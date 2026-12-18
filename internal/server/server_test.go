package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"workshop-spawner/internal/config"
	"workshop-spawner/internal/enrich"
	"workshop-spawner/internal/inventory"
	"workshop-spawner/internal/oc"
	"workshop-spawner/internal/server"
	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsdfake"
)

type testEnv struct {
	http   *httptest.Server
	fd     *wsdfake.Daemon
	client *wsd.Client
	cfg    config.Config
	csrf   string
	lxd    *fakeLXD
	srv    *server.Server
	agg    *inventory.Aggregator
}

type fakeLXD struct {
	mu         sync.Mutex
	devices    map[string]map[string]string
	patches    []map[string]any
	orphans    map[string]string
	deleted    []string
	failDelete bool
}

func newFakeLXD(t *testing.T) (*enrich.LXD, *fakeLXD) {
	t.Helper()
	fl := &fakeLXD{devices: map[string]map[string]string{
		"ttyUSB0": {"type": "unix-char", "source": "/dev/ttyUSB0", "path": "/dev/ttyUSB0"},
		"root":    {"type": "disk", "path": "/", "pool": "default"},
	}, orphans: map[string]string{}}
	socket := filepath.Join(t.TempDir(), "lxd.socket")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/1.0/instances", func(w http.ResponseWriter, r *http.Request) {
		fl.mu.Lock()
		list := []map[string]any{{
			"name": "dev-p1", "status": "Running", "last_used_at": time.Now(),
		}}
		for name, status := range fl.orphans {
			list = append(list, map[string]any{"name": name, "status": status})
		}
		fl.mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{
			"type": "sync", "status_code": 200, "metadata": list,
		})
	})
	mux.HandleFunc("/1.0/instances/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		fl.mu.Lock()
		defer fl.mu.Unlock()
		status, ok := fl.orphans[name]
		if r.Method == "DELETE" {
			if fl.failDelete {
				json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": "delete denied"})
				return
			}
			if !ok {
				json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": "Instance not found"})
				return
			}
			delete(fl.orphans, name)
			fl.deleted = append(fl.deleted, name)
			json.NewEncoder(w).Encode(map[string]any{"type": "sync", "status_code": 200})
			return
		}
		if !ok {
			json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": "Instance not found"})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"type": "sync", "status_code": 200,
			"metadata": map[string]any{"name": name, "status": status},
		})
	})
	mux.HandleFunc("/1.0/instances/dev-p1", func(w http.ResponseWriter, r *http.Request) {
		fl.mu.Lock()
		defer fl.mu.Unlock()
		if r.Method == "PATCH" {
			var body struct {
				Devices map[string]any `json:"devices"`
			}
			json.NewDecoder(r.Body).Decode(&body)
			fl.patches = append(fl.patches, body.Devices)
			for k, v := range body.Devices {
				if v == nil {
					delete(fl.devices, k)
					continue
				}
				attrs := map[string]string{}
				for ak, av := range v.(map[string]any) {
					attrs[ak] = av.(string)
				}
				fl.devices[k] = attrs
			}
			json.NewEncoder(w).Encode(map[string]any{"type": "sync", "status_code": 200})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{
			"type": "sync", "status_code": 200,
			"metadata": map[string]any{"name": "dev-p1", "status": "Running", "devices": fl.devices},
		})
	})
	mux.HandleFunc("/1.0/instances/dev-p1/state", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"type": "sync", "status_code": 200,
			"metadata": map[string]any{
				"cpu":    map[string]any{"usage": 0},
				"memory": map[string]any{"usage": 1024, "total": 4096},
				"disk":   map[string]any{},
			},
		})
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close(); ln.Close() })
	return enrich.NewLXD(socket, ""), fl
}

func newTestEnv(t *testing.T, mutate func(*config.Config)) *testEnv {
	t.Helper()
	client, fd := wsdfake.New(t)
	home := t.TempDir()
	npm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"version": "1.20.0"})
	}))
	t.Cleanup(npm.Close)
	cfg := config.Config{
		Port:              8484,
		User:              "tester",
		UID:               os.Getuid(),
		GID:               os.Getgid(),
		Home:              home,
		OpencodeConfigDir: filepath.Join(home, "central"),
		SpawnRoot:         home,
		NPMRegistry:       npm.URL,
		RefreshInterval:   5 * time.Second,
	}
	if mutate != nil {
		mutate(&cfg)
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
	fd.Workshops["p1"] = &wsd.Workshops{
		Workshops: []*wsd.WorkshopInfo{{
			ProjectID: "p1", Name: "dev", Base: "ubuntu@24.04", Status: "Running",
			Sdks: []*wsd.Sdk{{Name: "opencode"}},
		}},
	}
	agg.Refresh(context.Background())
	srv, err := server.New(cfg, client, agg, ocm, lxd)
	if err != nil {
		t.Fatal(err)
	}
	srv.LaunchTerminal = func(uid, gid int, groups []uint32, dir, workshop string) error {
		return fmt.Errorf("no session found for uid %d (test env is headless)", uid)
	}
	hs := httptest.NewUnstartedServer(srv.Handler())
	hs.Listener = ln
	hs.Start()
	t.Cleanup(hs.Close)
	env := &testEnv{http: hs, fd: fd, client: client, cfg: cfg, lxd: fl, srv: srv, agg: agg}
	req, _ := http.NewRequest("GET", hs.URL+"/", nil)
	if cfg.AuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.AuthToken)
	}
	rsp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer rsp.Body.Close()
	for _, c := range rsp.Cookies() {
		if c.Name == "csrf_token" {
			env.csrf = c.Value
		}
	}
	if env.csrf == "" {
		t.Fatal("no csrf cookie set")
	}
	return env
}

