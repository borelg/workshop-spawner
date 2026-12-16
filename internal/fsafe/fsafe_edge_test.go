package fsafe_test

import (
	"os"
	"path/filepath"
	"testing"

	"workshop-spawner/internal/fsafe"
)

// Independent T2 tester probes. Fixtures deliberately use RELATIVE symlink
// targets so escapes are exercised without absolute-path assumptions.

func TestEdgeWriteFileRelativeSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(outside, "victim.txt")
	writeFile(t, victim, "precious")
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "evil.txt")
	if err := os.Symlink("../outside/victim.txt", link); err != nil {
		t.Fatal(err)
	}
	if err := fsafe.WriteFile(link, []byte("evil"), 0o644, os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("expected refusal for relative symlink escaping root")
	}
	if got := readFile(t, victim); got != "precious" {
		t.Fatalf("outside target modified: %q", got)
	}
	fi, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink was replaced by a regular file")
	}
}

func TestEdgeWriteFileDanglingSymlinkNotCreatedThrough(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(base, "outside-missing.txt")
	if err := os.Symlink("../outside-missing.txt", filepath.Join(root, "dangle.txt")); err != nil {
		t.Fatal(err)
	}
	if err := fsafe.WriteFile(filepath.Join(root, "dangle.txt"), []byte("evil"), 0o644, os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("expected refusal for dangling symlink")
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatalf("dangling target created through symlink: %v", err)
	}
}

func TestEdgeMkdirAllRelativeSymlinkIntermediate(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(outside, "marker.txt")
	writeFile(t, marker, "outside marker")
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../outside", filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	err := fsafe.MkdirAll(filepath.Join(root, "link", "deep", "deeper"), os.Getuid(), os.Getgid())
	if err == nil {
		t.Fatal("expected refusal for symlinked intermediate component")
	}
	if _, err := os.Lstat(filepath.Join(outside, "deep")); !os.IsNotExist(err) {
		t.Fatalf("dirs created outside root: %v", err)
	}
	if got := readFile(t, marker); got != "outside marker" {
		t.Fatalf("marker modified: %q", got)
	}
}

func TestEdgeMkdirAllFinalComponentSymlink(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "final")); err != nil {
		t.Fatal(err)
	}
	if err := fsafe.MkdirAll(filepath.Join(root, "final"), os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("expected refusal when final component is a symlink to a dir")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("outside dir modified: %v", entries)
	}
}

func TestEdgeRelContainedTable(t *testing.T) {
	root := "/srv/root"
	bad := []string{"../x", "a/../../x", "/abs", "/etc/passwd", "..", "a/../../../etc"}
	for _, rel := range bad {
		if got, err := fsafe.RelContained(root, rel); err == nil {
			t.Fatalf("RelContained(%q) = %q, want error", rel, got)
		}
	}
	ok := map[string]string{
		"a/b":        filepath.Join(root, "a/b"),
		"..hidden":   filepath.Join(root, "..hidden"),
		"..hidden/x": filepath.Join(root, "..hidden/x"),
		"a/..b/c":    filepath.Join(root, "a/..b/c"),
		// Plan T2 interface: error on ".." elements AFTER Clean.
		// Clean("a/./../b") == "b" (contained), so this must be accepted.
		// (Dispatch probe expected an error here; that contradicts the plan.)
		"a/./../b": filepath.Join(root, "b"),
		"a/..":     root,
	}
	for rel, want := range ok {
		got, err := fsafe.RelContained(root, rel)
		if err != nil {
			t.Fatalf("RelContained(%q): %v", rel, err)
		}
		if got != want {
			t.Fatalf("RelContained(%q) = %q, want %q", rel, got, want)
		}
	}
}

func TestEdgeCheckPathDanglingChainAndMissing(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "missing.txt"), filepath.Join(root, "dangle")); err != nil {
		t.Fatal(err)
	}
	if err := fsafe.CheckPath(filepath.Join(root, "dangle")); err == nil {
		t.Fatal("expected refusal for dangling symlink")
	}
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link2")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "link2"), filepath.Join(root, "link1")); err != nil {
		t.Fatal(err)
	}
	if err := fsafe.CheckPath(filepath.Join(root, "link1", "file.txt")); err == nil {
		t.Fatal("expected refusal for symlink chain")
	}
	if err := fsafe.CheckPath(filepath.Join(root, "no", "such", "deep", "file.txt")); err != nil {
		t.Fatalf("missing path should pass CheckPath: %v", err)
	}
}
