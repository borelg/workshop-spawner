package inventory

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsdfake"
)

// A panic inside refresh (recovered higher up, e.g. by net/http) must still
// release the single-flight slot: waiters are freed and later Refresh calls
// start a new run instead of blocking on a never-closed channel.
func TestRefreshPanicReleasesFlight(t *testing.T) {
	c, fd := wsdfake.New(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".workshop.lock"), []byte("L1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fd.Projects = []wsd.Project{{ID: "p1", Path: dir}}
	fd.Workshops["p1"] = &wsd.Workshops{
		Workshops: []*wsd.WorkshopInfo{{ProjectID: "p1", Name: "dev", Status: "Running"}},
	}
	agg := New(c, nil, nil, nil, false, false)
	agg.beforeRefresh = func() {
		time.Sleep(100 * time.Millisecond)
		panic("injected refresh panic")
	}

	leaderDone := make(chan struct{})
	go func() {
		defer close(leaderDone)
		defer func() {
			if recover() == nil {
				t.Error("expected the injected panic to propagate")
			}
		}()
		agg.Refresh(context.Background())
	}()
	time.Sleep(30 * time.Millisecond) // leader has published the flight
	waiterDone := make(chan struct{})
	go func() {
		defer close(waiterDone)
		agg.Refresh(context.Background())
	}()
	select {
	case <-waiterDone:
	case <-time.After(5 * time.Second):
		t.Fatal("waiter wedged on the flight of a panicking run")
	}
	<-leaderDone

	agg.beforeRefresh = nil
	done := make(chan struct{})
	go func() {
		defer close(done)
		agg.Refresh(context.Background())
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Refresh wedged after a panic in the previous run")
	}
	snap := agg.Snapshot()
	if snap.DaemonError != "" || len(snap.Entries) != 1 || snap.Entries[0].Name != "dev" {
		t.Fatalf("post-panic snapshot: %+v", snap)
	}
}
