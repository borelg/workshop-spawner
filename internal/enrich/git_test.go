package enrich

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func gitFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-q", "-b", "main")
	runGit(t, dir, "config", "user.email", "test@example.com")
	runGit(t, dir, "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", "f.txt")
	runGit(t, dir, "commit", "-qm", "init")
	return dir
}

func writeMarkerHook(t *testing.T, path, marker string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestGitFsmonitorHookInert(t *testing.T) {
	dir := gitFixture(t)
	marker := filepath.Join(t.TempDir(), "marker")
	hook := filepath.Join(t.TempDir(), "fsm")
	writeMarkerHook(t, hook, marker)
	runGit(t, dir, "config", "core.fsmonitor", hook)

	info := NewGit(0, os.Geteuid(), os.Getegid()).Info(context.Background(), dir)
	if !info.OK || info.Branch != "main" {
		t.Fatalf("expected branch reported, got %+v", info)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("repo-controlled core.fsmonitor hook executed during enrichment")
	}
}

func TestGitHooksPathInert(t *testing.T) {
	dir := gitFixture(t)
	marker := filepath.Join(t.TempDir(), "marker")
	hooksDir := t.TempDir()
	writeMarkerHook(t, filepath.Join(hooksDir, "post-index-change"), marker)
	runGit(t, dir, "config", "core.hooksPath", hooksDir)
	now := time.Now()
	if err := os.Chtimes(filepath.Join(dir, "f.txt"), now, now); err != nil {
		t.Fatal(err)
	}

	info := NewGit(0, os.Geteuid(), os.Getegid()).Info(context.Background(), dir)
	if !info.OK || info.Branch != "main" {
		t.Fatalf("expected branch reported, got %+v", info)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("repo-controlled core.hooksPath hook executed during enrichment")
	}
}

func TestGitGlobalConfigIsolated(t *testing.T) {
	dir := gitFixture(t)
	marker := filepath.Join(t.TempDir(), "marker")
	hook := filepath.Join(t.TempDir(), "fsm")
	writeMarkerHook(t, hook, marker)
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[core]\n\tfsmonitor = "+hook+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))

	info := NewGit(0, os.Geteuid(), os.Getegid()).Info(context.Background(), dir)
	if !info.OK || info.Branch != "main" {
		t.Fatalf("expected branch reported, got %+v", info)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("ambient global git config executed during enrichment")
	}
}

func TestGitNormalRepo(t *testing.T) {
	dir := gitFixture(t)
	runGit(t, dir, "remote", "add", "origin", "https://example.com/repo.git")
	g := NewGit(0, os.Geteuid(), os.Getegid())
	info := g.Info(context.Background(), dir)
	if !info.OK || info.Branch != "main" || info.Remote != "https://example.com/repo.git" || info.Dirty || info.Error != "" {
		t.Fatalf("clean repo info: %+v", info)
	}
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	info = g.Info(context.Background(), dir)
	if !info.OK || !info.Dirty {
		t.Fatalf("expected dirty repo, got %+v", info)
	}
}

func TestGitTimeout(t *testing.T) {
	stubDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(stubDir, "git"), []byte("#!/bin/sh\nexec sleep 5\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	info := NewGit(0, os.Geteuid(), os.Getegid()).Info(ctx, t.TempDir())
	if info.OK || info.Error == "" {
		t.Fatalf("expected timeout error, got %+v", info)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("git run not bounded by context timeout")
	}
}

func TestGitInfoDeadlineCap(t *testing.T) {
	stubDir := t.TempDir()
	stub := "#!/bin/sh\nsleep 4\ncase \"$*\" in\n*rev-parse*) echo main;;\nesac\n"
	if err := os.WriteFile(filepath.Join(stubDir, "git"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	start := time.Now()
	info := NewGit(0, os.Geteuid(), os.Getegid()).Info(context.Background(), t.TempDir())
	if elapsed := time.Since(start); elapsed > 9*time.Second {
		t.Fatalf("Info not bounded by an overall deadline: %v", elapsed)
	}
	if !info.OK || info.Branch != "main" {
		t.Fatalf("branch must survive the deadline cap: %+v", info)
	}
}

func TestGitNonRepoError(t *testing.T) {
	info := NewGit(0, os.Geteuid(), os.Getegid()).Info(context.Background(), t.TempDir())
	if info.OK || !strings.Contains(info.Error, "not a git repository") {
		t.Fatalf("expected non-repo error reason, got %+v", info)
	}
}

func TestGitBuildCmdDropsPrivileges(t *testing.T) {
	uid, gid := os.Geteuid()+1, os.Getegid()+1
	g := NewGit(time.Minute, uid, gid)
	cmd := g.buildCmd(context.Background(), t.TempDir(), "status", "--porcelain")
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.Credential == nil {
		t.Fatal("expected credential drop when uid != euid")
	}
	cred := cmd.SysProcAttr.Credential
	if cred.Uid != uint32(uid) || cred.Gid != uint32(gid) {
		t.Fatalf("credential uid/gid = %d/%d, want %d/%d", cred.Uid, cred.Gid, uid, gid)
	}
	if len(cred.Groups) != 1 || cred.Groups[0] != uint32(gid) {
		t.Fatalf("credential groups = %v, want [%d]", cred.Groups, gid)
	}
}

func TestGitBuildCmdNoDropForSameUser(t *testing.T) {
	g := NewGit(time.Minute, os.Geteuid(), os.Getegid())
	cmd := g.buildCmd(context.Background(), t.TempDir(), "status", "--porcelain")
	if cmd.SysProcAttr != nil {
		t.Fatalf("expected no privilege drop when uid == euid, got %+v", cmd.SysProcAttr)
	}
}

// procAlive reports whether pid is still running; zombies count as dead.
func procAlive(pid int) bool {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "State:") {
			f := strings.Fields(line)
			return len(f) > 1 && f[1] != "Z" && f[1] != "X"
		}
	}
	return false
}

func TestGitRunKillsOrphanedChildren(t *testing.T) {
	stubDir := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "orphan.pid")
	// The orphan redirects its output so it cannot hold the result pipes:
	// only a process-group kill can stop it before its natural exit.
	stub := "#!/bin/sh\nsleep 30 >/dev/null 2>&1 &\necho $! > " + pidFile + "\nexec sleep 10\n"
	if err := os.WriteFile(filepath.Join(stubDir, "git"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	info := NewGit(0, os.Geteuid(), os.Getegid()).Info(ctx, t.TempDir())
	if info.OK || info.Error == "" {
		t.Fatalf("expected timeout error, got %+v", info)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("run not bounded by context: %v", time.Since(start))
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("stub did not record orphan pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10 && procAlive(pid); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if procAlive(pid) {
		t.Fatalf("orphaned child %d survived context cancellation (no process-group kill)", pid)
	}
}

func TestGitStatusFailureSurfaced(t *testing.T) {
	stubDir := t.TempDir()
	stub := "#!/bin/sh\ncase \"$*\" in\n*\" status \"*) echo 'status broke' >&2; exit 3;;\n*rev-parse*) echo main;;\n*) exit 0;;\nesac\n"
	if err := os.WriteFile(filepath.Join(stubDir, "git"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stubDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	info := NewGit(0, os.Geteuid(), os.Getegid()).Info(context.Background(), t.TempDir())
	if !info.OK || info.Branch != "main" {
		t.Fatalf("branch must survive a status failure: %+v", info)
	}
	if !strings.Contains(info.Error, "status unavailable") {
		t.Fatalf("status failure must surface in Error, got %+v", info)
	}
	if info.Dirty {
		t.Fatalf("failed status must not claim dirty: %+v", info)
	}
}
