package inventory_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"workshop-spawner/internal/enrich"
	"workshop-spawner/internal/inventory"
	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsdfake"
)

func setup(t *testing.T) (*inventory.Aggregator, *wsdfake.Daemon, string) {
	t.Helper()
	c, fd := wsdfake.New(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".workshop.lock"), []byte("07d334bd\n"), 0o644)
	fd.Projects = []wsd.Project{{ID: "p1", Path: dir}}
	fd.Workshops["p1"] = &wsd.Workshops{
		Workshops: []*wsd.WorkshopInfo{
			{ProjectID: "p1", Name: "dev", Base: "ubuntu@24.04", Status: "Running",
				Sdks: []*wsd.Sdk{{Name: "opencode"}}},
			{ProjectID: "p1", Name: "tools", Base: "ubuntu@24.04", Status: "Stopped"},
		},
		Files: []*wsd.WorkshopFile{
			{ProjectID: "p1", Name: "dev", Path: filepath.Join(dir, "workshop.yaml")},
			{ProjectID: "p1", Name: "planned", Path: filepath.Join(dir, ".workshop", "planned.yaml")},
		},
	}
	agg := inventory.New(c, nil, nil, nil, false, false)
	return agg, fd, dir
}

func TestRefreshJoin(t *testing.T) {
	agg, _, dir := setup(t)
	agg.Refresh(context.Background())
	snap := agg.Snapshot()
	if snap.DaemonError != "" {
		t.Fatalf("daemon error: %s", snap.DaemonError)
	}
	if snap.DaemonVersion != "0.9.9-fake" {
		t.Fatalf("version: %q", snap.DaemonVersion)
	}
	if len(snap.Entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(snap.Entries))
	}
	byName := map[string]inventory.Entry{}
	for _, e := range snap.Entries {
		byName[e.Name] = e
	}
	dev := byName["dev"]
	if !dev.Launched || dev.Status != "Running" || dev.ProjectPath != dir {
		t.Fatalf("dev entry: %+v", dev)
	}
	if dev.DefinitionPath != filepath.Join(dir, "workshop.yaml") {
		t.Fatalf("dev definition: %q", dev.DefinitionPath)
	}
	if dev.LockID != "07d334bd" {
		t.Fatalf("lock id: %q", dev.LockID)
	}
	planned := byName["planned"]
	if planned.Launched || planned.Status != "Not launched" {
		t.Fatalf("planned entry: %+v", planned)
	}
}

func TestRefreshDaemonDown(t *testing.T) {
	c := wsd.New("/nonexistent/socket")
	agg := inventory.New(c, nil, nil, nil, false, false)
	agg.Refresh(context.Background())
	snap := agg.Snapshot()
	if snap.DaemonError == "" {
		t.Fatal("expected daemon error")
	}
	if len(snap.Entries) != 0 {
		t.Fatalf("expected no entries, got %d", len(snap.Entries))
	}
}

func TestGitEnrichment(t *testing.T) {
	c, fd := wsdfake.New(t)
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		if out, err := runGit(dir, args...); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-b", "main")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	os.WriteFile(filepath.Join(dir, "f.txt"), []byte("hi"), 0o644)
	run("add", ".")
	run("commit", "-m", "init")
	fd.Projects = []wsd.Project{{ID: "p1", Path: dir}}
	fd.Workshops["p1"] = &wsd.Workshops{
		Workshops: []*wsd.WorkshopInfo{{ProjectID: "p1", Name: "dev", Status: "Stopped"}},
	}
	agg := inventory.New(c, enrich.NewGit(0, os.Geteuid(), os.Getegid()), nil, nil, true, false)
	agg.Refresh(context.Background())
	snap := agg.Snapshot()
	if len(snap.Entries) != 1 || snap.Entries[0].Git == nil {
		t.Fatalf("entries: %+v", snap.Entries)
	}
	g := snap.Entries[0].Git
	if !g.OK || g.Branch != "main" || g.Dirty {
		t.Fatalf("git info: %+v", g)
	}
	os.WriteFile(filepath.Join(dir, "f.txt"), []byte("changed"), 0o644)
	agg2 := inventory.New(c, enrich.NewGit(0, os.Geteuid(), os.Getegid()), nil, nil, true, false)
	agg2.Refresh(context.Background())
	if !agg2.Snapshot().Entries[0].Git.Dirty {
		t.Fatal("expected dirty repo")
	}
}