func (e *testEnv) do(t *testing.T, method, path, body string, auth bool) (*http.Response, map[string]any) {
	t.Helper()
	var req *http.Request
	var err error
	if body != "" {
		req, err = http.NewRequest(method, e.http.URL+path, strings.NewReader(body))
	} else {
		req, err = http.NewRequest(method, e.http.URL+path, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-CSRF-Token", e.csrf)
	if auth {
		req.Header.Set("Authorization", "Bearer secret")
	}
	rsp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer rsp.Body.Close()
	var data map[string]any
	json.NewDecoder(rsp.Body).Decode(&data)
	return rsp, data
}

func TestPagesRender(t *testing.T) {
	env := newTestEnv(t, nil)
	for _, path := range []string{"/", "/spawn", "/config", "/settings", "/w/p1/dev"} {
		rsp, err := http.Get(env.http.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body := make([]byte, 4096)
		n, _ := rsp.Body.Read(body)
		rsp.Body.Close()
		if rsp.StatusCode != 200 || !strings.Contains(string(body[:n]), "Workshop Spawner") {
			t.Fatalf("page %s: status %d", path, rsp.StatusCode)
		}
	}
}

// T11 smoke: the badge and jobs panel are served on EVERY page (the reattach
// point after navigation), and the embedded app.js carries the shared poller.
func TestJobsUIPresentOnEveryPage(t *testing.T) {
	env := newTestEnv(t, nil)
	for _, path := range []string{"/", "/spawn", "/config", "/settings", "/w/p1/dev"} {
		rsp, err := http.Get(env.http.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(rsp.Body)
		rsp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if rsp.StatusCode != 200 {
			t.Fatalf("page %s: status %d", path, rsp.StatusCode)
		}
		for _, marker := range []string{`id="jobs-badge"`, `id="jobs-backdrop"`, `id="jobs-list"`} {
			if !strings.Contains(string(body), marker) {
				t.Fatalf("page %s missing %s", path, marker)
			}
		}
	}
	rsp, err := http.Get(env.http.URL + "/static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(rsp.Body)
	rsp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if rsp.StatusCode != 200 || !strings.Contains(string(body), "startJobsPoller();") {
		t.Fatalf("embedded app.js must start the shared jobs poller: status %d", rsp.StatusCode)
	}
}

func TestSnapshotAPI(t *testing.T) {
	env := newTestEnv(t, nil)
	rsp, data := env.do(t, "GET", "/api/snapshot", "", false)
	if rsp.StatusCode != 200 {
		t.Fatalf("status %d: %v", rsp.StatusCode, data)
	}
	entries := data["entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("entries: %v", entries)
	}
}

func TestDevicesFlow(t *testing.T) {
	env := newTestEnv(t, nil)
	rsp, data := env.do(t, "GET", "/api/workshops/p1/dev/devices", "", false)
	if rsp.StatusCode != 200 {
		t.Fatalf("devices: %d %v", rsp.StatusCode, data)
	}
	devs := data["devices"].([]any)
	if len(devs) != 2 {
		t.Fatalf("expected 2 devices: %v", devs)
	}
	var tty map[string]any
	for _, d := range devs {
		dm := d.(map[string]any)
		if dm["name"] == "ttyUSB0" {
			tty = dm
		}
	}
	if tty == nil || tty["bootSafe"] != false || tty["passthrough"] != true {
		t.Fatalf("ttyUSB0 view: %v", tty)
	}

	rsp, data = env.do(t, "POST", "/api/workshops/p1/dev/devices/make-safe", `{"device":"ttyUSB0"}`, false)
	if rsp.StatusCode != 200 || data["kind"] != "major-minor" {
		t.Fatalf("make-safe: %d %v", rsp.StatusCode, data)
	}
	env.lxd.mu.Lock()
	fixed := env.lxd.devices["ttyUSB0"]
	env.lxd.mu.Unlock()
	if fixed["major"] != "188" || fixed["minor"] != "0" {
		t.Fatalf("device not made boot-safe: %v", fixed)
	}

	rsp, data = env.do(t, "POST", "/api/workshops/p1/dev/devices/detach", `{"device":"root"}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("must refuse removing workshop-managed disk: %d %v", rsp.StatusCode, data)
	}
	rsp, data = env.do(t, "POST", "/api/workshops/p1/dev/devices/detach", `{"device":"ttyUSB0"}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("detach: %d %v", rsp.StatusCode, data)
	}
	env.lxd.mu.Lock()
	_, exists := env.lxd.devices["ttyUSB0"]
	env.lxd.mu.Unlock()
	if exists {
		t.Fatal("device should be removed")
	}

	rsp, _ = env.do(t, "POST", "/api/workshops/p1/dev/devices/attach", `{"path":"/dev/ttyUSB99"}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("attach of absent device should fail: %d", rsp.StatusCode)
	}
}

func TestTerminalEndpointWiring(t *testing.T) {
	env := newTestEnv(t, nil)
	os.MkdirAll(filepath.Join(env.cfg.SpawnRoot, "proj"), 0o755)
	rsp, data := env.do(t, "POST", "/api/workshops/p1/dev/terminal", "{}", false)
	if rsp.StatusCode != 500 {
		t.Fatalf("headless env should fail with session error, got %d: %v", rsp.StatusCode, data)
	}
	if !strings.Contains(data["error"].(string), "session") && !strings.Contains(data["error"].(string), "terminal") {
		t.Fatalf("expected session/terminal error, got: %v", data)
	}
	rsp, _ = env.do(t, "POST", "/api/workshops/p1/missing/terminal", "{}", false)
	if rsp.StatusCode != 404 {
		t.Fatalf("unknown workshop should 404, got %d", rsp.StatusCode)
	}
}

func TestForcedRefresh(t *testing.T) {
	env := newTestEnv(t, nil)
	rsp, data := env.do(t, "POST", "/api/refresh", "{}", false)
	if rsp.StatusCode != 200 {
		t.Fatalf("refresh: %d %v", rsp.StatusCode, data)
	}
	if data["entries"] == nil {
		t.Fatalf("expected entries in refresh response: %v", data)
	}
}

func TestCSRFProtection(t *testing.T) {
	env := newTestEnv(t, nil)
	req, _ := http.NewRequest("POST", env.http.URL+"/api/workshops/p1/dev/actions", strings.NewReader(`{"action":"stop"}`))
	rsp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rsp.Body.Close()
	if rsp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF, got %d", rsp.StatusCode)
	}
}

func TestActionFlow(t *testing.T) {
	env := newTestEnv(t, nil)
	rsp, data := env.do(t, "POST", "/api/workshops/p1/dev/actions", `{"action":"stop"}`, false)
	if rsp.StatusCode != 200 || data["changeId"] == "" {
		t.Fatalf("action: %d %v", rsp.StatusCode, data)
	}
	changeID := data["changeId"].(string)
	rsp, data = env.do(t, "GET", "/api/changes/"+changeID, "", false)
	if rsp.StatusCode != 200 || data["change"] == nil {
		t.Fatalf("change: %d %v", rsp.StatusCode, data)
	}
	rsp, data = env.do(t, "POST", "/api/workshops/p1/dev/actions", `{"action":"remove"}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("remove without confirm should fail: %d %v", rsp.StatusCode, data)
	}
	rsp, data = env.do(t, "POST", "/api/workshops/p1/dev/actions", `{"action":"remove","confirm":"dev"}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("remove with confirm: %d %v", rsp.StatusCode, data)
	}
	rsp, _ = env.do(t, "POST", "/api/workshops/p1/dev/actions", `{"action":"destroy"}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("unknown action should fail: %d", rsp.StatusCode)
	}
}

func TestAuthToken(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.AuthToken = "secret" })
	rsp, _ := env.do(t, "GET", "/api/snapshot", "", false)
	if rsp.StatusCode != 401 {
		t.Fatalf("expected 401, got %d", rsp.StatusCode)
	}
	rsp, _ = env.do(t, "GET", "/api/snapshot", "", true)
	if rsp.StatusCode != 200 {
		t.Fatalf("expected 200 with token, got %d", rsp.StatusCode)
	}
}

func waitForJob(t *testing.T, env *testEnv, jobID string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		_, data := env.do(t, "GET", "/api/jobs/"+jobID, "", false)
		job := data["job"].(map[string]any)
		if job["status"] != "running" {
			return job
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("job did not finish in time")
	return nil
}

func TestSpawnFlow(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.Exec = wsdfake.ExecBehavior{Stdout: "upgraded to 1.20.0\n"}
	path := filepath.Join(env.cfg.SpawnRoot, "newproj")
	body := fmt.Sprintf(`{"path":%q,"name":"dev","base":"ubuntu@24.04","sdks":[{"name":"opencode"}],"centralConfig":true,"latestOpencode":true,"codingSquad":true}`, path)
	rsp, data := env.do(t, "POST", "/api/spawn", body, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("spawn: %d %v", rsp.StatusCode, data)
	}
	job := waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" {
		t.Fatalf("spawn job: %v", job)
	}
	def, err := os.ReadFile(filepath.Join(path, "workshop.yaml"))
	if err != nil || !strings.Contains(string(def), "name: dev") {
		t.Fatalf("definition: %v %s", err, def)
	}
	if env.fd.LastRemount == nil || env.fd.LastRemount["host-source"] != env.cfg.OpencodeConfigDir {
		t.Fatalf("expected central config remount: %v", env.fd.LastRemount)
	}
	if env.fd.LastExec == nil {
		t.Fatal("expected opencode upgrade exec")
	}
	if _, err := os.Stat(filepath.Join(path, ".opencode", "agent", "squad-lead.md")); err != nil {
		t.Fatalf("squad not installed by spawn: %v", err)
	}
	if _, err := os.Stat(filepath.Join(path, ".opencode", "coding-squad.json")); err != nil {
		t.Fatalf("squad manifest missing: %v", err)
	}
	rsp, data = env.do(t, "POST", "/api/spawn", `{"path":"/etc/evil","name":"dev"}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("path escape should fail: %d %v", rsp.StatusCode, data)
	}
}

func TestSquadFlow(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.Exec = wsdfake.ExecBehavior{Stdout: "1.20.0\n"}
	proj := filepath.Join(env.cfg.Home, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	rsp, data := env.do(t, "GET", "/api/squad", "", false)
	if rsp.StatusCode != 200 {
		t.Fatalf("bundle info: %d %v", rsp.StatusCode, data)
	}
	bundle := data["bundle"].(map[string]any)
	if bundle["command"] != "squad" || len(bundle["agents"].([]any)) != 4 {
		t.Fatalf("bundle: %v", bundle)
	}
	rsp, data = env.do(t, "POST", "/api/squad/install", `{"projectId":"p1","name":"dev"}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("install: %d %v", rsp.StatusCode, data)
	}
	job := waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" {
		t.Fatalf("install job: %v", job)
	}
	if _, err := os.Stat(filepath.Join(proj, ".opencode", "agent", "critic.md")); err != nil {
		t.Fatalf("critic not installed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(proj, ".opencode", "skills", "coding-squad", "SKILL.md")); err != nil {
		t.Fatalf("coding-squad skill missing: %v", err)
	}
	env.do(t, "POST", "/api/refresh", "{}", false)
	rsp, data = env.do(t, "GET", "/api/snapshot", "", false)
	if rsp.StatusCode != 200 {
		t.Fatalf("snapshot: %d", rsp.StatusCode)
	}
	entries := data["entries"].([]any)
	sq := entries[0].(map[string]any)["squad"].(map[string]any)
	if sq["installed"] != true {
		t.Fatalf("squad badge missing from inventory: %v", sq)
	}
	rsp, data = env.do(t, "POST", "/api/squad/uninstall", `{"all":true}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("uninstall: %d %v", rsp.StatusCode, data)
	}
	job = waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" {
		t.Fatalf("uninstall job: %v", job)
	}
	if _, err := os.Stat(filepath.Join(proj, ".opencode", "agent", "critic.md")); err == nil {
		t.Fatal("critic survived uninstall")
	}
	rsp, _ = env.do(t, "POST", "/api/squad/install", `{"projectId":"p1","name":"nope"}`, false)
	if rsp.StatusCode != 404 {
		t.Fatalf("unknown workshop should 404: %d", rsp.StatusCode)
	}
	rsp, _ = env.do(t, "POST", "/api/squad/install", `{}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("missing params should 400: %d", rsp.StatusCode)
	}
}

func TestOCConfigRoundtrip(t *testing.T) {
	env := newTestEnv(t, nil)
	rsp, data := env.do(t, "GET", "/api/opencode/config", "", false)
	if rsp.StatusCode != 200 || data["exists"] != false {
		t.Fatalf("get config: %d %v", rsp.StatusCode, data)
	}
	cfg := `{"provider":{"p":{"options":{"apiKey":"real-key"}}}}`
	rsp, data = env.do(t, "PUT", "/api/opencode/config", fmt.Sprintf(`{"config":%q}`, cfg), false)
	if rsp.StatusCode != 200 {
		t.Fatalf("put config: %d %v", rsp.StatusCode, data)
	}
	rsp, data = env.do(t, "GET", "/api/opencode/config", "", false)
	if strings.Contains(data["config"].(string), "real-key") {
		t.Fatal("GET leaked api key")
	}
	masked := data["config"].(string)
	rsp, data = env.do(t, "PUT", "/api/opencode/config", fmt.Sprintf(`{"config":%q}`, masked), false)
	if rsp.StatusCode != 200 {
		t.Fatalf("put masked: %d %v", rsp.StatusCode, data)
	}
	stored, _ := os.ReadFile(filepath.Join(env.cfg.OpencodeConfigDir, "opencode.json"))
	if !strings.Contains(string(stored), "real-key") {
		t.Fatalf("sentinel not restored: %s", stored)
	}
	rsp, _ = env.do(t, "PUT", "/api/opencode/config", `{"config":"not json"}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("invalid json should fail: %d", rsp.StatusCode)
	}
}

func TestGetConfigInvalidStoredFailsClosed(t *testing.T) {
	env := newTestEnv(t, nil)
	const secret = "sk-plant-secret-9f8e7d"
	path := filepath.Join(env.cfg.OpencodeConfigDir, "opencode.json")
	if err := os.MkdirAll(env.cfg.OpencodeConfigDir, 0o700); err != nil {
		t.Fatal(err)
	}
	bad := `{"provider":{"p":{"options":{"apiKey":"` + secret + `"}}`
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	rsp, data := env.do(t, "GET", "/api/opencode/config", "", false)
	if rsp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid stored config: got %d, want 422", rsp.StatusCode)
	}
	if data["ok"] != false || data["invalid"] != true || data["error"] != "stored config is not valid JSON" {
		t.Fatalf("unexpected 422 body: %v", data)
	}
	if _, hasConfig := data["config"]; hasConfig {
		t.Fatalf("422 body must not carry config content: %v", data)
	}
	body, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), secret) {
		t.Fatal("422 body leaks key material")
	}
	good := `{"provider":{"p":{"options":{"apiKey":"` + secret + `"}}}}`
	if err := os.WriteFile(path, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	rsp, data = env.do(t, "GET", "/api/opencode/config", "", false)
	if rsp.StatusCode != 200 {
		t.Fatalf("valid stored config: %d", rsp.StatusCode)
	}
	cfg, _ := data["config"].(string)
	if strings.Contains(cfg, secret) || !strings.Contains(cfg, oc.MaskSentinel) {
		t.Fatalf("valid config masking regressed: %s", cfg)
	}
}

func TestApplyJobReportsRestartAfterFailure(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.FailNext = map[string]string{"remount": "mount denied"}
	rsp, data := env.do(t, "POST", "/api/opencode/apply", `{"all":true}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("apply: %d %v", rsp.StatusCode, data)
	}
	job := waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "error" {
		t.Fatalf("expected failed apply job, got %v", job)
	}
	if !strings.Contains(job["error"].(string), "workshop restarted") {
		t.Fatalf("job error must note the restart: %v", job["error"])
	}
	steps := job["steps"].([]any)
	detail, _ := steps[0].(map[string]any)["detail"].(string)
	if !strings.Contains(detail, "workshop restarted") {
		t.Fatalf("step detail must note the restart: %s", detail)
	}
	if got := env.fd.Workshops["p1"].Workshops[0].Status; got != "Running" {
		t.Fatalf("workshop left %s after failed apply", got)
	}
}

func TestConfigSaveAwaitsReload(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("static", "app.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "await load();") {
		t.Fatal("post-save load() must be awaited so editor/savedValue cannot stay stale")
	}
}

func TestApplyAndUpgrade(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.Exec = wsdfake.ExecBehavior{Stdout: "1.20.0\n"}
	rsp, data := env.do(t, "POST", "/api/opencode/apply", `{"all":true}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("apply: %d %v", rsp.StatusCode, data)
	}
	job := waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" {
		t.Fatalf("apply job: %v", job)
	}
	rsp, data = env.do(t, "POST", "/api/opencode/upgrade", `{"all":true}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("upgrade: %d %v", rsp.StatusCode, data)
	}
	job = waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" {
		t.Fatalf("upgrade job: %v", job)
	}
}

func TestJobsAPI(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.Exec = wsdfake.ExecBehavior{Stdout: "1.20.0\n"}
	rsp, data := env.do(t, "GET", "/api/jobs", "", false)
	if rsp.StatusCode != 200 {
		t.Fatalf("jobs list: %d %v", rsp.StatusCode, data)
	}
	if _, ok := data["jobs"].([]any); !ok {
		t.Fatalf("expected jobs array: %v", data)
	}
	rsp, data = env.do(t, "POST", "/api/opencode/apply", `{"all":true}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("apply: %d %v", rsp.StatusCode, data)
	}
	jobID := data["jobId"].(string)
	rsp, data = env.do(t, "GET", "/api/jobs", "", false)
	if rsp.StatusCode != 200 {
		t.Fatalf("jobs list: %d %v", rsp.StatusCode, data)
	}
	var found map[string]any
	for _, j := range data["jobs"].([]any) {
		jm := j.(map[string]any)
		if jm["id"] == jobID {
			found = jm
		}
	}
	if found == nil {
		t.Fatalf("job %s missing from list: %v", jobID, data)
	}
	if found["kind"] != "apply-config" || found["status"] == nil || found["steps"] == nil {
		t.Fatalf("job fields: %v", found)
	}
	rsp, _ = env.do(t, "POST", "/api/jobs/missing/cancel", "{}", false)
	if rsp.StatusCode != 404 {
		t.Fatalf("cancel of unknown job should 404: %d", rsp.StatusCode)
	}
	rsp, data = env.do(t, "POST", "/api/jobs/"+jobID+"/cancel", "{}", false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("cancel: %d %v", rsp.StatusCode, data)
	}
}

func TestJobsAPIAuthAndCSRF(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.AuthToken = "secret" })
	rsp, _ := env.do(t, "GET", "/api/jobs", "", false)
	if rsp.StatusCode != 401 {
		t.Fatalf("jobs list without token should 401: %d", rsp.StatusCode)
	}
	rsp, _ = env.do(t, "GET", "/api/jobs", "", true)
	if rsp.StatusCode != 200 {
		t.Fatalf("jobs list with token should 200: %d", rsp.StatusCode)
	}
	rsp, _ = env.do(t, "POST", "/api/jobs/x/cancel", "{}", false)
	if rsp.StatusCode != 401 {
		t.Fatalf("cancel without token should 401: %d", rsp.StatusCode)
	}
	req, _ := http.NewRequest("POST", env.http.URL+"/api/jobs/x/cancel", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer secret")
	rsp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rsp2.Body.Close()
	if rsp2.StatusCode != 403 {
		t.Fatalf("cancel without CSRF should 403: %d", rsp2.StatusCode)
	}
	req, _ = http.NewRequest("POST", env.http.URL+"/api/jobs/x/cancel", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("X-CSRF-Token", env.csrf)
	req.Header.Set("Origin", "http://evil.com")
	rsp2, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rsp2.Body.Close()
	if rsp2.StatusCode != 403 {
		t.Fatalf("cross-origin cancel should 403: %d", rsp2.StatusCode)
	}
}

// T11: pin the /api/jobs shape the header badge and jobs panel consume —
// id/kind/status/steps(name,status)/createdAt on every job, list ordered
// createdAt-desc, running jobs listed, and a cancel reflected in the list as
// status error with error text "cancelled".
func TestJobsAPIShapeForUI(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.Exec = wsdfake.ExecBehavior{Stdout: "1.20.0\n"}
	_, data := env.do(t, "POST", "/api/opencode/apply", `{"all":true}`, false)
	firstID := data["jobId"].(string)
	waitForJob(t, env, firstID)
	_, data = env.do(t, "POST", "/api/opencode/apply", `{"all":true}`, false)
	secondID := data["jobId"].(string)
	waitForJob(t, env, secondID)

	rsp, data := env.do(t, "GET", "/api/jobs", "", false)
	if rsp.StatusCode != 200 {
		t.Fatalf("jobs list: %d %v", rsp.StatusCode, data)
	}
	jobs := data["jobs"].([]any)
	pos := map[string]int{}
	var prev time.Time
	for i, j := range jobs {
		jm := j.(map[string]any)
		for _, field := range []string{"id", "kind", "status", "createdAt"} {
			if s, _ := jm[field].(string); s == "" {
				t.Fatalf("job %d missing %s: %v", i, field, jm)
			}
		}
		created, err := time.Parse(time.RFC3339Nano, jm["createdAt"].(string))
		if err != nil {
			t.Fatalf("createdAt not RFC3339: %v", err)
		}
		if i > 0 && created.After(prev) {
			t.Fatalf("jobs not createdAt-desc at %d: %v", i, jobs)
		}
		prev = created
		steps, ok := jm["steps"].([]any)
		if !ok || len(steps) == 0 {
			t.Fatalf("job steps missing/empty: %v", jm)
		}
		for _, s := range steps {
			sm := s.(map[string]any)
			name, _ := sm["name"].(string)
			status, _ := sm["status"].(string)
			if name == "" || status == "" {
				t.Fatalf("step name/status missing: %v", sm)
			}
		}
		pos[jm["id"].(string)] = i
	}
	if _, ok := pos[firstID]; !ok {
		t.Fatalf("first job missing from list: %v", jobs)
	}
	if _, ok := pos[secondID]; !ok {
		t.Fatalf("second job missing from list: %v", jobs)
	}
	if pos[secondID] >= pos[firstID] {
		t.Fatalf("newer job must list first: %v", pos)
	}

	release := stallFakeDaemon(t, env)
	_, data = env.do(t, "POST", "/api/opencode/apply", `{"all":true}`, false)
	runID := data["jobId"].(string)
	_, data = env.do(t, "GET", "/api/jobs", "", false)
	jobs = data["jobs"].([]any)
	lead := jobs[0].(map[string]any)
	if lead["id"] != runID || lead["status"] != "running" {
		t.Fatalf("running job must lead the list: %v", lead)
	}
	rsp, data = env.do(t, "POST", "/api/jobs/"+runID+"/cancel", "{}", false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("cancel: %d %v", rsp.StatusCode, data)
	}
	release()
	waitForJob(t, env, runID)
	_, data = env.do(t, "GET", "/api/jobs", "", false)
	var cancelled map[string]any
	for _, j := range data["jobs"].([]any) {
		jm := j.(map[string]any)
		if jm["id"] == runID {
			cancelled = jm
		}
	}
	if cancelled == nil || cancelled["status"] != "error" || cancelled["error"] != "cancelled" {
		t.Fatalf("cancelled job in list: %v", cancelled)
	}
}

func TestJobsCancelStopsSpawn(t *testing.T) {
	env := newTestEnv(t, nil)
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
	path := filepath.Join(env.cfg.SpawnRoot, "cancelproj")
	body := fmt.Sprintf(`{"path":%q,"name":"dev","base":"ubuntu@24.04"}`, path)
	rsp, data := env.do(t, "POST", "/api/spawn", body, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("spawn: %d %v", rsp.StatusCode, data)
	}
	jobID := data["jobId"].(string)
	deadline = time.Now().Add(5 * time.Second)
	for {
		_, data := env.do(t, "GET", "/api/jobs/"+jobID, "", false)
		job := data["job"].(map[string]any)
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
	job := waitForJob(t, env, jobID)
	if job["status"] != "error" || job["error"] != "cancelled" {
		t.Fatalf("cancelled spawn job: %v", job)
	}
}

func stallFakeDaemon(t *testing.T, env *testEnv) func() {
	t.Helper()
	pr, pw := io.Pipe()
	stall := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", env.client.SocketPath())
		},
	}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		req, _ := http.NewRequest("POST", "http://localhost/v1/projects", pr)
		if rsp, err := stall.Do(req); err == nil {
			rsp.Body.Close()
		}
	}()
	release := func() {
		pw.Close()
		pr.Close()
		<-done
	}
	t.Cleanup(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		_, err := env.client.SysInfo(ctx)
		cancel()
		if err != nil {
			return release
		}
		if time.Now().After(deadline) {
			t.Fatal("fake daemon did not stall")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func jobStep(t *testing.T, steps []any, name string) map[string]any {
	t.Helper()
	for _, s := range steps {
		sm := s.(map[string]any)
		if sm["name"] == name {
			return sm
		}
	}
	t.Fatalf("step %q not found: %v", name, steps)
	return nil
}

func TestSpawnImmediateCancelNoLaunch(t *testing.T) {
	env := newTestEnv(t, nil)
	release := stallFakeDaemon(t, env)
	changesBefore := len(env.fd.Changes)
	path := filepath.Join(env.cfg.SpawnRoot, "immcancel")
	body := fmt.Sprintf(`{"path":%q,"name":"dev","base":"ubuntu@24.04"}`, path)
	rsp, data := env.do(t, "POST", "/api/spawn", body, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("spawn: %d %v", rsp.StatusCode, data)
	}
	jobID := data["jobId"].(string)
	rsp, data = env.do(t, "POST", "/api/jobs/"+jobID+"/cancel", "{}", false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("immediate cancel: %d %v", rsp.StatusCode, data)
	}
	release()
	time.Sleep(300 * time.Millisecond)
	job := waitForJob(t, env, jobID)
	if job["status"] != "error" || job["error"] != "cancelled" {
		t.Fatalf("immediately cancelled spawn: %v", job)
	}
	steps := job["steps"].([]any)
	for _, name := range []string{"launch", "config", "opencode", "squad"} {
		if st := jobStep(t, steps, name); st["status"] != "pending" {
			t.Fatalf("step %s progressed after immediate cancel: %v", name, st)
		}
	}
	if env.fd.LastAction != nil {
		t.Fatalf("workshop action posted after immediate cancel: %v", env.fd.LastAction)
	}
	if n := len(env.fd.Changes); n != changesBefore {
		t.Fatalf("cancelled spawn created daemon changes: before=%d after=%d", changesBefore, n)
	}
}

func TestApplyConfigMultiTargetCancel(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.Workshops["p1"].Workshops = append(env.fd.Workshops["p1"].Workshops, &wsd.WorkshopInfo{
		ProjectID: "p1", Name: "dev2", Base: "ubuntu@24.04", Status: "Running",
		Sdks: []*wsd.Sdk{{Name: "opencode"}},
	})
	env.do(t, "POST", "/api/refresh", "{}", false)
	release := stallFakeDaemon(t, env)
	rsp, data := env.do(t, "POST", "/api/opencode/apply", `{"all":true}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("apply: %d %v", rsp.StatusCode, data)
	}
	jobID := data["jobId"].(string)
	deadline := time.Now().Add(5 * time.Second)
	var first string
	for {
		_, d := env.do(t, "GET", "/api/jobs/"+jobID, "", false)
		job := d["job"].(map[string]any)
		steps := job["steps"].([]any)
		if len(steps) != 2 {
			t.Fatalf("expected 2 targets: %v", steps)
		}
		for _, s := range steps {
			sm := s.(map[string]any)
			if sm["status"] == "running" {
				first = sm["name"].(string)
			}
		}
		if first != "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no target started: %v", job)
		}
		time.Sleep(20 * time.Millisecond)
	}
	second := "dev"
	if first == "dev" {
		second = "dev2"
	}
	rsp, data = env.do(t, "POST", "/api/jobs/"+jobID+"/cancel", "{}", false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("cancel: %d %v", rsp.StatusCode, data)
	}
	release()
	time.Sleep(300 * time.Millisecond)
	syncCtx, syncCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer syncCancel()
	if _, err := env.client.SysInfo(syncCtx); err != nil {
		t.Fatalf("fake sync after release: %v", err)
	}
	job := waitForJob(t, env, jobID)
	if job["status"] != "error" || job["error"] != "cancelled" {
		t.Fatalf("cancelled apply job: %v", job)
	}
	steps := job["steps"].([]any)
	if st := jobStep(t, steps, second); st["status"] != "pending" {
		t.Fatalf("second target touched after cancel: %v", st)
	}
	if st := jobStep(t, steps, first); st["status"] != "error" {
		t.Fatalf("first target step after cancel: %v", st)
	}
	if env.fd.LastRemount != nil {
		t.Fatalf("remount happened after cancel: %v", env.fd.LastRemount)
	}
	if la := env.fd.LastAction; la != nil {
		for _, n := range la["names"].([]any) {
			if n == second {
				t.Fatalf("action targeted second workshop after cancel: %v", la)
			}
		}
	}
}

func TestSettingsAPI(t *testing.T) {
	env := newTestEnv(t, nil)
	rsp, data := env.do(t, "GET", "/api/settings", "", false)
	if rsp.StatusCode != 200 {
		t.Fatalf("settings: %d %v", rsp.StatusCode, data)
	}
	settings := data["settings"].(map[string]any)
	if settings["user"] != "tester" {
		t.Fatalf("settings: %v", settings)
	}
	rsp, _ = env.do(t, "PUT", "/api/settings", `{"port":"9999"}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("port should not be editable via API: %d", rsp.StatusCode)
	}
}

// fakeSnapctl installs a fake snapctl on PATH and returns the persisted-
// state log: one "set k=v" line per pair snapd would commit. A `set` call
// is one transaction — on failure nothing is persisted.
func fakeSnapctl(t *testing.T) string {
	t.Helper()
	state, _ := fakeSnapctlMode(t, false)
	return state
}

// fakeSnapctlMode returns (state log, raw argv log). The raw log records
// every snapctl invocation verbatim so tests can assert transaction shape.
func fakeSnapctlMode(t *testing.T, failSet bool) (string, string) {
	t.Helper()
	state, raw, _ := fakeSnapctlFull(t, failSet)
	return state, raw
}

// fakeSnapctlFull additionally returns an exact-argv log: every snapctl
// invocation's arguments NUL-separated, so values with spaces, quotes or
// newlines can be asserted element-for-element.
func fakeSnapctlFull(t *testing.T, failSet bool) (string, string, string) {
	t.Helper()
	binDir := t.TempDir()
	raw := filepath.Join(t.TempDir(), "snapctl.raw")
	state := filepath.Join(t.TempDir(), "snapctl.state")
	argv := filepath.Join(t.TempDir(), "snapctl.argv")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + raw + "\nprintf '%s\\0' \"$@\" >> " + argv + "\n"
	if failSet {
		script += "if [ \"$1\" = set ]; then echo 'snapctl: simulated failure' >&2; exit 1; fi\n"
	} else {
		script += "if [ \"$1\" = set ]; then shift; for p in \"$@\"; do printf 'set %s\\n' \"$p\" >> " + state + "; done; fi\n"
	}
	script += "exit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "snapctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SNAP_INSTANCE_NAME", "workshop-spawner")
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	return state, raw, argv
}

func snapctlArgv(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	elems := strings.Split(string(data), "\x00")
	return elems[:len(elems)-1] // trailing NUL after last element
}

func snapctlCalls(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line != "" {
			calls = append(calls, line)
		}
	}
	return calls
}

func TestPutSettingsRejectsRootUser(t *testing.T) {
	log := fakeSnapctl(t)
	env := newTestEnv(t, nil)
	rsp, data := env.do(t, "PUT", "/api/settings", `{"user":"root"}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("user=root: got %d, want 400: %v", rsp.StatusCode, data)
	}
	errs, ok := data["errors"].(map[string]any)
	if !ok || errs["user"] == nil || errs["user"] == "" {
		t.Fatalf("expected per-key error for user: %v", data)
	}
	if calls := snapctlCalls(t, log); len(calls) != 0 {
		t.Fatalf("invalid setting was applied: %v", calls)
	}
}

func TestPutSettingsAtomicAcrossKeys(t *testing.T) {
	log := fakeSnapctl(t)
	env := newTestEnv(t, nil)
	body := `{"git-enabled":"false","refresh-interval":"10s","spawn-root":"/"}`
	rsp, data := env.do(t, "PUT", "/api/settings", body, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("bad spawn-root: got %d, want 400: %v", rsp.StatusCode, data)
	}
	errs, ok := data["errors"].(map[string]any)
	if !ok || errs["spawn-root"] == nil || errs["spawn-root"] == "" {
		t.Fatalf("expected per-key error for spawn-root: %v", data)
	}
	if errs["git-enabled"] != nil {
		t.Fatalf("valid key reported as invalid: %v", data)
	}
	if calls := snapctlCalls(t, log); len(calls) != 0 {
		t.Fatalf("keys applied despite validation failure (partial apply): %v", calls)
	}
}

func TestPutSettingsValidKeysApplied(t *testing.T) {
	state, raw := fakeSnapctlMode(t, false)
	env := newTestEnv(t, nil)
	rsp, data := env.do(t, "PUT", "/api/settings", `{"git-enabled":"false","refresh-interval":"10s"}`, false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("valid settings: %d %v", rsp.StatusCode, data)
	}
	calls := snapctlCalls(t, raw)
	if len(calls) != 1 {
		t.Fatalf("want a single snapctl transaction, got %v", calls)
	}
	if calls[0] != "set git-enabled=false refresh-interval=10s" {
		t.Fatalf("batch must carry every key in one call, got: %v", calls)
	}
	persisted := snapctlCalls(t, state)
	if len(persisted) != 2 {
		t.Fatalf("want both keys persisted, got %v", persisted)
	}
}

func TestPutSettingsSnapctlFailureIsAtomic(t *testing.T) {
	state, raw := fakeSnapctlMode(t, true)
	env := newTestEnv(t, nil)
	rsp, data := env.do(t, "PUT", "/api/settings", `{"git-enabled":"false","refresh-interval":"10s"}`, false)
	if rsp.StatusCode != 500 {
		t.Fatalf("snapctl failure: got %d, want 500: %v", rsp.StatusCode, data)
	}
	msg, _ := data["error"].(string)
	if !strings.Contains(msg, "git-enabled") || !strings.Contains(msg, "refresh-interval") {
		t.Fatalf("error must name the failed batch: %v", data)
	}
	calls := snapctlCalls(t, raw)
	if len(calls) != 1 {
		t.Fatalf("want exactly one batched attempt (no per-key writes), got %v", calls)
	}
	if !strings.Contains(calls[0], "git-enabled=false") || !strings.Contains(calls[0], "refresh-interval=10s") {
		t.Fatalf("attempt must carry every key, got: %v", calls)
	}
	if persisted := snapctlCalls(t, state); len(persisted) != 0 {
		t.Fatalf("keys persisted despite transaction failure: %v", persisted)
	}
}

func TestPutSettingsEmptyBodyOutsideSnap(t *testing.T) {
	t.Setenv("SNAP_INSTANCE_NAME", "")
	env := newTestEnv(t, nil)
	rsp, data := env.do(t, "PUT", "/api/settings", `{}`, false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("empty body outside snap: got %d, want 200 ok=true: %v", rsp.StatusCode, data)
	}
}

func TestPutSettingsArgvElementsExact(t *testing.T) {
	for _, value := range []string{`a b'c"d`, "line1\nline2"} {
		t.Run(value, func(t *testing.T) {
			_, _, argv := fakeSnapctlFull(t, false)
			env := newTestEnv(t, nil)
			body, err := json.Marshal(map[string]string{"auth-token": value})
			if err != nil {
				t.Fatal(err)
			}
			rsp, data := env.do(t, "PUT", "/api/settings", string(body), false)
			if rsp.StatusCode != 200 || data["ok"] != true {
				t.Fatalf("auth-token PUT: %d %v", rsp.StatusCode, data)
			}
			got := snapctlArgv(t, argv)
			want := []string{"set", "auth-token=" + value}
			if len(got) != len(want) {
				t.Fatalf("argv elements: got %q, want %q", got, want)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("argv[%d]: got %q, want %q (no shell quoting may alter elements)", i, got[i], want[i])
				}
			}
		})
	}
}

func TestHostHeaderRejected(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.AuthToken = "secret" })
	hosts := []string{
		"evil.com",
		"127.0.0.1.evil.com",
		"localhost.evil.com",
		fmt.Sprintf("127.0.0.1:%d", env.cfg.Port+1),
	}
	for _, host := range hosts {
		for _, path := range []string{"/api/snapshot", "/healthz", "/"} {
			req, _ := http.NewRequest("GET", env.http.URL+path, nil)
			req.Host = host
			rsp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			rsp.Body.Close()
			if rsp.StatusCode != http.StatusForbidden {
				t.Fatalf("Host %s path %s: got %d, want 403 before auth", host, path, rsp.StatusCode)
			}
		}
	}
}

