package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// The leader of a shared refresh run must not inherit the request ctx: a
// client disconnect mid-refresh cancels the leader's HTTP request, but the
// shared run (and every waiter's snapshot) must survive it.
func TestRefreshLeaderDisconnectKeepsSnapshot(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.Delay = 150 * time.Millisecond
	base := env.fd.RequestCount()

	doRefresh := func(ctx context.Context) (int, map[string]any, error) {
		req, err := http.NewRequestWithContext(ctx, "POST", env.http.URL+"/api/refresh", nil)
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("X-CSRF-Token", env.csrf)
		rsp, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer rsp.Body.Close()
		var data map[string]any
		json.NewDecoder(rsp.Body).Decode(&data)
		return rsp.StatusCode, data, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	leaderDone := make(chan error, 1)
	go func() {
		_, _, err := doRefresh(ctx)
		leaderDone <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for env.fd.RequestCount() == base && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if env.fd.RequestCount() == base {
		t.Fatal("leader refresh never reached workshopd")
	}

	type result struct {
		code int
		data map[string]any
		err  error
	}
	waiterDone := make(chan result, 1)
	go func() {
		code, data, err := doRefresh(context.Background())
		waiterDone <- result{code, data, err}
	}()
	time.Sleep(100 * time.Millisecond) // let the waiter join the in-flight run
	cancel()
	if err := <-leaderDone; err == nil {
		t.Fatal("expected the cancelled leader request to fail")
	}
	select {
	case r := <-waiterDone:
		if r.err != nil {
			t.Fatalf("waiter request: %v", r.err)
		}
		if r.code != http.StatusOK {
			t.Fatalf("waiter status %d", r.code)
		}
		if de, _ := r.data["daemonError"].(string); de != "" {
			t.Fatalf("leader disconnect poisoned the shared snapshot: %s", de)
		}
		entries, _ := r.data["entries"].([]any)
		if len(entries) != 1 {
			t.Fatalf("waiter snapshot entries: %v", r.data["entries"])
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiter refresh wedged")
	}
}
