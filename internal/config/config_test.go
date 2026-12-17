package config

import (
	"net"
	"os"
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

func TestValidateValue(t *testing.T) {
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	realDir := filepath.Join(base, "real")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(base, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		key, value string
		wantErr    bool
	}{
		{"user", u.Username, u.Uid == "0"},
		{"user", "root", true},
		{"user", "no-such-user-xyz", true},
		{"user", "", true},
		{"port", "8484", false},
		{"port", "1", false},
		{"port", "65535", false},
		{"port", "0", true},
		{"port", "65536", true},
		{"port", "-1", true},
		{"port", "abc", true},
		{"port", "", true},
		{"refresh-interval", "5s", false},
		{"refresh-interval", "2s", false},
		{"refresh-interval", "1s", true},
		{"refresh-interval", "500ms", true},
		{"refresh-interval", "bogus", true},
		{"refresh-interval", "", true},
		{"spawn-root", realDir, false},
		{"spawn-root", "/", true},
		{"spawn-root", "relative/path", true},
		{"spawn-root", "", true},
		{"spawn-root", linkDir, true},
		{"spawn-root", filepath.Join(base, "missing"), true},
		{"opencode-config-dir", realDir, false},
		{"opencode-config-dir", "/", true},
		{"opencode-config-dir", "relative/path", true},
		{"opencode-config-dir", linkDir, true},
		{"workshop-socket", "/run/workshop.socket", false},
		{"workshop-socket", "run/workshop.socket", true},
		{"workshop-socket", "", true},
		{"lxd-socket", "/run/lxd.socket", false},
		{"lxd-socket", "run/lxd.socket", true},
		{"lxd-project", "workshop.tester", false},
		{"lxd-project", "", true},
		{"git-enabled", "true", false},
		{"git-enabled", "false", false},
		{"git-enabled", "yes", true},
		{"git-enabled", "", true},
		{"lxd-enabled", "true", false},
		{"lxd-enabled", "maybe", true},
		{"npm-registry", "https://registry.npmjs.org", false},
		{"npm-registry", "http://localhost:4873", false},
		{"npm-registry", "ftp://registry.npmjs.org", true},
		{"npm-registry", "registry.npmjs.org", true},
		{"npm-registry", "", true},
		{"auth-token", "", false},
		{"auth-token", "anything goes", false},
		{"no-such-key", "x", true},
	}
	for _, tc := range cases {
		err := ValidateValue(tc.key, tc.value)
		if tc.wantErr && err == nil {
			t.Errorf("ValidateValue(%q, %q): expected error, got nil", tc.key, tc.value)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("ValidateValue(%q, %q): unexpected error: %v", tc.key, tc.value, err)
		}
	}
}

func TestValidateSettings(t *testing.T) {
	if err := ValidateSettings(map[string]string{}); err != nil {
		t.Fatalf("empty settings: %v", err)
	}
	if err := ValidateSettings(map[string]string{"git-enabled": "true", "lxd-project": "p"}); err != nil {
		t.Fatalf("valid settings: %v", err)
	}
	err := ValidateSettings(map[string]string{"git-enabled": "true", "user": "root"})
	if err == nil {
		t.Fatal("expected error for user=root among valid keys")
	}
}

func TestLoadRejectsShortRefreshInterval(t *testing.T) {
	t.Setenv("WS_REFRESH_INTERVAL", "1s")
	if _, err := Load(); err == nil {
		t.Fatal("expected Load to reject refresh-interval below 2s")
	}
	t.Setenv("WS_REFRESH_INTERVAL", "2s")
	if _, err := Load(); err != nil {
		t.Fatalf("2s should be accepted: %v", err)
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
