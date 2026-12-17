package server_test

// Independent T12 tester probes (NOT the implementer's tests). Spec: plan Task
// T12 + Review Focus 4/5. These pin the orphan-remove contract (exact
// case-sensitive confirm, traversal containment, non-orphan protection, LXD
// failure -> 502 with no auto-stop, security gates, success+refresh) and the
// bulk targets contract (unknown -> 404, subset side effects on the fake
// daemon, empty-targets semantics, ineligible filtering). Assertions target
// real side effects (fake LXD state, fake workshopd change log, on-disk squad
// manifest), not the handler's self-report.

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"workshop-spawner/internal/config"
	"workshop-spawner/internal/inventory"
	"workshop-spawner/internal/oc"
	"workshop-spawner/internal/server"
	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsdfake"
)

func seedOrphan(t *testing.T, env *testEnv, name, status string) {
	t.Helper()
	env.lxd.mu.Lock()
	env.lxd.orphans[name] = status
	env.lxd.mu.Unlock()
	// auth=true is harmless on token-less envs (secure() skips the bearer check
	// when no token is configured) and required when a token is set.
	env.do(t, "POST", "/api/refresh", "{}", true)
}

func orphanNames(t *testing.T, env *testEnv) []string {
	t.Helper()
	_, data := env.do(t, "GET", "/api/snapshot", "", true)
	var out []string
	for _, o := range data["orphans"].([]any) {
		out = append(out, o.(map[string]any)["instance"].(string))
	}
	return out
}

func deletedNames(env *testEnv) []string {
	env.lxd.mu.Lock()
	defer env.lxd.mu.Unlock()
	return append([]string(nil), env.lxd.deleted...)
}

// changeKindCounts snapshots the fake workshopd change log by kind. Safe to
// read once the bulk job has finished and no refresh is in flight (tests do
// not start the background ticker).
func changeKindCounts(fd *wsdfake.Daemon) map[string]int {
	m := map[string]int{}
	for _, c := range fd.Changes {
		m[c.Kind]++
	}
	return m
}

func TestOrphanRemoveConfirmExactness(t *testing.T) {
	env := newTestEnv(t, nil)
	const name = "workshop-MixedCase-1"
	seedOrphan(t, env, name, "Stopped")
	path := "/api/orphans/" + name + "/remove"

	// Each of these must be rejected with 400 and delete nothing.
	bad := []string{
		`{"confirm":"workshop-mixedcase-1"}`, // case differs
		`{"confirm":"WORKSHOP-MIXEDCASE-1"}`, // case differs
		`{"confirm":"` + name + ` "}`,        // trailing space
		`{"confirm":" ` + name + `"}`,        // leading space
		`{"confirm":"` + name + `\t"}`,       // trailing tab
		`{"confirm":""}`,                     // empty
		`{}`,                                 // missing field
		`{"confirm":123}`,                    // wrong type
		`not json`,                           // malformed
	}
	for _, body := range bad {
		rsp, data := env.do(t, "POST", path, body, false)
		if rsp.StatusCode != 400 {
			t.Fatalf("confirm %q: got %d, want 400: %v", body, rsp.StatusCode, data)
		}
	}
	if d := deletedNames(env); len(d) != 0 {
		t.Fatalf("rejected confirms must delete nothing, got %v", d)
	}
	// The orphan must still be present after all the rejected attempts.
	if got := orphanNames(t, env); len(got) != 1 || got[0] != name {
		t.Fatalf("orphan must survive rejected confirms: %v", got)
	}
	// Exact confirm succeeds.
	rsp, data := env.do(t, "POST", path, `{"confirm":"`+name+`"}`, false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("exact confirm: %d %v", rsp.StatusCode, data)
	}
}