func TestReadyStatusAndLXDMatching(t *testing.T) {
	c, fd := wsdfake.New(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".workshop.lock"), []byte("07d334bd\n"), 0o644)
	fd.Projects = []wsd.Project{{ID: "07d334bd", Path: dir}}
	fd.Workshops["07d334bd"] = &wsd.Workshops{
		Workshops: []*wsd.WorkshopInfo{
			{ProjectID: "07d334bd", Name: "dev", Status: "Ready"},
			{ProjectID: "07d334bd", Name: "tools", Status: "Stopped"},
		},
	}

	socket := filepath.Join(t.TempDir(), "lxd.socket")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/1.0/instances", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"type": "sync", "status_code": 200,
			"metadata": []enrich.LXDInstance{
				{Name: "ws-07d334bd-dev", Status: "Running", LastUsedAt: time.Now()},
				{Name: "ws-07d334bd-tools", Status: "Stopped"},
				{Name: "workshop-leftover", Status: "Stopped", Config: map[string]string{"user.workshop": "1"}},
			},
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"type": "sync", "status_code": 200,
			"metadata": map[string]any{
				"cpu":    map[string]any{"usage": 0},
				"memory": map[string]any{"usage": 2048, "total": 8192},
				"disk":   map[string]any{},
			},
		})
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close(); ln.Close() })

	agg := inventory.New(c, nil, enrich.NewLXD(socket, "workshop.tester"), nil, false, true)
	agg.Refresh(context.Background())
	snap := agg.Snapshot()
	if snap.LXDError != "" {
		t.Fatalf("lxd error: %s", snap.LXDError)
	}
	byName := map[string]inventory.Entry{}
	for _, e := range snap.Entries {
		byName[e.Name] = e
	}
	dev := byName["dev"]
	if !dev.Running || dev.Status != "Ready" {
		t.Fatalf("dev should be running with Ready status: %+v", dev)
	}
	if dev.Stats == nil || dev.Stats.MemUsage != 2048 {
		t.Fatalf("dev stats: %+v", dev.Stats)
	}
	tools := byName["tools"]
	if tools.Running {
		t.Fatal("tools should not be running")
	}
	if tools.Stats == nil || tools.Stats.Status != "Stopped" {
		t.Fatalf("tools stats: %+v", tools.Stats)
	}
	if len(snap.Orphans) != 1 || snap.Orphans[0].Instance != "workshop-leftover" {
		t.Fatalf("orphans: %+v", snap.Orphans)
	}
}

func TestGitNotARepo(t *testing.T) {
	c, fd := wsdfake.New(t)
	dir := t.TempDir()
	fd.Projects = []wsd.Project{{ID: "p1", Path: dir}}
	fd.Workshops["p1"] = &wsd.Workshops{
		Workshops: []*wsd.WorkshopInfo{{ProjectID: "p1", Name: "dev", Status: "Stopped"}},
	}
	agg := inventory.New(c, enrich.NewGit(0, os.Geteuid(), os.Getegid()), nil, nil, true, false)
	agg.Refresh(context.Background())
	g := agg.Snapshot().Entries[0].Git
	if g == nil || g.OK || !g.NotRepo || g.Error != "" {
		t.Fatalf("a plain folder must read notRepo, not a git error: %+v", g)
	}
}

func TestSnapshotJSONArrays(t *testing.T) {
	c := wsd.New("/nonexistent/socket")
	agg := inventory.New(c, nil, nil, nil, false, false)
	for _, snap := range []inventory.Snapshot{agg.Snapshot(), func() inventory.Snapshot { agg.Refresh(context.Background()); return agg.Snapshot() }()} {
		data, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), `"entries":[]`) {
			t.Fatalf("entries must serialize as []: %s", data)
		}
		if !strings.Contains(string(data), `"orphans":[]`) {
			t.Fatalf("orphans must serialize as []: %s", data)
		}
	}
	if agg.Snapshot().DaemonError == "" {
		t.Fatal("expected daemon error")
	}
}

