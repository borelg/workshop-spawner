package server_test

// Independent edge-case verification for plan task T7 (JobManager correctness
// + jobs API). Assertions here are derived from the spec, not from the
// implementer's tests. Manager-level tests use only the exported API; stored
// CreatedAt is adjusted through the exported field of the *Job New returns
// (single-goroutine, no concurrent access).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"workshop-spawner/internal/config"
	"workshop-spawner/internal/server"
)

// --- 1. Steps aliasing probe ---------------------------------------------

// Breaks if Get/List return a snapshot whose Steps share the stored backing
// array (the pre-T7 shallow `return *job` bug).
func TestEdgeGetStepsAliasing(t *testing.T) {
	m := server.NewJobManager()
	j := m.New("spawn", []string{"a", "b"})
	m.Step(j.ID, "a", "running", "d1")

	s1, ok := m.Get(j.ID)
	if !ok {
		t.Fatal("job not found")
	}
	s1.Steps[0].Status = "tampered"
	s1.Steps[0].Detail = "tampered"
	s1.Steps[1].Name = "tampered"

	s2, _ := m.Get(j.ID)
	if s2.Steps[0].Name != "a" || s2.Steps[0].Status != "running" || s2.Steps[0].Detail != "d1" {
		t.Fatalf("Get leaked Steps backing array: %+v", s2.Steps)
	}
	if s2.Steps[1].Name != "b" {
		t.Fatalf("Get leaked Steps name: %+v", s2.Steps[1])
	}

	// Same probe through List.
	l := m.List()
	l[0].Steps[0].Status = "tampered-via-list"
	s3, _ := m.Get(j.ID)
	if s3.Steps[0].Status != "running" {
		t.Fatalf("List leaked Steps backing array: %+v", s3.Steps)
	}
}

// --- 2. Result aliasing probes -------------------------------------------

// Breaks if copyResult does not recurse into nested maps / slices.
func TestEdgeGetResultAliasing(t *testing.T) {
	m := server.NewJobManager()
	j := m.New("spawn", []string{"a"})
	m.SetResult(j.ID, map[string]any{
		"name":   "dev",
		"nested": map[string]any{"k": "v"},
		"list":   []any{map[string]any{"x": "y"}},
	})

	s1, _ := m.Get(j.ID)
	res := s1.Result.(map[string]any)
	res["name"] = "tampered"
	res["extra"] = "tampered"
	res["nested"].(map[string]any)["k"] = "tampered"
	res["list"].([]any)[0].(map[string]any)["x"] = "tampered"

	s2, _ := m.Get(j.ID)
	r2 := s2.Result.(map[string]any)
	if r2["name"] != "dev" {
		t.Fatalf("top-level Result map leaked: %v", r2)
	}
	if _, extra := r2["extra"]; extra {
		t.Fatalf("added key leaked into stored Result: %v", r2)
	}
	if r2["nested"].(map[string]any)["k"] != "v" {
		t.Fatalf("nested Result map leaked: %v", r2)
	}
	if r2["list"].([]any)[0].(map[string]any)["x"] != "y" {
		t.Fatalf("Result slice element leaked: %v", r2)
	}
}

// Breaks if copyResult only special-cases map[string]any: SetResult accepts
// any, and a typed map is a legal JSON-shaped Result. Spec: "Get deep-copies
// Steps and Result".
func TestEdgeGetResultTypedMapAliasing(t *testing.T) {
	m := server.NewJobManager()
	j := m.New("spawn", []string{"a"})
	m.SetResult(j.ID, map[string]string{"k": "v"})

	s1, _ := m.Get(j.ID)
	s1.Result.(map[string]string)["k"] = "tampered"

	s2, _ := m.Get(j.ID)
	if got := s2.Result.(map[string]string)["k"]; got != "v" {
		t.Fatalf("typed-map Result leaked: got %q, want %q", got, "v")
	}
}

// --- 3. Cancel semantics --------------------------------------------------

