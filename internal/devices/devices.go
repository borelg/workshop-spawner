package devices

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type Serial struct {
	Path      string `json:"path"`
	ByID      string `json:"byId,omitempty"`
	Model     string `json:"model,omitempty"`
	Vendor    string `json:"vendor,omitempty"`
	VendorID  string `json:"vendorId,omitempty"`
	ProductID string `json:"productId,omitempty"`
	Major     uint32 `json:"major"`
	Minor     uint32 `json:"minor"`
}

func MajorMinor(rdev uint64) (uint32, uint32) {
	major := uint32((rdev >> 8) & 0xfff)
	minor := uint32((rdev & 0xff) | ((rdev >> 12) & 0xfff00))
	return major, minor
}

func ParseUdevProps(out string) map[string]string {
	props := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		if i := strings.Index(line, "="); i > 0 {
			props[line[:i]] = line[i+1:]
		}
	}
	return props
}

const scanTTL = 10 * time.Second

var (
	scanMu    sync.Mutex
	scanAt    time.Time
	scanCache []Serial
	scanOK    bool
)

// serialPaths and udevadmInfo are seams so tests can count udevadm execs
// without real device nodes.
var serialPaths = func() []string {
	var paths []string
	for _, pattern := range []string{"/dev/ttyUSB*", "/dev/ttyACM*"} {
		matches, _ := filepath.Glob(pattern)
		paths = append(paths, matches...)
	}
	return paths
}

var udevadmInfo = func(ctx context.Context, path string) ([]byte, error) {
	ctx2, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx2, "udevadm", "info", "-q", "property", "-n", path).Output()
}

func Scan(ctx context.Context) []Serial {
	scanMu.Lock()
	defer scanMu.Unlock()
	if scanOK && time.Since(scanAt) < scanTTL {
		return scanCache
	}
	serials := scanDevices(ctx)
	if ctx.Err() != nil {
		// A cancelled scan may be degraded; never cache it for the TTL.
		return serials
	}
	scanCache = serials
	scanAt = time.Now()
	scanOK = true
	return scanCache
}

func scanDevices(ctx context.Context) []Serial {
	paths := serialPaths()
	byID := make(map[string]string)
	if links, err := os.ReadDir("/dev/serial/by-id"); err == nil {
		for _, l := range links {
			full := filepath.Join("/dev/serial/by-id", l.Name())
			if target, err := filepath.EvalSymlinks(full); err == nil {
				byID[target] = full
			}
		}
	}
	var serials []Serial
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			continue
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			continue
		}
		major, minor := MajorMinor(uint64(st.Rdev))
		s := Serial{Path: p, ByID: byID[p], Major: major, Minor: minor}
		out, err := udevadmInfo(ctx, p)
		if err == nil {
			props := ParseUdevProps(string(out))
			s.VendorID = props["ID_VENDOR_ID"]
			s.ProductID = props["ID_MODEL_ID"]
			s.Model = props["ID_MODEL_FROM_DATABASE"]
			if s.Model == "" {
				s.Model = props["ID_MODEL"]
			}
			s.Vendor = props["ID_VENDOR_FROM_DATABASE"]
			if s.Vendor == "" {
				s.Vendor = props["ID_VENDOR"]
			}
		}
		serials = append(serials, s)
	}
	return serials
}

func IsBootSafe(dev map[string]string) bool {
	switch dev["type"] {
	case "unix-hotplug":
		return true
	case "unix-char", "unix-block":
		return dev["major"] != "" && dev["minor"] != ""
	default:
		return true
	}
}

func IsPassthrough(dev map[string]string) bool {
	switch dev["type"] {
	case "unix-char", "unix-block", "unix-hotplug", "usb":
		return true
	default:
		return false
	}
}

func HotplugDevice(vendorID, productID string, uid, gid int) map[string]string {
	dev := map[string]string{
		"type":              "unix-hotplug",
		"required":          "false",
		"ownership.inherit": "true",
		"uid":               strconv.Itoa(uid),
		"gid":               strconv.Itoa(gid),
		"mode":              "0660",
	}
	if vendorID != "" {
		dev["vendorid"] = vendorID
	}
	if productID != "" {
		dev["productid"] = productID
	}
	return dev
}

func CharDevice(source string, major, minor uint32, uid, gid int) map[string]string {
	return map[string]string{
		"type":   "unix-char",
		"source": source,
		"path":   source,
		"major":  strconv.FormatUint(uint64(major), 10),
		"minor":  strconv.FormatUint(uint64(minor), 10),
		"uid":    strconv.Itoa(uid),
		"gid":    strconv.Itoa(gid),
		"mode":   "0660",
	}
}

func MakeSafePlan(dev map[string]string, serials []Serial, uid, gid int) (map[string]string, string, error) {
	if dev["type"] != "unix-char" && dev["type"] != "unix-block" {
		return nil, "", fmt.Errorf("device type %q does not need conversion", dev["type"])
	}
	if IsBootSafe(dev) {
		return nil, "", fmt.Errorf("device is already boot-safe")
	}
	source := dev["source"]
	for _, s := range serials {
		if s.Path == source && s.VendorID != "" && s.ProductID != "" {
			return HotplugDevice(s.VendorID, s.ProductID, uid, gid), "hotplug", nil
		}
	}
	base := filepath.Base(source)
	var major uint32
	var minorStr string
	switch {
	case strings.HasPrefix(base, "ttyUSB"):
		major = 188
		minorStr = strings.TrimPrefix(base, "ttyUSB")
	case strings.HasPrefix(base, "ttyACM"):
		major = 166
		minorStr = strings.TrimPrefix(base, "ttyACM")
	default:
		return nil, "", fmt.Errorf("cannot infer major/minor for %q while the device is unplugged; plug it in and retry", source)
	}
	minor, err := strconv.ParseUint(minorStr, 10, 32)
	if err != nil {
		return nil, "", fmt.Errorf("cannot infer minor number from %q", base)
	}
	return CharDevice(source, major, uint32(minor), uid, gid), "major-minor", nil
}
