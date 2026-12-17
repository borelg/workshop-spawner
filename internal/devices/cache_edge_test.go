package devices

// Independent T8 probes (tester): the 10s udev scan cache — concurrent
// coalescing, empty-result caching, and the TTL boundary. Uses the
// serialPaths/udevadmInfo seams; no real udevadm is executed.

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func edgeResetScan(t *testing.T) {
	t.Helper()
	oldPaths, oldUdev := serialPaths, udevadmInfo
	t.Cleanup(func() {
		serialPaths, udevadmInfo = oldPaths, oldUdev
		scanMu.Lock()
		scanOK, scanCache, scanAt = false, nil, time.Time{}
		scanMu.Unlock()
	})
	scanMu.Lock()
	scanOK, scanCache, scanAt = false, nil, time.Time{}
	scanMu.Unlock()
}

func edgeDevFile(t *testing.T) string {
	t.Helper()
	dev := filepath.Join(t.TempDir(), "ttyUSB0")
	if err := os.WriteFile(dev, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return dev
}

// Probe 4a: ten concurrent scans inside the TTL exec udevadm exactly once
// and all callers see the same parsed result.
func TestScanCacheCoalescesConcurrentScans(t *testing.T) {
	edgeResetScan(t)
	dev := edgeDevFile(t)
	serialPaths = func() []string { return []string{dev} }
	calls := 0
	udevadmInfo = func(ctx context.Context, path string) ([]byte, error) {
		calls++ // only reached under scanMu, serialized by Scan
		time.Sleep(50 * time.Millisecond)
		return []byte("ID_VENDOR_ID=10c4\nID_MODEL_ID=ea60\n"), nil
	}

	var wg sync.WaitGroup
	results := make([][]Serial, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = Scan(context.Background())
		}(i)
	}
	wg.Wait()

	if calls != 1 {
		t.Fatalf("10 concurrent scans: %d udevadm execs, want 1", calls)
	}
	for i, r := range results {
		if len(r) != 1 || r[0].Path != dev || r[0].VendorID != "10c4" || r[0].ProductID != "ea60" {
			t.Fatalf("caller %d result: %+v", i, r)
		}
	}
}

// Probe 4b: an empty scan is cached too (no exec storm on device-less
// hosts); a device appearing within the TTL is not re-scanned; after TTL
// expiry the next scan execs udevadm again and sees the device.
func TestScanCacheEmptyResultAndExpiry(t *testing.T) {
	edgeResetScan(t)
	dev := edgeDevFile(t)
	paths := []string(nil)
	serialPaths = func() []string { return paths }
	calls := 0
	udevadmInfo = func(ctx context.Context, path string) ([]byte, error) {
		calls++
		return []byte("ID_VENDOR_ID=abcd\nID_MODEL_ID=0001\n"), nil
	}

	if got := Scan(context.Background()); len(got) != 0 {
		t.Fatalf("first scan: %+v, want empty", got)
	}
	if got := Scan(context.Background()); len(got) != 0 || calls != 0 {
		t.Fatalf("second scan within TTL: %+v, calls=%d; empty result must be cached", got, calls)
	}

	paths = []string{dev} // device appears, still inside TTL
	if got := Scan(context.Background()); len(got) != 0 || calls != 0 {
		t.Fatalf("scan within TTL re-executed or saw new device: %+v, calls=%d", got, calls)
	}

	scanMu.Lock()
	scanAt = scanAt.Add(-11 * time.Second)
	scanMu.Unlock()
	got := Scan(context.Background())
	if calls != 1 {
		t.Fatalf("after TTL expiry: %d execs, want 1", calls)
	}
	if len(got) != 1 || got[0].Path != dev || got[0].VendorID != "abcd" {
		t.Fatalf("post-expiry scan: %+v", got)
	}
	if again := Scan(context.Background()); calls != 1 || len(again) != 1 {
		t.Fatalf("scan right after expiry re-executed: calls=%d", calls)
	}
}

// Probe 4c: TTL boundary — strictly inside 10s serves the cache; at exactly
// 10s (time.Since >= scanTTL) the scan re-executes.
func TestScanCacheTTLBoundary(t *testing.T) {
	edgeResetScan(t)
	dev := edgeDevFile(t)
	serialPaths = func() []string { return []string{dev} }
	calls := 0
	udevadmInfo = func(ctx context.Context, path string) ([]byte, error) {
		calls++
		return nil, nil
	}

	Scan(context.Background())
	if calls != 1 {
		t.Fatalf("first scan execs: %d", calls)
	}

	scanMu.Lock()
	scanAt = time.Now().Add(-9 * time.Second)
	scanMu.Unlock()
	Scan(context.Background())
	if calls != 1 {
		t.Fatalf("scan at 9s re-executed (calls=%d); TTL is 10s", calls)
	}

	scanMu.Lock()
	scanAt = time.Now().Add(-scanTTL)
	scanMu.Unlock()
	Scan(context.Background())
	if calls != 2 {
		t.Fatalf("scan at exactly TTL must re-exec, calls=%d", calls)
	}
}