func TestLoopbackHostsAccepted(t *testing.T) {
	env := newTestEnv(t, nil)
	port := fmt.Sprint(env.cfg.Port)
	for _, host := range []string{
		"127.0.0.1:" + port,
		"localhost:" + port,
		"[::1]:" + port,
		"127.0.0.1",
		"localhost",
	} {
		req, _ := http.NewRequest("GET", env.http.URL+"/healthz", nil)
		req.Host = host
		rsp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		rsp.Body.Close()
		if rsp.StatusCode != http.StatusOK {
			t.Fatalf("Host %s: got %d, want 200", host, rsp.StatusCode)
		}
	}
}

func TestOriginExactMatch(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.AuthToken = "secret" })
	port := fmt.Sprint(env.cfg.Port)
	post := func(host, origin string) int {
		t.Helper()
		req, _ := http.NewRequest("POST", env.http.URL+"/api/refresh", strings.NewReader("{}"))
		if host != "" {
			req.Host = host
		}
		req.Header.Set("Authorization", "Bearer secret")
		req.Header.Set("X-CSRF-Token", env.csrf)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rsp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		rsp.Body.Close()
		return rsp.StatusCode
	}
	for _, origin := range []string{
		"http://evil.com",
		"http://127.0.0.1:9999",
		"http://localhost:" + port,
	} {
		if code := post("", origin); code != http.StatusForbidden {
			t.Fatalf("Origin %s: got %d, want 403", origin, code)
		}
	}
	if code := post("evil.com", "http://evil.com"); code != http.StatusForbidden {
		t.Fatalf("rebound Host+Origin with valid credentials: got %d, want 403", code)
	}
	if code := post("", env.http.URL); code != http.StatusOK {
		t.Fatalf("loopback Origin: got %d, want 200", code)
	}
	if code := post("localhost:"+port, "http://localhost:"+port); code != http.StatusOK {
		t.Fatalf("localhost Host+Origin: got %d, want 200", code)
	}
	if code := post("", ""); code != http.StatusOK {
		t.Fatalf("absent Origin (CLI client): got %d, want 200", code)
	}
}

