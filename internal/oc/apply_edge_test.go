package oc_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"workshop-spawner/internal/oc"
	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsdfake"
)

// edgeFixture builds a manager backed by the fake daemon with one workshop
// whose initial status is controlled by the caller.
func edgeFixture(t *testing.T, status string) (*oc.Manager, *wsdfake.Daemon, *wsd.Client) {
	t.Helper()
	c, fd := wsdfake.New(t)
	fd.Workshops["p1"] = &wsd.Workshops{Workshops: []*wsd.WorkshopInfo{{
		ProjectID: "p1", Name: "dev", Status: status,
	}}}
	store := oc.NewStore(filepath.Join(t.TempDir(), "central"), os.Getuid(), os.Getgid())
	return oc.NewManager(c, store, nil), fd, c
}

func statusOf(fd *wsdfake.Daemon) string {
	return fd.Workshops["p1"].Workshops[0].Status
}

func countKind(fd *wsdfake.Daemon, kind string) int {
	n := 0
	for _, chg := range fd.Changes {
		if chg.Kind == kind {
			n++
		}
	}
	return n
}

// Probe 1a: remount denied after a successful stop -> workshop Running again,
// error names the remount failure AND the restart, sequence stop->remount->start.
func TestEdgeRemountDeniedRestarts(t *testing.T) {
	m, fd, _ := edgeFixture(t, "Running")
	fd.FailNext = map[string]string{"remount": "mount denied"}
	err := m.ApplyConfig(context.Background(), "p1", "dev", true)
	if err == nil {
		t.Fatal("expected partial failure")
	}
	if !strings.Contains(err.Error(), "remount") || !strings.Contains(err.Error(), "mount denied") {
		t.Fatalf("error must name remount failure: %v", err)
	}
	if !strings.Contains(err.Error(), "workshop restarted") {
		t.Fatalf("error must report restart: %v", err)
	}
	if got := statusOf(fd); got != "Running" {
		t.Fatalf("workshop left %s, want Running", got)
	}
	if countKind(fd, "stop") != 1 || countKind(fd, "remount") != 1 || countKind(fd, "start") != 1 {
		t.Fatalf("expected stop+remount+start, got stop=%d remount=%d start=%d",
			countKind(fd, "stop"), countKind(fd, "remount"), countKind(fd, "start"))
	}
	if fd.LastAction["action"] != "start" {
		t.Fatalf("last action must be the restart, got %+v", fd.LastAction)
	}
}

// Probe 1b: start denied after stop, best-effort restart succeeds -> error
// reports the start failure plus restart; two start changes; Running.
func TestEdgeStartDeniedThenRestartSucceeds(t *testing.T) {
	m, fd, _ := edgeFixture(t, "Running")
	fd.FailNext = map[string]string{"start": "start denied"}
	err := m.ApplyConfig(context.Background(), "p1", "dev", true)
	if err == nil {
		t.Fatal("expected partial failure")
	}
	if !strings.Contains(err.Error(), "start denied") || !strings.Contains(err.Error(), "workshop restarted") {
		t.Fatalf("error must report start failure and restart: %v", err)
	}
	if got := statusOf(fd); got != "Running" {
		t.Fatalf("workshop left %s, want Running", got)
	}
	if n := countKind(fd, "start"); n != 2 {
		t.Fatalf("expected initial start + restart = 2 start changes, got %d", n)
	}
}

// Probe 1c: remount denied AND the best-effort restart (a start change) also
// denied -> error reports BOTH failures and that the workshop is left stopped;
// status Stopped; a restart start action was nonetheless issued. FailNext is
// one-shot per kind, so arming remount+start independently fails the apply and
// then the recovery deterministically (no timing tricks).
func TestEdgeRemountDeniedRestartAlsoDenied(t *testing.T) {
	m, fd, _ := edgeFixture(t, "Running")
	fd.FailNext = map[string]string{"remount": "mount denied", "start": "restart denial"}
	err := m.ApplyConfig(context.Background(), "p1", "dev", true)
	if err == nil {
		t.Fatal("expected failure")
	}
	msg := err.Error()
	if !strings.Contains(msg, "mount denied") || !strings.Contains(msg, "restart denial") {
		t.Fatalf("error must report both failures: %v", err)
	}
	if !strings.Contains(msg, "restart failed") || !strings.Contains(msg, "left stopped") {
		t.Fatalf("error must report failed restart and stopped state: %v", err)
	}
	if got := statusOf(fd); got != "Stopped" {
		t.Fatalf("workshop should be left Stopped, got %s", got)
	}
	if n := countKind(fd, "start"); n != 1 {
		t.Fatalf("expected exactly one (restart) start attempt, got %d", n)
	}
	if fd.LastAction["action"] != "start" {
		t.Fatalf("restart start action must have been issued: %+v", fd.LastAction)
	}
}