func TestExactMatchWinsOverPrefixAmbiguity(t *testing.T) {
	c, fd := wsdfake.New(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".workshop.lock"), []byte("p1\n"), 0o644)
	fd.Projects = []wsd.Project{{ID: "p1", Path: dir}}
	fd.Workshops["p1"] = &wsd.Workshops{
		Workshops: []*wsd.WorkshopInfo{
			{ProjectID: "p1", Name: "dev", Status: "Ready"},
			{ProjectID: "p1", Name: "dev-tools", Status: "Ready"},
		},
	}
	socket := filepath.Join(t.TempDir(), "lxd.socket")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/1.0/instances", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"type": "sync", "status_code": 200,
			"metadata": []enrich.LXDInstance{
				{Name: "dev-p1", Status: "Ready", LastUsedAt: time.Now()},
				{Name: "dev-tools-p1", Status: "Ready", LastUsedAt: time.Now()},
			},
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"type": "sync", "status_code": 200,
			"metadata": map[string]any{
				"cpu":    map[string]any{"usage": 0},
				"memory": map[string]any{"usage": 111, "total": 222},
				"disk":   map[string]any{},
			},
		})
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close(); ln.Close() })

	agg := inventory.New(c, nil, enrich.NewLXD(socket, "workshop.tester"), nil, false, true)
	agg.Refresh(context.Background())
	snap := agg.Snapshot()
	if len(snap.Orphans) != 0 {
		t.Fatalf("expected no orphans, got %+v", snap.Orphans)
	}
	for _, e := range snap.Entries {
		if e.Stats == nil {
			t.Fatalf("entry %s has no stats", e.Name)
		}
	}
}

func TestRefreshSingleFlight(t *testing.T) {
	agg, fd, _ := setup(t)
	fd.Delay = 150 * time.Millisecond

	done := make(chan struct{})
	go func() {
		defer close(done)
		agg.Refresh(context.Background())
	}()
	deadline := time.Now().Add(2 * time.Second)
	for fd.RequestCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if fd.RequestCount() == 0 {
		t.Fatal("first refresh never reached workshopd")
	}
	agg.Refresh(context.Background())
	<-done
	if n := fd.ProjectFetchCount(); n != 1 {
		t.Fatalf("concurrent refreshes must share one run: %d project fetches", n)
	}
	if len(agg.Snapshot().Entries) != 3 {
		t.Fatalf("entries: %d", len(agg.Snapshot().Entries))
	}
}

func TestLXDStatsFetchedInParallel(t *testing.T) {
	c, fd := wsdfake.New(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".workshop.lock"), []byte("L1\n"), 0o644)
	fd.Projects = []wsd.Project{{ID: "p1", Path: dir}}
	names := []string{"dev", "tools", "build", "test"}
	var wis []*wsd.WorkshopInfo
	for _, n := range names {
		wis = append(wis, &wsd.WorkshopInfo{ProjectID: "p1", Name: n, Status: "Running"})
	}
	fd.Workshops["p1"] = &wsd.Workshops{Workshops: wis}

	socket := filepath.Join(t.TempDir(), "lxd.socket")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var insts []enrich.LXDInstance
	for _, n := range names {
		insts = append(insts, enrich.LXDInstance{Name: n + "-L1", Status: "Running", LastUsedAt: time.Now()})
	}
	var mu sync.Mutex
	inFlight, maxInFlight := 0, 0
	mux := http.NewServeMux()
	mux.HandleFunc("/1.0/instances", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"type": "sync", "status_code": 200, "metadata": insts,
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/1.0/instances/"), "/state")
		mem := 0
		for i, n := range names {
			if n+"-L1" == name {
				mem = 1000 + i
			}
		}
		mu.Lock()
		inFlight++
		if inFlight > maxInFlight {
			maxInFlight = inFlight
		}
		mu.Unlock()
		time.Sleep(80 * time.Millisecond)
		mu.Lock()
		inFlight--
		mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{
			"type": "sync", "status_code": 200,
			"metadata": map[string]any{
				"cpu":    map[string]any{"usage": 0},
				"memory": map[string]any{"usage": mem, "total": 8192},
				"disk":   map[string]any{},
			},
		})
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close(); ln.Close() })

	agg := inventory.New(c, nil, enrich.NewLXD(socket, "workshop.tester"), nil, false, true)
	agg.Refresh(context.Background())
	snap := agg.Snapshot()
	if snap.LXDError != "" {
		t.Fatalf("lxd error: %s", snap.LXDError)
	}
	byName := map[string]inventory.Entry{}
	for _, e := range snap.Entries {
		byName[e.Name] = e
	}
	for i, n := range names {
		e := byName[n]
		if e.Stats == nil || e.Stats.MemUsage != uint64(1000+i) {
			t.Fatalf("entry %s stats: %+v", n, e.Stats)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if maxInFlight < 2 {
		t.Fatalf("LXD state fetches ran serially (max concurrency %d)", maxInFlight)
	}
}

func runGit(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}
