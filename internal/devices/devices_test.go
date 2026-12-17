package devices

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestScanCached(t *testing.T) {
	dir := t.TempDir()
	dev := filepath.Join(dir, "ttyUSB0")
	if err := os.WriteFile(dev, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	oldPaths, oldUdev := serialPaths, udevadmInfo
	t.Cleanup(func() { serialPaths, udevadmInfo = oldPaths, oldUdev })
	serialPaths = func() []string { return []string{dev} }
	calls := 0
	udevadmInfo = func(ctx context.Context, path string) ([]byte, error) {
		calls++
		return []byte("ID_VENDOR_ID=10c4\nID_MODEL_ID=ea60\n"), nil
	}
	scanMu.Lock()
	scanOK = false
	scanCache = nil
	scanAt = time.Time{}
	scanMu.Unlock()

	first := Scan(context.Background())
	second := Scan(context.Background())
	if calls != 1 {
		t.Fatalf("two scans within 10s must exec udevadm once, got %d", calls)
	}
	if len(first) != 1 || first[0].VendorID != "10c4" || first[0].ProductID != "ea60" {
		t.Fatalf("scan result: %+v", first)
	}
	if len(second) != 1 || second[0].Path != dev {
		t.Fatalf("cached scan result: %+v", second)
	}

	scanMu.Lock()
	scanAt = scanAt.Add(-11 * time.Second)
	scanMu.Unlock()
	Scan(context.Background())
	if calls != 2 {
		t.Fatalf("scan after TTL must re-exec udevadm, got %d calls", calls)
	}
}

func TestScanCancelledContextNotCached(t *testing.T) {
	edgeResetScan(t)
	dev := edgeDevFile(t)
	serialPaths = func() []string { return []string{dev} }
	calls := 0
	udevadmInfo = func(ctx context.Context, path string) ([]byte, error) {
		calls++
		return []byte("ID_VENDOR_ID=10c4\nID_MODEL_ID=ea60\n"), nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	Scan(ctx)
	if calls != 1 {
		t.Fatalf("cancelled scan execs: %d", calls)
	}
	Scan(context.Background())
	if calls != 2 {
		t.Fatalf("cancelled scan must not be cached for 10s: %d execs, want 2", calls)
	}
}

func TestMajorMinor(t *testing.T) {
	major, minor := MajorMinor(188<<8 | 0)
	if major != 188 || minor != 0 {
		t.Fatalf("got %d:%d", major, minor)
	}
	major, minor = MajorMinor(166<<8 | 3)
	if major != 166 || minor != 3 {
		t.Fatalf("got %d:%d", major, minor)
	}
}

func TestParseUdevProps(t *testing.T) {
	props := ParseUdevProps("ID_VENDOR_ID=10c4\nID_MODEL_ID=ea60\nID_MODEL=CP2102\n")
	if props["ID_VENDOR_ID"] != "10c4" || props["ID_MODEL_ID"] != "ea60" {
		t.Fatalf("props: %v", props)
	}
}

func TestIsBootSafe(t *testing.T) {
	if IsBootSafe(map[string]string{"type": "unix-char", "source": "/dev/ttyUSB0"}) {
		t.Fatal("plain unix-char must be unsafe")
	}
	if !IsBootSafe(map[string]string{"type": "unix-char", "major": "188", "minor": "0"}) {
		t.Fatal("unix-char with major/minor must be safe")
	}
	if !IsBootSafe(map[string]string{"type": "unix-hotplug"}) {
		t.Fatal("unix-hotplug must be safe")
	}
	if !IsBootSafe(map[string]string{"type": "disk"}) {
		t.Fatal("disk is not a passthrough concern")
	}
}

func TestMakeSafePlanHotplug(t *testing.T) {
	dev := map[string]string{"type": "unix-char", "source": "/dev/ttyUSB0"}
	serials := []Serial{{Path: "/dev/ttyUSB0", VendorID: "10c4", ProductID: "ea60"}}
	plan, kind, err := MakeSafePlan(dev, serials, 1000, 1000)
	if err != nil || kind != "hotplug" {
		t.Fatalf("plan: %v %v %v", plan, kind, err)
	}
	if plan["type"] != "unix-hotplug" || plan["vendorid"] != "10c4" || plan["productid"] != "ea60" {
		t.Fatalf("plan: %v", plan)
	}
	if plan["required"] != "false" || plan["uid"] != "1000" {
		t.Fatalf("plan attrs: %v", plan)
	}
}

func TestMakeSafePlanFallback(t *testing.T) {
	dev := map[string]string{"type": "unix-char", "source": "/dev/ttyUSB0"}
	plan, kind, err := MakeSafePlan(dev, nil, 1000, 1000)
	if err != nil || kind != "major-minor" {
		t.Fatalf("plan: %v %v %v", plan, kind, err)
	}
	if plan["major"] != "188" || plan["minor"] != "0" {
		t.Fatalf("plan: %v", plan)
	}
	dev = map[string]string{"type": "unix-char", "source": "/dev/ttyACM2"}
	plan, _, err = MakeSafePlan(dev, nil, 1000, 1000)
	if err != nil || plan["major"] != "166" || plan["minor"] != "2" {
		t.Fatalf("acm plan: %v %v", plan, err)
	}
	dev = map[string]string{"type": "unix-char", "source": "/dev/weird"}
	if _, _, err := MakeSafePlan(dev, nil, 1000, 1000); err == nil {
		t.Fatal("unknown source should error")
	}
	dev = map[string]string{"type": "unix-char", "source": "/dev/ttyUSB0", "major": "188", "minor": "0"}
	if _, _, err := MakeSafePlan(dev, nil, 1000, 1000); err == nil {
		t.Fatal("already-safe device should error")
	}
}

func TestIsPassthrough(t *testing.T) {
	if !IsPassthrough(map[string]string{"type": "unix-hotplug"}) {
		t.Fatal("hotplug is passthrough")
	}
	if IsPassthrough(map[string]string{"type": "disk"}) {
		t.Fatal("disk is not passthrough")
	}
	if IsPassthrough(map[string]string{"type": "proxy"}) {
		t.Fatal("proxy is not passthrough")
	}
}
