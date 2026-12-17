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
	"time"

	"workshop-spawner/internal/squad"
)

// T5 routed minor: the final manifest Remove must tolerate ENOENT. The
// manifest cannot list itself (its hash would be a fixed point), so the
// realistic trigger is the manifest vanishing mid-uninstall. The manifest
// is padded with many hash-matching files to widen the file-loop window;
// a second goroutine deletes the manifest once the loop is underway.
// Acceptable outcomes: success, or the clean "not installed" error when the
// deleter wins before readManifest. A raw ENOENT failure is the bug.
func TestUninstallToleratesManifestRemovedMidway(t *testing.T) {
	for round := 0; round < 5; round++ {
		dir := t.TempDir()
		install(t, dir, squad.FormatV1)
		root := filepath.Join(dir, ".opencode")
		mpath := filepath.Join(root, squad.ManifestRel)
		var m squad.Manifest
		if err := json.Unmarshal([]byte(read(t, mpath)), &m); err != nil {
			t.Fatal(err)
		}
		padDir := filepath.Join(root, "pad")
		if err := os.MkdirAll(padDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 500; i++ {
			rel := fmt.Sprintf("pad/f%d", i)
			data := []byte(fmt.Sprintf("pad file %d\n", i))
			if err := os.WriteFile(filepath.Join(root, rel), data, 0o644); err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(data)
			m.Files[rel] = hex.EncodeToString(sum[:])
		}
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mpath, data, 0o644); err != nil {
			t.Fatal(err)
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		var uninstallErr error
		go func() {
			defer wg.Done()
			<-start
			_, uninstallErr = squad.Uninstall(dir)
		}()
		go func() {
			defer wg.Done()
			<-start
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				entries, err := os.ReadDir(padDir)
				if err != nil || len(entries) < 500 {
					break
				}
			}
			os.Remove(mpath)
		}()
		close(start)
		wg.Wait()

		if uninstallErr != nil && !strings.Contains(uninstallErr.Error(), "not installed") {
			t.Fatalf("round %d: uninstall failed when manifest vanished: %v", round, uninstallErr)
		}
		if _, err := os.Stat(mpath); !os.IsNotExist(err) {
			t.Fatalf("round %d: manifest survived: %v", round, err)
		}
	}
}
