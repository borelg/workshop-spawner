package terminal

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fakeProc(t *testing.T, uid int, env string) string {
	t.Helper()
	root := t.TempDir()
	pid := filepath.Join(root, "4242")
	if err := os.MkdirAll(pid, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pid, "environ"), []byte(env), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pid, "comm"), []byte("gnome-shell\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestFindSession(t *testing.T) {
	env := "HOME=/home/gabri\x00DISPLAY=:0\x00DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus\x00PATH=/usr/bin:/bin\x00"
	root := fakeProc(t, os.Getuid(), env)
	got, err := findSession(root, os.Getuid())
	if err != nil {
		t.Fatal(err)
	}
	if envValue(got, "DISPLAY") != ":0" {
		t.Fatalf("env: %v", got)
	}
	if _, err := findSession(root, os.Getuid()+1); err == nil {
		t.Fatal("expected error for foreign uid")
	}
}

func TestFindSessionPrefersGraphical(t *testing.T) {
	root := t.TempDir()
	plain := filepath.Join(root, "100")
	graphical := filepath.Join(root, "200")
	os.MkdirAll(plain, 0o755)
	os.MkdirAll(graphical, 0o755)
	os.WriteFile(filepath.Join(plain, "environ"), []byte("PATH=/usr/bin\x00HOME=/home/x\x00"), 0o644)
	os.WriteFile(filepath.Join(graphical, "environ"), []byte("PATH=/usr/bin\x00DISPLAY=:1\x00DBUS_SESSION_BUS_ADDRESS=unix:x\x00"), 0o644)
	got, err := findSession(root, os.Getuid())
	if err != nil {
		t.Fatal(err)
	}
	if envValue(got, "DISPLAY") != ":1" {
		t.Fatalf("expected graphical session, got %v", got)
	}
}

func TestSanitizeEnv(t *testing.T) {
	env := []string{
		"DISPLAY=:0",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus",
		"HOME=/home/gabri",
		"PATH=/usr/bin:/bin",
		"LC_ALL=en_US.UTF-8",
		"LD_PRELOAD=/snap/firefox/9137/gnome-platform/$LIB/bindtextdomain.so",
		"LD_LIBRARY_PATH=/snap/firefox/9137/lib",
		"GIO_MODULE_DIR=/home/gabri/snap/firefox/common/.cache/gio-modules",
		"GTK_PATH=/snap/firefox/9137/gnome-platform",
		"SNAP_INSTANCE_NAME=firefox",
		"SNAP=/snap/firefox/9137",
		"PYTHONPATH=/snap/foo",
		"XDG_DATA_DIRS=/usr/share:/snap/firefox/9137/share",
	}
	got := sanitizeEnv(env)
	joined := strings.Join(got, "\n")
	for _, bad := range []string{"LD_PRELOAD", "LD_LIBRARY_PATH", "GIO_MODULE_DIR", "GTK_PATH", "SNAP", "PYTHONPATH"} {
		if strings.Contains(joined, bad) {
			t.Fatalf("sanitize kept %s: %v", bad, got)
		}
	}
	for _, good := range []string{"DISPLAY=:0", "HOME=/home/gabri", "LC_ALL=en_US.UTF-8"} {
		if !strings.Contains(joined, good) {
			t.Fatalf("sanitize dropped %s: %v", good, got)
		}
	}
	if envValue(got, "XDG_DATA_DIRS") != "/usr/share" {
		t.Fatalf("snap paths not filtered from XDG_DATA_DIRS: %v", got)
	}
}

func TestFindSessionPrefersDesktopOverSnapApp(t *testing.T) {
	root := t.TempDir()
	snapApp := filepath.Join(root, "300")
	desktop := filepath.Join(root, "400")
	os.MkdirAll(snapApp, 0o755)
	os.MkdirAll(desktop, 0o755)
	os.WriteFile(filepath.Join(snapApp, "environ"), []byte("DISPLAY=:0\x00DBUS_SESSION_BUS_ADDRESS=unix:x\x00XDG_RUNTIME_DIR=/run/user/1000\x00SNAP_INSTANCE_NAME=firefox\x00LD_PRELOAD=/snap/x.so\x00"), 0o644)
	os.WriteFile(filepath.Join(snapApp, "comm"), []byte("firefox\n"), 0o644)
	os.WriteFile(filepath.Join(desktop, "environ"), []byte("DISPLAY=:0\x00DBUS_SESSION_BUS_ADDRESS=unix:x\x00"), 0o644)
	os.WriteFile(filepath.Join(desktop, "comm"), []byte("gnome-shell\n"), 0o644)
	got, err := findSession(root, os.Getuid())
	if err != nil {
		t.Fatal(err)
	}
	if envValue(got, "SNAP_INSTANCE_NAME") != "" {
		t.Fatalf("picked snap app session: %v", got)
	}
}

