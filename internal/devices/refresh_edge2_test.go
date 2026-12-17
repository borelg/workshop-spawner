package devices

// Independent round-2 probe (tester): a scan under a cancelled context must
// not populate the 10s cache. The next fresh scan re-execs udevadm (2 seam
// execs total), returns the complete result, and THAT result is cached.
// The udevadm seam honors ctx like exec.CommandContext would, so the
// cancelled scan is observably degraded (no vendor/product ids).

import (
	"context"
	"testing"
)

func TestScanCancelledContextNotCachedEdge2(t *testing.T) {
	edgeResetScan(t)
	dev := edgeDevFile(t)
	serialPaths = func() []string { return []string{dev} }
	calls := 0
	udevadmInfo = func(ctx context.Context, path string) ([]byte, error) {
		calls++ // only reached under scanMu, serialized by Scan
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return []byte("ID_VENDOR_ID=10c4\nID_MODEL_ID=ea60\n"), nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	degraded := Scan(ctx)
	if calls != 1 {
		t.Fatalf("cancelled scan seam execs = %d, want 1", calls)
	}
	if len(degraded) != 1 || degraded[0].Path != dev || degraded[0].VendorID != "" {
		t.Fatalf("cancelled scan should be degraded (udevadm refused): %+v", degraded)
	}

	fresh := Scan(context.Background())
	if calls != 2 {
		t.Fatalf("cancelled scan was cached for the TTL: %d execs after fresh scan, want 2", calls)
	}
	if len(fresh) != 1 || fresh[0].VendorID != "10c4" || fresh[0].ProductID != "ea60" {
		t.Fatalf("fresh scan served the degraded cancelled result: %+v", fresh)
	}

	if again := Scan(context.Background()); calls != 2 || len(again) != 1 || again[0].VendorID != "10c4" {
		t.Fatalf("fresh result not cached: calls=%d, result=%+v", calls, again)
	}
}
