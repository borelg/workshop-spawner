package fsafe_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"workshop-spawner/internal/fsafe"
)

func owner(t *testing.T, path string) (int, int) {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("no stat_t for %s", path)
	}
	return int(st.Uid), int(st.Gid)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestWriteFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sub, "file.txt")
	uid, gid := os.Getuid(), os.Getgid()
	if err := fsafe.WriteFile(path, []byte("hello"), 0o644, uid, gid); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != "hello" {
		t.Fatalf("content: %q", got)
	}
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o644 {
		t.Fatalf("mode: %v", fi.Mode().Perm())
	}
	if u, g := owner(t, path); u != uid || g != gid {
		t.Fatalf("owner: %d/%d want %d/%d", u, g, uid, gid)
	}
	if err := fsafe.WriteFile(path, []byte("world"), 0o600, uid, gid); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != "world" {
		t.Fatalf("overwrite content: %q", got)
	}
	fi, _ = os.Lstat(path)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("overwrite mode: %v", fi.Mode().Perm())
	}
}

func TestWriteFileRefusesSymlinkTarget(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside.txt")
	writeFile(t, outside, "outside marker")
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "target.txt")
	if err := os.Symlink(outside, target); err != nil {
		t.Fatal(err)
	}
	if err := fsafe.WriteFile(target, []byte("evil"), 0o644, os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("expected refusal for symlinked target")
	}
	if got := readFile(t, outside); got != "outside marker" {
		t.Fatalf("symlink target modified: %q", got)
	}
}

func TestWriteFileRefusesSymlinkedIntermediate(t *testing.T) {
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
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := fsafe.WriteFile(filepath.Join(root, "link", "file.txt"), []byte("evil"), 0o644, os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("expected refusal for symlinked intermediate dir")
	}
	if got := readFile(t, marker); got != "outside marker" {
		t.Fatalf("marker modified: %q", got)
	}
	if _, err := os.Stat(filepath.Join(outside, "file.txt")); err == nil {
		t.Fatal("file created inside symlinked dir")
	}
}

func TestWriteFileRefusesDanglingSymlink(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(base, "missing.txt")
	target := filepath.Join(root, "target.txt")
	if err := os.Symlink(missing, target); err != nil {
		t.Fatal(err)
	}
	if err := fsafe.WriteFile(target, []byte("evil"), 0o644, os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("expected refusal for dangling symlink")
	}
	if _, err := os.Stat(missing); err == nil {
		t.Fatal("dangling symlink target created")
	}
}

func TestMkdirAllRoundTrip(t *testing.T) {
	dir := t.TempDir()
	uid, gid := os.Getuid(), os.Getgid()
	nested := filepath.Join(dir, "a", "b", "c")
	if err := fsafe.MkdirAll(nested, uid, gid); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(dir, "a"), filepath.Join(dir, "a", "b"), nested} {
		fi, err := os.Lstat(d)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.IsDir() {
			t.Fatalf("%s not a dir", d)
		}
		if fi.Mode().Perm() != 0o755 {
			t.Fatalf("%s mode: %v", d, fi.Mode().Perm())
		}
		if u, g := owner(t, d); u != uid || g != gid {
			t.Fatalf("%s owner: %d/%d want %d/%d", d, u, g, uid, gid)
		}
	}
	if err := fsafe.MkdirAll(nested, uid, gid); err != nil {
		t.Fatalf("idempotent: %v", err)
	}
}

func TestMkdirAllRefusesSymlinkComponent(t *testing.T) {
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
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := fsafe.MkdirAll(filepath.Join(root, "link", "sub"), os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("expected refusal for symlinked component")
	}
	if _, err := os.Stat(filepath.Join(outside, "sub")); err == nil {
		t.Fatal("dir created inside symlinked target")
	}
	if got := readFile(t, marker); got != "outside marker" {
		t.Fatalf("marker modified: %q", got)
	}
}

func TestMkdirAllRefusesFileComponent(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file.txt")
	writeFile(t, file, "data")
	if err := fsafe.MkdirAll(filepath.Join(file, "sub"), os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("expected refusal for non-directory component")
	}
}

func TestRelContained(t *testing.T) {
	root := "/srv/root"
	ok := map[string]string{
		"a/b":      "/srv/root/a/b",
		"a/../b":   "/srv/root/b",
		"file.txt": "/srv/root/file.txt",
		".":        "/srv/root",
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
	bad := []string{"../x", "a/../../x", "/etc/passwd", "..", "a/../../../etc"}
	for _, rel := range bad {
		if _, err := fsafe.RelContained(root, rel); err == nil {
			t.Fatalf("RelContained(%q): expected error", rel)
		}
	}
}

func TestCheckPath(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "file.txt"), "data")
	if err := fsafe.CheckPath(filepath.Join(root, "file.txt")); err != nil {
		t.Fatalf("real path: %v", err)
	}
	if err := fsafe.CheckPath(filepath.Join(root, "missing.txt")); err != nil {
		t.Fatalf("missing path: %v", err)
	}
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := fsafe.CheckPath(filepath.Join(root, "link")); err == nil {
		t.Fatal("expected refusal for symlink")
	}
	if err := fsafe.CheckPath(filepath.Join(root, "link", "file.txt")); err == nil {
		t.Fatal("expected refusal for symlinked intermediate")
	}
}

func TestWriteFileRefusesHardlinkWithoutTruncating(t *testing.T) {
	dir := t.TempDir()
	victim := filepath.Join(dir, "victim")
	if err := os.WriteFile(victim, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "planted")
	if err := os.Link(victim, link); err != nil {
		t.Skipf("hardlinks unavailable: %v", err)
	}
	if err := fsafe.WriteFile(link, []byte("pwned"), 0o644, os.Getuid(), os.Getgid()); err == nil {
		t.Fatal("write through a hardlink must be refused")
	}
	if got, _ := os.ReadFile(victim); string(got) != "precious" {
		t.Fatalf("hardlinked target was modified: %q", got)
	}
}

func TestWriteFileRefusesFIFOWithoutBlocking(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- fsafe.WriteFile(fifo, []byte("x"), 0o644, os.Getuid(), os.Getgid()) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("write to a FIFO must be refused")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("WriteFile blocked on a FIFO")
	}
}

func TestWriteFileOverwritesRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	os.WriteFile(path, []byte("a much longer original body"), 0o600)
	if err := fsafe.WriteFile(path, []byte("short"), 0o644, os.Getuid(), os.Getgid()); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "short" {
		t.Fatalf("content = %q, want truncated overwrite", got)
	}
}
