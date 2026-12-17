package oc_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"workshop-spawner/internal/oc"
	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsdfake"
)

const sampleConfig = `{
  "$schema": "https://opencode.ai/config.json",
  "provider": {
    "bailian-token-plan": {
      "npm": "@ai-sdk/openai-compatible",
      "name": "Alibaba Token Plan",
      "options": {
        "baseURL": "https://example.invalid/v1",
        "apiKey": "super-secret-key"
      },
      "models": { "auto": { "name": "Auto" } }
    }
  }
}`

func TestMaskAndRestore(t *testing.T) {
	masked, err := oc.Mask([]byte(sampleConfig))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(masked), "super-secret-key") {
		t.Fatal("masked config leaks api key")
	}
	if !strings.Contains(string(masked), oc.MaskSentinel) {
		t.Fatal("sentinel missing")
	}
	restored, err := oc.RestoreSentinels(masked, []byte(sampleConfig))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(restored), "super-secret-key") {
		t.Fatal("restore did not bring back the key")
	}
}

func TestStoreSaveLoad(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "central")
	uid, gid := os.Getuid(), os.Getgid()
	store := oc.NewStore(dir, uid, gid)
	if store.Exists() {
		t.Fatal("should not exist yet")
	}
	if err := store.Save([]byte(sampleConfig)); err != nil {
		t.Fatal(err)
	}
	if !store.Exists() {
		t.Fatal("should exist after save")
	}
	info, err := os.Stat(store.Path())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode: %v", info.Mode().Perm())
	}
	if err := store.Save([]byte(`{"provider":{}}`)); err != nil {
		t.Fatal(err)
	}
	bak, err := os.ReadFile(store.Path() + ".bak")
	if err != nil || !strings.Contains(string(bak), "super-secret-key") {
		t.Fatalf("backup: %v %s", err, bak)
	}
	if err := store.Save([]byte(`not json`)); err == nil {
		t.Fatal("expected validation error")
	}
	if err := store.Save([]byte(`{"provider": 42}`)); err == nil {
		t.Fatal("expected provider type error")
	}
}

func TestSaveRefusesSymlinkedConfig(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "central")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside.json")
	if err := os.WriteFile(outside, []byte(`{"marker":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "opencode.json")); err != nil {
		t.Fatal(err)
	}
	store := oc.NewStore(dir, os.Getuid(), os.Getgid())
	if err := store.Save([]byte(sampleConfig)); err == nil {
		t.Fatal("expected refusal for symlinked config file")
	}
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != `{"marker":true}` {
		t.Fatalf("symlink target modified: %v %s", err, data)
	}
	if _, err := os.Stat(filepath.Join(dir, "opencode.json.bak")); err == nil {
		t.Fatal("symlinked config content copied into backup")
	}
}

func TestSaveRefusesSymlinkedTmp(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "central")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside.json")
	if err := os.WriteFile(outside, []byte(`{"marker":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "opencode.json.tmp")); err != nil {
		t.Fatal(err)
	}
	store := oc.NewStore(dir, os.Getuid(), os.Getgid())
	if err := store.Save([]byte(sampleConfig)); err == nil {
		t.Fatal("expected refusal for symlinked tmp file")
	}
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != `{"marker":true}` {
		t.Fatalf("symlink target modified: %v %s", err, data)
	}
}

func TestSaveRefusesSymlinkedBackup(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "central")
	store := oc.NewStore(dir, os.Getuid(), os.Getgid())
	if err := store.Save([]byte(sampleConfig)); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside.bak")
	if err := os.WriteFile(outside, []byte("marker"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "opencode.json.bak")); err != nil {
		t.Fatal(err)
	}
	if err := store.Save([]byte(`{"provider":{}}`)); err == nil {
		t.Fatal("expected refusal for symlinked backup file")
	}
	data, err := os.ReadFile(outside)
	if err != nil || string(data) != "marker" {
		t.Fatalf("symlink target modified: %v %s", err, data)
	}
}

func TestSaveRefusesSymlinkedDir(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	store := oc.NewStore(link, os.Getuid(), os.Getgid())
	if err := store.Save([]byte(sampleConfig)); err == nil {
		t.Fatal("expected refusal for symlinked config dir")
	}
	if _, err := os.Stat(filepath.Join(real, "opencode.json")); err == nil {
		t.Fatal("config written through symlinked dir")
	}
}

