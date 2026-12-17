package config

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Independent T5 routed-minor probes (tester). Spec: Load validates EVERY
// provided key through ValidateValue, on both the env and snapctl paths;
// unset keys keep defaults; a fully valid environment loads.

func clearWSEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"WS_USER", "WS_SPAWN_ROOT", "WS_OPENCODE_CONFIG_DIR", "WS_GIT_ENABLED",
		"WS_LXD_ENABLED", "WS_PORT", "WS_REFRESH_INTERVAL", "WS_LXD_PROJECT",
		"WS_NPM_REGISTRY", "WS_AUTH_TOKEN", "WS_LXD_SOCKET", "WS_WORKSHOP_SOCKET",
		"SNAP_INSTANCE_NAME",
	} {
		t.Setenv(k, "")
	}
}

// Break caught: Load validating only some keys (the WS_USER=root parity
// gap) or skipping validation on the env path entirely.
func TestLoadEdgeRejectsEveryInvalidEnvKey(t *testing.T) {
	cases := []struct {
		env, value, wantMsg string
	}{
		{"WS_USER", "root", "root"},
		{"WS_SPAWN_ROOT", "/", "spawn-root"},
		{"WS_OPENCODE_CONFIG_DIR", "/", "opencode-config-dir"},
		{"WS_GIT_ENABLED", "maybe", "git-enabled"},
		{"WS_LXD_ENABLED", "yesplease", "lxd-enabled"},
		{"WS_PORT", "0", "port"},
		{"WS_PORT", "70000", "port"},
		{"WS_PORT", "abc", "port"},
		{"WS_REFRESH_INTERVAL", "1s", "refresh-interval"},
		{"WS_REFRESH_INTERVAL", "junk", "refresh-interval"},
		{"WS_NPM_REGISTRY", "ftp://registry.example", "npm-registry"},
		{"WS_NPM_REGISTRY", "registry.example", "npm-registry"},
		{"WS_SPAWN_ROOT", "relative/dir", "spawn-root"},
		{"WS_LXD_SOCKET", "relative.sock", "lxd-socket"},
	}
	for _, tc := range cases {
		t.Run(tc.env+"="+tc.value, func(t *testing.T) {
			clearWSEnv(t)
			t.Setenv(tc.env, tc.value)
			_, err := Load()
			if err == nil {
				t.Fatalf("Load accepted %s=%q", tc.env, tc.value)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("error should name %q: %v", tc.wantMsg, err)
			}
		})
	}
}

// fakeSnapctl installs a snapctl shim answering `get <key>` with value.
func fakeSnapctl(t *testing.T, key, value string) {
	t.Helper()
	binDir := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = get ] && [ \"$2\" = " + key + " ]; then echo '" + value + "'; fi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "snapctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SNAP_INSTANCE_NAME", "workshop-spawner")
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
}

// Break caught: validation applied to env values but not snapctl values
// (parity gap on the snap path), for user and for a non-user key.
func TestLoadEdgeRejectsInvalidSnapctlKeys(t *testing.T) {
	t.Run("user=root", func(t *testing.T) {
		clearWSEnv(t)
		fakeSnapctl(t, "user", "root")
		_, err := Load()
		if err == nil || !strings.Contains(err.Error(), "root") {
			t.Fatalf("snapctl user=root: %v", err)
		}
	})
	t.Run("port=abc", func(t *testing.T) {
		clearWSEnv(t)
		fakeSnapctl(t, "port", "abc")
		_, err := Load()
		if err == nil || !strings.Contains(err.Error(), "port") {
			t.Fatalf("snapctl port=abc: %v", err)
		}
	})
	t.Run("spawn-root=/", func(t *testing.T) {
		clearWSEnv(t)
		fakeSnapctl(t, "spawn-root", "/")
		_, err := Load()
		if err == nil || !strings.Contains(err.Error(), "spawn-root") {
			t.Fatalf("snapctl spawn-root=/: %v", err)
		}
	})
}

// Break caught: validation rejecting valid values, or parsed values not
// landing in the Config (ParseBool/Atoi/ParseDuration results dropped).
func TestLoadEdgeValidEnvApplies(t *testing.T) {
	clearWSEnv(t)
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if u.Uid == "0" {
		t.Skip("test needs a non-root current user")
	}
	t.Setenv("WS_USER", u.Username)
	t.Setenv("WS_PORT", "9100")
	t.Setenv("WS_REFRESH_INTERVAL", "3s")
	t.Setenv("WS_GIT_ENABLED", "false")
	t.Setenv("WS_LXD_ENABLED", "true")
	t.Setenv("WS_NPM_REGISTRY", "http://registry.example.internal")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("valid env rejected: %v", err)
	}
	if cfg.Port != 9100 || cfg.RefreshInterval != 3*time.Second || cfg.GitEnabled || !cfg.LXDEnabled {
		t.Fatalf("parsed values not applied: %+v", cfg)
	}
	if cfg.NPMRegistry != "http://registry.example.internal" || cfg.User != u.Username {
		t.Fatalf("registry/user not applied: %+v", cfg)
	}
}

// Break caught: defaults drifting, or unset keys being treated as provided
// (e.g. empty string failing validation).
func TestLoadEdgeUnsetKeysKeepDefaults(t *testing.T) {
	clearWSEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 8484 || cfg.RefreshInterval != 5*time.Second || !cfg.GitEnabled || !cfg.LXDEnabled {
		t.Fatalf("defaults changed: %+v", cfg)
	}
	if cfg.NPMRegistry != "https://registry.npmjs.org" {
		t.Fatalf("default registry: %q", cfg.NPMRegistry)
	}
	if cfg.User != u.Username || cfg.SpawnRoot != u.HomeDir {
		t.Fatalf("default user/spawn-root: %q %q", cfg.User, cfg.SpawnRoot)
	}
}
