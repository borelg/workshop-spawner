package squad_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"workshop-spawner/internal/config"
	"workshop-spawner/internal/oc"
	"workshop-spawner/internal/spawn"
	"workshop-spawner/internal/squad"
)

// Independent T2 tester probes for squad confinement, spawn.Validate and
// oc.Save symlink safety. spawn/oc probes live here per dispatch file scope.

func hashOf(t *testing.T, data []byte) string {
	t.Helper()
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func editManifest(t *testing.T, proj string, fn func(m *squad.Manifest)) {
	t.Helper()
	mpath := filepath.Join(proj, ".opencode", squad.ManifestRel)
	var m squad.Manifest
	if err := json.Unmarshal([]byte(read(t, mpath)), &m); err != nil {
		t.Fatal(err)
	}
	fn(&m)
	data, err := json.Marshal(&m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mpath, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEdgeInstallSymlinkedAgentDir(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target string // relative to proj/.opencode
	}{
		{"absolute", ""},
		{"relative", "../../outside"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			proj := filepath.Join(base, "proj")
			if err := os.Mkdir(proj, 0o755); err != nil {
				t.Fatal(err)
			}
			outside := filepath.Join(base, "outside")
			if err := os.Mkdir(outside, 0o755); err != nil {
				t.Fatal(err)
			}
			sentinel := filepath.Join(outside, "sentinel.txt")
			if err := os.WriteFile(sentinel, []byte("keep"), 0o644); err != nil {
				t.Fatal(err)
			}
			ocDir := filepath.Join(proj, ".opencode")
			if err := os.Mkdir(ocDir, 0o755); err != nil {
				t.Fatal(err)
			}
			target := tc.target
			if target == "" {
				target = outside
			}
			if err := os.Symlink(target, filepath.Join(ocDir, "agent")); err != nil {
				t.Fatal(err)
			}
			if _, err := squad.Install(proj, os.Getuid(), os.Getgid(), squad.FormatV1); err == nil {
				t.Fatal("expected refusal for symlinked agent dir")
			}
			if got := read(t, sentinel); got != "keep" {
				t.Fatalf("sentinel modified: %q", got)
			}
			entries, err := os.ReadDir(outside)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != "sentinel.txt" {
				t.Fatalf("outside dir touched: %v", entries)
			}
			if _, err := os.Lstat(filepath.Join(ocDir, squad.ManifestRel)); !os.IsNotExist(err) {
				t.Fatalf("manifest written despite refusal: %v", err)
			}
		})
	}
}

func TestEdgeInstallSymlinkedOpencodeRoot(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../outside", filepath.Join(proj, ".opencode")); err != nil {
		t.Fatal(err)
	}
	if _, err := squad.Install(proj, os.Getuid(), os.Getgid(), squad.FormatV1); err == nil {
		t.Fatal("expected refusal for symlinked .opencode root")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("outside dir touched: %v", entries)
	}
}

func TestEdgeUninstallTraversalHashMatch(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	install(t, proj, squad.FormatV1)
	victim := filepath.Join(base, "victim.txt")
	content := []byte("precious")
	if err := os.WriteFile(victim, content, 0o644); err != nil {
		t.Fatal(err)
	}
	editManifest(t, proj, func(m *squad.Manifest) {
		m.Files["../../victim.txt"] = hashOf(t, content)
	})
	_, err := squad.Uninstall(proj)
	if err == nil {
		t.Fatal("expected whole uninstall refused for traversal key")
	}
	if !strings.Contains(err.Error(), "../../victim.txt") {
		t.Fatalf("error should name invalid key: %v", err)
	}
	if got := read(t, victim); got != "precious" {
		t.Fatal("victim deleted or modified")
	}
	// Fail-closed: nothing may be deleted before the refusal.
	if _, err := os.Stat(filepath.Join(proj, ".opencode", "agent", "critic.md")); err != nil {
		t.Fatalf("owned file deleted despite refusal: %v", err)
	}
	if _, err := os.Stat(filepath.Join(proj, ".opencode", squad.ManifestRel)); err != nil {
		t.Fatalf("manifest deleted despite refusal: %v", err)
	}
}

