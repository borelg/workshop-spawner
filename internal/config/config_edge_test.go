package config

// Independent tester probes for T4 (S5): ValidateValue / ValidateSettings
// rules and Load parity with the 2s refresh-interval floor. These assert the
// spec, not the implementation's happy path.

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

// edgeValidUser returns an existing non-root account usable in valid cases.
func edgeValidUser(t *testing.T) string {
	t.Helper()
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if u.Uid != "0" {
		return u.Username
	}
	if _, err := user.Lookup("nobody"); err == nil {
		return "nobody"
	}
	t.Skip("no non-root account available")
	return ""
}

func TestEdgeValidateValueRules(t *testing.T) {
	validUser := edgeValidUser(t)
	// Resolve the temp base so a symlinked TMPDIR cannot skew the
	// symlink-free assertions below.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	realDir := filepath.Join(base, "real")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realSub := filepath.Join(realDir, "sub")
	if err := os.Mkdir(realSub, 0o755); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(base, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(base, "does-not-exist")

	cases := []struct {
		key, value string
		wantErr    bool
	}{
		// user: exists + non-root
		{"user", "root", true},
		{"user", "no-such-user-zz-9x", true},
		{"user", "", true},
		{"user", validUser, false},
		// port: integer 1..65535
		{"port", "0", true},
		{"port", "70000", true},
		{"port", "65536", true},
		{"port", "-1", true},
		{"port", "abc", true},
		{"port", "", true},
		{"port", "9000 ", true},
		{"port", "1", false},
		{"port", "65535", false},
		{"port", "9000", false},
		// refresh-interval: parseable, >= 2s
		{"refresh-interval", "1s", true},
		{"refresh-interval", "0s", true},
		{"refresh-interval", "xx", true},
		{"refresh-interval", "1999ms", true},
		{"refresh-interval", "-5s", true},
		{"refresh-interval", "2", true},
		{"refresh-interval", "", true},
		{"refresh-interval", "2s", false},
		{"refresh-interval", "5s", false},
		{"refresh-interval", "1m", false},
		// spawn-root / opencode-config-dir: absolute, != /, symlink-free, existing
		{"spawn-root", "/", true},
		{"spawn-root", "/.", true},
		{"spawn-root", "relative/path", true},
		{"spawn-root", "", true},
		{"spawn-root", linkDir, true},
		{"spawn-root", missing, true},
		{"spawn-root", filepath.Join(linkDir, "sub"), true}, // symlinked parent component
		{"spawn-root", realDir, false},
		{"spawn-root", realDir + "/", false},
		{"spawn-root", realSub, false},
		{"opencode-config-dir", "/", true},
		{"opencode-config-dir", "relative/path", true},
		{"opencode-config-dir", linkDir, true},
		{"opencode-config-dir", missing, true},
		{"opencode-config-dir", filepath.Join(linkDir, "sub"), true},
		{"opencode-config-dir", realDir, false},
		// sockets: absolute (need not exist)
		{"lxd-socket", "relative/lxd.socket", true},
		{"lxd-socket", "", true},
		{"lxd-socket", "/run/does-not-exist.socket", false},
		{"workshop-socket", "relative/w.socket", true},
		{"workshop-socket", "/run/does-not-exist.socket", false},
		// lxd-project: non-empty
		{"lxd-project", "", true},
		{"lxd-project", "workshop.tester", false},
		// bools
		{"git-enabled", "maybe", true},
		{"git-enabled", "yes", true},
		{"git-enabled", "", true},
		{"git-enabled", "true", false},
		{"git-enabled", "false", false},
		{"git-enabled", "1", false},
		{"lxd-enabled", "maybe", true},
		{"lxd-enabled", "0", false},
		// npm-registry: http(s) URL
		{"npm-registry", "ftp://x", true},
		{"npm-registry", "registry.npmjs.org", true},
		{"npm-registry", "", true},
		{"npm-registry", "://x", true},
		{"npm-registry", "https://registry.npmjs.org", false},
		{"npm-registry", "http://localhost:4873", false},
		// auth-token free; unknown keys rejected
		{"auth-token", "", false},
		{"auth-token", "anything goes", false},
		{"no-such-key", "x", true},
		{"", "x", true},
	}
	for _, tc := range cases {
		err := ValidateValue(tc.key, tc.value)
		if tc.wantErr && err == nil {
			t.Errorf("ValidateValue(%q, %q) = nil, want error", tc.key, tc.value)
		}
		if !tc.wantErr && err != nil {
			t.Errorf("ValidateValue(%q, %q) = %v, want nil", tc.key, tc.value, err)
		}
	}
}

func TestEdgeValidateSettingsReportsEveryBadKey(t *testing.T) {
	if err := ValidateSettings(map[string]string{}); err != nil {
		t.Fatalf("empty map: %v", err)
	}
	err := ValidateSettings(map[string]string{
		"git-enabled":      "true", // valid
		"user":             "root", // invalid
		"refresh-interval": "1s",   // invalid
		"no-such-key":      "x",    // invalid
	})
	if err == nil {
		t.Fatal("expected error for mixed map")
	}
	errs, ok := err.(SettingsErrors)
	if !ok {
		t.Fatalf("error type %T, want SettingsErrors", err)
	}
	for _, k := range []string{"user", "refresh-interval", "no-such-key"} {
		if msgs := errs[k]; msgs == "" {
			t.Errorf("missing per-key error for %q in %v", k, errs)
		}
	}
	if _, present := errs["git-enabled"]; present {
		t.Errorf("valid key reported invalid: %v", errs)
	}
	if len(errs) != 3 {
		t.Errorf("want exactly 3 bad keys, got %v", errs)
	}
}

// Parity probe: the daemon's Load path must enforce the same 2s floor as
// ValidateValue, so a bad env/snapctl value cannot crash-loop the daemon.
func TestEdgeLoadEnforcesIntervalFloorAndPort(t *testing.T) {
	for _, bad := range []string{"1s", "0s", "xx", "1999ms"} {
		t.Run("interval="+bad, func(t *testing.T) {
			t.Setenv("WS_REFRESH_INTERVAL", bad)
			_, err := Load()
			if err == nil {
				t.Fatalf("Load accepted WS_REFRESH_INTERVAL=%q", bad)
			}
			if !strings.Contains(err.Error(), "refresh-interval") {
				t.Fatalf("error %q does not name refresh-interval", err)
			}
		})
	}
	t.Run("interval=2s", func(t *testing.T) {
		t.Setenv("WS_REFRESH_INTERVAL", "2s")
		if _, err := Load(); err != nil {
			t.Fatalf("Load rejected 2s floor value: %v", err)
		}
	})
	for _, bad := range []string{"0", "70000", "abc"} {
		t.Run("port="+bad, func(t *testing.T) {
			t.Setenv("WS_PORT", bad)
			if _, err := Load(); err == nil {
				t.Fatalf("Load accepted WS_PORT=%q", bad)
			}
		})
	}
}
