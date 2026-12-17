package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

var (
	buildOnce sync.Once
	buildBin  string
	buildErr  error
)

func spawnerBinary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		goBin, err := exec.LookPath("go")
		if err != nil {
			goBin = filepath.Join(os.Getenv("GOROOT"), "bin", "go")
		}
		dir, err := os.MkdirTemp("", "ws-spawner-test")
		if err != nil {
			buildErr = err
			return
		}
		buildBin = filepath.Join(dir, "workshop-spawner")
		out, err := exec.Command(goBin, "build", "-o", buildBin, ".").CombinedOutput()
		if err != nil {
			buildErr = fmt.Errorf("go build: %v: %s", err, out)
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return buildBin
}

func TestValidateSubcommand(t *testing.T) {
	bin := spawnerBinary(t)
	cases := []struct {
		args    []string
		wantErr bool
		stderr  string
	}{
		{[]string{"git-enabled=true", "port=8484"}, false, ""},
		{[]string{}, false, ""},
		{[]string{"refresh-interval=1s"}, true, "refresh-interval"},
		{[]string{"user=root"}, true, "user"},
		{[]string{"spawn-root=/"}, true, "spawn-root"},
		{[]string{"no-such-key=x"}, true, "no-such-key"},
		{[]string{"git-enabled=true", "port=0"}, true, "port"},
		{[]string{"missing-equals"}, true, "key=value"},
	}
	for _, tc := range cases {
		out, err := exec.Command(bin, append([]string{"validate"}, tc.args...)...).CombinedOutput()
		if tc.wantErr {
			if err == nil {
				t.Errorf("validate %v: expected exit 1, got 0: %s", tc.args, out)
				continue
			}
			if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
				t.Errorf("validate %v: expected exit code 1, got %v", tc.args, err)
			}
			if !strings.Contains(string(out), tc.stderr) {
				t.Errorf("validate %v: stderr %q missing %q", tc.args, out, tc.stderr)
			}
		} else if err != nil {
			t.Errorf("validate %v: unexpected error: %v: %s", tc.args, err, out)
		}
	}
}

func TestConfigureHook(t *testing.T) {
	bin := spawnerBinary(t)
	cases := []struct {
		name    string
		values  map[string]string
		wantErr bool
		stderr  string
	}{
		{"unset", map[string]string{}, false, ""},
		{"valid", map[string]string{"port": "9999", "refresh-interval": "5s", "git-enabled": "true"}, false, ""},
		{"bad-interval", map[string]string{"refresh-interval": "1s"}, true, "refresh-interval"},
		{"bad-port", map[string]string{"port": "99999"}, true, "port"},
		{"root-user", map[string]string{"user": "root"}, true, "user"},
		{"bad-second-key", map[string]string{"git-enabled": "true", "spawn-root": "/"}, true, "spawn-root"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			binDir := t.TempDir()
			var script strings.Builder
			script.WriteString("#!/bin/sh\n[ \"$1\" = get ] || exit 0\ncase \"$2\" in\n")
			for k, v := range tc.values {
				fmt.Fprintf(&script, "  %s) printf '%%s\\n' %q ;;\n", k, v)
			}
			script.WriteString("esac\nexit 0\n")
			if err := os.WriteFile(filepath.Join(binDir, "snapctl"), []byte(script.String()), 0o755); err != nil {
				t.Fatal(err)
			}
			snapDir := t.TempDir()
			if err := os.Mkdir(filepath.Join(snapDir, "bin"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(bin, filepath.Join(snapDir, "bin", "workshop-spawner")); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("sh", "snap/hooks/configure")
			cmd.Env = append(os.Environ(), "PATH="+binDir+":"+os.Getenv("PATH"), "SNAP="+snapDir)
			out, err := cmd.CombinedOutput()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("hook accepted invalid settings %v: %s", tc.values, out)
				}
				if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
					t.Fatalf("expected exit code 1, got %v", err)
				}
				if !strings.Contains(string(out), tc.stderr) {
					t.Fatalf("hook stderr %q missing %q", out, tc.stderr)
				}
			} else if err != nil {
				t.Fatalf("hook rejected valid settings %v: %v: %s", tc.values, err, out)
			}
		})
	}
}