func applyFixture(t *testing.T) (*oc.Manager, *wsdfake.Daemon) {
	t.Helper()
	c, fd := wsdfake.New(t)
	fd.Workshops["p1"] = &wsd.Workshops{Workshops: []*wsd.WorkshopInfo{{
		ProjectID: "p1", Name: "dev", Status: "Running",
	}}}
	dir := filepath.Join(t.TempDir(), "central")
	store := oc.NewStore(dir, os.Getuid(), os.Getgid())
	return oc.NewManager(c, store, nil), fd
}

func TestApplyConfigRestartsAfterRemountFailure(t *testing.T) {
	m, fd := applyFixture(t)
	fd.FailNext = map[string]string{"remount": "mount denied"}
	err := m.ApplyConfig(context.Background(), "p1", "dev", true)
	if err == nil {
		t.Fatal("expected partial failure from remount")
	}
	if !strings.Contains(err.Error(), "remount") || !strings.Contains(err.Error(), "workshop restarted") {
		t.Fatalf("error must report remount failure and restart: %v", err)
	}
	if got := fd.Workshops["p1"].Workshops[0].Status; got != "Running" {
		t.Fatalf("workshop left %s after failed apply", got)
	}
	if fd.LastAction["action"] != "start" {
		t.Fatalf("expected restart attempt, last action: %+v", fd.LastAction)
	}
}

func TestApplyConfigRestartsAfterStartFailure(t *testing.T) {
	m, fd := applyFixture(t)
	fd.FailNext = map[string]string{"start": "start denied"}
	err := m.ApplyConfig(context.Background(), "p1", "dev", true)
	if err == nil {
		t.Fatal("expected partial failure from start")
	}
	if !strings.Contains(err.Error(), "start") || !strings.Contains(err.Error(), "workshop restarted") {
		t.Fatalf("error must report start failure and restart: %v", err)
	}
	if got := fd.Workshops["p1"].Workshops[0].Status; got != "Running" {
		t.Fatalf("workshop left %s after failed apply", got)
	}
	starts := 0
	for _, chg := range fd.Changes {
		if chg.Kind == "start" {
			starts++
		}
	}
	if starts != 2 {
		t.Fatalf("expected initial start plus best-effort restart, got %d start changes", starts)
	}
}

func TestApplyConfigVisibilityFailureLeavesRunning(t *testing.T) {
	m, fd := applyFixture(t)
	fd.Exec = wsdfake.ExecBehavior{ExitCode: 1}
	err := m.ApplyConfig(context.Background(), "p1", "dev", true)
	if err == nil || !strings.Contains(err.Error(), "not visible") {
		t.Fatalf("expected config visibility failure, got %v", err)
	}
	if got := fd.Workshops["p1"].Workshops[0].Status; got != "Running" {
		t.Fatalf("workshop left %s after visibility failure", got)
	}
}

func TestApplyConfigStoppedWorkshopNoRestart(t *testing.T) {
	m, fd := applyFixture(t)
	fd.FailNext = map[string]string{"remount": "mount denied"}
	err := m.ApplyConfig(context.Background(), "p1", "dev", false)
	if err == nil || !strings.Contains(err.Error(), "remount") {
		t.Fatalf("expected remount failure, got %v", err)
	}
	if fd.LastAction != nil {
		t.Fatalf("stopped workshop must not be started: %+v", fd.LastAction)
	}
}

func TestApplyConfigStopWaitFailureRecovers(t *testing.T) {
	m, fd := applyFixture(t)
	fd.FailWaitNext = map[string]string{"stop": "wait transport boom"}
	err := m.ApplyConfig(context.Background(), "p1", "dev", true)
	if err == nil {
		t.Fatal("expected partial failure from stop wait")
	}
	if !strings.Contains(err.Error(), "stop") || !strings.Contains(err.Error(), "workshop restarted") {
		t.Fatalf("error must report stop wait failure and recovery: %v", err)
	}
	if got := statusOf(fd); got != "Running" {
		t.Fatalf("workshop left %s after stop wait failure", got)
	}
	if countKind(fd, "start") != 1 || fd.LastAction["action"] != "start" {
		t.Fatalf("expected best-effort start, last action: %+v", fd.LastAction)
	}
	if countKind(fd, "remount") != 0 {
		t.Fatal("remount must not run after a failed stop wait")
	}
}