// Probe 1d: stop itself fails -> error surfaced, NO restart attempt, no
// remount, workshop untouched (still Running per fake).
func TestEdgeStopFailureNoRestart(t *testing.T) {
	m, fd, _ := edgeFixture(t, "Running")
	fd.FailNext = map[string]string{"stop": "stop denied"}
	err := m.ApplyConfig(context.Background(), "p1", "dev", true)
	if err == nil || !strings.Contains(err.Error(), "stop") || !strings.Contains(err.Error(), "stop denied") {
		t.Fatalf("expected stop failure surfaced, got %v", err)
	}
	if strings.Contains(err.Error(), "restarted") || strings.Contains(err.Error(), "restart") {
		t.Fatalf("stop failure must not claim a restart: %v", err)
	}
	if n := countKind(fd, "start"); n != 0 {
		t.Fatalf("no start should be attempted after stop failure, got %d", n)
	}
	if countKind(fd, "remount") != 0 || fd.LastRemount != nil {
		t.Fatalf("remount must not run after stop failure")
	}
	if got := statusOf(fd); got != "Running" {
		t.Fatalf("failed stop must leave status Running, got %s", got)
	}
}

// Probe 1e: workshop initially Stopped (running=false) -> no stop/start churn
// on either the failure path or the success path.
func TestEdgeStoppedWorkshopNoChurn(t *testing.T) {
	m, fd, _ := edgeFixture(t, "Stopped")
	fd.FailNext = map[string]string{"remount": "mount denied"}
	err := m.ApplyConfig(context.Background(), "p1", "dev", false)
	if err == nil || !strings.Contains(err.Error(), "remount") {
		t.Fatalf("expected remount failure, got %v", err)
	}
	if fd.LastAction != nil || countKind(fd, "stop") != 0 || countKind(fd, "start") != 0 {
		t.Fatalf("stopped workshop must not be stopped/started: %+v", fd.LastAction)
	}
	if got := statusOf(fd); got != "Stopped" {
		t.Fatalf("status must stay Stopped, got %s", got)
	}

	// Success path for a stopped workshop: remount only, no actions.
	m2, fd2, _ := edgeFixture(t, "Stopped")
	if err := m2.ApplyConfig(context.Background(), "p1", "dev", false); err != nil {
		t.Fatalf("apply on stopped workshop: %v", err)
	}
	if fd2.LastAction != nil || countKind(fd2, "stop") != 0 || countKind(fd2, "start") != 0 {
		t.Fatalf("success path must not stop/start a stopped workshop: %+v", fd2.LastAction)
	}
	if countKind(fd2, "remount") != 1 {
		t.Fatalf("expected exactly one remount, got %d", countKind(fd2, "remount"))
	}
}

// Probe: config-visibility exec error (not just non-zero exit) after a
// successful start leaves the workshop Running and surfaces the error.
func TestEdgeVisibilityExecErrorLeavesRunning(t *testing.T) {
	m, fd, _ := edgeFixture(t, "Running")
	fd.Exec = wsdfake.ExecBehavior{Err: "exec boom"}
	err := m.ApplyConfig(context.Background(), "p1", "dev", true)
	if err == nil || !strings.Contains(err.Error(), "not visible") {
		t.Fatalf("expected visibility failure, got %v", err)
	}
	if got := statusOf(fd); got != "Running" {
		t.Fatalf("workshop left %s after visibility failure, want Running", got)
	}
}

// Probe 2 (WithoutCancel ruling): cancelling the apply context mid-remount must
// NOT prevent the best-effort restart. recoverStopped derives a WithoutCancel
// context, so the restart succeeds even though the caller cancelled. cancel()
// here is an instant local call, so it provably lands before the restart.
func TestEdgeCancelledContextStillRestarts(t *testing.T) {
	m, fd, c := edgeFixture(t, "Running")
	fd.FailNext = map[string]string{"remount": "mount denied"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- m.ApplyConfig(ctx, "p1", "dev", true) }()

	// The instant the remount change exists, cancel. recoverStopped is the
	// only restart path and it derives a WithoutCancel context, so the
	// restart must succeed even though the parent ctx is now cancelled.
	deadline := time.Now().Add(5 * time.Second)
	for {
		cctx, ccancel := context.WithTimeout(context.Background(), time.Second)
		chgs, err := c.Changes(cctx, "")
		ccancel()
		seen := false
		if err == nil {
			for _, chg := range chgs {
				if chg.Kind == "remount" {
					seen = true
				}
			}
		}
		if seen {
			cancel()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("remount change never appeared")
		}
	}

	var err error
	select {
	case err = <-errCh:
	case <-time.After(10 * time.Second):
		t.Fatal("ApplyConfig did not return after cancel")
	}
	if err == nil || !strings.Contains(err.Error(), "restarted") {
		t.Fatalf("cancelled apply must still report restart: %v", err)
	}
	if ctx.Err() == nil {
		t.Fatal("parent context should be cancelled")
	}
	if got := statusOf(fd); got != "Running" {
		t.Fatalf("workshop must be restarted despite cancel, got %s", got)
	}
	var restart *wsd.Change
	for _, chg := range fd.Changes {
		if chg.Kind == "start" {
			restart = chg
		}
	}
	if restart == nil {
		t.Fatal("no restart start change issued after cancel")
	}
	if restart.Err != "" {
		t.Fatalf("restart must succeed under WithoutCancel, got err %q", restart.Err)
	}
}
