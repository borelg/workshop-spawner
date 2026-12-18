package server_test

// T12 round-1 re-verification probes (tester, independent of the implementer's
// server_test.go additions and of orphan_edge_test.go; self-contained so the
// file also compiles against the pre-fix scratch tree). Spec pins:
//  (c) orphan remove must re-check membership against a FRESH inventory: an
//      orphan adopted as a managed workshop AFTER the cache was taken must
//      yield 404 and the instance must survive (exact-name match path);
//  (d) duplicate bulk targets collapse to one action per (project,name) —
//      side-effect counts on the fake daemon, cross-project same-name NOT
//      collapsed, unknown targets still 404 with zero side effects;
//  (e) LXD GetInstance/Stats/PatchDevices escape traversal names: the RAW
//      request path seen by a mux-less unix-socket handler must stay contained
//      under /1.0/instances/<escaped-name>.

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"workshop-spawner/internal/enrich"
	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsdfake"
)

func scope2KindCounts(fd *wsdfake.Daemon) map[string]int {
	m := map[string]int{}
	for _, c := range fd.Changes {
		m[c.Kind]++
	}
	return m
}

func scope2OrphanNames(t *testing.T, env *testEnv) []string {
	t.Helper()
	_, data := env.do(t, "GET", "/api/snapshot", "", false)
	var out []string
	for _, o := range data["orphans"].([]any) {
		out = append(out, o.(map[string]any)["instance"].(string))
	}
	return out
}

func scope2Has(names []string, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}

// (c) Adoption after the cache: the workshop name equals the orphan instance
// name EXACTLY (a different match path than suffix matching). No client-side
// refresh happens — the handler must re-check on its own before deleting.
func TestOrphanRemoveRecheckAdoptedExactName(t *testing.T) {
	env := newTestEnv(t, nil)
	const adopted = "workshop-adopt-7"
	const stays = "workshop-stay-7"
	env.lxd.mu.Lock()
	env.lxd.orphans[adopted] = "Stopped"
	env.lxd.orphans[stays] = "Stopped"
	env.lxd.mu.Unlock()
	env.do(t, "POST", "/api/refresh", "{}", false)
	if got := scope2OrphanNames(t, env); !scope2Has(got, adopted) || !scope2Has(got, stays) {
		t.Fatalf("seed: cached snapshot must list both orphans, got %v", got)
	}

	// The instance becomes managed AFTER the cache was taken.
	env.fd.Workshops["p1"].Workshops = append(env.fd.Workshops["p1"].Workshops, &wsd.WorkshopInfo{
		ProjectID: "p1", Name: adopted, Base: "ubuntu@24.04", Status: "Stopped",
	})
	before := scope2KindCounts(env.fd)

	rsp, data := env.do(t, "POST", "/api/orphans/"+adopted+"/remove", `{"confirm":"`+adopted+`"}`, false)
	if rsp.StatusCode != 404 {
		t.Fatalf("adopted orphan remove: got %d, want 404 (re-check against fresh inventory): %v", rsp.StatusCode, data)
	}
	env.lxd.mu.Lock()
	nDeleted := len(env.lxd.deleted)
	_, stillThere := env.lxd.orphans[adopted]
	env.lxd.mu.Unlock()
	if nDeleted != 0 || !stillThere {
		t.Fatalf("now-managed instance must survive: deleted=%d still=%v", nDeleted, stillThere)
	}
	after := scope2KindCounts(env.fd)
	for _, kind := range []string{"stop", "start"} {
		if after[kind] != before[kind] {
			t.Fatalf("refused remove must not touch workshopd: %s %d->%d", kind, before[kind], after[kind])
		}
	}
	// The handler's own refresh must have updated the cached snapshot.
	got := scope2OrphanNames(t, env)
	if scope2Has(got, adopted) || !scope2Has(got, stays) {
		t.Fatalf("handler refresh must drop the adopted orphan and keep the real one: %v", got)
	}
	// The managed workshop is still served by the daemon.
	ws, err := env.client.Workshops(context.Background(), "p1")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, w := range ws.Workshops {
		if w.Name == adopted {
			found = true
		}
	}
	if !found {
		t.Fatalf("adopted workshop must remain managed: %+v", ws.Workshops)
	}
	// Control: a genuine orphan is still removable after the re-check change.
	rsp, data = env.do(t, "POST", "/api/orphans/"+stays+"/remove", `{"confirm":"`+stays+`"}`, false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("genuine orphan remove: %d %v", rsp.StatusCode, data)
	}
	env.lxd.mu.Lock()
	deleted := append([]string(nil), env.lxd.deleted...)
	_, adoptedStill := env.lxd.orphans[adopted]
	env.lxd.mu.Unlock()
	if len(deleted) != 1 || deleted[0] != stays || !adoptedStill {
		t.Fatalf("exactly the genuine orphan must be deleted: deleted=%v adoptedStill=%v", deleted, adoptedStill)
	}
}