func TestEdgeUninstallAbsoluteKey(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	install(t, proj, squad.FormatV1)
	victim := filepath.Join(base, "victim.txt")
	content := []byte("precious")
	if err := os.WriteFile(victim, content, 0o644); err != nil {
		t.Fatal(err)
	}
	editManifest(t, proj, func(m *squad.Manifest) {
		m.Files[victim] = hashOf(t, content) // absolute path key
	})
	if _, err := squad.Uninstall(proj); err == nil {
		t.Fatal("expected refusal for absolute manifest key")
	}
	if got := read(t, victim); got != "precious" {
		t.Fatal("victim deleted or modified")
	}
}

func TestEdgeUninstallKeyThroughSymlinkedDir(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	install(t, proj, squad.FormatV1)
	skills := filepath.Join(proj, ".opencode", "skills")
	skillFile := filepath.Join(skills, "coding-squad", "SKILL.md")
	data := read(t, skillFile) // hash matches manifest entry
	if err := os.RemoveAll(skills); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(filepath.Join(outside, "coding-squad"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "coding-squad", "SKILL.md"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, skills); err != nil {
		t.Fatal(err)
	}
	if _, err := squad.Uninstall(proj); err == nil {
		t.Fatal("expected refusal for manifest key through symlinked dir")
	}
	if got := read(t, filepath.Join(outside, "coding-squad", "SKILL.md")); got != data {
		t.Fatal("outside file deleted or modified through symlink")
	}
	if _, err := os.Stat(filepath.Join(proj, ".opencode", "agent", "critic.md")); err != nil {
		t.Fatalf("owned file deleted despite refusal: %v", err)
	}
}

func TestEdgeUninstallSymlinkedOpencodeRoot(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	install(t, proj, squad.FormatV1)
	stash := filepath.Join(base, "stash")
	if err := os.Rename(filepath.Join(proj, ".opencode"), stash); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../stash", filepath.Join(proj, ".opencode")); err != nil {
		t.Fatal(err)
	}
	if _, err := squad.Uninstall(proj); err == nil {
		t.Fatal("expected refusal when .opencode root is a symlink")
	}
	if _, err := os.Stat(filepath.Join(stash, "agent", "critic.md")); err != nil {
		t.Fatalf("file deleted through symlinked root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stash, squad.ManifestRel)); err != nil {
		t.Fatalf("manifest deleted through symlinked root: %v", err)
	}
}

func TestEdgeRoundTripAndModifiedKept(t *testing.T) {
	t.Run("clean", func(t *testing.T) {
		dir := t.TempDir()
		res := install(t, dir, squad.FormatV1)
		out, err := squad.Uninstall(dir)
		if err != nil {
			t.Fatal(err)
		}
		if out.Removed != res.Written || len(out.Kept) != 0 {
			t.Fatalf("round trip: written=%d removed=%d kept=%v", res.Written, out.Removed, out.Kept)
		}
		if squad.Status(dir).Installed {
			t.Fatal("status still installed")
		}
		if _, err := squad.Uninstall(dir); err == nil {
			t.Fatal("second uninstall must fail (not installed)")
		}
	})
	t.Run("modified-owned-file-kept", func(t *testing.T) {
		dir := t.TempDir()
		res := install(t, dir, squad.FormatV1)
		critic := filepath.Join(dir, ".opencode", "agent", "critic.md")
		if err := os.WriteFile(critic, []byte("user edits"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := squad.Uninstall(dir)
		if err != nil {
			t.Fatal(err)
		}
		if out.Removed != res.Written-1 || len(out.Kept) != 1 || out.Kept[0] != "agent/critic.md" {
			t.Fatalf("result: %+v (written=%d)", out, res.Written)
		}
		if got := read(t, critic); got != "user edits" {
			t.Fatal("user-modified owned file removed")
		}
	})
}

func TestEdgeSpawnValidateParentSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{root, outside} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{SpawnRoot: root, UID: os.Getuid(), GID: os.Getgid(), Home: root}
	for _, path := range []string{
		filepath.Join(root, "link", "proj"), // missing leaf under escaping parent
		filepath.Join(root, "link"),         // the symlink itself
	} {
		if err := spawn.Validate(cfg, spawn.Request{Path: path, Name: "dev"}); err == nil {
			t.Fatalf("expected rejection for symlink escape: %s", path)
		}
	}
	// Positive control: a real contained path must still validate.
	if err := spawn.Validate(cfg, spawn.Request{Path: filepath.Join(root, "real", "proj"), Name: "dev"}); err != nil {
		t.Fatalf("contained path rejected: %v", err)
	}
	// Prepare must not write outside through the escaping parent either.
	req := spawn.Request{Path: filepath.Join(root, "link", "proj"), Name: "dev"}
	if _, err := spawn.Prepare(cfg, req); err == nil {
		t.Fatal("expected Prepare refusal for symlink escape")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("outside dir written: %v", entries)
	}
}

func TestEdgeOcSaveSymlinkedConfig(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "central")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside.json")
	if err := os.WriteFile(outside, []byte(`{"marker":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "opencode.json")); err != nil {
		t.Fatal(err)
	}
	store := oc.NewStore(dir, os.Getuid(), os.Getgid())
	if err := store.Save([]byte(`{"provider":{}}`)); err == nil {
		t.Fatal("expected refusal for symlinked config path")
	}
	if got := read(t, outside); got != `{"marker":true}` {
		t.Fatalf("symlink target modified: %q", got)
	}
	for _, suffix := range []string{".bak", ".tmp"} {
		if _, err := os.Lstat(filepath.Join(dir, "opencode.json"+suffix)); !os.IsNotExist(err) {
			t.Fatalf("backup/tmp created from symlinked content: %v", err)
		}
	}
}

func TestEdgeOcSaveDanglingConfigSymlink(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "central")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(base, "missing.json")
	if err := os.Symlink(missing, filepath.Join(dir, "opencode.json")); err != nil {
		t.Fatal(err)
	}
	store := oc.NewStore(dir, os.Getuid(), os.Getgid())
	if err := store.Save([]byte(`{"provider":{}}`)); err == nil {
		t.Fatal("expected refusal for dangling config symlink")
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatalf("dangling target created: %v", err)
	}
}

func TestEdgeOcSaveSymlinkedBak(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "central")
	store := oc.NewStore(dir, os.Getuid(), os.Getgid())
	first := `{"provider":{"a":{}}}`
	if err := store.Save([]byte(first)); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside-bak.json")
	if err := os.WriteFile(outside, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(store.Path() + ".bak"); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, store.Path()+".bak"); err != nil {
		t.Fatal(err)
	}
	if err := store.Save([]byte(`{"provider":{"b":{}}}`)); err == nil {
		t.Fatal("expected refusal for symlinked .bak path")
	}
	if got := read(t, outside); got != "precious" {
		t.Fatalf("bak symlink target modified: %q", got)
	}
	if got := read(t, store.Path()); got != first {
		t.Fatalf("config changed despite failed save: %q", got)
	}
}

func TestEdgeConcurrentInstallUninstall(t *testing.T) {
	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dir := t.TempDir()
			if _, err := squad.Install(dir, os.Getuid(), os.Getgid(), squad.FormatV1); err != nil {
				errs <- fmt.Errorf("install: %w", err)
				return
			}
			if _, err := squad.Uninstall(dir); err != nil {
				errs <- fmt.Errorf("uninstall: %w", err)
				return
			}
			if squad.Status(dir).Installed {
				errs <- fmt.Errorf("still installed after uninstall")
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
