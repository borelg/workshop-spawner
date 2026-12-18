package server_test

// Lifecycle error paths driven through the HTTP API against the fake daemon's
// failure knobs (FailNextChange, HoldChanges): a failed change surfaces its
// error and leaves the workshop as it was; a held change is observable in
// progress and abortable for launch/stop/remove without applying its effect;
// a spawn job stuck in its launch wait is cancellable.

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// workshopStatus refreshes the inventory and returns dev's status, or "" when
// it is no longer listed as launched.
func workshopStatus(t *testing.T, env *testEnv, name string) string {
	t.Helper()
	if rsp, data := env.do(t, "POST", "/api/refresh", "{}", false); rsp.StatusCode != 200 {
		t.Fatalf("refresh: %d %v", rsp.StatusCode, data)
	}
	_, data := env.do(t, "GET", "/api/snapshot", "", false)
	entries, _ := data["entries"].([]any)
	for _, e := range entries {
		em := e.(map[string]any)
		if em["name"] == name && em["launched"] == true {
			return em["status"].(string)
		}
	}
	return ""
}

func startAction(t *testing.T, env *testEnv, action string) string {
	t.Helper()
	body := fmt.Sprintf(`{"action":%q}`, action)
	if action == "remove" {
		body = `{"action":"remove","confirm":"dev"}`
	}
	rsp, data := env.do(t, "POST", "/api/workshops/p1/dev/actions", body, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("%s: %d %v", action, rsp.StatusCode, data)
	}
	return data["changeId"].(string)
}

func getChange(t *testing.T, env *testEnv, id string) map[string]any {
	t.Helper()
	rsp, data := env.do(t, "GET", "/api/changes/"+id, "", false)
	if rsp.StatusCode != 200 {
		t.Fatalf("change %s: %d %v", id, rsp.StatusCode, data)
	}
	return data["change"].(map[string]any)
}

func TestLifecycleChangeErrorSurfacesAndLeavesState(t *testing.T) {
	for _, tc := range []struct{ action, before string }{
		{"stop", "Running"},
		{"remove", "Running"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			env := newTestEnv(t, nil)
			env.fd.FailNextChange(tc.action, errors.New("lxd: instance busy"))
			chg := getChange(t, env, startAction(t, env, tc.action))
			if chg["ready"] != true || chg["err"] != "lxd: instance busy" {
				t.Fatalf("failed %s change should be ready with its error: %v", tc.action, chg)
			}
			if got := workshopStatus(t, env, "dev"); got != tc.before {
				t.Fatalf("after failed %s: status %q, want %q", tc.action, got, tc.before)
			}
		})
	}
}

func TestLifecycleLaunchErrorKeepsWorkshopUnlaunched(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.Workshops["p1"].Workshops[0].Status = "Stopped"
	env.fd.FailNextChange("launch", errors.New("image download failed"))
	chg := getChange(t, env, startAction(t, env, "launch"))
	if chg["err"] != "image download failed" {
		t.Fatalf("launch change: %v", chg)
	}
	if got := workshopStatus(t, env, "dev"); got != "Stopped" {
		t.Fatalf("failed launch changed status to %q", got)
	}
}

