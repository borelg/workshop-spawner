package server_test

import (
	"context"
	"encoding/json"
	"fmt"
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
	http *httptest.Server
	fd   *wsdfake.Daemon
	cfg  config.Config
	csrf string
	lxd  *fakeLXD
}

type fakeLXD struct {
	mu      sync.Mutex
	devices map[string]map[string]string
	patches []map[string]any
}

func newFakeLXD(t *testing.T) (*enrich.LXD, *fakeLXD) {
	t.Helper()
	fl := &fakeLXD{devices: map[string]map[string]string{
		"ttyUSB0": {"type": "unix-char", "source": "/dev/ttyUSB0", "path": "/dev/ttyUSB0"},
		"root":    {"type": "disk", "path": "/", "pool": "default"},
	}}
	socket := filepath.Join(t.TempDir(), "lxd.socket")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/1.0/instances", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"type": "sync", "status_code": 200,
			"metadata": []map[string]any{{
				"name": "dev-p1", "status": "Running", "last_used_at": time.Now(),
			}},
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
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)
	env := &testEnv{http: hs, fd: fd, cfg: cfg, lxd: fl}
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
