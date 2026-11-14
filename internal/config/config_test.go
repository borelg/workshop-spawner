package config

import (
	"net"
	"os/user"
	"path/filepath"
	"testing"
)

func TestLoadDefaultsLXDProject(t *testing.T) {
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WS_USER", u.Username)
	t.Setenv("WS_LXD_PROJECT", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LXDProject != "workshop."+u.Username {
		t.Fatalf("expected workshop.%s, got %q", u.Username, cfg.LXDProject)
	}
	t.Setenv("WS_LXD_PROJECT", "custom")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LXDProject != "custom" {
		t.Fatalf("override failed: %q", cfg.LXDProject)
	}
}

func TestDetectWorkshopSocket(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "workshop.socket")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	old := workshopSocketCandidates
	defer func() { workshopSocketCandidates = old }()

	workshopSocketCandidates = []string{"/nonexistent/first.socket", sock}
	if got := detectWorkshopSocket(); got != sock {
		t.Fatalf("expected %q, got %q", sock, got)
	}
	workshopSocketCandidates = []string{"/nonexistent/a.socket", "/nonexistent/b.socket"}
	if got := detectWorkshopSocket(); got != "/nonexistent/a.socket" {
		t.Fatalf("expected first candidate as fallback, got %q", got)
	}
}
