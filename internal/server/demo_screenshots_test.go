package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

func gitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Demo User", "GIT_AUTHOR_EMAIL=demo@example.com",
		"GIT_COMMITTER_NAME=Demo User", "GIT_COMMITTER_EMAIL=demo@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func demoRepo(t *testing.T, home, name, branch string, dirty bool, seed func(dir string)) string {
	t.Helper()
	dir := filepath.Join(home, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, dir, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(dir, "README.md"), []byte("# "+name+"\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "workshop.yaml"), []byte("name: "+name+"\nbase: ubuntu@24.04\nsdks:\n  - name: opencode\n"), 0o644)
	if seed != nil {
		seed(dir)
	}
	gitCmd(t, dir, "add", ".")
	gitCmd(t, dir, "commit", "-q", "-m", "initial")
	if branch != "main" {
		gitCmd(t, dir, "checkout", "-q", "-b", branch)
	}
	if dirty {
		os.WriteFile(filepath.Join(dir, "README.md"), []byte("# "+name+"\n\nwork in progress\n"), 0o644)
	}
	return dir
}

func TestDemoScreenshots(t *testing.T) {
	if os.Getenv("WS_DEMO") == "" {
		t.Skip("set WS_DEMO=1 to run the screenshot demo server")
	}
	home := t.TempDir()
	projects := filepath.Join(os.Getenv("HOME"), "projects")
	os.MkdirAll(projects, 0o755)
	t.Cleanup(func() {
		for _, n := range []string{"edge-gateway", "ml-playground", "docs-site"} {
			os.RemoveAll(filepath.Join(projects, n))
		}
	})
	p1 := demoRepo(t, projects, "edge-gateway", "main", true, nil)
	p2 := demoRepo(t, projects, "ml-playground", "feat/train-loop", false, func(dir string) {
		os.MkdirAll(filepath.Join(dir, ".workshop"), 0o755)
		os.WriteFile(filepath.Join(dir, ".workshop", "sandbox.yaml"), []byte("name: sandbox\nbase: ubuntu@24.04\n"), 0o644)
	})
	p3 := demoRepo(t, projects, "docs-site", "main", false, nil)

	client, fd := wsdfake.New(t)
	fd.SysVersion = "0.9.4"
	fd.Exec = wsdfake.ExecBehavior{Stdout: "1.19.4\n"}
	fd.Projects = []wsd.Project{
		{ID: "p1", Path: p1},
		{ID: "p2", Path: p2},
		{ID: "p3", Path: p3},
	}
	fd.Workshops["p1"] = &wsd.Workshops{Workshops: []*wsd.WorkshopInfo{{
		ProjectID: "p1", Name: "edge-gateway", Base: "ubuntu@24.04", Runtime: "lxd", Status: "Running",
		Hostname: "edge-gateway", Sdks: []*wsd.Sdk{{Name: "opencode", Channel: "latest/stable"}, {Name: "go", Channel: "1.27/stable"}},
	}}}
	fd.Workshops["p2"] = &wsd.Workshops{
		Workshops: []*wsd.WorkshopInfo{{
			ProjectID: "p2", Name: "ml-playground", Base: "ubuntu@24.04", Runtime: "lxd", Status: "Running",
			Hostname: "ml-playground", Sdks: []*wsd.Sdk{{Name: "opencode", Channel: "latest/stable"}, {Name: "node", Channel: "22/stable"}},
		}},
		Files: []*wsd.WorkshopFile{{ProjectID: "p2", Name: "sandbox", Path: filepath.Join(p2, ".workshop", "sandbox.yaml")}},
	}
	fd.Workshops["p3"] = &wsd.Workshops{Workshops: []*wsd.WorkshopInfo{{
		ProjectID: "p3", Name: "docs-site", Base: "ubuntu@24.04", Runtime: "lxd", Status: "Stopped",
		Sdks: []*wsd.Sdk{{Name: "node", Channel: "22/stable"}},
	}}}
	fd.Sdks = []wsd.SdkSummary{
		{Name: "opencode", Summary: "AI coding agent for the terminal", Channel: "latest/stable"},
		{Name: "go", Summary: "Go toolchain", Channel: "1.27/stable"},
		{Name: "node", Summary: "Node.js runtime", Channel: "22/stable"},
		{Name: "python", Summary: "Python interpreter and pip", Channel: "3.12/stable"},
		{Name: "rust", Summary: "Rust toolchain", Channel: "stable"},
	}

	npm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"version": "1.20.0"})
	}))
	t.Cleanup(npm.Close)

	lxdSocket := filepath.Join(t.TempDir(), "lxd.socket")
	ln, err := net.Listen("unix", lxdSocket)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	now := time.Now()
	instances := []map[string]any{
		{"name": "edge-gateway-p1", "status": "Running", "type": "container", "created_at": now.Add(-12 * 24 * time.Hour), "last_used_at": now.Add(-3 * time.Minute)},
		{"name": "ml-playground-p2", "status": "Running", "type": "container", "created_at": now.Add(-5 * 24 * time.Hour), "last_used_at": now.Add(-26 * time.Minute)},
		{"name": "docs-site-p3", "status": "Stopped", "type": "container", "created_at": now.Add(-20 * 24 * time.Hour), "last_used_at": now.Add(-2 * 24 * time.Hour)},
		{"name": "workshop-old-experiment", "status": "Running", "type": "container", "config": map[string]string{"user.workshop": "true"}, "created_at": now.Add(-40 * 24 * time.Hour), "last_used_at": now.Add(-9 * 24 * time.Hour)},
	}
	mem := map[string]uint64{"edge-gateway-p1": 1395864371, "ml-playground-p2": 3328599654}
	mux := http.NewServeMux()
	mux.HandleFunc("/1.0/instances", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"type": "sync", "status_code": 200, "metadata": instances})
	})
	mux.HandleFunc("/1.0/instances/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/1.0/instances/")
		isState := strings.HasSuffix(name, "/state")
		name = strings.TrimSuffix(name, "/state")
		if isState {
			cpu := int64(time.Since(start).Seconds() * 0.32 * 1e9)
			json.NewEncoder(w).Encode(map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{
				"cpu":    map[string]any{"usage": cpu},
				"memory": map[string]any{"usage": mem[name], "total": uint64(8589934592)},
				"disk":   map[string]any{"root": map[string]any{"usage": uint64(4939212390)}},
			}})
			return
		}
		devices := map[string]any{
			"root": map[string]string{"type": "disk", "path": "/", "pool": "default"},
		}
		if name == "edge-gateway-p1" {
			devices["ttyUSB0"] = map[string]string{"type": "unix-hotplug", "subsystem": "usb", "vendorid": "1a86", "productid": "7523", "mode": "0660"}
		}
		json.NewEncoder(w).Encode(map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{
			"name": name, "status": "Running", "devices": devices,
		}})
	})
	lxdSrv := &http.Server{Handler: mux}
	go lxdSrv.Serve(ln)
	t.Cleanup(func() { lxdSrv.Close(); ln.Close() })

	cfg := config.Config{
		Port:              8490,
		User:              "workshop",
		UID:               os.Getuid(),
		GID:               os.Getgid(),
		Home:              home,
		OpencodeConfigDir: filepath.Join(home, "central"),
		SpawnRoot:         home,
		NPMRegistry:       npm.URL,
		RefreshInterval:   5 * time.Second,
		GitEnabled:        true,
		LXDEnabled:        true,
	}
	store := oc.NewStore(cfg.OpencodeConfigDir, cfg.UID, cfg.GID)
	if err := store.EnsureDir(); err != nil {
		t.Fatal(err)
	}
	store.Save([]byte(`{
  "$schema": "https://opencode.ai/config.json",
  "model": "anthropic/claude-sonnet-4-5",
  "autoupdate": true,
  "provider": {
    "anthropic": { "options": { "apiKey": "sk-ant-api03-DEMO0000000000000000000000000000000000000000" } },
    "openai": { "options": { "apiKey": "sk-proj-DEMO000000000000000000000000000000000000" } }
  }
}`))
	ocm := oc.NewManager(client, store, oc.NewNpm(cfg.NPMRegistry, time.Hour))
	lxd := enrich.NewLXD(lxdSocket, "")
	agg := inventory.New(client, enrich.NewGit(30*time.Second, os.Geteuid(), os.Getegid()), lxd, ocm, true, true)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	agg.Refresh(ctx)
	go agg.Run(ctx, cfg.RefreshInterval)

	srv, err := server.New(cfg, client, agg, ocm, lxd)
	if err != nil {
		t.Fatal(err)
	}
	tcp, err := net.Listen("tcp", "127.0.0.1:8490")
	if err != nil {
		t.Fatal(err)
	}
	go http.Serve(tcp, srv.Handler())
	t.Cleanup(func() { tcp.Close() })
	fmt.Println("DEMO_URL=http://127.0.0.1:8490")

	stop := os.Getenv("WS_DEMO_STOP")
	if stop == "" {
		stop = "/tmp/ws-demo.stop"
	}
	os.Remove(stop)
	deadline := time.Now().Add(6 * time.Minute)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(stop); err == nil {
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
}