// Breaks if Cancel does not mark error/"cancelled", does not flip running
// steps, invokes the cancel func more than once, or if Finish/Step can
// resurrect a cancelled job (pre-T7 Finish had no status guard).
func TestEdgeCancelSemantics(t *testing.T) {
	m := server.NewJobManager()

	if m.Cancel("ghost") {
		t.Fatal("Cancel of unknown id must return false")
	}

	j := m.New("spawn", []string{"a", "b", "c"})
	m.Step(j.ID, "a", "done", "ok")
	m.Step(j.ID, "b", "running", "")
	calls := 0
	m.RegisterCancel(j.ID, func() { calls++ })

	if !m.Cancel(j.ID) {
		t.Fatal("Cancel of running job returned false")
	}
	if calls != 1 {
		t.Fatalf("cancel func called %d times, want 1", calls)
	}
	snap, _ := m.Get(j.ID)
	if snap.Status != "error" || snap.Error != "cancelled" {
		t.Fatalf("cancelled job: status=%q error=%q", snap.Status, snap.Error)
	}
	wantSteps := []string{"done", "error", "pending"}
	for i, want := range wantSteps {
		if snap.Steps[i].Status != want {
			t.Fatalf("step %s: got %q, want %q", snap.Steps[i].Name, snap.Steps[i].Status, want)
		}
	}

	// Double cancel: idempotent, no second invocation, state unchanged.
	if m.Cancel(j.ID) {
		t.Fatal("second Cancel must return false")
	}
	if calls != 1 {
		t.Fatalf("cancel func called %d times after double cancel, want 1", calls)
	}

	// Late Finish(nil) / Finish(err) must not resurrect or overwrite.
	m.Finish(j.ID, nil)
	m.Finish(j.ID, errors.New("boom"))
	snap, _ = m.Get(j.ID)
	if snap.Status != "error" || snap.Error != "cancelled" {
		t.Fatalf("Finish overwrote cancellation: status=%q error=%q", snap.Status, snap.Error)
	}

	// Late Step calls must not resurrect the job to running/done.
	m.Step(j.ID, "b", "running", "")
	m.Step(j.ID, "c", "done", "")
	snap, _ = m.Get(j.ID)
	if snap.Status != "error" || snap.Error != "cancelled" {
		t.Fatalf("Step resurrected cancelled job: status=%q error=%q", snap.Status, snap.Error)
	}

	// Cancel of an already-done job is false.
	j2 := m.New("spawn", []string{"a"})
	m.Finish(j2.ID, nil)
	if m.Cancel(j2.ID) {
		t.Fatal("Cancel of done job must return false")
	}
}

// --- 4. End-to-end spawn cancel against a held fake daemon ----------------

// Breaks if the cancel endpoint does not stop the spawn worker: the fake
// daemon is stalled (its ServeHTTP holds the daemon mutex while decoding a
// never-ending request body), so the job is parked in "register". Cancel must
// end the job error/"cancelled" and no later step may complete.
func TestEdgeSpawnCancelE2E(t *testing.T) {
	env := newTestEnv(t, nil)

	// Stall the fake: POST with a pipe body that is never written.
	pr, pw := io.Pipe()
	stall := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", env.client.SocketPath())
		},
	}}
	stallDone := make(chan struct{})
	go func() {
		defer close(stallDone)
		req, _ := http.NewRequest("POST", "http://localhost/v1/projects", pr)
		if rsp, err := stall.Do(req); err == nil {
			rsp.Body.Close()
		}
	}()
	t.Cleanup(func() {
		pw.Close()
		pr.Close()
		<-stallDone
	})

	// Wait until the fake is actually blocked.
	deadline := time.Now().Add(5 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		_, err := env.client.SysInfo(ctx)
		cancel()
		if err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake daemon did not stall")
		}
		time.Sleep(20 * time.Millisecond)
	}

	path := filepath.Join(env.cfg.SpawnRoot, "edgecancel")
	body := fmt.Sprintf(`{"path":%q,"name":"dev","base":"ubuntu@24.04"}`, path)
	// Setup (inventory OC annotate) may already have created daemon changes;
	// the invariant is that the cancelled spawn creates no NEW ones.
	changesBefore := len(env.fd.Changes)
	rsp, data := env.do(t, "POST", "/api/spawn", body, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("spawn: %d %v", rsp.StatusCode, data)
	}
	jobID := data["jobId"].(string)

	// Park in register (EnsureProject blocks on the stalled fake).
	deadline = time.Now().Add(5 * time.Second)
	var job map[string]any
	for {
		_, d := env.do(t, "GET", "/api/jobs/"+jobID, "", false)
		job = d["job"].(map[string]any)
		steps := job["steps"].([]any)
		if steps[1].(map[string]any)["status"] == "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job never reached register: %v", job)
		}
		time.Sleep(20 * time.Millisecond)
	}

	rsp, data = env.do(t, "POST", "/api/jobs/"+jobID+"/cancel", "{}", false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("cancel: %d %v", rsp.StatusCode, data)
	}

	assertCancelled := func(when string) {
		_, d := env.do(t, "GET", "/api/jobs/"+jobID, "", false)
		j := d["job"].(map[string]any)
		if j["status"] != "error" || j["error"] != "cancelled" {
			t.Fatalf("%s: job not cancelled: %v", when, j)
		}
		steps := j["steps"].([]any)
		for _, idx := range []int{2, 3, 4, 5} { // launch, config, opencode, squad
			st := steps[idx].(map[string]any)
			if st["status"] != "pending" {
				t.Fatalf("%s: step %v progressed after cancel: %v", when, st["name"], st)
			}
		}
	}
	assertCancelled("immediately after cancel")

	// Release the stall; the worker must still not progress.
	pw.Close()
	<-stallDone
	time.Sleep(300 * time.Millisecond)
	assertCancelled("after stall released")

	if env.fd.LastAction != nil {
		t.Fatalf("spawn posted a workshop action after cancel: %v", env.fd.LastAction)
	}
	if n := len(env.fd.Changes); n != changesBefore {
		t.Fatalf("cancelled spawn created new daemon changes: before=%d after=%d", changesBefore, n)
	}
}

