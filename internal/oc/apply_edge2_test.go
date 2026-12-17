package oc_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
)

// Round-1 stop-wait recovery probes (independent of oc_test.go's versions).
// Helpers edgeFixture/statusOf/countKind come from apply_edge_test.go.

// Probe E2-1: stop WAIT fails (API error, outcome unknown) -> a start must be
// issued, the workshop must end Running, and the error must honestly name both
// the wait failure and the recovery. Break caught: returning the wait error
// directly (pre-fix behavior) leaves the workshop Stopped with no start.
func TestEdge2StopWaitFailureRestarts(t *testing.T) {
	m, fd, _ := edgeFixture(t, "Running")
	fd.FailWaitNext = map[string]string{"stop": "wait transport boom"}
	err := m.ApplyConfig(context.Background(), "p1", "dev", true)
	if err == nil {
		t.Fatal("expected partial failure from stop wait")
	}
	msg := err.Error()
	if !strings.Contains(msg, "wait transport boom") {
		t.Fatalf("error must surface the injected wait failure, got: %v", err)
	}
	if !strings.Contains(msg, "workshop restarted") {
		t.Fatalf("error must report the recovery, got: %v", err)
	}
	if got := statusOf(fd); got != "Running" {
		t.Fatalf("workshop left %s after stop wait failure, want Running", got)
	}
	if countKind(fd, "stop") != 1 || countKind(fd, "start") != 1 || countKind(fd, "remount") != 0 {
		t.Fatalf("want stop=1 start=1 remount=0, got stop=%d start=%d remount=%d",
			countKind(fd, "stop"), countKind(fd, "start"), countKind(fd, "remount"))
	}
	if fd.LastAction["action"] != "start" {
		t.Fatalf("last action must be the recovery start, got %+v", fd.LastAction)
	}
	names, _ := fd.LastAction["names"].([]any)
	if len(names) != 1 || names[0] != "dev" {
		t.Fatalf("recovery start must target dev, got %+v", fd.LastAction["names"])
	}
	// Scenario sanity: the stop change itself succeeded; only the wait failed.
	// Recovery must have actually succeeded, not merely been attempted.
	var stopID, startID int
	for id, chg := range fd.Changes {
		n, convErr := strconv.Atoi(id)
		if convErr != nil {
			t.Fatalf("non-numeric change id %q", id)
		}
		switch chg.Kind {
		case "stop":
			stopID = n
			if chg.Err != "" {
				t.Fatalf("fixture must fail the wait, not the stop change: %q", chg.Err)
			}
		case "start":
			startID = n
			if chg.Err != "" {
				t.Fatalf("recovery start must succeed, got err %q", chg.Err)
			}
		}
	}
	if stopID == 0 || startID == 0 || stopID >= startID {
		t.Fatalf("expected stop (id %d) before recovery start (id %d)", stopID, startID)
	}
}

// Probe E2-2: stop wait fails AND the recovery start is denied -> the error
// must report BOTH failures and say the workshop was left stopped; status
// Stopped; the start attempt was nonetheless issued. Break caught: masking the
// double failure as a plain restart, or claiming "workshop restarted".
func TestEdge2StopWaitFailureStartDeniedLeftStopped(t *testing.T) {
	m, fd, _ := edgeFixture(t, "Running")
	fd.FailWaitNext = map[string]string{"stop": "wait transport boom"}
	fd.FailNext = map[string]string{"start": "restart denial"}
	err := m.ApplyConfig(context.Background(), "p1", "dev", true)
	if err == nil {
		t.Fatal("expected double failure")
	}
	msg := err.Error()
	if !strings.Contains(msg, "wait transport boom") || !strings.Contains(msg, "restart denial") {
		t.Fatalf("error must name both failures, got: %v", err)
	}
	if !strings.Contains(msg, "restart failed") || !strings.Contains(msg, "left stopped") {
		t.Fatalf("error must report failed restart and stopped state, got: %v", err)
	}
	if strings.Contains(msg, "workshop restarted") {
		t.Fatalf("must not claim a successful restart, got: %v", err)
	}
	if got := statusOf(fd); got != "Stopped" {
		t.Fatalf("workshop must be left Stopped, got %s", got)
	}
	if countKind(fd, "start") != 1 || countKind(fd, "remount") != 0 {
		t.Fatalf("want exactly one (recovery) start and no remount, got start=%d remount=%d",
			countKind(fd, "start"), countKind(fd, "remount"))
	}
	if fd.LastAction["action"] != "start" {
		t.Fatalf("recovery start must have been issued, got %+v", fd.LastAction)
	}
}

