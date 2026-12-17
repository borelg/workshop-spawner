package config

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// T5 routed minor: Load must validate every PROVIDED key (env and snapctl
// paths alike) through ValidateValue, closing the WS_USER=root parity gap.
// Unset keys keep their defaults.

func TestLoadRejectsRootUserFromEnv(t *testing.T) {
	t.Setenv("WS_USER", "root")
	_, err := Load()
	if err == nil {
		t.Fatal("Load accepted WS_USER=root")
	}
	if !strings.Contains(err.Error(), "root") {
		t.Fatalf("error should name root: %v", err)
	}
}

func TestLoadRejectsRootSpawnRootFromEnv(t *testing.T) {
	t.Setenv("WS_SPAWN_ROOT", "/")
	_, err := Load()
	if err == nil {
		t.Fatal("Load accepted WS_SPAWN_ROOT=/")
	}
	if !strings.Contains(err.Error(), "spawn-root") {
		t.Fatalf("error should name spawn-root: %v", err)
	}
}

func TestLoadRejectsBadBoolFromEnv(t *testing.T) {
	t.Setenv("WS_GIT_ENABLED", "maybe")
	if _, err := Load(); err == nil {
		t.Fatal("Load accepted WS_GIT_ENABLED=maybe")
	}
}

func TestLoadRejectsRootUserFromSnapctl(t *testing.T) {
	binDir := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = get ] && [ \"$2\" = user ]; then echo root; fi\nexit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "snapctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SNAP_INSTANCE_NAME", "workshop-spawner")
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	t.Setenv("WS_USER", "")
	_, err := Load()
	if err == nil {
		t.Fatal("Load accepted snapctl user=root")
	}
	if !strings.Contains(err.Error(), "root") {
		t.Fatalf("error should name root: %v", err)
	}
}

func TestLoadKeepsDefaultsForUnsetKeys(t *testing.T) {
	for _, k := range []string{
		"WS_USER", "WS_SPAWN_ROOT", "WS_OPENCODE_CONFIG_DIR", "WS_GIT_ENABLED",
		"WS_LXD_ENABLED", "WS_PORT", "WS_REFRESH_INTERVAL", "WS_LXD_PROJECT",
		"WS_NPM_REGISTRY", "WS_AUTH_TOKEN", "WS_LXD_SOCKET", "WS_WORKSHOP_SOCKET",
	} {
		t.Setenv(k, "")
	}
	t.Setenv("SNAP_INSTANCE_NAME", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.User != u.Username {
		t.Fatalf("default user: got %q, want %q", cfg.User, u.Username)
	}
	if cfg.Port != 8484 || cfg.RefreshInterval != 5*time.Second || !cfg.GitEnabled || !cfg.LXDEnabled {
		t.Fatalf("defaults changed: %+v", cfg)
	}
	if cfg.SpawnRoot != u.HomeDir {
		t.Fatalf("default spawn root: got %q, want %q", cfg.SpawnRoot, u.HomeDir)
	}
}
