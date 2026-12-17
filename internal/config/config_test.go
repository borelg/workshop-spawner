package config

import (
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strings"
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
		{"npm-registry", "http://", true},
		{"npm-registry", "https:/x", true},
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

// fakeSnapctlScript installs a fake snapctl on PATH. On `set` it either
// persists every pair to a state file (success) or exits 1 persisting
// nothing (failure), modeling snapd's single-transaction semantics.
func fakeSnapctlScript(t *testing.T, failSet bool) (log, state string) {
	t.Helper()
	binDir := t.TempDir()
	log = filepath.Join(t.TempDir(), "snapctl.log")
	state = filepath.Join(t.TempDir(), "state")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + log + "\n"
	if failSet {
		script += "if [ \"$1\" = set ]; then echo 'snapctl: simulated failure' >&2; exit 1; fi\n"
	} else {
		script += "if [ \"$1\" = set ]; then shift; printf '%s\\n' \"$@\" >> " + state + "; fi\n"
	}
	script += "exit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "snapctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SNAP_INSTANCE_NAME", "workshop-spawner")
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	return log, state
}

func TestSetAllSingleTransaction(t *testing.T) {
	log, state := fakeSnapctlScript(t, false)
	if err := SetAll(map[string]string{}); err != nil {
		t.Fatalf("empty map: %v", err)
	}
	if data, err := os.ReadFile(log); err == nil && len(data) > 0 {
		t.Fatalf("empty map invoked snapctl: %s", data)
	}
	if err := SetAll(map[string]string{"refresh-interval": "10s", "git-enabled": "false"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 {
		t.Fatalf("want one snapctl call, got %v", lines)
	}
	if lines[0] != "set git-enabled=false refresh-interval=10s" {
		t.Fatalf("want one batched set with sorted pairs, got %q", lines[0])
	}
	st, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	if string(st) != "git-enabled=false\nrefresh-interval=10s\n" {
		t.Fatalf("persisted state: %q", st)
	}
}

func TestSetAllFailureNamesBatchPersistsNothing(t *testing.T) {
	log, state := fakeSnapctlScript(t, true)
	err := SetAll(map[string]string{"refresh-interval": "10s", "git-enabled": "false"})
	if err == nil {
		t.Fatal("expected error from failing snapctl")
	}
	if !strings.Contains(err.Error(), "git-enabled") || !strings.Contains(err.Error(), "refresh-interval") {
		t.Fatalf("error must name the batch: %v", err)
	}
	data, _ := os.ReadFile(log)
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "set ") {
		t.Fatalf("want exactly one batched set attempt, got %v", lines)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("state persisted despite transaction failure")
	}
}

func TestSetAllOutsideSnap(t *testing.T) {
	t.Setenv("SNAP_INSTANCE_NAME", "")
	if err := SetAll(map[string]string{"git-enabled": "true"}); err == nil {
		t.Fatal("expected error outside a snap")
	}
}

func TestSetAllEmptyOutsideSnap(t *testing.T) {
	t.Setenv("SNAP_INSTANCE_NAME", "")
	if err := SetAll(nil); err != nil {
		t.Fatalf("SetAll(nil) outside snap must no-op: %v", err)
	}
	if err := SetAll(map[string]string{}); err != nil {
		t.Fatalf("SetAll(empty) outside snap must no-op: %v", err)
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
