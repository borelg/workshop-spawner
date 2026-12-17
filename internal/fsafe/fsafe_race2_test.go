package fsafe_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"workshop-spawner/internal/fsafe"
	"workshop-spawner/internal/squad"
)

// Independent T2 round-1 tester probe (race2). Unlike the leaf-swap race, this
// swaps the .opencode ROOT component itself between a real dir and a
// symlink->outside while squad.Install / fsafe.MkdirAll / squad.Uninstall run.
// Operations may succeed inside the real root or error, but must NEVER create,
// modify, or delete anything outside the root. The swap goroutine only ever
// touches the .opencode component (RemoveAll on a symlink unlinks the link, not
// the target), so any outside change is attributable to the code under test.

const race2Iters = 300

// race2SwapRoot flips oc between: removed -> symlink(outside) -> removed -> dir.
func race2SwapRoot(stop <-chan struct{}, done chan<- struct{}, oc, outside string) {
	defer close(done)
	for {
		select {
		case <-stop:
			return
		default:
		}
		_ = os.RemoveAll(oc)
		_ = os.Symlink(outside, oc)
		_ = os.RemoveAll(oc)
		_ = os.Mkdir(oc, 0o755)
	}
}

func race2Mkdir(t *testing.T, p string) {
	t.Helper()
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

// race2AssertOnlyMarker pins outside to exactly marker.txt=="keep".
func race2AssertOnlyMarker(t *testing.T, outside string, iter int) {
	t.Helper()
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Errorf("iter %d: read outside: %v", iter, err)
		return
	}
	if len(entries) != 1 || entries[0].Name() != "marker.txt" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("iter %d: outside dir touched: %v", iter, names)
	}
	if data, err := os.ReadFile(filepath.Join(outside, "marker.txt")); err != nil || string(data) != "keep" {
		t.Errorf("iter %d: outside marker modified: %v %q", iter, err, data)
	}
}

func race2Snapshot(outside string) map[string]string {
	m := map[string]string{}
	_ = filepath.WalkDir(outside, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(outside, p)
		if data, e := os.ReadFile(p); e == nil {
			m[rel] = string(data)
		}
		return nil
	})
	return m
}

func race2AssertUnchanged(t *testing.T, outside string, want map[string]string, iter int) {
	t.Helper()
	got := race2Snapshot(outside)
	if len(got) != len(want) {
		t.Errorf("iter %d: outside entry count %d want %d (got keys %v)", iter, len(got), len(want), race2Keys(got))
		return
	}
	for k, v := range want {
		if gv, ok := got[k]; !ok || gv != v {
			t.Errorf("iter %d: outside file %q deleted or modified", iter, k)
		}
	}
}

func race2Keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func race2CopyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, e := os.ReadFile(p)
		if e != nil {
			return e
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRace2MkdirAllRootSwap(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	outside := filepath.Join(base, "outside")
	race2Mkdir(t, proj)
	race2Mkdir(t, outside)
	if err := os.WriteFile(filepath.Join(outside, "marker.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	oc := filepath.Join(proj, ".opencode")
	race2Mkdir(t, oc)

	uid, gid := os.Getuid(), os.Getgid()
	stop := make(chan struct{})
	done := make(chan struct{})
	go race2SwapRoot(stop, done, oc, outside)

	deep := filepath.Join(oc, "deep", "deeper")
	for i := 0; i < race2Iters; i++ {
		_ = fsafe.MkdirAll(deep, uid, gid)
		race2AssertOnlyMarker(t, outside, i)
	}
	close(stop)
	<-done
	race2AssertOnlyMarker(t, outside, race2Iters)
}

func TestRace2InstallRootSwap(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	outside := filepath.Join(base, "outside")
	race2Mkdir(t, proj)
	race2Mkdir(t, outside)
	if err := os.WriteFile(filepath.Join(outside, "marker.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	oc := filepath.Join(proj, ".opencode")
	race2Mkdir(t, oc)

	uid, gid := os.Getuid(), os.Getgid()
	stop := make(chan struct{})
	done := make(chan struct{})
	go race2SwapRoot(stop, done, oc, outside)

	for i := 0; i < race2Iters; i++ {
		_, _ = squad.Install(proj, uid, gid, squad.FormatV1)
		race2AssertOnlyMarker(t, outside, i)
	}
	close(stop)
	<-done
	race2AssertOnlyMarker(t, outside, race2Iters)
}

func TestRace2UninstallRootSwap(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	outside := filepath.Join(base, "outside")
	race2Mkdir(t, proj)
	race2Mkdir(t, outside)
	if err := os.WriteFile(filepath.Join(outside, "marker.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	oc := filepath.Join(proj, ".opencode")

	uid, gid := os.Getuid(), os.Getgid()
	// Start from a valid install, then mirror it into outside (plus the marker)
	// so a buggy unlink-through-symlink would delete real, hash-matching files.
	if _, err := squad.Install(proj, uid, gid, squad.FormatV1); err != nil {
		t.Fatal(err)
	}
	race2CopyTree(t, oc, outside)
	want := race2Snapshot(outside)

	stop := make(chan struct{})
	done := make(chan struct{})
	go race2SwapRoot(stop, done, oc, outside)

	for i := 0; i < race2Iters; i++ {
		// Keep a valid install present so Uninstall exercises its delete path
		// against the swapping root rather than erroring "not installed".
		if !squad.Status(proj).Installed {
			_, _ = squad.Install(proj, uid, gid, squad.FormatV1)
		}
		_, _ = squad.Uninstall(proj)
		race2AssertUnchanged(t, outside, want, i)
	}
	close(stop)
	<-done
	race2AssertUnchanged(t, outside, want, race2Iters)
}