func TestLifecycleHeldChangeAbortable(t *testing.T) {
	for _, tc := range []struct{ action, before, setup string }{
		{"launch", "Stopped", "Stopped"},
		{"stop", "Running", "Running"},
		{"remove", "Running", "Running"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			env := newTestEnv(t, nil)
			env.fd.Workshops["p1"].Workshops[0].Status = tc.setup
			env.fd.HoldChanges(400 * time.Millisecond)
			id := startAction(t, env, tc.action)

			chg := getChange(t, env, id)
			if chg["ready"] == true || chg["status"] != "Doing" {
				t.Fatalf("held %s change should be in progress: %v", tc.action, chg)
			}
			rsp, data := env.do(t, "POST", "/api/changes/"+id+"/abort", "{}", false)
			if rsp.StatusCode != 200 {
				t.Fatalf("abort: %d %v", rsp.StatusCode, data)
			}
			chg = getChange(t, env, id)
			if chg["ready"] != true || chg["status"] != "Abort" || chg["err"] == "" {
				t.Fatalf("aborted %s change: %v", tc.action, chg)
			}
			// past the original hold, the aborted effect must still not apply
			time.Sleep(500 * time.Millisecond)
			if chg = getChange(t, env, id); chg["status"] != "Abort" {
				t.Fatalf("aborted %s change later settled as %v", tc.action, chg["status"])
			}
			if got := workshopStatus(t, env, "dev"); got != tc.before {
				t.Fatalf("aborted %s applied anyway: status %q, want %q", tc.action, got, tc.before)
			}
		})
	}
}

func TestLifecycleHeldChangeAppliesWhenSettled(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.HoldChanges(200 * time.Millisecond)
	id := startAction(t, env, "stop")
	if got := workshopStatus(t, env, "dev"); got != "Running" {
		t.Fatalf("stop applied before its change settled: %q", got)
	}
	deadline := time.Now().Add(5 * time.Second)
	for getChange(t, env, id)["ready"] != true {
		if time.Now().After(deadline) {
			t.Fatal("held change never settled")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := workshopStatus(t, env, "dev"); got != "Stopped" {
		t.Fatalf("settled stop: status %q, want Stopped", got)
	}

	// remove settles by dropping the environment from the inventory
	env.fd.HoldChanges(0)
	startAction(t, env, "remove")
	if got := workshopStatus(t, env, "dev"); got != "" {
		t.Fatalf("removed workshop still listed as launched (%q)", got)
	}
}

func TestLifecycleAbortUnknownChange(t *testing.T) {
	env := newTestEnv(t, nil)
	rsp, data := env.do(t, "POST", "/api/changes/999/abort", "{}", false)
	if rsp.StatusCode != 502 || !strings.Contains(fmt.Sprint(data["error"]), "not found") {
		t.Fatalf("abort unknown change: %d %v", rsp.StatusCode, data)
	}
}

func TestSpawnCancelDuringHeldLaunch(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.HoldChanges(time.Minute)
	path := filepath.Join(env.cfg.SpawnRoot, "heldlaunch")
	body := fmt.Sprintf(`{"path":%q,"name":"dev","base":"ubuntu@24.04"}`, path)
	rsp, data := env.do(t, "POST", "/api/spawn", body, false)
	if rsp.StatusCode != 200 {
		t.Fatalf("spawn: %d %v", rsp.StatusCode, data)
	}
	jobID := data["jobId"].(string)

	// wait until the job is blocked in the launch long-poll
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, d := env.do(t, "GET", "/api/jobs/"+jobID, "", false)
		job := d["job"].(map[string]any)
		launching := false
		for _, s := range job["steps"].([]any) {
			sm := s.(map[string]any)
			if sm["name"] == "launch" && sm["status"] == "running" {
				launching = true
			}
		}
		if launching {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job never reached launch: %v", job)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if rsp, d := env.do(t, "POST", "/api/jobs/"+jobID+"/cancel", "{}", false); rsp.StatusCode != 200 {
		t.Fatalf("cancel: %d %v", rsp.StatusCode, d)
	}
	start := time.Now()
	job := waitForJob(t, env, jobID)
	if job["status"] != "error" || !strings.Contains(fmt.Sprint(job["error"]), "cancel") {
		t.Fatalf("cancelled spawn: %v", job)
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("cancel took %v to stop a held launch wait", el)
	}
	// the launch change itself is still in progress on the daemon side
	chgs, err := env.client.Changes(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	var pending int
	for _, c := range chgs {
		if c.Kind == "launch" && !c.Ready {
			pending++
		}
	}
	if pending != 1 {
		t.Fatalf("expected the held launch change to remain pending, got %d", pending)
	}
}
