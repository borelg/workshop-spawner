package squad_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"workshop-spawner/internal/squad"
)

// Independent T5 routed-minor probe (tester). Actual contract read from
// squad.go: Uninstall with no manifest reports the clean "not installed"
// error (readManifest), while files listed in the manifest that already
// vanished (ENOENT) are skipped, and the final manifest Remove tolerates
// ENOENT. A raw ENOENT failure or a panic on the second call is the bug.

// Break caught: second uninstall crashing or returning a raw ENOENT
// instead of the clean not-installed contract; first uninstall failing to
// remove the manifest.
func TestUninstallEdgeTwiceSecondReportsNotInstalled(t *testing.T) {
	dir := t.TempDir()
	install(t, dir, squad.FormatV1)
	root := filepath.Join(dir, ".opencode")
	mpath := filepath.Join(root, squad.ManifestRel)

	res1, err := squad.Uninstall(dir)
	if err != nil {
		t.Fatalf("first uninstall: %v", err)
	}
	if res1.Removed == 0 {
		t.Fatalf("first uninstall removed nothing: %+v", res1)
	}
	if _, err := os.Stat(mpath); !os.IsNotExist(err) {
		t.Fatalf("manifest survived first uninstall: %v", err)
	}

	res2, err := squad.Uninstall(dir)
	if err == nil {
		t.Fatalf("second uninstall succeeded unexpectedly: %+v (contract is the clean not-installed error)", res2)
	}
	if !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("second uninstall must report not-installed cleanly, got: %v", err)
	}
	if strings.Contains(err.Error(), "no such file") {
		t.Fatalf("raw ENOENT leaked to caller: %v", err)
	}
}

// Break caught: the file loop aborting on ENOENT for a manifest-listed
// file that already vanished (idempotency at file level), leaving the
// rest of the bundle and the manifest behind.
func TestUninstallEdgeSkipsAlreadyGoneFiles(t *testing.T) {
	dir := t.TempDir()
	install(t, dir, squad.FormatV1)
	root := filepath.Join(dir, ".opencode")
	mpath := filepath.Join(root, squad.ManifestRel)
	var m squad.Manifest
	if err := json.Unmarshal([]byte(read(t, mpath)), &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Files) < 2 {
		t.Fatalf("manifest too small to probe: %d files", len(m.Files))
	}
	var victim string
	for rel := range m.Files {
		victim = rel
		break
	}
	if err := os.Remove(filepath.Join(root, victim)); err != nil {
		t.Fatal(err)
	}
	res, err := squad.Uninstall(dir)
	if err != nil {
		t.Fatalf("uninstall with one file already gone: %v", err)
	}
	if res.Removed != len(m.Files)-1 {
		t.Fatalf("removed %d, want %d (gone file skipped, rest removed)", res.Removed, len(m.Files)-1)
	}
	if _, err := os.Stat(mpath); !os.IsNotExist(err) {
		t.Fatalf("manifest survived: %v", err)
	}
}