// --- 5. HTTP security parity for jobs endpoints ---------------------------

// Breaks if GET /api/jobs or POST cancel are mounted outside secure(), or if
// GET starts requiring CSRF / POST stops requiring it.
func TestEdgeJobsHTTPSecurity(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.AuthToken = "secret" })

	// GET without bearer -> 401.
	rsp, _ := env.do(t, "GET", "/api/jobs", "", false)
	if rsp.StatusCode != 401 {
		t.Fatalf("GET /api/jobs without bearer: got %d, want 401", rsp.StatusCode)
	}
	// GET with bearer but WITHOUT CSRF header -> 200 (GET is CSRF-exempt).
	req, _ := http.NewRequest("GET", env.http.URL+"/api/jobs", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rsp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]any
	json.NewDecoder(rsp2.Body).Decode(&data)
	rsp2.Body.Close()
	if rsp2.StatusCode != 200 {
		t.Fatalf("GET /api/jobs with bearer, no CSRF: got %d, want 200", rsp2.StatusCode)
	}
	if _, ok := data["jobs"].([]any); !ok {
		t.Fatalf("expected jobs array: %v", data)
	}

	// POST cancel without bearer (CSRF present) -> 401.
	rsp, _ = env.do(t, "POST", "/api/jobs/ghost/cancel", "{}", false)
	if rsp.StatusCode != 401 {
		t.Fatalf("cancel without bearer: got %d, want 401", rsp.StatusCode)
	}
	// POST cancel with bearer, without CSRF -> 403.
	req, _ = http.NewRequest("POST", env.http.URL+"/api/jobs/ghost/cancel", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer secret")
	rsp2, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rsp2.Body.Close()
	if rsp2.StatusCode != 403 {
		t.Fatalf("cancel without CSRF: got %d, want 403", rsp2.StatusCode)
	}
	// POST cancel with bearer+CSRF but evil Origin -> 403.
	for _, origin := range []string{"http://evil.com", "http://127.0.0.1:1"} {
		req, _ = http.NewRequest("POST", env.http.URL+"/api/jobs/ghost/cancel", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("X-CSRF-Token", env.csrf)
		req.Header.Set("Origin", origin)
		rsp2, err = http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		rsp2.Body.Close()
		if rsp2.StatusCode != 403 {
			t.Fatalf("cancel with Origin %s: got %d, want 403", origin, rsp2.StatusCode)
		}
	}
	// Fully legitimate request passes middleware and reaches the handler:
	// unknown id -> 404 (not 401/403).
	req, _ = http.NewRequest("POST", env.http.URL+"/api/jobs/ghost/cancel", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("X-CSRF-Token", env.csrf)
	req.Header.Set("Origin", env.http.URL)
	rsp2, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rsp2.Body.Close()
	if rsp2.StatusCode != 404 {
		t.Fatalf("legitimate cancel of unknown id: got %d, want 404", rsp2.StatusCode)
	}

	// Without auth-token configured, GET /api/jobs needs no headers at all.
	env2 := newTestEnv(t, nil)
	rsp3, err := http.Get(env2.http.URL + "/api/jobs")
	if err != nil {
		t.Fatal(err)
	}
	rsp3.Body.Close()
	if rsp3.StatusCode != 200 {
		t.Fatalf("GET /api/jobs without auth configured: got %d, want 200", rsp3.StatusCode)
	}
}

// Cancel of a finished job over HTTP is a no-op 200 (spec: 404 only unknown).
func TestEdgeCancelFinishedJobHTTP(t *testing.T) {
	env := newTestEnv(t, nil)
	rsp, data := env.do(t, "POST", "/api/spawn",
		fmt.Sprintf(`{"path":%q,"name":"dev","base":"ubuntu@24.04"}`, filepath.Join(env.cfg.SpawnRoot, "finproj")), false)
	if rsp.StatusCode != 200 {
		t.Fatalf("spawn: %d %v", rsp.StatusCode, data)
	}
	jobID := data["jobId"].(string)
	job := waitForJob(t, env, jobID)
	if job["status"] != "done" {
		t.Fatalf("spawn job: %v", job)
	}
	rsp, data = env.do(t, "POST", "/api/jobs/"+jobID+"/cancel", "{}", false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("cancel finished job: %d %v", rsp.StatusCode, data)
	}
	_, d := env.do(t, "GET", "/api/jobs/"+jobID, "", false)
	j := d["job"].(map[string]any)
	if j["status"] != "done" {
		t.Fatalf("cancel of finished job changed state: %v", j)
	}
}

// --- 6. Prune: hard cap 500 + age >1h -------------------------------------

// Breaks if the cap is not enforced, evicts the wrong end, or drops running
// jobs in preference to finished ones.
func TestEdgePruneHardCap600(t *testing.T) {
	m := server.NewJobManager()
	base := time.Now().Add(-30 * time.Minute) // all synthetic ages < 1h: cap path only
	ids := make([]string, 600)
	for i := 0; i < 600; i++ {
		j := m.New("spawn", []string{"a"})
		j.CreatedAt = base.Add(time.Duration(i) * time.Millisecond)
		m.Finish(j.ID, nil)
		ids[i] = j.ID
	}
	list := m.List()
	if len(list) != 500 {
		t.Fatalf("hard cap: got %d jobs, want 500", len(list))
	}
	if list[0].ID != ids[599] || list[499].ID != ids[100] {
		t.Fatalf("cap kept wrong end: newest=%s oldest=%s", list[0].ID, list[499].ID)
	}
	for i := 0; i < 100; i++ {
		if _, ok := m.Get(ids[i]); ok {
			t.Fatalf("oldest finished job %d not evicted at cap", i)
		}
	}
	for i := 100; i < 600; i++ {
		if _, ok := m.Get(ids[i]); !ok {
			t.Fatalf("recent job %d wrongly evicted at cap", i)
		}
	}
}

func TestEdgePruneCapPrefersFinished(t *testing.T) {
	m := server.NewJobManager()
	run := m.New("spawn", []string{"a"})
	run.CreatedAt = time.Now().Add(-2 * time.Hour) // oldest, but running
	for i := 0; i < 501; i++ {
		j := m.New("spawn", []string{"a"})
		m.Finish(j.ID, nil)
	}
	if _, ok := m.Get(run.ID); !ok {
		t.Fatal("running job evicted at cap while finished jobs were available")
	}
	if n := len(m.List()); n != 500 {
		t.Fatalf("cap with running job: got %d, want 500", n)
	}
}

// Breaks if age prune evicts running jobs, keeps finished jobs older than 1h,
// or evicts finished jobs younger than 1h.
func TestEdgePruneAge(t *testing.T) {
	m := server.NewJobManager()
	now := time.Now()

	oldDone := m.New("spawn", []string{"a"})
	m.Finish(oldDone.ID, nil)
	oldDone.CreatedAt = now.Add(-2 * time.Hour)

	oldRunning := m.New("spawn", []string{"a"})
	oldRunning.CreatedAt = now.Add(-2 * time.Hour)

	recentDone := m.New("spawn", []string{"a"})
	m.Finish(recentDone.ID, nil)

	youngDone := m.New("spawn", []string{"a"})
	m.Finish(youngDone.ID, nil)
	youngDone.CreatedAt = now.Add(-59 * time.Minute)

	m.New("spawn", []string{"a"}) // trigger prune

	if _, ok := m.Get(oldDone.ID); ok {
		t.Fatal("finished job older than 1h not evicted")
	}
	if _, ok := m.Get(oldRunning.ID); !ok {
		t.Fatal("running job older than 1h must not be age-evicted")
	}
	if _, ok := m.Get(recentDone.ID); !ok {
		t.Fatal("recent finished job wrongly evicted")
	}
	if _, ok := m.Get(youngDone.ID); !ok {
		t.Fatal("finished job younger than 1h wrongly evicted")
	}
}

// --- List ordering ---------------------------------------------------------

// Breaks if List is not CreatedAt-descending or returns a nil empty slice.
func TestEdgeListOrderDesc(t *testing.T) {
	m := server.NewJobManager()
	if l := m.List(); l == nil || len(l) != 0 {
		t.Fatalf("empty List: got %#v, want non-nil empty", l)
	}
	now := time.Now()
	j1 := m.New("spawn", []string{"a"})
	j2 := m.New("apply-config", []string{"a"})
	j3 := m.New("spawn", []string{"a"})
	j1.CreatedAt = now.Add(-2 * time.Hour)
	j2.CreatedAt = now.Add(-time.Hour)
	j3.CreatedAt = now
	l := m.List()
	if len(l) != 3 || l[0].ID != j3.ID || l[1].ID != j2.ID || l[2].ID != j1.ID {
		ids := []string{}
		for _, j := range l {
			ids = append(ids, j.ID)
		}
		t.Fatalf("List not CreatedAt desc: %v", ids)
	}
}

// --- 7. Concurrency ---------------------------------------------------------

// Breaks (under -race) if any manager path touches shared state without the
// mutex, or if snapshots alias live memory while writers mutate it.
func TestEdgeConcurrentStepGetListMarshal(t *testing.T) {
	m := server.NewJobManager()
	j := m.New("spawn", []string{"a", "b"})
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				status := "running"
				if i%2 == 0 {
					status = "done"
				}
				m.Step(j.ID, "a", status, fmt.Sprintf("g%d-i%d", g, i))
				m.SetResult(j.ID, map[string]any{"g": g, "nested": map[string]any{"i": i}})
				snap, ok := m.Get(j.ID)
				if !ok {
					t.Error("job disappeared during concurrent access")
					return
				}
				if _, err := json.Marshal(snap); err != nil {
					t.Errorf("marshal Get: %v", err)
					return
				}
				if _, err := json.Marshal(m.List()); err != nil {
					t.Errorf("marshal List: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}

// Breaks if concurrent Finish/Step can resurrect a cancelled job, or race
// with Cancel's state mutation.
func TestEdgeCancelThenConcurrentFinish(t *testing.T) {
	m := server.NewJobManager()
	j := m.New("spawn", []string{"a", "b"})
	m.RegisterCancel(j.ID, func() {})
	if !m.Cancel(j.ID) {
		t.Fatal("Cancel returned false")
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				m.Finish(j.ID, nil)
				m.Step(j.ID, "a", "done", "")
				snap, ok := m.Get(j.ID)
				if !ok {
					t.Error("job disappeared")
					return
				}
				if snap.Status != "error" || snap.Error != "cancelled" {
					t.Errorf("cancelled job resurrected: %q %q", snap.Status, snap.Error)
					return
				}
				if _, err := json.Marshal(m.List()); err != nil {
					t.Errorf("marshal List: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
}
