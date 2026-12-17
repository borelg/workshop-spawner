package inventory_test

// Independent T8 probes (tester): single-flight Refresh under real
// concurrency, client-timeout bounding of a slow daemon, parallel LXD state
// fetches bounded at 8 with results identical to a serial baseline, and the
// 8s Git.Info cap against a PATH-stubbed slow git.

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"workshop-spawner/internal/enrich"
	"workshop-spawner/internal/inventory"
	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsdfake"
)

func edgeSetup(t *testing.T) (*inventory.Aggregator, *wsdfake.Daemon, string) {
	t.Helper()
	c, fd := wsdfake.New(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".workshop.lock"), []byte("07d334bd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fd.Projects = []wsd.Project{{ID: "p1", Path: dir}}
	fd.Workshops["p1"] = &wsd.Workshops{
		Workshops: []*wsd.WorkshopInfo{
			{ProjectID: "p1", Name: "dev", Status: "Running"},
			{ProjectID: "p1", Name: "tools", Status: "Stopped"},
		},
		Files: []*wsd.WorkshopFile{
			{ProjectID: "p1", Name: "dev", Path: filepath.Join(dir, "workshop.yaml")},
			{ProjectID: "p1", Name: "planned", Path: filepath.Join(dir, ".workshop", "planned.yaml")},
		},
	}
	return inventory.New(c, nil, nil, nil, false, false), fd, dir
}

// Probe 1: five concurrent Refresh callers must share exactly one run;
// a sequential call after completion must start a new one.
func TestRefreshFiveConcurrentCallersOneFetch(t *testing.T) {
	agg, fd, _ := edgeSetup(t)
	fd.Delay = 200 * time.Millisecond

	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			agg.Refresh(context.Background())
		}()
	}
	close(start)
	wg.Wait()

	if n := fd.ProjectFetchCount(); n != 1 {
		t.Fatalf("5 concurrent Refresh calls: got %d project fetches, want exactly 1", n)
	}
	if len(agg.Snapshot().Entries) != 3 {
		t.Fatalf("shared run produced %d entries, want 3", len(agg.Snapshot().Entries))
	}

	agg.Refresh(context.Background())
	if n := fd.ProjectFetchCount(); n != 2 {
		t.Fatalf("sequential Refresh after completion: got %d fetches, want 2 (new run)", n)
	}
}

// Probe 2: a daemon that sleeps 40s must not stretch Refresh to 40s; the
// client timeout seam (SetTimeout) bounds it. Uses the 2s knob allowed by
// the probe spec instead of waiting out the 30s default.
func TestRefreshSlowDaemonBoundedByClientTimeout(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.Delay = 40 * time.Second
	c.SetTimeout(2 * time.Second)
	agg := inventory.New(c, nil, nil, nil, false, false)

	start := time.Now()
	agg.Refresh(context.Background())
	elapsed := time.Since(start)

	if elapsed > 5*time.Second {
		t.Fatalf("Refresh took %v against a 40s-slow daemon; client timeout (2s) not honored", elapsed)
	}
	snap := agg.Snapshot()
	if snap.DaemonError == "" {
		t.Fatal("expected daemon error surfaced in snapshot")
	}
	if !strings.Contains(snap.DaemonError, "deadline exceeded") {
		t.Fatalf("expected timeout error, got %q", snap.DaemonError)
	}
	if n := fd.ProjectFetchCount(); n != 0 {
		t.Fatalf("projects fetched %d times despite SysInfo timing out", n)
	}
}

// probeLXD builds a fake LXD whose /state endpoint sleeps perState and
// reports distinct memory per instance; it records peak concurrency,
// readable through the returned accessor under the fake's mutex.
func probeLXD(t *testing.T, names []string, perState time.Duration) (*enrich.LXD, func() int) {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "lxd.socket")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	lastUsed := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	insts := make([]enrich.LXDInstance, 0, len(names))
	for _, n := range names {
		insts = append(insts, enrich.LXDInstance{Name: n + "-L1", Status: "Running", LastUsedAt: lastUsed})
	}
	memFor := func(instName string) uint64 {
		for i, n := range names {
			if n+"-L1" == instName {
				return uint64(2000 + 7*i)
			}
		}
		return 0
	}
	var mu sync.Mutex
	inFlight, peak := 0, 0
	mux := http.NewServeMux()
	mux.HandleFunc("/1.0/instances", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"type": "sync", "status_code": 200, "metadata": insts,
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/1.0/instances/"), "/state")
		mem := memFor(name)
		mu.Lock()
		inFlight++
		if inFlight > peak {
			peak = inFlight
		}
		mu.Unlock()
		time.Sleep(perState)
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
	return enrich.NewLXD(socket, "workshop.tester"), func() int {
		mu.Lock()
		defer mu.Unlock()
		return peak
	}
}