func TestQueryTokenRejected(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.AuthToken = "secret" })
	rsp, err := http.Get(env.http.URL + "/api/snapshot?token=secret")
	if err != nil {
		t.Fatal(err)
	}
	rsp.Body.Close()
	if rsp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("query token: got %d, want 401", rsp.StatusCode)
	}
	rsp, _ = env.do(t, "GET", "/api/snapshot", "", true)
	if rsp.StatusCode != http.StatusOK {
		t.Fatalf("bearer token: got %d, want 200", rsp.StatusCode)
	}
}

func TestCSRFCookieFlags(t *testing.T) {
	env := newTestEnv(t, nil)
	rsp, err := http.Get(env.http.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer rsp.Body.Close()
	var cookie *http.Cookie
	for _, c := range rsp.Cookies() {
		if c.Name == "csrf_token" {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("no csrf cookie set")
	}
	if !cookie.HttpOnly {
		t.Fatal("csrf cookie must be HttpOnly")
	}
	if cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("csrf cookie SameSite: got %v, want Strict", cookie.SameSite)
	}
	if cookie.Path != "/" {
		t.Fatalf("csrf cookie Path: got %q, want /", cookie.Path)
	}
}

func TestCSRFMetaTag(t *testing.T) {
	env := newTestEnv(t, nil)
	rsp, err := http.Get(env.http.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(rsp.Body)
	rsp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf(`<meta name="csrf-token" content="%s">`, env.csrf)
	if !strings.Contains(string(body), want) {
		t.Fatalf("page missing csrf meta tag %q", want)
	}
}

func TestCSRFTokenMismatch(t *testing.T) {
	env := newTestEnv(t, nil)
	req, _ := http.NewRequest("POST", env.http.URL+"/api/refresh", strings.NewReader("{}"))
	req.Header.Set("X-CSRF-Token", "wrong-token")
	rsp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rsp.Body.Close()
	if rsp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong CSRF token: got %d, want 403", rsp.StatusCode)
	}
}

// T12: orphan remove matrix — exact typed confirm, unknown instance 404,
// success deletes via the fake LXD, LXD failure surfaces as 502.
func TestOrphanRemoveMatrix(t *testing.T) {
	env := newTestEnv(t, nil)
	const orphan = "workshop-orphan-1"
	env.lxd.mu.Lock()
	env.lxd.orphans[orphan] = "Stopped"
	env.lxd.mu.Unlock()
	env.do(t, "POST", "/api/refresh", "{}", false)
	_, data := env.do(t, "GET", "/api/snapshot", "", false)
	if orphs, ok := data["orphans"].([]any); !ok || len(orphs) != 1 {
		t.Fatalf("expected the seeded orphan in snapshot: %v", data["orphans"])
	}

	rsp, data := env.do(t, "POST", "/api/orphans/"+orphan+"/remove", `{"confirm":"wrong"}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("confirm mismatch: got %d, want 400: %v", rsp.StatusCode, data)
	}
	rsp, _ = env.do(t, "POST", "/api/orphans/"+orphan+"/remove", `{}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("missing confirm: got %d, want 400", rsp.StatusCode)
	}
	rsp, _ = env.do(t, "POST", "/api/orphans/"+orphan+"/remove", `not json`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("invalid body: got %d, want 400", rsp.StatusCode)
	}
	rsp, _ = env.do(t, "POST", "/api/orphans/nope/remove", `{"confirm":"nope"}`, false)
	if rsp.StatusCode != 404 {
		t.Fatalf("unknown instance: got %d, want 404", rsp.StatusCode)
	}
	rsp, _ = env.do(t, "POST", "/api/orphans/dev-p1/remove", `{"confirm":"dev-p1"}`, false)
	if rsp.StatusCode != 404 {
		t.Fatalf("registered workshop instance is not an orphan: got %d, want 404", rsp.StatusCode)
	}
	env.lxd.mu.Lock()
	nDeleted := len(env.lxd.deleted)
	env.lxd.mu.Unlock()
	if nDeleted != 0 {
		t.Fatalf("rejected removes must not delete anything: %d", nDeleted)
	}

	rsp, data = env.do(t, "POST", "/api/orphans/"+orphan+"/remove", `{"confirm":"`+orphan+`"}`, false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("remove with exact confirm: %d %v", rsp.StatusCode, data)
	}
	env.lxd.mu.Lock()
	deleted := append([]string(nil), env.lxd.deleted...)
	_, stillThere := env.lxd.orphans[orphan]
	env.lxd.mu.Unlock()
	if len(deleted) != 1 || deleted[0] != orphan || stillThere {
		t.Fatalf("fake LXD must record the delete: deleted=%v stillThere=%v", deleted, stillThere)
	}
	env.do(t, "POST", "/api/refresh", "{}", false)
	_, data = env.do(t, "GET", "/api/snapshot", "", false)
	if orphs, _ := data["orphans"].([]any); len(orphs) != 0 {
		t.Fatalf("orphan must disappear after refresh: %v", data["orphans"])
	}

	const orphan2 = "workshop-orphan-2"
	env.lxd.mu.Lock()
	env.lxd.orphans[orphan2] = "Running"
	env.lxd.failDelete = true
	env.lxd.mu.Unlock()
	env.do(t, "POST", "/api/refresh", "{}", false)
	rsp, data = env.do(t, "POST", "/api/orphans/"+orphan2+"/remove", `{"confirm":"`+orphan2+`"}`, false)
	if rsp.StatusCode != 502 {
		t.Fatalf("LXD delete failure: got %d, want 502: %v", rsp.StatusCode, data)
	}
}

// T12: orphan remove sits behind the same auth/CSRF/Origin gates as every
// other mutating endpoint.
func TestOrphanRemoveAuthAndCSRF(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.AuthToken = "secret" })
	const orphan = "workshop-orphan-1"
	env.lxd.mu.Lock()
	env.lxd.orphans[orphan] = "Stopped"
	env.lxd.mu.Unlock()
	env.do(t, "POST", "/api/refresh", "{}", true)
	path := "/api/orphans/" + orphan + "/remove"
	body := `{"confirm":"` + orphan + `"}`

	rsp, _ := env.do(t, "POST", path, body, false)
	if rsp.StatusCode != 401 {
		t.Fatalf("remove without token: got %d, want 401", rsp.StatusCode)
	}
	req, _ := http.NewRequest("POST", env.http.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer secret")
	rsp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rsp2.Body.Close()
	if rsp2.StatusCode != 403 {
		t.Fatalf("remove without CSRF: got %d, want 403", rsp2.StatusCode)
	}
	req, _ = http.NewRequest("POST", env.http.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("X-CSRF-Token", env.csrf)
	req.Header.Set("Origin", "http://evil.com")
	rsp2, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rsp2.Body.Close()
	if rsp2.StatusCode != 403 {
		t.Fatalf("cross-origin remove: got %d, want 403", rsp2.StatusCode)
	}
	rsp, data := env.do(t, "POST", path, body, true)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("authorized remove: %d %v", rsp.StatusCode, data)
	}
}