// Probe E2-3: definitive stop-change denial (change Err set, wait succeeds) ->
// NO restart, NO remount; the workshop was never stopped so it stays Running.
// Break caught: routing a definitive stop failure into recoverStopped (a
// spurious start after a stop that never happened). Existing contract from
// 7273865 must survive the stop-wait rework.
func TestEdge2DefinitiveStopDenialNoRestart(t *testing.T) {
	m, fd, _ := edgeFixture(t, "Running")
	fd.FailNext = map[string]string{"stop": "stop denied"}
	err := m.ApplyConfig(context.Background(), "p1", "dev", true)
	if err == nil || !strings.Contains(err.Error(), "stop denied") {
		t.Fatalf("expected definitive stop failure surfaced, got %v", err)
	}
	if strings.Contains(err.Error(), "restart") || strings.Contains(err.Error(), "restarted") {
		t.Fatalf("definitive stop denial must not mention restart, got: %v", err)
	}
	if countKind(fd, "start") != 0 || countKind(fd, "remount") != 0 {
		t.Fatalf("no start/remount after definitive stop denial, got start=%d remount=%d",
			countKind(fd, "start"), countKind(fd, "remount"))
	}
	if fd.LastAction["action"] != "stop" {
		t.Fatalf("only the stop action may be issued, got %+v", fd.LastAction)
	}
	if got := statusOf(fd); got != "Running" {
		t.Fatalf("failed stop must leave status Running, got %s", got)
	}
}

// Probe E2-4: stop wait fails and the recovery start is denied with an
// "already running" message in ANY letter case -> treated as recovered:
// Running, error says already running, never "left stopped"/"restart failed".
// Break caught: a case-sensitive already-running match misreports a running
// workshop as left stopped.
func TestEdge2AlreadyRunningToleratedCaseInsensitive(t *testing.T) {
	for _, denial := range []string{
		"workshop dev is already running",
		"WORKSHOP DEV IS ALREADY RUNNING",
		"Workshop dev is Already Running",
	} {
		t.Run(denial, func(t *testing.T) {
			m, fd, _ := edgeFixture(t, "Running")
			fd.FailWaitNext = map[string]string{"stop": "wait transport boom"}
			fd.FailNext = map[string]string{"start": denial}
			err := m.ApplyConfig(context.Background(), "p1", "dev", true)
			if err == nil {
				t.Fatal("expected partial failure from stop wait")
			}
			msg := err.Error()
			if !strings.Contains(msg, "wait transport boom") || !strings.Contains(msg, "already running") {
				t.Fatalf("error must name wait failure and already-running outcome, got: %v", err)
			}
			if strings.Contains(msg, "left stopped") || strings.Contains(msg, "restart failed") {
				t.Fatalf("already-running must count as recovered, got: %v", err)
			}
			if got := statusOf(fd); got != "Running" {
				t.Fatalf("workshop left %s, want Running", got)
			}
			if countKind(fd, "start") != 1 || countKind(fd, "remount") != 0 {
				t.Fatalf("want one start attempt and no remount, got start=%d remount=%d",
					countKind(fd, "start"), countKind(fd, "remount"))
			}
		})
	}
}

// Probe E2-5: remount WAIT fails (API error) after a successful stop -> same
// recovery contract: start issued, Running, honest error naming the remount
// wait failure and the restart. Break caught: remount wait errors bypassing
// recoverStopped.
func TestEdge2RemountWaitFailureRestarts(t *testing.T) {
	m, fd, _ := edgeFixture(t, "Running")
	fd.FailWaitNext = map[string]string{"remount": "remount wait boom"}
	err := m.ApplyConfig(context.Background(), "p1", "dev", true)
	if err == nil {
		t.Fatal("expected partial failure from remount wait")
	}
	msg := err.Error()
	if !strings.Contains(msg, "remount wait boom") || !strings.Contains(msg, "workshop restarted") {
		t.Fatalf("error must name remount wait failure and restart, got: %v", err)
	}
	if got := statusOf(fd); got != "Running" {
		t.Fatalf("workshop left %s, want Running", got)
	}
	if countKind(fd, "stop") != 1 || countKind(fd, "remount") != 1 || countKind(fd, "start") != 1 {
		t.Fatalf("want stop=1 remount=1 start=1, got stop=%d remount=%d start=%d",
			countKind(fd, "stop"), countKind(fd, "remount"), countKind(fd, "start"))
	}
	if fd.LastAction["action"] != "start" {
		t.Fatalf("last action must be the recovery start, got %+v", fd.LastAction)
	}
}
