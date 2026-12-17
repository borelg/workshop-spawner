package inventory_test

// Independent round-2 probes (tester) for the T8 refresh fixes, driven
// through the REAL server API handler (POST /api/refresh):
//
//	(a) a panic inside refresh, recovered by net/http at the API handler,
//	    must release the single-flight slot: a concurrent ticker-style
//	    waiter and every later Refresh complete within 5s;
//	(b) a leader disconnecting 100ms into a 1s-slow POST must not poison
//	    the shared run: a concurrent direct Refresh waiter still gets a
//	    good snapshot (no DaemonError) and the run stays coalesced.
//
// The beforeRefresh seam is installed via InstallBeforeRefreshForTest
// (before_refresh_seam_test.go, same test binary).

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"workshop-spawner/internal/config"
	"workshop-spawner/internal/inventory"
	"workshop-spawner/internal/server"
	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsdfake"
)

func edge2Env(t *testing.T) (*inventory.Aggregator, *wsdfake.Daemon, *httptest.Server, string) {
	t.Helper()
	c, fd := wsdfake.New(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".workshop.lock"), []byte("L1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fd.Projects = []wsd.Project{{ID: "p1", Path: dir}}
	fd.Workshops["p1"] = &wsd.Workshops{
		Workshops: []*wsd.WorkshopInfo{{ProjectID: "p1", Name: "dev", Status: "Running"}},
	}
	agg := inventory.New(c, nil, nil, nil, false, false)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Port: ln.Addr().(*net.TCPAddr).Port}
	s, err := server.New(cfg, c, agg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewUnstartedServer(s.Handler())
	hs.Listener = ln
	hs.Start()
	t.Cleanup(hs.Close)

	// CSRF token comes from the cookie the page handler sets.
	rsp, err := http.Get(hs.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer rsp.Body.Close()
	var csrf string
	for _, ck := range rsp.Cookies() {
		if ck.Name == "csrf_token" {
			csrf = ck.Value
		}
	}
	if csrf == "" {
		t.Fatal("no csrf cookie set")
	}
	return agg, fd, hs, csrf
}

func edge2Post(ctx context.Context, hs *httptest.Server, csrf string) (int, inventory.Snapshot, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", hs.URL+"/api/refresh", nil)
	if err != nil {
		return 0, inventory.Snapshot{}, err
	}
	req.Header.Set("X-CSRF-Token", csrf)
	rsp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, inventory.Snapshot{}, err
	}
	defer rsp.Body.Close()
	var snap inventory.Snapshot
	if err := json.NewDecoder(rsp.Body).Decode(&snap); err != nil {
		return rsp.StatusCode, inventory.Snapshot{}, err
	}
	return rsp.StatusCode, snap, nil
}

func edge2GoodSnapshot(t *testing.T, snap inventory.Snapshot, where string) {
	t.Helper()
	if snap.DaemonError != "" {
		t.Fatalf("%s: DaemonError = %q, want empty", where, snap.DaemonError)
	}
	if len(snap.Entries) != 1 || snap.Entries[0].Name != "dev" {
		t.Fatalf("%s: entries = %+v, want the single 'dev' entry", where, snap.Entries)
	}
}

// Probe (a): panic once via beforeRefresh while Refresh runs inside the real
// API handler; net/http recovers it. The flight slot must still be released:
// a concurrent direct (ticker-style) waiter returns, the next POST refresh
// succeeds, and a later direct Refresh is not wedged. Every wait bounded 5s.
func TestRefreshPanicAtAPIHandlerNoWedgeEdge2(t *testing.T) {
	agg, fd, hs, csrf := edge2Env(t)

	var once sync.Once
	entered := make(chan struct{}, 1)
	waiterStarted := make(chan struct{})
	release := make(chan struct{})
	inventory.InstallBeforeRefreshForTest(agg, func() {
		once.Do(func() {
			entered <- struct{}{} // flight is published before refresh() runs
			<-waiterStarted       // hold the flight until the waiter is in
			time.Sleep(20 * time.Millisecond)
			<-release
			panic("edge2 injected refresh panic")
		})
	})

	leaderDone := make(chan error, 1)
	go func() {
		_, _, err := edge2Post(context.Background(), hs, csrf)
		leaderDone <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh never entered the beforeRefresh seam")
	}

	// Ticker-style direct waiter joins the panicking run's flight.
	waiterDone := make(chan struct{})
	go func() {
		defer close(waiterDone)
		close(waiterStarted)
		agg.Refresh(context.Background())
	}()
	<-waiterStarted
	time.Sleep(20 * time.Millisecond) // waiter reaches the flight select
	close(release)                    // let the seam panic
	select {
	case <-waiterDone:
	case <-time.After(5 * time.Second):
		t.Fatal("direct Refresh waiter wedged on the flight of a panicking run")
	}

	select {
	case err := <-leaderDone:
		if err == nil {
			t.Fatal("expected the panicking POST to fail at the transport (net/http recovers and closes the connection)")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("panicking POST /api/refresh never finished")
	}

	// The server survived the recovered panic.
	hz, err := http.Get(hs.URL + "/healthz")
	if err != nil {
		t.Fatalf("healthz after recovered panic: %v", err)
	}
	hz.Body.Close()
	if hz.StatusCode != http.StatusOK {
		t.Fatalf("healthz status %d after recovered panic", hz.StatusCode)
	}

	// Next Refresh via the API handler completes with a good snapshot.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	code, snap, err := edge2Post(ctx, hs, csrf)
	if err != nil {
		t.Fatalf("POST /api/refresh after recovered panic: %v", err)
	}
	if code != http.StatusOK {
		t.Fatalf("POST /api/refresh after recovered panic: status %d", code)
	}
	edge2GoodSnapshot(t, snap, "post-panic POST")

	// Ticker-style direct Refresh after the panic is not wedged either.
	directDone := make(chan struct{})
	go func() {
		defer close(directDone)
		agg.Refresh(context.Background())
	}()
	select {
	case <-directDone:
	case <-time.After(5 * time.Second):
		t.Fatal("direct Refresh wedged after a panic in a previous run")
	}
	edge2GoodSnapshot(t, agg.Snapshot(), "post-panic direct Refresh")

	// The panicking run fetched nothing; the two later runs fetched once
	// each. Normally exactly 2; if scheduling kept the waiter from joining
	// the dying flight it legitimately started its own run (3).
	if n := fd.ProjectFetchCount(); n < 2 || n > 3 {
		t.Fatalf("project fetches = %d, want 2 (or 3 if the waiter started a fresh run); panicking run must fetch 0", n)
	}
}

// Probe (b): POST /api/refresh leads a shared run against a 1s-slow daemon;
// the leader's request ctx is cancelled at 100ms. A concurrent direct
// (ticker-style) Refresh waiter must still get the GOOD shared snapshot.
func TestRefreshLeaderDisconnectDirectWaiterEdge2(t *testing.T) {
	agg, fd, hs, csrf := edge2Env(t)
	fd.Delay = 1 * time.Second
	base := fd.RequestCount()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	leaderDone := make(chan error, 1)
	go func() {
		_, _, err := edge2Post(ctx, hs, csrf)
		leaderDone <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for fd.RequestCount() == base && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if fd.RequestCount() == base {
		t.Fatal("leader refresh never reached workshopd")
	}

	// Direct waiter joins the in-flight run before the leader disconnects.
	waiterDone := make(chan inventory.Snapshot, 1)
	go func() {
		agg.Refresh(context.Background())
		waiterDone <- agg.Snapshot()
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()

	if err := <-leaderDone; err == nil {
		t.Fatal("expected the cancelled leader POST to fail")
	}
	select {
	case snap := <-waiterDone:
		edge2GoodSnapshot(t, snap, "waiter snapshot after leader disconnect")
	case <-time.After(5 * time.Second):
		t.Fatal("direct Refresh waiter wedged after leader disconnect")
	}
	if n := fd.ProjectFetchCount(); n != 1 {
		t.Fatalf("project fetches = %d, want 1 (leader + waiter coalesced)", n)
	}
}
