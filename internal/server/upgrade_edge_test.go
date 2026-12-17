package server_test

import (
	"net/http"
	"testing"

	"workshop-spawner/internal/config"
	"workshop-spawner/internal/wsdfake"
)

// Independent T5 probes (tester). Spec: single-target upgrade is validated
// against the CURRENT inventory (unknown pid/name -> 404, no job); known
// target starts a job; bearer scheme is case-insensitive (RFC 7235).

// Break caught: upgrade firing an async job against an arbitrary workshopd
// target without inventory validation, or validating only one of pid/name.
func TestUpgradeEdgeUnknownTargets404AndNoJob(t *testing.T) {
	env := newTestEnv(t, nil)
	_, before := env.do(t, "GET", "/api/jobs", "", false)
	nBefore := len(before["jobs"].([]any))
	for _, body := range []string{
		`{"projectId":"p1","name":"ghost"}`,   // known pid, unknown name
		`{"projectId":"nope","name":"dev"}`,   // unknown pid, known name
		`{"projectId":"nope","name":"ghost"}`, // both unknown
		`{"projectId":"p1","name":"DEV"}`,     // case must not fuzzy-match
		`{"projectId":"p1","name":"dev/../x"}`,
	} {
		rsp, data := env.do(t, "POST", "/api/opencode/upgrade", body, false)
		if rsp.StatusCode != 404 {
			t.Fatalf("upgrade %s: got %d %v, want 404", body, rsp.StatusCode, data)
		}
	}
	_, after := env.do(t, "GET", "/api/jobs", "", false)
	if n := len(after["jobs"].([]any)); n != nBefore {
		t.Fatalf("404 upgrades must not create jobs: %d -> %d", nBefore, n)
	}
}

// Break caught: missing pid/name silently treated as all=true, or a
// malformed body accepted.
func TestUpgradeEdgeMissingFields400(t *testing.T) {
	env := newTestEnv(t, nil)
	for _, body := range []string{
		`{"projectId":"p1"}`,
		`{"name":"dev"}`,
		`{}`,
		`not json`,
	} {
		rsp, data := env.do(t, "POST", "/api/opencode/upgrade", body, false)
		if rsp.StatusCode != 400 {
			t.Fatalf("upgrade %s: got %d %v, want 400", body, rsp.StatusCode, data)
		}
	}
}

// Break caught: inventory validation rejecting a KNOWN target, or the job
// never reaching done against the fake daemon.
func TestUpgradeEdgeKnownTargetJobDone(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.Exec = wsdfake.ExecBehavior{Stdout: "1.20.0\n"}
	rsp, data := env.do(t, "POST", "/api/opencode/upgrade", `{"projectId":"p1","name":"dev"}`, false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("known target: got %d %v, want 200 ok", rsp.StatusCode, data)
	}
	jobID, _ := data["jobId"].(string)
	if jobID == "" {
		t.Fatalf("no jobId: %v", data)
	}
	job := waitForJob(t, env, jobID)
	if job["status"] != "done" {
		t.Fatalf("known target job: %v", job)
	}
}

// Break caught: scheme comparison still case-sensitive, token comparison
// loosened (wrong token accepted), or "bearer" without the space accepted.
func TestBearerEdgeSchemeCaseAndWrongToken(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.AuthToken = "tok" })
	status := func(header string) int {
		req, _ := http.NewRequest("GET", env.http.URL+"/api/snapshot", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		rsp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		rsp.Body.Close()
		return rsp.StatusCode
	}
	for _, header := range []string{"bearer tok", "BEARER tok", "BeArEr tok", "Bearer tok"} {
		if got := status(header); got != 200 {
			t.Fatalf("Authorization %q: got %d, want 200", header, got)
		}
	}
	// NB: trailing-OWS cases ("bearer tok ") are stripped by net/http before
	// the handler sees them — framework behavior, not this code's contract.
	for _, header := range []string{"bearer wrong", "BEARER wrong", "Bearer", "bearer", "bearertok", "Basic tok", ""} {
		if got := status(header); got != 401 {
			t.Fatalf("Authorization %q: got %d, want 401", header, got)
		}
	}
}
