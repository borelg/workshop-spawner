package server_test

import (
	"net/http"
	"testing"

	"workshop-spawner/internal/config"
	"workshop-spawner/internal/wsdfake"
)

// T5 (R5): a single-target upgrade must validate pid/name against the
// current inventory; an unknown workshop is a 404, not an async job that
// fails later against an arbitrary workshopd target.
func TestUpgradeSingleTargetValidatesInventory(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.Exec = wsdfake.ExecBehavior{Stdout: "1.20.0\n"}
	for _, body := range []string{
		`{"projectId":"p1","name":"ghost"}`,
		`{"projectId":"nope","name":"dev"}`,
	} {
		rsp, data := env.do(t, "POST", "/api/opencode/upgrade", body, false)
		if rsp.StatusCode != 404 {
			t.Fatalf("upgrade %s: got %d %v, want 404", body, rsp.StatusCode, data)
		}
	}
	rsp, data := env.do(t, "POST", "/api/opencode/upgrade", `{"projectId":"p1","name":"dev"}`, false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("known target upgrade: got %d %v, want 200", rsp.StatusCode, data)
	}
	job := waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" {
		t.Fatalf("known target job: %v", job)
	}
}

// T5 routed minor: the bearer scheme is case-insensitive per RFC 7235.
func TestBearerSchemeCaseInsensitive(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.AuthToken = "secret" })
	for _, header := range []string{"bearer secret", "BEARER secret", "BeArEr secret", "Bearer secret"} {
		req, _ := http.NewRequest("GET", env.http.URL+"/api/snapshot", nil)
		req.Header.Set("Authorization", header)
		rsp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		rsp.Body.Close()
		if rsp.StatusCode != 200 {
			t.Fatalf("Authorization %q: got %d, want 200", header, rsp.StatusCode)
		}
	}
	for _, header := range []string{"bearer wrong", "Bearer", "Basic secret", "bearersecret"} {
		req, _ := http.NewRequest("GET", env.http.URL+"/api/snapshot", nil)
		req.Header.Set("Authorization", header)
		rsp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		rsp.Body.Close()
		if rsp.StatusCode != 401 {
			t.Fatalf("Authorization %q: got %d, want 401", header, rsp.StatusCode)
		}
	}
}
