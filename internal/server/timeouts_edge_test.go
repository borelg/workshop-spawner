package server

// Independent T8 probes (tester): http.Server timeout fields via the
// httpServer() read seam, and POST /api/refresh coalescing with a
// ticker-equivalent direct Aggregator.Refresh.

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"workshop-spawner/internal/config"
	"workshop-spawner/internal/inventory"
	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsdfake"
)

// Probe 7: server fields asserted on the unstarted http.Server config.
func TestHTTPServerTimeoutFieldsEdge(t *testing.T) {
	s, err := New(config.Config{Port: 9797}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := s.httpServer()
	for _, tc := range []struct {
		name string
		got  time.Duration
		want time.Duration
	}{
		{"ReadTimeout", srv.ReadTimeout, 15 * time.Second},
		{"WriteTimeout", srv.WriteTimeout, 120 * time.Second},
		{"IdleTimeout", srv.IdleTimeout, 120 * time.Second},
		{"ReadHeaderTimeout", srv.ReadHeaderTimeout, 10 * time.Second},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %v, want %v", tc.name, tc.got, tc.want)
		}
	}
	if srv.Addr != s.Cfg.ListenAddr() {
		t.Errorf("Addr = %q, want %q", srv.Addr, s.Cfg.ListenAddr())
	}
	if srv.Handler == nil {
		t.Error("httpServer() has nil Handler")
	}
}

// Probe 1 (server leg): POST /api/refresh arriving while a ticker-equivalent
// direct Refresh is in flight must coalesce into ONE projects fetch, and the
// POST must return the shared run's snapshot. A later POST starts a new run.
func TestAPIRefreshCoalescesWithDirectRefresh(t *testing.T) {
	client, fd := wsdfake.New(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".workshop.lock"), []byte("L9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fd.Projects = []wsd.Project{{ID: "p1", Path: dir}}
	fd.Workshops["p1"] = &wsd.Workshops{
		Workshops: []*wsd.WorkshopInfo{{ProjectID: "p1", Name: "dev", Status: "Running"}},
	}
	fd.Delay = 200 * time.Millisecond
	agg := inventory.New(client, nil, nil, nil, false, false)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Port: ln.Addr().(*net.TCPAddr).Port}
	s, err := New(cfg, client, agg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewUnstartedServer(s.Handler())
	hs.Listener = ln
	hs.Start()
	t.Cleanup(hs.Close)

	postRefresh := func() inventory.Snapshot {
		t.Helper()
		req, err := http.NewRequest("POST", hs.URL+"/api/refresh", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-CSRF-Token", s.csrf)
		rsp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer rsp.Body.Close()
		if rsp.StatusCode != http.StatusOK {
			t.Fatalf("POST /api/refresh status %d", rsp.StatusCode)
		}
		var snap inventory.Snapshot
		if err := json.NewDecoder(rsp.Body).Decode(&snap); err != nil {
			t.Fatal(err)
		}
		return snap
	}

	// Ticker-equivalent direct refresh starts first.
	done := make(chan struct{})
	go func() {
		defer close(done)
		agg.Refresh(context.Background())
	}()
	deadline := time.Now().Add(3 * time.Second)
	for fd.RequestCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if fd.RequestCount() == 0 {
		t.Fatal("direct refresh never reached workshopd")
	}

	snap := postRefresh() // concurrent with the in-flight run
	<-done
	if n := fd.ProjectFetchCount(); n != 1 {
		t.Fatalf("POST /api/refresh + direct Refresh: %d project fetches, want 1 (coalesced)", n)
	}
	if len(snap.Entries) != 1 || snap.Entries[0].Name != "dev" {
		t.Fatalf("POST returned snapshot without the shared run's entries: %+v", snap.Entries)
	}

	postRefresh() // after completion: a new run
	if n := fd.ProjectFetchCount(); n != 2 {
		t.Fatalf("sequential POST /api/refresh: %d fetches, want 2 (new run)", n)
	}
}
