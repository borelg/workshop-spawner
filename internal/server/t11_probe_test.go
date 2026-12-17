package server_test

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// Independent T11 probe (tester). Spec: plan Task T11 + Review Focus 4 —
// long jobs stay observable and cancellable across page navigation.
// The header badge count is derived client-side from GET /api/jobs by counting
// status=="running"; this pins the server side of that contract with a REAL
// spawn job held mid-flight by the fake-daemon stall seam: running with steps
// in the list, cancel flips it to error/"cancelled" (steps no longer running),
// the running count drops to 0, cancel is idempotent, unknown ids 404.
func TestT11ProbeSpawnCancelObservableInJobsList(t *testing.T) {
	env := newTestEnv(t, nil)
	release := stallFakeDaemon(t, env)

	path := filepath.Join(env.cfg.SpawnRoot, "t11probe")
	body := fmt.Sprintf(`{"path":%q,"name":"dev","base":"ubuntu@24.04"}`, path)
	rsp, data := env.do(t, "POST", "/api/spawn", body, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("spawn: %d %v", rsp.StatusCode, data)
	}
	jobID := data["jobId"].(string)

	// Hold until the register step is running: the job is observable mid-flight.
	deadline := time.Now().Add(5 * time.Second)
	var job map[string]any
	for {
		_, d := env.do(t, "GET", "/api/jobs/"+jobID, "", false)
		job = d["job"].(map[string]any)
		steps := job["steps"].([]any)
		if len(steps) > 1 && steps[1].(map[string]any)["status"] == "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job never reached register: %v", job)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job["kind"] != "spawn" || job["status"] != "running" {
		t.Fatalf("mid-flight spawn job: %v", job)
	}

	// Badge source: the list shows the running job with steps; exactly one
	// status=="running" entry, which is what the client formula counts.
	_, data = env.do(t, "GET", "/api/jobs", "", false)
	jobs := data["jobs"].([]any)
	running := 0
	var listed map[string]any
	for _, j := range jobs {
		jm := j.(map[string]any)
		if jm["status"] == "running" {
			running++
		}
		if jm["id"] == jobID {
			listed = jm
		}
	}
	if listed == nil || running != 1 {
		t.Fatalf("running spawn job must be the only running entry: running=%d listed=%v", running, listed)
	}
	if steps, ok := listed["steps"].([]any); !ok || len(steps) == 0 {
		t.Fatalf("listed job must carry steps for the panel: %v", listed)
	}

	// Cancel via the endpoint the UI posts to.
	rsp, data = env.do(t, "POST", "/api/jobs/"+jobID+"/cancel", "{}", false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("cancel: %d %v", rsp.StatusCode, data)
	}
	_, data = env.do(t, "GET", "/api/jobs/"+jobID, "", false)
	job = data["job"].(map[string]any)
	if job["status"] != "error" || job["error"] != "cancelled" {
		t.Fatalf("cancelled job: %v", job)
	}
	for _, s := range job["steps"].([]any) {
		if sm := s.(map[string]any); sm["status"] == "running" {
			t.Fatalf("no step may stay running after cancel: %v", sm)
		}
	}

	// Let the stalled daemon call fail; the cancelled state must survive.
	release()
	waitForJob(t, env, jobID)
	_, data = env.do(t, "GET", "/api/jobs", "", false)
	running = 0
	found := false
	for _, j := range data["jobs"].([]any) {
		jm := j.(map[string]any)
		if jm["status"] == "running" {
			running++
		}
		if jm["id"] == jobID {
			found = true
			if jm["status"] != "error" || jm["error"] != "cancelled" {
				t.Fatalf("cancelled job must stay cancelled in the list: %v", jm)
			}
		}
	}
	if !found || running != 0 {
		t.Fatalf("badge count must drop to 0 after cancel: found=%v running=%d", found, running)
	}

	// Idempotency: a second cancel on the finished job must not change state.
	rsp, _ = env.do(t, "POST", "/api/jobs/"+jobID+"/cancel", "{}", false)
	if rsp.StatusCode != 200 {
		t.Fatalf("second cancel status: %d", rsp.StatusCode)
	}
	_, data = env.do(t, "GET", "/api/jobs/"+jobID, "", false)
	job = data["job"].(map[string]any)
	if job["status"] != "error" || job["error"] != "cancelled" {
		t.Fatalf("second cancel changed state: %v", job)
	}

	// Unknown ids are 404 on both read and cancel.
	rsp, _ = env.do(t, "GET", "/api/jobs/does-not-exist", "", false)
	if rsp.StatusCode != 404 {
		t.Fatalf("unknown job GET: %d", rsp.StatusCode)
	}
	rsp, _ = env.do(t, "POST", "/api/jobs/does-not-exist/cancel", "{}", false)
	if rsp.StatusCode != 404 {
		t.Fatalf("unknown job cancel: %d", rsp.StatusCode)
	}
}
