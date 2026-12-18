package enrich

import (
	"context"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

type GitInfo struct {
	Branch string `json:"branch"`
	Remote string `json:"remote,omitempty"`
	Dirty  bool   `json:"dirty"`
	OK     bool   `json:"ok"`
	// NotRepo marks a project folder that simply is not a git repository:
	// a normal state, not a failure, so it carries no Error.
	NotRepo bool   `json:"notRepo,omitempty"`
	Error   string `json:"error,omitempty"`
}

type Git struct {
	mu      sync.Mutex
	cache   map[string]gitEntry
	warned  map[string]bool
	ttl     time.Duration
	uid     int
	gid     int
	binOnce sync.Once
	bin     string
}

type gitEntry struct {
	info GitInfo
	at   time.Time
}

func NewGit(ttl time.Duration, uid, gid int) *Git {
	return &Git{cache: make(map[string]gitEntry), warned: make(map[string]bool), ttl: ttl, uid: uid, gid: gid}
}

func (g *Git) binary() string {
	g.binOnce.Do(func() {
		if p, err := exec.LookPath("git"); err == nil {
			g.bin = p
			return
		}
		for _, p := range []string{"/usr/bin/git", "/bin/git"} {
			if _, err := os.Stat(p); err == nil {
				g.bin = p
				return
			}
		}
		g.bin = "git"
	})
	return g.bin
}

// Residual risk (accepted): repo-configured clean/textconv filters still
// execute during enrichment, but only as the workshop user — the credential
// drop closes the root boundary. This is the same trust class as editors/IDEs
// opening a hostile repo. fsmonitor/hooksPath hooks and system/global config
// are disabled below. To be documented in docs/security.md (T16).
func (g *Git) buildCmd(ctx context.Context, path string, args ...string) *exec.Cmd {
	full := append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "--no-optional-locks", "-C", path}, args...)
	cmd := exec.CommandContext(ctx, g.binary(), full...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
	if g.uid != os.Geteuid() {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Credential: &syscall.Credential{Uid: uint32(g.uid), Gid: uint32(g.gid), Groups: []uint32{uint32(g.gid)}},
		}
	}
	return cmd
}

func (g *Git) run(ctx context.Context, path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := g.buildCmd(ctx, path, args...)
	// Bound wall time even when orphaned grandchildren hold the output pipes:
	// run in a dedicated process group, kill the whole group on cancellation,
	// and stop waiting for pipe EOF shortly after.
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
	cmd.WaitDelay = time.Second
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func (g *Git) Info(ctx context.Context, path string) GitInfo {
	g.mu.Lock()
	if e, ok := g.cache[path]; ok && time.Since(e.at) < g.ttl {
		g.mu.Unlock()
		return e.info
	}
	g.mu.Unlock()

	// Cap the whole badge (three sequential runs) so one slow repo cannot
	// stretch enrichment to ~18s; per-run 5s bounds still apply inside.
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	info := GitInfo{}
	branch, err := g.run(ctx, path, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		reason := errReason(err)
		if strings.Contains(reason, "not a git repository") {
			info.NotRepo = true
			g.store(path, info)
			return info
		}
		info.Error = reason
		g.mu.Lock()
		if !g.warned[path] {
			g.warned[path] = true
			log.Printf("git enrichment failed for %s: %s", path, info.Error)
		}
		g.mu.Unlock()
		g.store(path, info)
		return info
	}
	info.OK = true
	info.Branch = branch
	if remote, err := g.run(ctx, path, "remote", "get-url", "origin"); err == nil {
		info.Remote = remote
	}
	if status, err := g.run(ctx, path, "status", "--porcelain"); err != nil {
		info.Error = "status unavailable: " + errReason(err)
	} else if status != "" {
		info.Dirty = true
	}
	g.store(path, info)
	return info
}

func errReason(err error) string {
	if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
		return strings.TrimSpace(string(ee.Stderr))
	}
	return err.Error()
}

func (g *Git) store(path string, info GitInfo) {
	g.mu.Lock()
	g.cache[path] = gitEntry{info: info, at: time.Now()}
	g.mu.Unlock()
}