func TestApplyConfigStopWaitToleratesAlreadyRunning(t *testing.T) {
	m, fd := applyFixture(t)
	fd.FailWaitNext = map[string]string{"stop": "wait transport boom"}
	fd.FailNext = map[string]string{"start": "workshop dev is already running"}
	err := m.ApplyConfig(context.Background(), "p1", "dev", true)
	if err == nil {
		t.Fatal("expected partial failure from stop wait")
	}
	if !strings.Contains(err.Error(), "already running") || strings.Contains(err.Error(), "left stopped") {
		t.Fatalf("already-running start must count as recovered: %v", err)
	}
	if got := statusOf(fd); got != "Running" {
		t.Fatalf("workshop left %s, want Running", got)
	}
	if countKind(fd, "start") != 1 {
		t.Fatalf("expected one start attempt, got %d", countKind(fd, "start"))
	}
}

func TestNpmLatest(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/opencode-ai/latest" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]string{"version": "1.20.0"})
	}))
	defer srv.Close()
	npm := oc.NewNpm(srv.URL, time.Hour)
	v, err := npm.Latest(context.Background())
	if err != nil || v != "1.20.0" {
		t.Fatalf("latest: %q %v", v, err)
	}
	v, err = npm.Latest(context.Background())
	if err != nil || v != "1.20.0" || calls != 1 {
		t.Fatalf("cache: %q %v calls=%d", v, err, calls)
	}
}

func TestNpmFailureNoCache(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	}))
	defer srv.Close()
	npm := oc.NewNpm(srv.URL, time.Hour)
	if _, err := npm.Latest(context.Background()); err == nil {
		t.Fatal("expected error")
	}
}

func TestAnnotateAndUpgrade(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.Exec = wsdfake.ExecBehavior{Stdout: "1.19.5\n"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"version": "1.20.0"})
	}))
	defer srv.Close()
	dir := filepath.Join(t.TempDir(), "central")
	store := oc.NewStore(dir, os.Getuid(), os.Getgid())
	m := oc.NewManager(c, store, oc.NewNpm(srv.URL, time.Hour))

	sdks := []*wsd.Sdk{{Name: "opencode", Mounts: []*wsd.Mount{{
		Plug: wsd.PlugRef{Sdk: "opencode", Name: "opencode-config"}, HostSource: dir,
	}}}}
	info := m.Annotate(context.Background(), "p1", "/p", "dev", sdks, true)
	if info == nil {
		t.Fatal("expected oc info")
	}
	if info.Installed != "1.19.5" || info.Latest != "1.20.0" || info.UpToDate {
		t.Fatalf("info: %+v", info)
	}
	if !info.Centralized || info.ConfigSource != dir {
		t.Fatalf("mount info: %+v", info)
	}
	if m.Annotate(context.Background(), "p1", "/p", "dev", []*wsd.Sdk{{Name: "go"}}, true) != nil {
		t.Fatal("expected nil for non-opencode workshop")
	}

	fd.Exec = wsdfake.ExecBehavior{Stdout: "upgraded\n"}
	if _, err := m.Upgrade(context.Background(), "p1", "dev"); err != nil {
		t.Fatal(err)
	}
	cmd := fd.LastExec["command"].([]any)
	if cmd[0] != "/var/lib/workshop/sdk/opencode/bin/opencode" || cmd[1] != "upgrade" {
		t.Fatalf("upgrade command: %v", cmd)
	}
	if fd.LastExec["group-id"] != float64(0) {
		t.Fatalf("exec must specify group-id alongside user-id: %v", fd.LastExec)
	}

	if err := m.ApplyConfig(context.Background(), "p1", "dev", true); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if fd.LastRemount["host-source"] != dir {
		t.Fatalf("remount: %+v", fd.LastRemount)
	}
	if fd.LastAction["action"] != "start" {
		t.Fatalf("expected stop→remount→start sequence, last action: %+v", fd.LastAction)
	}
}