// (d) Duplicate targets must collapse to ONE action per (project,name), proven
// by fake-daemon side-effect counts; same name in different projects must NOT
// collapse; an unknown target mixed with duplicates must still 404 and act on
// nothing.
func TestBulkDupTargetsDedupeSideEffects(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.Exec = wsdfake.ExecBehavior{Stdout: "1.20.0\n"}
	proj1 := filepath.Join(env.cfg.Home, "proj")
	proj2 := filepath.Join(env.cfg.Home, "proj2")
	for _, p := range []string{proj1, proj2} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	env.fd.Projects = append(env.fd.Projects, wsd.Project{ID: "p2", Path: proj2})
	env.fd.Workshops["p2"] = &wsd.Workshops{Workshops: []*wsd.WorkshopInfo{{
		ProjectID: "p2", Name: "dev", Base: "ubuntu@24.04", Status: "Running",
		Sdks: []*wsd.Sdk{{Name: "opencode"}},
	}}}
	env.do(t, "POST", "/api/refresh", "{}", false)

	// 4 targets, 2 distinct (project,name) pairs, same workshop name "dev" in
	// both projects: exactly 2 actions, one stop+remount+start per workshop.
	base := scope2KindCounts(env.fd)
	rsp, data := env.do(t, "POST", "/api/opencode/apply",
		`{"targets":[{"projectId":"p1","name":"dev"},{"projectId":"p2","name":"dev"},{"projectId":"p1","name":"dev"},{"projectId":"p2","name":"dev"}]}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("apply cross-project dups: %d %v", rsp.StatusCode, data)
	}
	job := waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" || len(job["steps"].([]any)) != 2 {
		t.Fatalf("apply dups must act once per distinct target (2 steps): %v", job)
	}
	after := scope2KindCounts(env.fd)
	if after["remount"]-base["remount"] != 2 || after["stop"]-base["stop"] != 2 || after["start"]-base["start"] != 2 {
		t.Fatalf("apply dups side effects: remount %d stop %d start %d (want 2/2/2)",
			after["remount"]-base["remount"], after["stop"]-base["stop"], after["start"]-base["start"])
	}

	// Triple duplicate of one target: upgrade execs exactly twice (upgrade +
	// installed-version probe), one job step.
	base = scope2KindCounts(env.fd)
	rsp, data = env.do(t, "POST", "/api/opencode/upgrade",
		`{"targets":[{"projectId":"p1","name":"dev"},{"projectId":"p1","name":"dev"},{"projectId":"p1","name":"dev"}]}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("upgrade dups: %d %v", rsp.StatusCode, data)
	}
	job = waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" || len(job["steps"].([]any)) != 1 {
		t.Fatalf("upgrade dups must act once: %v", job)
	}
	after = scope2KindCounts(env.fd)
	if after["exec"]-base["exec"] != 2 {
		t.Fatalf("upgrade dups exec delta=%d, want 2", after["exec"]-base["exec"])
	}

	// Duplicates must not mask an unknown target: 404, zero side effects.
	base = scope2KindCounts(env.fd)
	rsp, _ = env.do(t, "POST", "/api/opencode/upgrade",
		`{"targets":[{"projectId":"p1","name":"dev"},{"projectId":"p1","name":"nope"},{"projectId":"p1","name":"dev"}]}`, false)
	if rsp.StatusCode != 404 {
		t.Fatalf("dup+unknown: got %d, want 404", rsp.StatusCode)
	}
	after = scope2KindCounts(env.fd)
	for k, v := range after {
		if v != base[k] {
			t.Fatalf("dup+unknown must not act: kind %s %d->%d", k, base[k], v)
		}
	}

	// Squad install with dups across projects: 2 steps, manifest in both dirs.
	rsp, data = env.do(t, "POST", "/api/squad/install",
		`{"targets":[{"projectId":"p1","name":"dev"},{"projectId":"p2","name":"dev"},{"projectId":"p1","name":"dev"}]}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("squad dups: %d %v", rsp.StatusCode, data)
	}
	job = waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" || len(job["steps"].([]any)) != 2 {
		t.Fatalf("squad dups must act once per distinct target: %v", job)
	}
	for _, root := range []string{proj1, proj2} {
		if _, err := os.Stat(filepath.Join(root, ".opencode", "coding-squad.json")); err != nil {
			t.Fatalf("squad manifest missing in %s: %v", root, err)
		}
	}
}

// (e) Raw-handler path pin: a mux-less unix-socket server records the exact
// request line path. Traversal/space/query/fragment characters in instance
// names must arrive percent-escaped and contained under /1.0/instances/.
func TestLXDClientEscapesTraversalNamesRawPath(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "lxd.socket")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	type req struct{ method, path string }
	var mu sync.Mutex
	var got []req
	h := func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, req{r.Method, r.URL.EscapedPath()})
		mu.Unlock()
		switch {
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/state"):
			json.NewEncoder(w).Encode(map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{
				"cpu": map[string]any{"usage": 0}, "memory": map[string]any{"usage": 4096, "total": 8192}, "disk": map[string]any{},
			}})
		case r.Method == "PATCH":
			json.NewEncoder(w).Encode(map[string]any{"type": "sync", "status_code": 200})
		default:
			json.NewEncoder(w).Encode(map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{
				"name": "contained", "status": "Stopped",
			}})
		}
	}
	srv := &http.Server{Handler: http.HandlerFunc(h)}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close(); ln.Close() })

	lxd := enrich.NewLXD(socket, "")
	ctx := context.Background()
	names := []struct{ name, esc string }{
		{"../evil", "..%2Fevil"},
		{"x/../../y", "x%2F..%2F..%2Fy"},
		{"a b", "a%20b"},
		{"q?z#f", "q%3Fz%23f"},
	}
	var want []req
	for _, n := range names {
		if _, err := lxd.GetInstance(ctx, n.name); err != nil {
			t.Fatalf("GetInstance(%q): %v", n.name, err)
		}
		if err := lxd.PatchDevices(ctx, n.name, map[string]any{"spawner-x": nil}); err != nil {
			t.Fatalf("PatchDevices(%q): %v", n.name, err)
		}
		stats := lxd.Stats(ctx, enrich.LXDInstance{Name: n.name, Status: "Running"})
		if stats.MemUsage != 4096 {
			t.Fatalf("Stats(%q) must round-trip the escaped /state path: %+v", n.name, stats)
		}
		want = append(want,
			req{"GET", "/1.0/instances/" + n.esc},
			req{"PATCH", "/1.0/instances/" + n.esc},
			req{"GET", "/1.0/instances/" + n.esc + "/state"},
		)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != len(want) {
		t.Fatalf("raw requests: got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("raw request %d: got %+v, want %+v (name must be escaped, path contained)", i, got[i], want[i])
		}
	}
}
