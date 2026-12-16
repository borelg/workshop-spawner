package fsafe_test

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"workshop-spawner/internal/fsafe"
)

// TestRaceSymlinkSwap exercises the TOCTOU window between validating a path and
// acting on it: a hostile workshop swaps a project subdir between a real dir and
// a symlink-to-outside while root-owned writes run. Operations may succeed inside
// the real root or error, but must NEVER create or modify anything outside root.
func TestRaceSymlinkSwap(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{root, outside} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	marker := filepath.Join(outside, "marker.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	uid, gid := os.Getuid(), os.Getgid()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.RemoveAll(sub)
			_ = os.Symlink(outside, sub)
			_ = os.RemoveAll(sub)
			_ = os.Mkdir(sub, 0o755)
		}
	}()

	checkOutside := func(iter int) {
		entries, err := os.ReadDir(outside)
		if err != nil {
			t.Errorf("iter %d: read outside: %v", iter, err)
			return
		}
		if len(entries) != 1 || entries[0].Name() != "marker.txt" {
			t.Errorf("iter %d: outside dir touched: %v", iter, entries)
		}
		if data, err := os.ReadFile(marker); err != nil || string(data) != "keep" {
			t.Errorf("iter %d: outside marker modified: %v %q", iter, err, data)
		}
	}

	const n = 200
	for i := 0; i < n; i++ {
		_ = fsafe.WriteFile(filepath.Join(sub, "file.txt"), []byte("data"), 0o644, uid, gid)
		_ = fsafe.MkdirAll(filepath.Join(sub, "deep"), uid, gid)
		checkOutside(i)
	}
	close(stop)
	wg.Wait()
	checkOutside(n)
}