// T12: bulk endpoints accept an explicit targets list (row selection) and
// scope the job to exactly the eligible selected workshops.
func TestBulkTargetsScope(t *testing.T) {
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

	rsp, data := env.do(t, "POST", "/api/opencode/apply",
		`{"targets":[{"projectId":"p1","name":"dev"},{"projectId":"p1","name":"dev2"},{"projectId":"p1","name":"dev3"}]}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("apply targets: %d %v", rsp.StatusCode, data)
	}
	job := waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" {
		t.Fatalf("apply targets job: %v", job)
	}
	if names := stepNames(job); len(names) != 3 || names[0] != "dev" || names[1] != "dev2" || names[2] != "dev3" {
		t.Fatalf("apply must scope to the selected targets in order: %v", names)
	}

	rsp, data = env.do(t, "POST", "/api/opencode/upgrade",
		`{"targets":[{"projectId":"p1","name":"dev"},{"projectId":"p1","name":"dev3"}]}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("upgrade targets: %d %v", rsp.StatusCode, data)
	}
	job = waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" {
		t.Fatalf("upgrade targets job: %v", job)
	}
	if names := stepNames(job); len(names) != 1 || names[0] != "dev" {
		t.Fatalf("upgrade must skip the stopped selection: %v", names)
	}

	rsp, data = env.do(t, "POST", "/api/squad/install",
		`{"targets":[{"projectId":"p1","name":"dev2"}]}`, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("squad targets: %d %v", rsp.StatusCode, data)
	}
	job = waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" {
		t.Fatalf("squad targets job: %v", job)
	}
	if names := stepNames(job); len(names) != 1 || names[0] != "dev2" {
		t.Fatalf("squad must scope to the selection: %v", names)
	}

	for _, ep := range []string{"/api/opencode/apply", "/api/opencode/upgrade", "/api/squad/install"} {
		rsp, _ = env.do(t, "POST", ep, `{"targets":[{"projectId":"p1","name":"nope"}]}`, false)
		if rsp.StatusCode != 404 {
			t.Fatalf("%s unknown target: got %d, want 404", ep, rsp.StatusCode)
		}
	}
	rsp, _ = env.do(t, "POST", "/api/opencode/upgrade",
		`{"targets":[{"projectId":"p1","name":"dev3"}]}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("all-ineligible selection: got %d, want 400", rsp.StatusCode)
	}
}

// T12 round-1: membership must be re-checked against a FRESH inventory right
// before the destructive delete — an orphan that became managed since the
// cached snapshot must never be deleted (TOCTOU).
func TestOrphanRemoveRechecksBeforeDelete(t *testing.T) {
	env := newTestEnv(t, nil)
	const orphan = "workshop-orphan-1"
	env.lxd.mu.Lock()
	env.lxd.orphans[orphan] = "Stopped"
	env.lxd.mu.Unlock()
	env.do(t, "POST", "/api/refresh", "{}", false)
	_, data := env.do(t, "GET", "/api/snapshot", "", false)
	if orphs := data["orphans"].([]any); len(orphs) != 1 {
		t.Fatalf("seed: cached snapshot must list the orphan: %v", data["orphans"])
	}
	// The instance becomes managed AFTER the cache: a workshop named
	// "orphan-1" matches "workshop-orphan-1" by suffix. No refresh here —
	// the handler must re-check on its own.
	env.fd.Workshops["p1"].Workshops = append(env.fd.Workshops["p1"].Workshops, &wsd.WorkshopInfo{
		ProjectID: "p1", Name: "orphan-1", Base: "ubuntu@24.04", Status: "Stopped",
	})
	rsp, data := env.do(t, "POST", "/api/orphans/"+orphan+"/remove", `{"confirm":"`+orphan+`"}`, false)
	if rsp.StatusCode != 404 && rsp.StatusCode != 409 {
		t.Fatalf("orphan became managed: got %d, want 404/409: %v", rsp.StatusCode, data)
	}
	env.lxd.mu.Lock()
	nDeleted := len(env.lxd.deleted)
	_, still := env.lxd.orphans[orphan]
	env.lxd.mu.Unlock()
	if nDeleted != 0 || !still {
		t.Fatalf("now-managed instance must not be deleted: deleted=%d still=%v", nDeleted, still)
	}
	// The handler's own refresh must have updated the cached snapshot.
	_, data = env.do(t, "GET", "/api/snapshot", "", false)
	if orphs := data["orphans"].([]any); len(orphs) != 0 {
		t.Fatalf("handler must refresh before deciding: %v", data["orphans"])
	}
}

// T12 round-1: duplicate targets collapse to a single action per workshop.
func TestBulkTargetsDedupe(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.Exec = wsdfake.ExecBehavior{Stdout: "1.20.0\n"}
	if err := os.MkdirAll(filepath.Join(env.cfg.Home, "proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	dup := `{"targets":[{"projectId":"p1","name":"dev"},{"projectId":"p1","name":"dev"},{"projectId":"p1","name":"dev"}]}`

	base := changeKindCounts(env.fd)
	rsp, data := env.do(t, "POST", "/api/opencode/apply", dup, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("apply dup: %d %v", rsp.StatusCode, data)
	}
	job := waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" || len(job["steps"].([]any)) != 1 {
		t.Fatalf("apply dup must act once: %v", job)
	}
	after := changeKindCounts(env.fd)
	if after["remount"]-base["remount"] != 1 || after["stop"]-base["stop"] != 1 || after["start"]-base["start"] != 1 {
		t.Fatalf("apply dup side effects: remount %d stop %d start %d",
			after["remount"]-base["remount"], after["stop"]-base["stop"], after["start"]-base["start"])
	}

	base = changeKindCounts(env.fd)
	rsp, data = env.do(t, "POST", "/api/opencode/upgrade", dup, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("upgrade dup: %d %v", rsp.StatusCode, data)
	}
	job = waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" || len(job["steps"].([]any)) != 1 {
		t.Fatalf("upgrade dup must act once: %v", job)
	}
	after = changeKindCounts(env.fd)
	if after["exec"]-base["exec"] != 2 { // one target x (upgrade + installed-version)
		t.Fatalf("upgrade dup execs: delta=%d, want 2", after["exec"]-base["exec"])
	}

	rsp, data = env.do(t, "POST", "/api/squad/install", dup, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("squad dup: %d %v", rsp.StatusCode, data)
	}
	job = waitForJob(t, env, data["jobId"].(string))
	if job["status"] != "done" || len(job["steps"].([]any)) != 1 {
		t.Fatalf("squad dup must act once: %v", job)
	}
}
