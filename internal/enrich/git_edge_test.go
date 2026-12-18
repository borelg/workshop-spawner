package enrich

// Independent tester probes for T3 (git enrichment privilege drop + config
// isolation, plan 2026-12-16-spawner-hardening-refresh.md, Review Focus 1).
// These build hostile fixtures from raw files (not the implementation's happy
// path) and pin the spec: fsmonitor/hooksPath inert, ambient config isolated,
// foreign-owned repos fail closed, runs bounded by the 5s context, exact
// env/args, and correct badges on normal/empty/non-repo paths.

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// edgeScript writes an executable shell script.
func edgeScript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// edgeRawStatus runs git status WITHOUT any of the enrichment protections,
// inheriting the test process env. Used to prove a hostile fixture is live.
func edgeRawStatus(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.Command("git", "-C", dir, "status", "--porcelain")
	cmd.Env = os.Environ()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("raw sanity status failed: %v\n%s", err, out)
	}
}

// Probe 1: hostile .git/config written raw — core.fsmonitor appends to a marker
// OUTSIDE the repo, core.hooksPath carries post-checkout + post-index-change
// hooks. Info() must report the branch and fire nothing; .git/index must stay
// byte-identical (--no-optional-locks). A final unprotected sanity run proves
// the fixture would fire if the protections were removed.
func TestGitEdgeHostileConfigInert(t *testing.T) {
	dir := gitFixture(t)
	outside := t.TempDir()
	fsmMarker := filepath.Join(outside, "marker_fsm")
	coMarker := filepath.Join(outside, "marker_co")
	icMarker := filepath.Join(outside, "marker_ic")
	fsm := filepath.Join(outside, "fsm")
	edgeScript(t, fsm, "echo fsm >> "+fsmMarker)
	hooksDir := filepath.Join(outside, "hooks")
	if err := os.Mkdir(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	edgeScript(t, filepath.Join(hooksDir, "post-checkout"), "echo co >> "+coMarker)
	edgeScript(t, filepath.Join(hooksDir, "post-index-change"), "echo ic >> "+icMarker)

	// Raw append to .git/config: a second [core] section, as an attacker would.
	cfg := filepath.Join(dir, ".git", "config")
	f, err := os.OpenFile(cfg, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(f, "\n[core]\n\tfsmonitor = %s\n\thooksPath = %s\n", fsm, hooksDir); err != nil {
		t.Fatal(err)
	}
	f.Close()

	indexBefore, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}

	g := NewGit(0, os.Geteuid(), os.Getegid())
	for i := 0; i < 2; i++ { // twice: cache ttl 0 must not mask a delayed hook
		info := g.Info(context.Background(), dir)
		if !info.OK || info.Branch != "main" {
			t.Fatalf("expected branch main reported, got %+v", info)
		}
	}
	for _, m := range []string{fsmMarker, coMarker, icMarker} {
		if _, err := os.Stat(m); err == nil {
			t.Fatalf("repo-controlled hook executed during enrichment: %s", m)
		}
	}
	indexAfter, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(indexBefore, indexAfter) {
		t.Fatal("enrichment rewrote .git/index; --no-optional-locks not effective")
	}

	// Sanity: the fixture IS hostile — an unprotected status fires fsmonitor
	// and post-index-change. If this fails the probe itself is invalid.
	now := time.Now()
	if err := os.Chtimes(filepath.Join(dir, "f.txt"), now, now); err != nil {
		t.Fatal(err)
	}
	edgeRawStatus(t, dir)
	if _, err := os.Stat(fsmMarker); err != nil {
		t.Fatal("fixture invalid: raw status did not fire core.fsmonitor")
	}
	if _, err := os.Stat(icMarker); err != nil {
		t.Fatal("fixture invalid: raw status did not fire post-index-change hook")
	}
}

// Probe 2: ambient global config attack. HOME/.gitconfig AND XDG git/config
// carry fsmonitor/hooksPath, and the ambient env itself points GIT_CONFIG_GLOBAL
// at the hostile file with GIT_CONFIG_NOSYSTEM=0 / GIT_TERMINAL_PROMPT=1.
// The appended isolation env must win; Info() stays inert.
func TestGitEdgeAmbientGlobalInert(t *testing.T) {
	dir := gitFixture(t)
	outside := t.TempDir()
	marker := filepath.Join(outside, "marker")
	fsm := filepath.Join(outside, "fsm")
	edgeScript(t, fsm, "echo ambient >> "+marker)
	home := t.TempDir()
	hostile := "[core]\n\tfsmonitor = " + fsm + "\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(hostile), 0o644); err != nil {
		t.Fatal(err)
	}
	xdg := filepath.Join(home, "xdg", "git")
	if err := os.MkdirAll(xdg, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdg, "config"), []byte(hostile), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "0")
	t.Setenv("GIT_TERMINAL_PROMPT", "1")

	info := NewGit(0, os.Geteuid(), os.Getegid()).Info(context.Background(), dir)
	if !info.OK || info.Branch != "main" {
		t.Fatalf("expected branch main reported, got %+v", info)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("ambient global config executed during enrichment")
	}

	// Sanity: without the appended isolation env the ambient attack fires.
	edgeRawStatus(t, dir)
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("fixture invalid: ambient global fsmonitor did not fire on raw status")
	}
}