func TestEnsurePath(t *testing.T) {
	env := ensurePath([]string{"PATH=/usr/bin:/bin"}, "/snap/bin")
	if envValue(env, "PATH") != "/usr/bin:/bin:/snap/bin" {
		t.Fatalf("path: %v", env)
	}
	env = ensurePath([]string{"PATH=/snap/bin:/usr/bin"}, "/snap/bin")
	if envValue(env, "PATH") != "/snap/bin:/usr/bin" {
		t.Fatalf("path duplicated: %v", env)
	}
	env = ensurePath(nil, "/snap/bin")
	if !strings.Contains(envValue(env, "PATH"), "/snap/bin") {
		t.Fatalf("default path: %v", env)
	}
}

func TestLaunchWithFakeTerminal(t *testing.T) {
	binDir := t.TempDir()
	outFile := filepath.Join(t.TempDir(), "args.txt")
	script := fmt.Sprintf("#!/bin/sh\npwd > %q\necho \"$@\" >> %q\n", outFile, outFile)
	if err := os.WriteFile(filepath.Join(binDir, "xterm"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	env := fmt.Sprintf("DISPLAY=:0\x00PATH=%s\x00HOME=%s\x00", binDir, os.Getenv("HOME"))
	root := fakeProc(t, os.Getuid(), env)
	dir := t.TempDir()
	if err := launch(root, os.Getuid(), os.Getgid(), nil, dir, "dev"); err != nil {
		t.Fatal(err)
	}
	deadline := 50
	var data []byte
	for i := 0; i < deadline; i++ {
		data, _ = os.ReadFile(outFile)
		// The fake xterm writes two lines (pwd, then args). Wait for the
		// second write to land; breaking on len(data) > 0 races the append.
		if strings.Contains(string(data), "workshop shell") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	got := string(data)
	if !strings.Contains(got, dir) {
		t.Fatalf("terminal did not run in project dir: %q", got)
	}
	if !strings.Contains(got, "workshop shell 'dev'; exec bash") {
		t.Fatalf("terminal did not run workshop shell for the named workshop: %q", got)
	}
}

func TestLaunchNoTerminal(t *testing.T) {
	env := "DISPLAY=:0\x00PATH=/nonexistent\x00"
	root := fakeProc(t, os.Getuid(), env)
	if err := launch(root, os.Getuid(), os.Getgid(), nil, t.TempDir(), "dev"); err == nil {
		t.Fatal("expected no-terminal error")
	}
}

func TestXtermArgsQuoting(t *testing.T) {
	args := xtermArgs("/home/u/my project", "workshop shell; exec bash")
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, `'/home/u/my project'`) {
		t.Fatalf("path not shell-quoted: %v", args)
	}
}

func TestShellQuote(t *testing.T) {
	cases := []struct{ in, want string }{
		{"abc", "'abc'"},
		{"/home/u/my project", "'/home/u/my project'"},
		{"a'b", `'a'\''b'`},
		{"x$(touch marker)", "'x$(touch marker)'"},
		{"x`touch marker`", "'x`touch marker`'"},
		{`a"b\c`, `'a"b\c'`},
	}
	for _, tc := range cases {
		if got := shellQuote(tc.in); got != tc.want {
			t.Errorf("shellQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestXtermArgsHostileDirDoesNotExecute(t *testing.T) {
	for _, name := range []string{"x$(touch marker)", "x`touch marker`"} {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, name)
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			args := xtermArgs(dir, "true")
			if !strings.Contains(args[3], "'"+dir+"'") {
				t.Fatalf("dir not present as single-quoted literal: %v", args)
			}
			cmd := exec.Command("bash", "-c", args[3])
			cmd.Dir = parent
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("generated command failed: %v: %s", err, out)
			}
			for _, probe := range []string{filepath.Join(parent, "marker"), filepath.Join(dir, "marker")} {
				if _, err := os.Stat(probe); err == nil {
					t.Fatalf("folder name executed as shell code: %s exists", probe)
				}
			}
		})
	}
}

func TestLaunchQuotesWorkshopName(t *testing.T) {
	binDir := t.TempDir()
	outFile := filepath.Join(t.TempDir(), "args.txt")
	marker := filepath.Join(t.TempDir(), "marker")
	script := fmt.Sprintf("#!/bin/sh\necho \"$@\" > %q\n", outFile)
	if err := os.WriteFile(filepath.Join(binDir, "xterm"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	env := fmt.Sprintf("DISPLAY=:0\x00PATH=%s\x00HOME=%s\x00", binDir, os.Getenv("HOME"))
	root := fakeProc(t, os.Getuid(), env)
	name := "x'; touch " + marker + "; '"
	if err := launch(root, os.Getuid(), os.Getgid(), nil, t.TempDir(), name); err != nil {
		t.Fatal(err)
	}
	var got string
	for i := 0; i < 50 && got == ""; i++ {
		data, _ := os.ReadFile(outFile)
		got = string(data)
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(got, "workshop shell "+shellQuote(name)+"; exec bash") {
		t.Fatalf("workshop name not passed shell-quoted: %q", got)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("hostile workshop name executed")
	}
}
