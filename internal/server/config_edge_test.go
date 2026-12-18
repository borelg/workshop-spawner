package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"workshop-spawner/internal/oc"
	"workshop-spawner/internal/wsdfake"
)

const leakSecret = "sk-LEAK-123"

func configPath(env *testEnv) string {
	return filepath.Join(env.cfg.OpencodeConfigDir, "opencode.json")
}

func plantConfig(t *testing.T, env *testEnv, content string) {
	t.Helper()
	if err := os.MkdirAll(env.cfg.OpencodeConfigDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath(env), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Probe 3: invalid stored JSON (several malformed shapes) carrying a secret ->
// 422, invalid:true, ok:false, NO config field and NO key material in the body.
func TestEdgeGetConfigInvalidFailsClosedNoLeak(t *testing.T) {
	bad := []string{
		`{"provider":{"p":{"options":{"apiKey":"` + leakSecret + `"}}`, // truncated
		`{"provider":{}} trailing garbage ` + leakSecret,               // trailing junk
		``,                                  // empty file
		`   `,                               // whitespace only
		`{"apiKey":"` + leakSecret + `"\q}`, // bad escape
		`{not json at all ` + leakSecret,
	}
	for i, content := range bad {
		env := newTestEnv(t, nil)
		plantConfig(t, env, content)
		rsp, data := env.do(t, "GET", "/api/opencode/config", "", false)
		if rsp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("case %d: got %d, want 422", i, rsp.StatusCode)
		}
		if data["ok"] != false || data["invalid"] != true || data["error"] != "stored config is not valid JSON" {
			t.Fatalf("case %d: unexpected 422 body: %v", i, data)
		}
		if _, has := data["config"]; has {
			t.Fatalf("case %d: 422 body must not carry config: %v", i, data)
		}
		body, _ := json.Marshal(data)
		if strings.Contains(string(body), leakSecret) {
			t.Fatalf("case %d: 422 body leaks secret: %s", i, body)
		}
	}
}

// Probe 3: valid stored JSON with apiKey -> 200, masked sentinel, never the key.
func TestEdgeGetConfigValidMasksKey(t *testing.T) {
	env := newTestEnv(t, nil)
	plantConfig(t, env, `{"provider":{"p":{"options":{"apiKey":"`+leakSecret+`"}}}}`)
	rsp, data := env.do(t, "GET", "/api/opencode/config", "", false)
	if rsp.StatusCode != 200 {
		t.Fatalf("valid config: got %d, want 200", rsp.StatusCode)
	}
	cfg, _ := data["config"].(string)
	if strings.Contains(cfg, leakSecret) {
		t.Fatalf("GET leaked full key: %s", cfg)
	}
	if !strings.Contains(cfg, oc.MaskSentinel) {
		t.Fatalf("GET missing mask sentinel: %s", cfg)
	}
}

// Probe 3: PUT valid -> GET round-trip; re-PUT the masked GET restores the real
// key on disk (sentinel restore intact), and GET never returns the full key.
func TestEdgeConfigPutGetRoundTripRestoresSentinel(t *testing.T) {
	env := newTestEnv(t, nil)
	original := `{"provider":{"p":{"options":{"apiKey":"` + leakSecret + `"}}}}`
	rsp, data := env.do(t, "PUT", "/api/opencode/config", fmt.Sprintf(`{"config":%q}`, original), false)
	if rsp.StatusCode != 200 {
		t.Fatalf("put: %d %v", rsp.StatusCode, data)
	}
	rsp, data = env.do(t, "GET", "/api/opencode/config", "", false)
	if rsp.StatusCode != 200 {
		t.Fatalf("get: %d", rsp.StatusCode)
	}
	masked, _ := data["config"].(string)
	if strings.Contains(masked, leakSecret) || !strings.Contains(masked, oc.MaskSentinel) {
		t.Fatalf("masked GET wrong: %s", masked)
	}
	// Round-trip the masked content back; the sentinel must restore the key.
	rsp, data = env.do(t, "PUT", "/api/opencode/config", fmt.Sprintf(`{"config":%q}`, masked), false)
	if rsp.StatusCode != 200 {
		t.Fatalf("put masked: %d %v", rsp.StatusCode, data)
	}
	stored, err := os.ReadFile(configPath(env))
	if err != nil || !strings.Contains(string(stored), leakSecret) {
		t.Fatalf("sentinel not restored on disk: %v %s", err, stored)
	}
	if strings.Contains(string(stored), oc.MaskSentinel) {
		t.Fatalf("sentinel persisted instead of restored: %s", stored)
	}
	// GET again still masks.
	_, data = env.do(t, "GET", "/api/opencode/config", "", false)
	if cfg, _ := data["config"].(string); strings.Contains(cfg, leakSecret) {
		t.Fatalf("GET leaked key after round-trip: %s", cfg)
	}
}

// Probe 4: PUT invalid JSON body -> 400 (pin the contract), and the stored
// config is left untouched (no corruption on rejected writes).
func TestEdgePutConfigInvalidBody400(t *testing.T) {
	env := newTestEnv(t, nil)
	good := `{"provider":{"p":{"options":{"apiKey":"keep-me"}}}}`
	rsp, _ := env.do(t, "PUT", "/api/opencode/config", fmt.Sprintf(`{"config":%q}`, good), false)
	if rsp.StatusCode != 200 {
		t.Fatalf("seed put: %d", rsp.StatusCode)
	}
	before, _ := os.ReadFile(configPath(env))

	invalid := []string{
		`{"config":"not json"}`,
		`{"config":""}`,
		`{"config":"[1,2,3]"}`,           // valid JSON, not an object
		`{"config":"null"}`,              // null doc
		`{"config":"{\"provider\":42}"}`, // provider wrong type
		`not a json request body`,        // malformed envelope
	}
	for i, body := range invalid {
		rsp, data := env.do(t, "PUT", "/api/opencode/config", body, false)
		if rsp.StatusCode != http.StatusBadRequest {
			t.Fatalf("case %d: got %d, want 400 (data=%v)", i, rsp.StatusCode, data)
		}
		after, _ := os.ReadFile(configPath(env))
		if string(after) != string(before) {
			t.Fatalf("case %d: rejected PUT modified stored config", i)
		}
	}
}

// Probe 2: cancel an apply job mid-remount via the jobs cancel API -> the
// workshop is STILL restarted (recoverStopped uses context.WithoutCancel).
// Polling for the remount change guarantees the stop already succeeded, so the
// workshop must end Running regardless of exactly where the cancel lands.
func TestEdgeApplyCancelledMidRemountStillRestarts(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.FailNext = map[string]string{"remount": "mount denied"}
	rsp, data := env.do(t, "POST", "/api/opencode/apply", `{"all":true}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("apply: %d %v", rsp.StatusCode, data)
	}
	jobID := data["jobId"].(string)

	// Wait until the remount change exists (stop fully succeeded, remount in
	// flight or failed), then cancel through the public jobs API.
	deadline := time.Now().Add(5 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		chgs, err := env.client.Changes(ctx, "")
		cancel()
		seen := false
		if err == nil {
			for _, chg := range chgs {
				if chg.Kind == "remount" {
					seen = true
				}
			}
		}
		if seen {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("remount change never appeared")
		}
		time.Sleep(time.Millisecond)
	}
	rsp, data = env.do(t, "POST", "/api/jobs/"+jobID+"/cancel", "{}", false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("cancel: %d %v", rsp.StatusCode, data)
	}

	job := waitForJob(t, env, jobID)
	if job["status"] != "error" {
		t.Fatalf("cancelled apply job should be error: %v", job)
	}
	// The safety invariant: the workshop is restarted despite the cancel.
	if got := env.fd.Workshops["p1"].Workshops[0].Status; got != "Running" {
		t.Fatalf("workshop must be restarted despite cancel, got %s", got)
	}
	// JobManager.Cancel marks the job "cancelled" and makes later Step/Finish
	// no-ops, so the job error is timing-dependent: either "cancelled" (cancel
	// won the race) or the apply error noting the restart. Both are valid; the
	// restart itself must have been issued and succeeded.
	jobErr, _ := job["error"].(string)
	if jobErr != "cancelled" && !strings.Contains(jobErr, "restarted") {
		t.Fatalf("job error should be cancelled or note restart: %q", jobErr)
	}
	var restartErr string
	starts := 0
	for _, chg := range env.fd.Changes {
		if chg.Kind == "start" {
			starts++
			restartErr = chg.Err
		}
	}
	if starts == 0 {
		t.Fatal("no restart start change issued after cancel")
	}
	if restartErr != "" {
		t.Fatalf("restart must succeed under WithoutCancel, got %q", restartErr)
	}
}

// rawDo is a concurrency-safe request helper (no t.Fatal) for race probes.
func rawDo(env *testEnv, method, path, body string) (*http.Response, error) {
	var req *http.Request
	var err error
	if body != "" {
		req, err = http.NewRequest(method, env.http.URL+path, strings.NewReader(body))
	} else {
		req, err = http.NewRequest(method, env.http.URL+path, nil)
	}
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-CSRF-Token", env.csrf)
	rsp, err := http.DefaultClient.Do(req)
	if rsp != nil {
		rsp.Body.Close()
	}
	return rsp, err
}

// Probe 5: apply flow concurrent with inventory refresh + snapshot reads. Run
// under -race; the race detector fails the test on any data race.
func TestEdgeApplyConcurrentWithRefreshRace(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.Exec = wsdfake.ExecBehavior{Stdout: "1.20.0\n"}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				rawDo(env, "POST", "/api/refresh", "{}")
				rawDo(env, "GET", "/api/snapshot", "")
				rawDo(env, "GET", "/api/jobs", "")
			}
		}()
	}
	for i := 0; i < 3; i++ {
		rsp, data := env.do(t, "POST", "/api/opencode/apply", `{"all":true}`, false)
		if rsp.StatusCode != 200 {
			t.Fatalf("apply %d: %d %v", i, rsp.StatusCode, data)
		}
		job := waitForJob(t, env, data["jobId"].(string))
		if job["status"] != "done" {
			t.Fatalf("apply job %d: %v", i, job)
		}
	}
	close(stop)
	wg.Wait()
}

// Probe 4 (static, no browser): the config editor lints JSON client-side before
// save and renders the invalid-config banner via textContent (not innerHTML),
// blocking the editor on a 422 invalid response.
func TestEdgeConfigUIStaticLintAndBanner(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("static", "app.js"))
	if err != nil {
		t.Fatal(err)
	}
	js := string(src)
	must := []string{
		`JSON.parse($("#config-editor").value)`,              // pre-save lint
		`$("#config-error").textContent`,                     // banner via textContent
		"The stored config is not valid JSON",                // banner copy
		`err.status === 422 && err.data && err.data.invalid`, // 422 invalid branch
		`$("#config-editor").disabled = blocked`,             // editor blocked
		`$("#config-save").disabled = blocked`,               // save blocked
	}
	for _, want := range must {
		if !strings.Contains(js, want) {
			t.Fatalf("app.js missing static contract fragment: %q", want)
		}
	}
	// The invalid-config banner must not be injected via innerHTML.
	if strings.Contains(js, `$("#config-error").innerHTML`) {
		t.Fatal("config-error banner must use textContent, not innerHTML")
	}
}