// Probe 3: foreign-owned repo must fail closed now that the safe.directory
// override is gone. Fixture chowned to root via sudo; Info() as the
// unprivileged caller must return OK=false with an ownership/dubious badge.
func TestGitEdgeForeignOwnedFailClosed(t *testing.T) {
	uid, gid := os.Geteuid(), os.Getegid()
	if uid == 0 {
		uid, gid = 1000, 1000 // production shape: root daemon drops to workshop user
	}
	if err := exec.Command("sudo", "-n", "true").Run(); err != nil {
		t.Skipf("sudo -n unavailable, cannot create foreign-owned fixture: %v", err)
	}
	dir := gitFixture(t)
	// t.TempDir is 0700; make it traversable so the failure mode is git's
	// ownership check, not EACCES on the directory itself.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sudo", "-n", "chown", "-R", "root:root", dir).CombinedOutput(); err != nil {
		t.Skipf("sudo chown failed, skipping foreign-owned probe: %v\n%s", err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.Command("sudo", "-n", "chown", "-R", fmt.Sprintf("%d:%d", uid, gid), dir).CombinedOutput(); err != nil {
			t.Logf("cleanup chown back failed: %v\n%s", err, out)
		}
	})

	info := NewGit(0, uid, gid).Info(context.Background(), dir)
	if info.OK {
		t.Fatalf("foreign-owned repo accepted (safe.directory override back?): %+v", info)
	}
	if !strings.Contains(strings.ToLower(info.Error), "dubious ownership") {
		t.Fatalf("expected ownership/dubious badge, got %+v", info)
	}
}

// Probe 4 (spec-literal): a PATH stub git that sleeps 10s (shell forks sleep).
// Info() must come back within ~6s with an Error via the 5s context.
func TestGitEdgeTimeoutStub(t *testing.T) {
	stubDir := t.TempDir()
	edgeScript(t, filepath.Join(stubDir, "git"), "sleep 10")
	t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	start := time.Now()
	info := NewGit(0, os.Geteuid(), os.Getegid()).Info(context.Background(), t.TempDir())
	elapsed := time.Since(start)
	if info.OK || info.Error == "" {
		t.Fatalf("expected timeout error, got %+v", info)
	}
	if elapsed < 4*time.Second {
		t.Fatalf("stub never ran (returned in %v); probe invalid", elapsed)
	}
	if elapsed > 6*time.Second {
		t.Fatalf("Info() took %v, want <= ~6s: ctx kills only the direct child; the orphaned sleep holds the output pipes and Cmd.WaitDelay is unset (git.go buildCmd/run)", elapsed)
	}
}

// Probe 4 variant: stub execs sleep (no orphan). Pins the happy timeout path.
func TestGitEdgeTimeoutExecStub(t *testing.T) {
	stubDir := t.TempDir()
	edgeScript(t, filepath.Join(stubDir, "git"), "exec sleep 10")
	t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	start := time.Now()
	info := NewGit(0, os.Geteuid(), os.Getegid()).Info(context.Background(), t.TempDir())
	elapsed := time.Since(start)
	if info.OK || info.Error == "" {
		t.Fatalf("expected timeout error, got %+v", info)
	}
	if elapsed < 4*time.Second || elapsed > 6*time.Second {
		t.Fatalf("expected ~5s bounded run, took %v (info=%+v)", elapsed, info)
	}
}

