package spawn_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"workshop-spawner/internal/config"
	"workshop-spawner/internal/spawn"
)

// T5 routed minor: Validate resolves symlinks via EvalSymlinks, so the
// refusal wording must say symlinked components are refused rather than
// the inaccurate "must not traverse symlinks".
func TestValidateRefusalWording(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{SpawnRoot: root, UID: os.Getuid(), GID: os.Getgid(), Home: root}
	req := spawn.Request{Path: filepath.Join(root, "link", "proj"), Name: "dev"}
	err := spawn.Validate(cfg, req)
	if err == nil {
		t.Fatal("expected refusal for symlink escape")
	}
	if !strings.Contains(err.Error(), "symlinked components are refused") {
		t.Fatalf("inaccurate wording: %v", err)
	}
	if strings.Contains(err.Error(), "must not traverse symlinks") {
		t.Fatalf("old wording survived: %v", err)
	}
}
