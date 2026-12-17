package enrich

// Independent tester probes for T3 fix round 1 (966a6ca + e04666c on 6a6e073).
// Round 2 hunts what round 1 left open:
//  (a) a setsid grandchild ESCAPES the process-group kill and holds the output
//      pipes — only Cmd.WaitDelay can stop Output() from hanging on pipe EOF;
//  (b) a status-only failure must surface in Error without losing OK/Branch
//      and without falsely claiming Dirty (pre-fix code swallowed it);
//  (c) a hostile repo clean filter that sleeps 8s in the FOREGROUND must not
//      push Info() past the 5s ctx + slack. Filter execution itself is an
//      accepted residual (lead ruling) — marker absence is NOT asserted.
// Self-contained helpers (edge2*) so this file also compiles against the
// 6a6e073 scratch tree for the mutation check.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func edge2Script(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// edge2Proc reads State and PPid from /proc/<pid>/status.
// ok=false means the process is gone; zombies count as dead.
func edge2Proc(pid int) (alive bool, ppid int) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return false, 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "State:":
			alive = f[1] != "Z" && f[1] != "X"
		case "PPid:":
			ppid, _ = strconv.Atoi(f[1])
		}
	}
	return alive, ppid
}

// edge2Session returns the session id from /proc/<pid>/stat (field 6).
func edge2Session(t *testing.T, pid int) int {
	t.Helper()
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		t.Fatalf("cannot read stat for %d: %v", pid, err)
	}
	s := string(data)
	i := strings.LastIndex(s, ")") // comm may contain spaces; skip past it
	f := strings.Fields(s[i+1:])
	// f[0]=state f[1]=ppid f[2]=pgrp f[3]=session
	if len(f) < 4 {
		t.Fatalf("short stat for %d: %q", pid, s)
	}
	sid, err := strconv.Atoi(f[3])
	if err != nil {
		t.Fatal(err)
	}
	return sid
}

// edge2HoldsPipe reports whether the test process still has any fd open on
// the given pipe inode link (e.g. "pipe:[12345]").
func edge2HoldsPipe(t *testing.T, link string) bool {
	t.Helper()
	if !strings.HasPrefix(link, "pipe:[") {
		t.Fatalf("grandchild fd 1 is not a pipe: %q — probe invalid", link)
	}
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		l, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name()))
		if err == nil && l == link {
			return true
		}
	}
	return false
}

