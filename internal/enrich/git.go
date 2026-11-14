package enrich

import (
	"context"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type GitInfo struct {
	Branch string `json:"branch"`
	Remote string `json:"remote,omitempty"`
	Dirty  bool   `json:"dirty"`
	OK     bool   `json:"ok"`
	Error  string `json:"error,omitempty"`
}

type Git struct {
	mu      sync.Mutex
	cache   map[string]gitEntry
	warned  map[string]bool
	ttl     time.Duration
	binOnce sync.Once
	bin     string
}

type gitEntry struct {
	info GitInfo
	at   time.Time
}

func NewGit(ttl time.Duration) *Git {
	return &Git{cache: make(map[string]gitEntry), warned: make(map[string]bool), ttl: ttl}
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

func (g *Git) run(ctx context.Context, path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	full := append([]string{"-c", "safe.directory=" + path, "-C", path}, args...)
	cmd := exec.CommandContext(ctx, g.binary(), full...)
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

	info := GitInfo{}
	branch, err := g.run(ctx, path, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		info.Error = err.Error()
		if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
			info.Error = strings.TrimSpace(string(ee.Stderr))
		}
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
	if status, err := g.run(ctx, path, "status", "--porcelain"); err == nil && status != "" {
		info.Dirty = true
	}
	g.store(path, info)
	return info
}

func (g *Git) store(path string, info GitInfo) {
	g.mu.Lock()
	g.cache[path] = gitEntry{info: info, at: time.Now()}
	g.mu.Unlock()
}