// Probe 5: 12 instances x 300ms must finish in ~2 waves (<1.5s, serial would
// be 3.6s), peak concurrency exactly the bounded 8, and every entry's stats
// must equal a serial baseline fetched through the same public API.
func TestLXDStateParallelBoundedEightEqualsSerial(t *testing.T) {
	c, fd := wsdfake.New(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".workshop.lock"), []byte("L1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	names := make([]string, 12)
	wis := make([]*wsd.WorkshopInfo, 12)
	for i := range names {
		names[i] = "w" + string(rune('a'+i))
		wis[i] = &wsd.WorkshopInfo{ProjectID: "p1", Name: names[i], Status: "Running"}
	}
	fd.Projects = []wsd.Project{{ID: "p1", Path: dir}}
	fd.Workshops["p1"] = &wsd.Workshops{Workshops: wis}

	lxd, peak := probeLXD(t, names, 300*time.Millisecond)
	agg := inventory.New(c, nil, lxd, nil, false, true)

	start := time.Now()
	agg.Refresh(context.Background())
	wall := time.Since(start)

	snap := agg.Snapshot()
	if snap.LXDError != "" {
		t.Fatalf("lxd error: %s", snap.LXDError)
	}
	if len(snap.Entries) != 12 {
		t.Fatalf("entries: %d, want 12", len(snap.Entries))
	}
	if wall >= 1500*time.Millisecond {
		t.Fatalf("12 x 300ms state fetches took %v; not parallel (serial ~3.6s)", wall)
	}
	if got := peak(); got != 8 {
		t.Fatalf("peak state-fetch concurrency = %d, want bounded 8", got)
	}

	byName := map[string]inventory.Entry{}
	for _, e := range snap.Entries {
		byName[e.Name] = e
	}
	// Serial baseline through the same enrich.LXD public API.
	for _, n := range names {
		e, ok := byName[n]
		if !ok || e.Stats == nil {
			t.Fatalf("entry %s missing stats", n)
		}
		want := lxd.Stats(context.Background(), enrich.LXDInstance{
			Name: n + "-L1", Status: "Running",
			LastUsedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		})
		if !reflect.DeepEqual(*e.Stats, want) {
			t.Fatalf("entry %s: parallel stats %+v != serial baseline %+v", n, *e.Stats, want)
		}
	}
}

func edgeGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("/usr/bin/git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func edgeRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	edgeGit(t, dir, "init", "-b", "main")
	edgeGit(t, dir, "config", "user.email", "probe@example.com")
	edgeGit(t, dir, "config", "user.name", "Probe")
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	edgeGit(t, dir, "add", ".")
	edgeGit(t, dir, "commit", "-m", "init")
	return dir
}

// Probe 6a: a normal repo is unaffected by the 8s cap.
func TestGitInfoNormalRepoUnaffected(t *testing.T) {
	dir := edgeRepo(t)
	g := enrich.NewGit(0, os.Geteuid(), os.Getegid())
	start := time.Now()
	info := g.Info(context.Background(), dir)
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("normal repo Info took %v", elapsed)
	}
	if !info.OK || info.Branch != "main" || info.Dirty || info.Error != "" {
		t.Fatalf("normal repo info: %+v", info)
	}
}

// Probe 6b: a PATH-stubbed git sleeping 4s per run would take ~12s for the
// three sequential runs; the 8s badge cap must bound Info to <=9s while the
// branch (first run) still lands or an error is surfaced.
func TestGitInfoSlowStubBoundedByEightSeconds(t *testing.T) {
	dir := edgeRepo(t) // created with the real git before PATH is stubbed
	stub := t.TempDir()
	script := "#!/bin/sh\n/usr/bin/sleep 4\nexec /usr/bin/git \"$@\"\n"
	if err := os.WriteFile(filepath.Join(stub, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stub)

	g := enrich.NewGit(0, os.Geteuid(), os.Getegid())
	start := time.Now()
	info := g.Info(context.Background(), dir)
	elapsed := time.Since(start)

	if elapsed > 9*time.Second {
		t.Fatalf("Info took %v with 4s-per-run stub; 8s cap not enforced (3 runs ~12s)", elapsed)
	}
	if elapsed < 7*time.Second {
		t.Fatalf("Info returned in %v; expected the cap to engage near 8s (stub sleeps 4s/run)", elapsed)
	}
	if !(info.OK && info.Branch == "main") && info.Error == "" {
		t.Fatalf("neither branch nor error surfaced: %+v", info)
	}
	if info.Branch != "main" {
		t.Fatalf("first run (branch) should complete within the cap: %+v", info)
	}
}
