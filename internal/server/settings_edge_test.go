package server_test

// Independent tester probes for T4 (S5): apiPutSettings atomicity with
// per-key 400 errors, the `validate` subcommand exit codes, and the snap
// configure hook validating every key. Reuses the fake snapctl seam from
// server_test.go (config.Set shells out to `snapctl`).

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestEdgePutSettingsMixedBodyAtomicWithReadback(t *testing.T) {
	log := fakeSnapctl(t)
	env := newTestEnv(t, nil)
	rsp, data := env.do(t, "PUT", "/api/settings", `{"refresh-interval":"10s","user":"root"}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("mixed body: got %d, want 400: %v", rsp.StatusCode, data)
	}
	if data["ok"] != false {
		t.Fatalf("want ok=false: %v", data)
	}
	errs, ok := data["errors"].(map[string]any)
	if !ok {
		t.Fatalf("want per-key errors map: %v", data)
	}
	if errs["user"] == nil || errs["user"] == "" {
		t.Fatalf("missing per-key error for user: %v", errs)
	}
	if _, present := errs["refresh-interval"]; present {
		t.Fatalf("valid key flagged invalid: %v", errs)
	}
	if calls := snapctlCalls(t, log); len(calls) != 0 {
		t.Fatalf("partial apply despite invalid key: %v", calls)
	}
	// Read back: nothing changed in the live settings view.
	rsp2, data2 := env.do(t, "GET", "/api/settings", "", false)
	if rsp2.StatusCode != 200 {
		t.Fatalf("GET settings: %d", rsp2.StatusCode)
	}
	settings := data2["settings"].(map[string]any)
	if settings["refreshInterval"] != "5s" {
		t.Fatalf("refreshInterval changed to %v, want 5s", settings["refreshInterval"])
	}
	if settings["user"] != "tester" {
		t.Fatalf("user changed to %v, want tester", settings["user"])
	}
}

// The dispatch probe asked for {valid port, user=root}. `port` is not in the
// PUT allowlist (pre-existing design), so the pair must still 400 and apply
// nothing; the per-key-map shape is pinned with an editable key above.
func TestEdgePutSettingsPortPairRejectedNothingApplied(t *testing.T) {
	log := fakeSnapctl(t)
	env := newTestEnv(t, nil)
	rsp, data := env.do(t, "PUT", "/api/settings", `{"port":"9000","user":"root"}`, false)
	if rsp.StatusCode != 400 {
		t.Fatalf("port+root body: got %d, want 400: %v", rsp.StatusCode, data)
	}
	if calls := snapctlCalls(t, log); len(calls) != 0 {
		t.Fatalf("keys applied despite rejection: %v", calls)
	}
	rsp2, data2 := env.do(t, "GET", "/api/settings", "", false)
	if rsp2.StatusCode != 200 {
		t.Fatalf("GET settings: %d", rsp2.StatusCode)
	}
	settings := data2["settings"].(map[string]any)
	if int(settings["port"].(float64)) != env.cfg.Port {
		t.Fatalf("port changed to %v, want %d", settings["port"], env.cfg.Port)
	}
}

func TestEdgePutSettingsAllValidAppliesEveryKey(t *testing.T) {
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	validUser := u.Username
	if u.Uid == "0" {
		validUser = "nobody"
	}
	log := fakeSnapctl(t)
	env := newTestEnv(t, nil)
	body := fmt.Sprintf(`{"user":%q,"refresh-interval":"7s","git-enabled":"false"}`, validUser)
	rsp, data := env.do(t, "PUT", "/api/settings", body, false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("all-valid body: %d %v", rsp.StatusCode, data)
	}
	joined := strings.Join(snapctlCalls(t, log), "\n")
	for _, want := range []string{"set user=" + validUser, "set refresh-interval=7s", "set git-enabled=false"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in snapctl calls:\n%s", want, joined)
		}
	}
}

func TestEdgePutSettingsEmptyMalformedUnknown(t *testing.T) {
	log := fakeSnapctl(t)
	env := newTestEnv(t, nil)
	rsp, data := env.do(t, "PUT", "/api/settings", `{}`, false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("empty body: %d %v", rsp.StatusCode, data)
	}
	if calls := snapctlCalls(t, log); len(calls) != 0 {
		t.Fatalf("empty body applied keys: %v", calls)
	}
	for _, body := range []string{`{"git-enabled":true}`, `not json`, `{"no-such-key":"x"}`} {
		rsp, _ := env.do(t, "PUT", "/api/settings", body, false)
		if rsp.StatusCode != 400 {
			t.Fatalf("body %s: got %d, want 400", body, rsp.StatusCode)
		}
	}
	if calls := snapctlCalls(t, log); len(calls) != 0 {
		t.Fatalf("rejected bodies applied keys: %v", calls)
	}
}

var (
	edgeBinOnce sync.Once
	edgeBinPath string
	edgeBinErr  error
)

// edgeBinary builds the real CLI with the explicit toolchain path.
func edgeBinary(t *testing.T) string {
	t.Helper()
	edgeBinOnce.Do(func() {
		root, err := os.Getwd()
		if err != nil {
			edgeBinErr = err
			return
		}
		for {
			if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
				break
			}
			parent := filepath.Dir(root)
			if parent == root {
				edgeBinErr = fmt.Errorf("go.mod not found above cwd")
				return
			}
			root = parent
		}
		dir, err := os.MkdirTemp("", "ws-edge-bin")
		if err != nil {
			edgeBinErr = err
			return
		}
		edgeBinPath = filepath.Join(dir, "workshop-spawner")
		out, err := exec.Command("/usr/local/go/bin/go", "build", "-o", edgeBinPath, root).CombinedOutput()
		if err != nil {
			edgeBinErr = fmt.Errorf("go build: %v: %s", err, out)
		}
	})
	if edgeBinErr != nil {
		t.Fatal(edgeBinErr)
	}
	return edgeBinPath
}

func TestEdgeValidateSubcommandExitCodes(t *testing.T) {
	bin := edgeBinary(t)
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	validUser := u.Username
	if u.Uid == "0" {
		validUser = "nobody"
	}
	cases := []struct {
		args    []string
		wantErr bool
		stderr  string
	}{
		{[]string{"port=abc"}, true, "port"},
		{[]string{"port=9000", "user=" + validUser}, false, ""},
		{[]string{"refresh-interval=1s"}, true, "refresh-interval"},
		{[]string{"user=root"}, true, "user"},
		{[]string{"spawn-root=/"}, true, "spawn-root"},
		{[]string{"unknown-key=x"}, true, "unknown-key"},
	}
	for _, tc := range cases {
		cmd := exec.Command(bin, append([]string{"validate"}, tc.args...)...)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		err := cmd.Run()
		if tc.wantErr {
			ee, ok := err.(*exec.ExitError)
			if !ok || ee.ExitCode() != 1 {
				t.Errorf("validate %v: want exit 1, got %v", tc.args, err)
			}
			if !strings.Contains(stderr.String(), tc.stderr) {
				t.Errorf("validate %v: stderr %q missing %q", tc.args, stderr.String(), tc.stderr)
			}
		} else if err != nil {
			t.Errorf("validate %v: want exit 0, got %v (stderr %q)", tc.args, err, stderr.String())
		}
	}
}

// edgeHook runs snap/hooks/configure under bash with a fake snapctl feeding
// the given key values and a fake SNAP tree pointing at the built binary.
func edgeHook(t *testing.T, bin string, values map[string]string) (string, error) {
	t.Helper()
	binDir := t.TempDir()
	var script strings.Builder
	script.WriteString("#!/bin/sh\n[ \"$1\" = get ] || exit 0\ncase \"$2\" in\n")
	for k, v := range values {
		fmt.Fprintf(&script, "  %s) printf '%%s\\n' %q ;;\n", k, v)
	}
	script.WriteString("esac\nexit 0\n")
	if err := os.WriteFile(filepath.Join(binDir, "snapctl"), []byte(script.String()), 0o755); err != nil {
		t.Fatal(err)
	}
	snapDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(snapDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bin, filepath.Join(snapDir, "bin", "workshop-spawner")); err != nil {
		t.Fatal(err)
	}
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(root, "snap", "hooks", "configure")); err == nil {
			break
		}
		parent := filepath.Dir(root)
		if parent == root {
			t.Fatal("snap/hooks/configure not found above cwd")
		}
		root = parent
	}
	cmd := exec.Command("bash", filepath.Join(root, "snap", "hooks", "configure"))
	cmd.Env = append(os.Environ(), "PATH="+binDir+":"+os.Getenv("PATH"), "SNAP="+snapDir)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestEdgeConfigureHookValidatesEveryKey(t *testing.T) {
	bin := edgeBinary(t)
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	validUser := u.Username
	if u.Uid == "0" {
		validUser = "nobody"
	}
	cases := []struct {
		name    string
		values  map[string]string
		wantErr bool
		stderr  string
	}{
		{"unset", map[string]string{}, false, ""},
		{"valid", map[string]string{"port": "9000", "refresh-interval": "5s", "user": validUser}, false, ""},
		{"bad-interval", map[string]string{"refresh-interval": "1s"}, true, "refresh-interval"},
		{"root-user", map[string]string{"user": "root"}, true, "user"},
		{"bad-second-key", map[string]string{"git-enabled": "true", "spawn-root": "/"}, true, "spawn-root"},
		{"bad-npm", map[string]string{"npm-registry": "ftp://x"}, true, "npm-registry"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := edgeHook(t, bin, tc.values)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("hook accepted %v: %s", tc.values, out)
				}
				if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() == 0 {
					t.Fatalf("want non-zero exit, got %v", err)
				}
				if !strings.Contains(out, tc.stderr) {
					t.Fatalf("hook output %q missing %q", out, tc.stderr)
				}
			} else if err != nil {
				t.Fatalf("hook rejected %v: %v: %s", tc.values, err, out)
			}
		})
	}
}