func TestOrphanRemoveTraversalAndNonOrphan(t *testing.T) {
	env := newTestEnv(t, nil)
	seedOrphan(t, env, "workshop-real-1", "Stopped")

	// URL-escaped traversal: name segment "../x". Must NOT escape the route,
	// must NOT delete anything, and must resolve to 404 (not an orphan).
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, _ := http.NewRequest("POST", env.http.URL+"/api/orphans/..%2Fx/remove",
		strings.NewReader(`{"confirm":"../x"}`))
	req.Header.Set("X-CSRF-Token", env.csrf)
	rsp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rsp.Body.Close()
	if rsp.StatusCode != 404 {
		t.Fatalf("escaped traversal ../x: got %d, want 404 (no path escape)", rsp.StatusCode)
	}
	if d := deletedNames(env); len(d) != 0 {
		t.Fatalf("traversal must delete nothing, got %v", d)
	}

	// A managed workshop NAME is not an orphan instance name -> 404, and the
	// managed instance must never be deleted.
	for _, target := range []string{"dev", "dev-p1"} {
		rsp, _ := env.do(t, "POST", "/api/orphans/"+target+"/remove", `{"confirm":"`+target+`"}`, false)
		if rsp.StatusCode != 404 {
			t.Fatalf("non-orphan %q: got %d, want 404", target, rsp.StatusCode)
		}
	}
	if d := deletedNames(env); len(d) != 0 {
		t.Fatalf("non-orphan removes must delete nothing (managed instance protected), got %v", d)
	}
	// The managed workshop is still served by the fake daemon.
	ws, err := env.client.Workshops(context.Background(), "p1")
	if err != nil || len(ws.Workshops) == 0 {
		t.Fatalf("managed workshop must remain: %v %+v", err, ws)
	}
	// The real orphan is untouched by all the rejected attempts.
	if got := orphanNames(t, env); len(got) != 1 || got[0] != "workshop-real-1" {
		t.Fatalf("real orphan must remain: %v", got)
	}
}

func TestOrphanRemoveRunningNoAutoStop(t *testing.T) {
	env := newTestEnv(t, nil)
	const name = "workshop-running-1"
	seedOrphan(t, env, name, "Running")
	before := changeKindCounts(env.fd)

	env.lxd.mu.Lock()
	env.lxd.failDelete = true
	env.lxd.mu.Unlock()

	rsp, data := env.do(t, "POST", "/api/orphans/"+name+"/remove", `{"confirm":"`+name+`"}`, false)
	if rsp.StatusCode != 502 {
		t.Fatalf("running orphan LXD delete failure: got %d, want 502: %v", rsp.StatusCode, data)
	}
	// No auto-stop: the handler must not issue any workshopd stop/start action.
	after := changeKindCounts(env.fd)
	for _, kind := range []string{"stop", "start"} {
		if after[kind] != before[kind] {
			t.Fatalf("running orphan remove must not auto-%s: before=%d after=%d", kind, before[kind], after[kind])
		}
	}
	// The orphan survives the failed delete.
	env.lxd.mu.Lock()
	_, still := env.lxd.orphans[name]
	env.lxd.mu.Unlock()
	if !still {
		t.Fatal("failed delete must leave the orphan in place")
	}
	if d := deletedNames(env); len(d) != 0 {
		t.Fatalf("failed delete must record nothing, got %v", d)
	}
}

func TestOrphanRemoveSecurityGates(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.AuthToken = "secret" })
	const name = "workshop-sec-1"
	seedOrphan(t, env, name, "Stopped")
	path := "/api/orphans/" + name + "/remove"
	body := `{"confirm":"` + name + `"}`

	// Missing bearer when a token is configured -> 401.
	req, _ := http.NewRequest("POST", env.http.URL+path, strings.NewReader(body))
	req.Header.Set("X-CSRF-Token", env.csrf)
	rsp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rsp.Body.Close()
	if rsp.StatusCode != 401 {
		t.Fatalf("no bearer: got %d, want 401", rsp.StatusCode)
	}

	// Bearer but missing CSRF -> 403.
	req, _ = http.NewRequest("POST", env.http.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer secret")
	rsp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rsp.Body.Close()
	if rsp.StatusCode != 403 {
		t.Fatalf("no CSRF: got %d, want 403", rsp.StatusCode)
	}

	// Bearer + CSRF but cross-origin -> 403.
	req, _ = http.NewRequest("POST", env.http.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("X-CSRF-Token", env.csrf)
	req.Header.Set("Origin", "http://evil.com")
	rsp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rsp.Body.Close()
	if rsp.StatusCode != 403 {
		t.Fatalf("cross-origin: got %d, want 403", rsp.StatusCode)
	}

	// Hostile Host header -> 403.
	req, _ = http.NewRequest("POST", env.http.URL+path, strings.NewReader(body))
	req.Host = "evil.com"
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("X-CSRF-Token", env.csrf)
	rsp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rsp.Body.Close()
	if rsp.StatusCode != 403 {
		t.Fatalf("evil host: got %d, want 403", rsp.StatusCode)
	}

	if d := deletedNames(env); len(d) != 0 {
		t.Fatalf("blocked requests must delete nothing, got %v", d)
	}
	// Fully authorized request succeeds.
	rsp2, data := env.do(t, "POST", path, body, true)
	if rsp2.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("authorized remove: %d %v", rsp2.StatusCode, data)
	}
}

