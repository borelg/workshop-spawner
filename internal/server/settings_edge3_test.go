package server_test

// Independent tester probes for T4 fix round 2 (35ee08a + b998b7c on 0d236ca):
//  1. PUT {} outside a snap must be a 200 no-op: the empty-map check must
//     run BEFORE the inSnap gate in config.SetAll. Outside-snap mode is
//     confirmed through the GET /api/settings read seam (inSnap=false),
//     and a fake snapctl stays on PATH so any stray invocation is caught.
//  2. config.SetAll must hand snapctl exact argv elements: an auth-token
//     value with spaces, single/double quotes or an embedded newline must
//     arrive element-for-element unaltered (no shell-quoting layer).
//     Asserted via a NUL-separated "$@" log, one byte per call in a count
//     log so newline values cannot inflate the invocation count.
//  3. PUT {} inside a snap must be 200 with ZERO snapctl invocations.
//
// The fake snapctl helper is self-contained (does not reuse fakeSnapctlFull)
// so this file also compiles against the pre-fix 0d236ca scratch tree for
// the mutation check, where probe 1 must FAIL.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"workshop-spawner/internal/config"
)

// edge3Snapctl installs a fake snapctl logging each invocation three ways:
// "$*" lines (raw), NUL-separated "$@" (argv), one 'x' byte per call (count).
// Sets SNAP_INSTANCE_NAME so inSnap() is true; callers may override after.
func edge3Snapctl(t *testing.T) (raw, argv, count string) {
	t.Helper()
	binDir := t.TempDir()
	raw = filepath.Join(t.TempDir(), "snapctl.raw")
	argv = filepath.Join(t.TempDir(), "snapctl.argv")
	count = filepath.Join(t.TempDir(), "snapctl.count")
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> " + raw + "\n" +
		"printf '%s\\0' \"$@\" >> " + argv + "\n" +
		"printf x >> " + count + "\n"
	if err := os.WriteFile(filepath.Join(binDir, "snapctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SNAP_INSTANCE_NAME", "workshop-spawner")
	t.Setenv("PATH", binDir+":"+os.Getenv("PATH"))
	return raw, argv, count
}

// edge3Argv splits the NUL-separated argv log into exact elements.
func edge3Argv(t *testing.T, log string) []string {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	elems := strings.Split(string(data), "\x00")
	return elems[:len(elems)-1] // trailing NUL after the final element
}

// edge3Calls counts invocations via the one-byte-per-call count log.
func edge3Calls(t *testing.T, log string) int {
	t.Helper()
	fi, err := os.Stat(log)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return int(fi.Size())
}

func TestEdge3PutEmptyOutsideSnapNoOp(t *testing.T) {
	raw, _, count := edge3Snapctl(t)
	t.Setenv("SNAP_INSTANCE_NAME", "") // outside snap, fake still on PATH
	env := newTestEnv(t, nil)
	// Read seam: prove the server really is in outside-snap mode.
	_, gdata := env.do(t, "GET", "/api/settings", "", false)
	gsettings, _ := gdata["settings"].(map[string]any)
	if gsettings == nil || gsettings["inSnap"] != false {
		t.Fatalf("read seam: want settings.inSnap=false, got %v", gdata)
	}
	rsp, data := env.do(t, "PUT", "/api/settings", `{}`, false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("PUT {} outside snap: got %d %v, want 200 ok=true", rsp.StatusCode, data)
	}
	if _, err := os.Stat(raw); !os.IsNotExist(err) {
		t.Fatalf("empty PUT outside snap invoked snapctl (raw log err=%v)", err)
	}
	if n := edge3Calls(t, count); n != 0 {
		t.Fatalf("empty PUT outside snap: want 0 snapctl calls, got %d", n)
	}
}

func TestEdge3SetAllArgvElementsExact(t *testing.T) {
	cases := []struct{ name, value string }{
		{"spaces_and_quotes", `a b'c"d`},
		{"embedded_newline", "line1\nline2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, argv, count := edge3Snapctl(t)
			if err := config.SetAll(map[string]string{"auth-token": tc.value}); err != nil {
				t.Fatalf("SetAll(auth-token=%q): %v", tc.value, err)
			}
			if n := edge3Calls(t, count); n != 1 {
				t.Fatalf("want exactly 1 snapctl invocation, got %d", n)
			}
			got := edge3Argv(t, argv)
			want := []string{"set", "auth-token=" + tc.value}
			if len(got) != len(want) {
				t.Fatalf("argv element count: got %q, want %q", got, want)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("argv[%d]: got %q, want %q (elements must pass through unaltered)", i, got[i], want[i])
				}
			}
		})
	}
}

func TestEdge3PutEmptyInsideSnapNoSnapctl(t *testing.T) {
	raw, _, count := edge3Snapctl(t)
	env := newTestEnv(t, nil)
	// Read seam: prove the server really is in inside-snap mode.
	_, gdata := env.do(t, "GET", "/api/settings", "", false)
	gsettings, _ := gdata["settings"].(map[string]any)
	if gsettings == nil || gsettings["inSnap"] != true {
		t.Fatalf("read seam: want settings.inSnap=true, got %v", gdata)
	}
	rsp, data := env.do(t, "PUT", "/api/settings", `{}`, false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("PUT {} inside snap: got %d %v, want 200 ok=true", rsp.StatusCode, data)
	}
	if _, err := os.Stat(raw); !os.IsNotExist(err) {
		t.Fatalf("empty PUT inside snap invoked snapctl (raw log err=%v)", err)
	}
	if n := edge3Calls(t, count); n != 0 {
		t.Fatalf("empty PUT inside snap: want 0 snapctl calls, got %d", n)
	}
}
