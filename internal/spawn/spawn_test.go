package spawn_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"workshop-spawner/internal/config"
	"workshop-spawner/internal/spawn"
)

func testConfig(t *testing.T) config.Config {
	t.Helper()
	home := t.TempDir()
	return config.Config{
		SpawnRoot: home,
		UID:       os.Getuid(),
		GID:       os.Getgid(),
		Home:      home,
	}
}

func TestValidate(t *testing.T) {
	cfg := testConfig(t)
	good := spawn.Request{Path: filepath.Join(cfg.SpawnRoot, "proj"), Name: "dev", Base: "ubuntu@24.04",
		SDKs: []spawn.SDKRef{{Name: "opencode"}, {Name: "go", Channel: "1.27/stable"}}}
	if err := spawn.Validate(cfg, good); err != nil {
		t.Fatal(err)
	}
	bad := []spawn.Request{
		{Path: good.Path, Name: "Bad Name"},
		{Path: good.Path, Name: "-leading"},
		{Path: "relative/path", Name: "dev"},
		{Path: "/etc/evil", Name: "dev"},
		{Path: filepath.Join(cfg.SpawnRoot, "..", "escape"), Name: "dev"},
		{Path: good.Path, Name: "dev", Base: "ubuntu; rm -rf"},
		{Path: good.Path, Name: "dev", SDKs: []spawn.SDKRef{{Name: "bad sdk"}}},
		{Path: good.Path, Name: "dev", SDKs: []spawn.SDKRef{{Name: "go", Channel: "bad channel!"}}},
	}
	for i, req := range bad {
		if err := spawn.Validate(cfg, req); err == nil {
			t.Fatalf("case %d: expected error for %+v", i, req)
		}
	}
}

func TestRenderYAML(t *testing.T) {
	req := spawn.Request{Name: "dev", SDKs: []spawn.SDKRef{{Name: "opencode"}, {Name: "go", Channel: "1.27/stable"}}}
	out := spawn.RenderYAML(req)
	expected := "name: dev\nbase: ubuntu@24.04\nsdks:\n  - name: opencode\n  - name: go\n    channel: 1.27/stable\n"
	if out != expected {
		t.Fatalf("yaml:\n%s", out)
	}
	empty := spawn.RenderYAML(spawn.Request{Name: "x"})
	if !strings.Contains(empty, "sdks: []") {
		t.Fatalf("empty yaml: %s", empty)
	}
}

func TestPrepare(t *testing.T) {
	cfg := testConfig(t)
	dir := filepath.Join(cfg.SpawnRoot, "proj")
	req := spawn.Request{Path: dir, Name: "dev", SDKs: []spawn.SDKRef{{Name: "opencode"}}}
	defPath, err := spawn.Prepare(cfg, req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(defPath)
	if err != nil || !strings.Contains(string(data), "name: dev") {
		t.Fatalf("definition: %v %s", err, data)
	}
	gi, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if err != nil || strings.TrimSpace(string(gi)) != ".workshop.lock" {
		t.Fatalf("gitignore: %v %s", err, gi)
	}
	if _, err := spawn.Prepare(cfg, req); err == nil {
		t.Fatal("expected overwrite protection")
	}
	req.Overwrite = true
	if _, err := spawn.Prepare(cfg, req); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	gi, _ = os.ReadFile(filepath.Join(dir, ".gitignore"))
	if strings.Count(string(gi), ".workshop.lock") != 1 {
		t.Fatalf("gitignore duplicated: %s", gi)
	}
}

func TestPrepareExistingGitignore(t *testing.T) {
	cfg := testConfig(t)
	dir := filepath.Join(cfg.SpawnRoot, "proj")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("node_modules\n.workshop.lock\n"), 0o644)
	req := spawn.Request{Path: dir, Name: "dev"}
	if _, err := spawn.Prepare(cfg, req); err != nil {
		t.Fatal(err)
	}
	gi, _ := os.ReadFile(filepath.Join(dir, ".gitignore"))
	if strings.Count(string(gi), ".workshop.lock") != 1 {
		t.Fatalf("gitignore: %s", gi)
	}
}

func TestValidateSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{SpawnRoot: root, UID: os.Getuid(), GID: os.Getgid(), Home: root}
	if err := os.Symlink(outside, filepath.Join(root, "evil")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		filepath.Join(root, "evil"),
		filepath.Join(root, "evil", "sub"),
		filepath.Join(root, "link", "proj"),
	} {
		req := spawn.Request{Path: path, Name: "dev"}
		if err := spawn.Validate(cfg, req); err == nil {
			t.Fatalf("expected rejection for symlink escape: %s", path)
		}
	}
}

func TestPrepareRefusesSymlinkedProjectDir(t *testing.T) {
	cfg := testConfig(t)
	real := filepath.Join(cfg.SpawnRoot, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(cfg.SpawnRoot, "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	req := spawn.Request{Path: alias, Name: "dev", Overwrite: true}
	if _, err := spawn.Prepare(cfg, req); err == nil {
		t.Fatal("expected refusal for symlinked project dir")
	}
	if _, err := os.Stat(filepath.Join(real, "workshop.yaml")); err == nil {
		t.Fatal("definition written through symlinked project dir")
	}
}

func TestPrepareRefusesSymlinkedDefinition(t *testing.T) {
	cfg := testConfig(t)
	dir := filepath.Join(cfg.SpawnRoot, "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(cfg.SpawnRoot, "outside.md")
	if err := os.WriteFile(outside, []byte("marker"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "workshop.yaml")); err != nil {
		t.Fatal(err)
	}
	req := spawn.Request{Path: dir, Name: "dev", Overwrite: true}
	if _, err := spawn.Prepare(cfg, req); err == nil {
		t.Fatal("expected refusal for symlinked definition file")
	}
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "marker" {
		t.Fatalf("marker overwritten: %v %s", err, data)
	}
}