func TestOrphanRemoveSuccessRefreshAndIdempotency(t *testing.T) {
	env := newTestEnv(t, nil)
	const name = "workshop-gone-1"
	seedOrphan(t, env, name, "Stopped")
	if got := orphanNames(t, env); len(got) != 1 {
		t.Fatalf("seed: %v", got)
	}
	rsp, data := env.do(t, "POST", "/api/orphans/"+name+"/remove", `{"confirm":"`+name+`"}`, false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("remove: %d %v", rsp.StatusCode, data)
	}
	// Fake LXD instance is gone.
	env.lxd.mu.Lock()
	_, still := env.lxd.orphans[name]
	deleted := append([]string(nil), env.lxd.deleted...)
	env.lxd.mu.Unlock()
	if still || len(deleted) != 1 || deleted[0] != name {
		t.Fatalf("fake LXD must record exactly one delete: still=%v deleted=%v", still, deleted)
	}
	// Snapshot orphans update only after a refresh.
	env.do(t, "POST", "/api/refresh", "{}", false)
	if got := orphanNames(t, env); len(got) != 0 {
		t.Fatalf("orphan must disappear after refresh: %v", got)
	}
	// A second remove of the now-gone instance is a 404 (idempotent, no double delete).
	rsp, _ = env.do(t, "POST", "/api/orphans/"+name+"/remove", `{"confirm":"`+name+`"}`, false)
	if rsp.StatusCode != 404 {
		t.Fatalf("second remove: got %d, want 404", rsp.StatusCode)
	}
	if d := deletedNames(env); len(d) != 1 {
		t.Fatalf("second remove must not delete again: %v", d)
	}
}

// nil-LXD server: the handler must refuse with 400 (LXD disabled), not panic.
func TestOrphanRemoveLXDDisabled(t *testing.T) {
	client, fd := wsdfake.New(t)
	home := t.TempDir()
	npm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"version": "1.20.0"})
	}))
	t.Cleanup(npm.Close)
	cfg := config.Config{
		Port: 8484, User: "tester", UID: os.Getuid(), GID: os.Getgid(),
		Home: home, OpencodeConfigDir: filepath.Join(home, "central"),
		SpawnRoot: home, NPMRegistry: npm.URL, RefreshInterval: 5 * time.Second,
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Port = ln.Addr().(*net.TCPAddr).Port
	store := oc.NewStore(cfg.OpencodeConfigDir, cfg.UID, cfg.GID)
	ocm := oc.NewManager(client, store, oc.NewNpm(cfg.NPMRegistry, time.Hour))
	lxd, fl := newFakeLXD(t)
	agg := inventory.New(client, nil, lxd, ocm, false, true)
	fd.Projects = []wsd.Project{{ID: "p1", Path: filepath.Join(home, "proj")}}
	fd.Workshops["p1"] = &wsd.Workshops{Workshops: []*wsd.WorkshopInfo{{
		ProjectID: "p1", Name: "dev", Base: "ubuntu@24.04", Status: "Running",
		Sdks: []*wsd.Sdk{{Name: "opencode"}},
	}}}
	fl.mu.Lock()
	fl.orphans["workshop-nil-1"] = "Stopped"
	fl.mu.Unlock()
	agg.Refresh(context.Background())
	// Server deliberately constructed with a nil LXD client.
	srv, err := server.New(cfg, client, agg, ocm, nil)
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewUnstartedServer(srv.Handler())
	hs.Listener = ln
	hs.Start()
	t.Cleanup(hs.Close)
	req, _ := http.NewRequest("GET", hs.URL+"/", nil)
	rsp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var csrf string
	for _, c := range rsp.Cookies() {
		if c.Name == "csrf_token" {
			csrf = c.Value
		}
	}
	rsp.Body.Close()
	req, _ = http.NewRequest("POST", hs.URL+"/api/orphans/workshop-nil-1/remove",
		strings.NewReader(`{"confirm":"workshop-nil-1"}`))
	req.Header.Set("X-CSRF-Token", csrf)
	rsp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != 400 {
		t.Fatalf("nil LXD: got %d, want 400 (LXD disabled)", rsp.StatusCode)
	}
	if d := deletedNames(&testEnv{lxd: fl}); len(d) != 0 {
		t.Fatalf("nil LXD must delete nothing: %v", d)
	}
}