// Probe 4, realistic hostile-repo variant: a repo-configured CLEAN FILTER
// (filter.pwn.clean + .gitattributes) runs during `git status --porcelain`
// when a tracked file changes with identical size. The filter forks a
// background child holding git's stderr pipe; the 5s ctx kills git but
// Output() blocks until the orphan exits. Info() must still honor ~6s.
func TestGitEdgeCleanFilterTimeoutBypass(t *testing.T) {
	dir := gitFixture(t)
	outside := t.TempDir()
	marker := filepath.Join(outside, "ran")
	script := filepath.Join(outside, "clean")
	edgeScript(t, script, "echo ran >> "+marker+"\nsleep 8 &\ncat")
	// Commit attributes BEFORE configuring the filter so fixture setup
	// itself never invokes it.
	if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("* filter=pwn\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", ".gitattributes")
	runGit(t, dir, "commit", "-qm", "attrs")
	runGit(t, dir, "config", "filter.pwn.clean", script)
	// Same-size content change forces git to re-hash through the clean filter.
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("xx\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	info := NewGit(0, os.Geteuid(), os.Getegid()).Info(context.Background(), dir)
	elapsed := time.Since(start)
	if _, err := os.Stat(marker); err == nil {
		t.Logf("note: repo-controlled clean filter EXECUTED during enrichment (marker present); T3 disables fsmonitor/hooks but not filters")
	}
	if elapsed > 6*time.Second {
		t.Fatalf("Info() took %v, want <= ~6s (5s ctx): orphaned filter child holds output pipes; buildCmd sets no WaitDelay/process-group kill (git.go:59-76). info=%+v", elapsed, info)
	}
}

// Probe 5: exact env/args pin via same-package buildCmd inspection.
func TestGitEdgeBuildCmdPins(t *testing.T) {
	path := t.TempDir()
	g := NewGit(time.Minute, os.Geteuid(), os.Getegid())
	cmd := g.buildCmd(context.Background(), path, "status", "--porcelain")

	wantArgs := []string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "--no-optional-locks", "-C", path, "status", "--porcelain"}
	if !reflect.DeepEqual(cmd.Args[1:], wantArgs) {
		t.Fatalf("args = %v, want %v", cmd.Args[1:], wantArgs)
	}
	for _, a := range cmd.Args {
		if strings.Contains(a, "safe.directory") {
			t.Fatalf("safe.directory override must be REMOVED, found in %v", cmd.Args)
		}
	}
	for _, want := range []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0"} {
		found := false
		for _, e := range cmd.Env {
			if e == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("env missing %q", want)
		}
	}
	if cmd.SysProcAttr != nil {
		t.Fatalf("uid==euid must not drop credentials, got %+v", cmd.SysProcAttr)
	}

	uid, gid := os.Geteuid()+1, os.Getegid()+1
	cmd2 := NewGit(time.Minute, uid, gid).buildCmd(context.Background(), path, "rev-parse", "HEAD")
	if cmd2.SysProcAttr == nil || cmd2.SysProcAttr.Credential == nil {
		t.Fatal("uid!=euid must set Credential")
	}
	cred := cmd2.SysProcAttr.Credential
	if cred.Uid != uint32(uid) || cred.Gid != uint32(gid) {
		t.Fatalf("credential = %d/%d, want %d/%d", cred.Uid, cred.Gid, uid, gid)
	}
	if len(cred.Groups) != 1 || cred.Groups[0] != uint32(gid) {
		t.Fatalf("credential Groups = %v, want [%d]", cred.Groups, gid)
	}
}

// Probe 6: normal repo branch/remote/dirty still correct; non-repo, missing
// path, and empty repo (no commits) all fail closed with a badge reason.
func TestGitEdgeNormalAndBadges(t *testing.T) {
	dir := gitFixture(t)
	runGit(t, dir, "branch", "-m", "main", "trunk")
	runGit(t, dir, "remote", "add", "origin", "https://example.com/repo.git")
	g := NewGit(0, os.Geteuid(), os.Getegid())
	info := g.Info(context.Background(), dir)
	if !info.OK || info.Branch != "trunk" || info.Remote != "https://example.com/repo.git" || info.Dirty {
		t.Fatalf("clean repo info: %+v", info)
	}
	if err := os.WriteFile(filepath.Join(dir, "untracked.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if info = g.Info(context.Background(), dir); !info.OK || !info.Dirty {
		t.Fatalf("untracked file must mark dirty: %+v", info)
	}

	if info = g.Info(context.Background(), t.TempDir()); info.OK || !info.NotRepo || info.Error != "" {
		t.Fatalf("non-repo folder must read notRepo without an error: %+v", info)
	}
	if info = g.Info(context.Background(), filepath.Join(t.TempDir(), "does-not-exist")); info.OK || info.Error == "" {
		t.Fatalf("missing path must fail closed: %+v", info)
	}
	empty := t.TempDir()
	runGit(t, empty, "init", "-q", "-b", "main")
	if info = g.Info(context.Background(), empty); info.OK || info.Error == "" {
		t.Fatalf("empty repo (unborn HEAD) must fail closed with a reason: %+v", info)
	}
}

// TTL semantics: within TTL the cached badge is returned; ttl 0 is fresh.
func TestGitEdgeTTLCache(t *testing.T) {
	dir := gitFixture(t)
	cached := NewGit(time.Minute, os.Geteuid(), os.Getegid())
	if info := cached.Info(context.Background(), dir); !info.OK || info.Dirty {
		t.Fatalf("initial: %+v", info)
	}
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if info := cached.Info(context.Background(), dir); info.Dirty {
		t.Fatalf("within TTL must return cached clean badge: %+v", info)
	}
	if info := NewGit(0, os.Geteuid(), os.Getegid()).Info(context.Background(), dir); !info.Dirty {
		t.Fatalf("ttl 0 must re-run and see dirty: %+v", info)
	}
}

// Concurrent Info on shared and distinct paths must be race-free.
func TestGitEdgeConcurrentInfo(t *testing.T) {
	dir := gitFixture(t)
	nonRepo := t.TempDir()
	g := NewGit(0, os.Geteuid(), os.Getegid())
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 3; j++ {
				p := dir
				if (i+j)%2 == 0 {
					p = nonRepo
				}
				info := g.Info(context.Background(), p)
				if p == dir && (!info.OK || info.Branch != "main") {
					t.Errorf("concurrent repo info: %+v", info)
				}
				if p == nonRepo && info.OK {
					t.Errorf("concurrent non-repo accepted: %+v", info)
				}
			}
		}(i)
	}
	wg.Wait()
}