func edge2ReadPid(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("stub did not record pid in %s: %v", path, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

// Probe (a): stub git spawns a setsid grandchild (sleep 12) that inherits and
// holds the stdout/stderr pipes, then execs sleep 10 itself. The 5s ctx kills
// the process group, but the grandchild escaped via setsid — Info() must still
// return within 6.5s (WaitDelay closes the parent pipe ends), and the
// grandchild must be dead OR reparented with the parent-side pipes closed.
// Against 6a6e073 (no Setpgid/WaitDelay/Cancel) Output() blocks on pipe EOF
// until the grandchild exits at ~12s → this probe FAILS (>9s).
func TestGitEdge2SetsidGrandchildPipeHold(t *testing.T) {
	stubDir := t.TempDir()
	pids := t.TempDir()
	stubPidFile := filepath.Join(pids, "stub.pid")
	grandPidFile := filepath.Join(pids, "grand.pid")
	edge2Script(t, filepath.Join(stubDir, "git"),
		"echo $$ > "+stubPidFile+"\n"+
			"setsid sh -c 'echo $$ > "+grandPidFile+"; exec sleep 12' &\n"+
			"exec sleep 10\n")
	t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	start := time.Now()
	info := NewGit(0, os.Geteuid(), os.Getegid()).Info(context.Background(), t.TempDir())
	elapsed := time.Since(start)

	grandPid := edge2ReadPid(t, grandPidFile)
	t.Cleanup(func() { _ = syscall.Kill(grandPid, syscall.SIGKILL) })

	if elapsed > 6500*time.Millisecond {
		t.Fatalf("Info() took %v, want <= 6.5s: setsid grandchild holds output pipes; no WaitDelay/pipe close bound (git.go run). info=%+v", elapsed, info)
	}
	if elapsed < 4*time.Second {
		t.Fatalf("stub never hit the 5s ctx (returned in %v); probe invalid", elapsed)
	}
	if info.OK || info.Error == "" {
		t.Fatalf("expected timeout error badge, got %+v", info)
	}

	stubPid := edge2ReadPid(t, stubPidFile)
	alive, ppid := edge2Proc(grandPid)
	if !alive {
		t.Logf("grandchild %d already dead at %v (acceptable branch)", grandPid, elapsed)
		return
	}
	// Alive branch: must have escaped the group kill via setsid (validity),
	// be reparented (its stub parent died), and hold NO parent-side pipe.
	if sid := edge2Session(t, grandPid); sid != grandPid {
		t.Fatalf("grandchild session %d != pid %d: setsid did not detach; probe invalid", sid, grandPid)
	}
	if ppid == stubPid || ppid == os.Getpid() {
		t.Fatalf("grandchild %d not reparented (ppid=%d, stub=%d)", grandPid, ppid, stubPid)
	}
	link, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/1", grandPid))
	if err != nil {
		t.Fatalf("cannot read grandchild fd 1: %v", err)
	}
	if edge2HoldsPipe(t, link) {
		t.Fatalf("test process still holds read end of %s: WaitDelay did not close parent pipes; Output() would hang", link)
	}
	t.Logf("grandchild %d reparented to %d, parent-side pipes closed, wall %v", grandPid, ppid, elapsed)
}

// Probe (b): status-only failure. Stub fails ONLY `status` (exit 7 with a
// stderr reason); rev-parse succeeds, remote fails (no origin). Spec: Error
// non-empty (surfacing the reason), Dirty false, OK true, Branch set. Pre-fix
// code swallowed the status error entirely (Error == "").
func TestGitEdge2StatusOnlyFailureBadge(t *testing.T) {
	stubDir := t.TempDir()
	edge2Script(t, filepath.Join(stubDir, "git"),
		"case \" $* \" in\n"+
			"*\" status \"*) echo 'edge2 status exploded' >&2; exit 7;;\n"+
			"*\" rev-parse \"*) echo edge2-branch;;\n"+
			"*\" remote \"*) exit 1;;\n"+
			"*) exit 0;;\n"+
			"esac\n")
	t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	info := NewGit(0, os.Geteuid(), os.Getegid()).Info(context.Background(), t.TempDir())
	if !info.OK {
		t.Fatalf("status failure must not clear OK: %+v", info)
	}
	if info.Branch != "edge2-branch" {
		t.Fatalf("Branch must survive status failure, got %q (info=%+v)", info.Branch, info)
	}
	if info.Dirty {
		t.Fatalf("failed status must not claim Dirty: %+v", info)
	}
	if info.Error == "" {
		t.Fatalf("status failure swallowed (Error empty): %+v", info)
	}
	if !strings.Contains(info.Error, "edge2 status exploded") {
		t.Fatalf("Error must surface the failure reason, got %q", info.Error)
	}
	if info.Remote != "" {
		t.Fatalf("failed remote must not set Remote: %+v", info)
	}
}

// Probe (c): hostile clean filter sleeping 8s in the FOREGROUND (git itself
// blocks on it). Same-size content change forces re-hash through the filter.
// Info() wall time must stay <= 6.5s (5s ctx + group kill + WaitDelay slack).
// Filter execution is an accepted residual per lead ruling: marker state is
// logged, never asserted absent.
func TestGitEdge2CleanFilterSleepWallBound(t *testing.T) {
	dir := gitFixture(t)
	outside := t.TempDir()
	marker := filepath.Join(outside, "ran")
	script := filepath.Join(outside, "clean")
	edge2Script(t, script, "echo ran >> "+marker+"\nsleep 8\ncat")
	// Commit attributes BEFORE configuring the filter so setup never runs it.
	if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("* filter=pwn\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".gitattributes")
	runGit(t, dir, "commit", "-qm", "attrs")
	runGit(t, dir, "config", "filter.pwn.clean", script)
	// Same-size change (3 bytes -> 3 bytes) forces git through the clean filter.
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("xx\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	info := NewGit(0, os.Geteuid(), os.Getegid()).Info(context.Background(), dir)
	elapsed := time.Since(start)

	if elapsed > 6500*time.Millisecond {
		t.Fatalf("Info() took %v, want <= 6.5s: foreground clean-filter sleep must be bounded by the 5s ctx + group kill (git.go run). info=%+v", elapsed, info)
	}
	if elapsed < 4*time.Second {
		t.Fatalf("status never hung on the filter (returned in %v); fixture invalid", elapsed)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Logf("clean filter EXECUTED during enrichment (accepted residual, lead ruling); wall %v", elapsed)
	} else {
		t.Logf("filter marker absent; wall %v", elapsed)
	}
	if !info.OK || info.Branch != "main" {
		t.Fatalf("branch must survive a killed status: %+v", info)
	}
	if info.Error == "" {
		t.Fatalf("killed status must surface an error: %+v", info)
	}
}