func TestBulkTargetsContract(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.Exec = wsdfake.ExecBehavior{Stdout: "1.20.0\n"}
	env.fd.Workshops["p1"].Workshops = append(env.fd.Workshops["p1"].Workshops,
		&wsd.WorkshopInfo{ProjectID: "p1", Name: "dev2", Base: "ubuntu@24.04", Status: "Running", Sdks: []*wsd.Sdk{{Name: "opencode"}}},
		&wsd.WorkshopInfo{ProjectID: "p1", Name: "dev3", Base: "ubuntu@24.04", Status: "Stopped", Sdks: []*wsd.Sdk{{Name: "opencode"}}},
	)
	if err := os.MkdirAll(filepath.Join(env.cfg.Home, "proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	env.do(t, "POST", "/api/refresh", "{}", false)

	stepNames := func(job map[string]any) []string {
		var names []string
		for _, s := range job["steps"].([]any) {
			names = append(names, s.(map[string]any)["name"].(string))
		}
		return names
	}

	// Unknown target -> 404 on all three endpoints; nothing acted.
	for _, ep := range []string{"/api/opencode/apply", "/api/opencode/upgrade", "/api/squad/install"} {
		base := changeKindCounts(env.fd)
		rsp, _ := env.do(t, "POST", ep, `{"targets":[{"projectId":"p1","name":"nope"}]}`, false)
		if rsp.StatusCode != 404 {
			t.Fatalf("%s unknown target: got %d, want 404", ep, rsp.StatusCode)
		}
		after := changeKindCounts(env.fd)
		for k, v := range after {
			if v != base[k] {
				t.Fatalf("%s unknown target must not act: kind %s %d->%d", ep, k, base[k], v)
			}
		}
	}

	// targets=[] with all=true -> acts on ALL eligible (dev,dev2 running; dev3 stopped).
	base := changeKindCounts(env.fd)
	rsp, data := env.do(t, "POST", "/api/opencode/upgrade", `{"targets":[],"all":true}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("upgrade targets=[] all=true: %d %v", rsp.StatusCode, data)
	}
	job := waitForJob(t, env, data["jobId"].(string))
	if names := stepNames(job); len(names) != 2 {
		t.Fatalf("targets=[] all=true must upgrade all running eligible: %v", names)
	}
	after := changeKindCounts(env.fd)
	if after["exec"]-base["exec"] != 4 { // 2 targets x (upgrade + installed-version)
		t.Fatalf("upgrade all must exec twice per target: exec delta=%d", after["exec"]-base["exec"])
	}

	// targets=[] alone (no all, no pid/name) -> 400, NOT treated as all.
	rsp, _ = env.do(t, "POST", "/api/opencode/upgrade", `{"targets":[]}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("targets=[] alone: got %d, want 400", rsp.StatusCode)
	}

	// Upgrade subset [dev2] -> only dev2 acted (2 execs), dev/dev3 untouched.
	base = changeKindCounts(env.fd)
	rsp, data = env.do(t, "POST", "/api/opencode/upgrade", `{"targets":[{"projectId":"p1","name":"dev2"}]}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("upgrade subset: %d %v", rsp.StatusCode, data)
	}
	job = waitForJob(t, env, data["jobId"].(string))
	if names := stepNames(job); len(names) != 1 || names[0] != "dev2" {
		t.Fatalf("upgrade subset steps: %v", names)
	}
	after = changeKindCounts(env.fd)
	if after["exec"]-base["exec"] != 2 {
		t.Fatalf("upgrade subset must exec only for dev2 (2 execs): delta=%d", after["exec"]-base["exec"])
	}

	// Upgrade mixed [dev(running), dev3(stopped)] -> stopped filtered out, only dev.
	rsp, data = env.do(t, "POST", "/api/opencode/upgrade",
		`{"targets":[{"projectId":"p1","name":"dev"},{"projectId":"p1","name":"dev3"}]}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("upgrade mixed: %d %v", rsp.StatusCode, data)
	}
	job = waitForJob(t, env, data["jobId"].(string))
	if names := stepNames(job); len(names) != 1 || names[0] != "dev" {
		t.Fatalf("upgrade must skip stopped selection: %v", names)
	}

	// Upgrade all-ineligible [dev3 stopped] -> 400, zero execs.
	base = changeKindCounts(env.fd)
	rsp, _ = env.do(t, "POST", "/api/opencode/upgrade", `{"targets":[{"projectId":"p1","name":"dev3"}]}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("upgrade all-ineligible: got %d, want 400", rsp.StatusCode)
	}
	after = changeKindCounts(env.fd)
	if after["exec"] != base["exec"] {
		t.Fatalf("all-ineligible upgrade must not exec: %d->%d", base["exec"], after["exec"])
	}

	// Apply subset [dev3 stopped] -> apply DOES include stopped (remount only, no stop/start).
	base = changeKindCounts(env.fd)
	rsp, data = env.do(t, "POST", "/api/opencode/apply", `{"targets":[{"projectId":"p1","name":"dev3"}]}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("apply stopped subset: %d %v", rsp.StatusCode, data)
	}
	job = waitForJob(t, env, data["jobId"].(string))
	if names := stepNames(job); len(names) != 1 || names[0] != "dev3" {
		t.Fatalf("apply stopped steps: %v", names)
	}
	after = changeKindCounts(env.fd)
	if after["remount"]-base["remount"] != 1 {
		t.Fatalf("apply stopped must remount once: delta=%d", after["remount"]-base["remount"])
	}
	if after["stop"] != base["stop"] || after["start"] != base["start"] {
		t.Fatalf("apply of a stopped workshop must not stop/start: stop %d->%d start %d->%d",
			base["stop"], after["stop"], base["start"], after["start"])
	}

	// Apply subset [dev running] -> exactly one remount + one stop + one start.
	base = changeKindCounts(env.fd)
	rsp, data = env.do(t, "POST", "/api/opencode/apply", `{"targets":[{"projectId":"p1","name":"dev"}]}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("apply running subset: %d %v", rsp.StatusCode, data)
	}
	job = waitForJob(t, env, data["jobId"].(string))
	if names := stepNames(job); len(names) != 1 || names[0] != "dev" {
		t.Fatalf("apply running steps: %v", names)
	}
	after = changeKindCounts(env.fd)
	if after["remount"]-base["remount"] != 1 || after["stop"]-base["stop"] != 1 || after["start"]-base["start"] != 1 {
		t.Fatalf("apply running must stop+remount+start once each: remount %d stop %d start %d",
			after["remount"]-base["remount"], after["stop"]-base["stop"], after["start"]-base["start"])
	}
}

// Squad install subset must write the squad manifest ONLY into the selected
// project's folder (real on-disk side effect, distinct project paths).
func TestBulkSquadSubsetFS(t *testing.T) {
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
		ProjectID: "p2", Name: "other", Base: "ubuntu@24.04", Status: "Running",
		Sdks: []*wsd.Sdk{{Name: "opencode"}},
	}}}
	env.do(t, "POST", "/api/refresh", "{}", false)

	manifest := func(root string) bool {
		_, err := os.Stat(filepath.Join(root, ".opencode", "coding-squad.json"))
		return err == nil
	}
	if manifest(proj1) || manifest(proj2) {
		t.Fatal("precondition: no squad installed yet")
	}

	// Select only p2/other.
	rsp, data := env.do(t, "POST", "/api/squad/install", `{"targets":[{"projectId":"p2","name":"other"}]}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("squad subset: %d %v", rsp.StatusCode, data)
	}
	job := waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" {
		t.Fatalf("squad subset job: %v", job)
	}
	if !manifest(proj2) {
		t.Fatal("selected project p2 must have the squad manifest")
	}
	if manifest(proj1) {
		t.Fatal("unselected project p1 must NOT have the squad manifest (subset scoping)")
	}
}
