package wsd_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsdfake"
)

func TestSysInfo(t *testing.T) {
	c, _ := wsdfake.New(t)
	info, err := c.SysInfo(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.Version != "0.9.9-fake" {
		t.Fatalf("got version %q", info.Version)
	}
}

func TestSocketNotFound(t *testing.T) {
	c := wsd.New("/nonexistent/workshop.socket")
	_, err := c.SysInfo(context.Background())
	var snf *wsd.SocketNotFoundError
	if !errors.As(err, &snf) {
		t.Fatalf("expected SocketNotFoundError, got %v", err)
	}
}

func TestProjectsAndEnsure(t *testing.T) {
	c, fd := wsdfake.New(t)
	ctx := context.Background()
	fd.Projects = []wsd.Project{{ID: "p1", Path: "/home/u/code"}}
	projects, err := c.Projects(ctx)
	if err != nil || len(projects) != 1 || projects[0].Path != "/home/u/code" {
		t.Fatalf("projects: %v %v", projects, err)
	}
	pr, err := c.EnsureProject(ctx, "/home/u/code")
	if err != nil || pr.ID != "p1" {
		t.Fatalf("ensure existing: %v %v", pr, err)
	}
	pr, err = c.EnsureProject(ctx, "/home/u/new")
	if err != nil || pr.ID == "" || pr.Path != "/home/u/new" {
		t.Fatalf("ensure new: %v %v", pr, err)
	}
}

func TestWorkshops(t *testing.T) {
	c, fd := wsdfake.New(t)
	ctx := context.Background()
	fd.Workshops["p1"] = &wsd.Workshops{
		Workshops: []*wsd.WorkshopInfo{{
			ProjectID: "p1", Name: "dev", Base: "ubuntu@24.04", Runtime: "lxd", Status: "Running",
			Sdks: []*wsd.Sdk{{Name: "opencode", Channel: "latest/stable", Version: "1.19.5"}},
		}},
		Files: []*wsd.WorkshopFile{{ProjectID: "p1", Name: "dev", Path: "/home/u/code/workshop.yaml"}},
	}
	ws, err := c.Workshops(ctx, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if len(ws.Workshops) != 1 || ws.Workshops[0].Status != "Running" {
		t.Fatalf("workshops: %+v", ws)
	}
	if len(ws.Files) != 1 || ws.Files[0].Path == "" {
		t.Fatalf("files: %+v", ws)
	}
	w, err := c.Workshop(ctx, "p1", "dev")
	if err != nil || w.Name != "dev" || w.Path == "" {
		t.Fatalf("workshop: %+v %v", w, err)
	}
	if _, err := c.Workshop(ctx, "p1", "missing"); err == nil {
		t.Fatal("expected error for missing workshop")
	}
}

func TestActionsAndChanges(t *testing.T) {
	c, fd := wsdfake.New(t)
	ctx := context.Background()
	id, err := c.Stop(ctx, "p1", []string{"dev"})
	if err != nil {
		t.Fatal(err)
	}
	if fd.LastAction["action"] != "stop" {
		t.Fatalf("action payload: %+v", fd.LastAction)
	}
	chg, err := c.Change(ctx, id, true)
	if err != nil || !chg.Ready {
		t.Fatalf("change: %+v %v", chg, err)
	}
	chg, err = c.WaitChange(ctx, id, time.Second)
	if err != nil || chg.ID != id {
		t.Fatalf("wait: %+v %v", chg, err)
	}
	if _, err := c.Launch(ctx, "p1", []string{"dev"}); err != nil {
		t.Fatal(err)
	}
	opts := fd.LastAction["options"].(map[string]any)
	if opts["mode"] != "transactional" {
		t.Fatalf("launch options: %+v", opts)
	}
	if _, err := c.Refresh(ctx, "p1", []string{"dev"}); err != nil {
		t.Fatal(err)
	}
	if fd.LastAction["options"].(map[string]any)["refresh-option"] != "update" {
		t.Fatalf("refresh options: %+v", fd.LastAction)
	}
	if _, err := c.Restore(ctx, "p1", []string{"dev"}); err != nil {
		t.Fatal(err)
	}
	if fd.LastAction["options"].(map[string]any)["refresh-option"] != "restore" {
		t.Fatalf("restore options: %+v", fd.LastAction)
	}
	if _, err := c.Remove(ctx, "p1", []string{"dev"}); err != nil {
		t.Fatal(err)
	}
	chgs, err := c.Changes(ctx, "all")
	if err != nil || len(chgs) < 5 {
		t.Fatalf("changes: %d %v", len(chgs), err)
	}
}

func TestRemount(t *testing.T) {
	c, fd := wsdfake.New(t)
	plug := &wsd.PlugRef{ProjectID: "p1", Workshop: "dev", Sdk: "opencode", Name: "opencode-config"}
	id, err := c.Remount(context.Background(), plug, "/home/u/.config/opencode-workshop")
	if err != nil || id == "" {
		t.Fatalf("remount: %q %v", id, err)
	}
	if fd.LastRemount["host-source"] != "/home/u/.config/opencode-workshop" {
		t.Fatalf("remount payload: %+v", fd.LastRemount)
	}
}

func TestExec(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.Exec = wsdfake.ExecBehavior{Stdout: "1.19.5\n", Stderr: "warn\n", ExitCode: 0}
	root := 0
	res, err := c.Exec(context.Background(), "p1", "dev", wsd.ExecOptions{
		Command: []string{"opencode", "--version"},
		UserID:  &root,
		Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(res.Stdout) != "1.19.5" {
		t.Fatalf("stdout: %q", res.Stdout)
	}
	if res.Stderr != "warn\n" {
		t.Fatalf("stderr: %q", res.Stderr)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit code: %d", res.ExitCode)
	}
	if fd.LastExec["user-id"] != float64(0) {
		t.Fatalf("exec payload user: %+v", fd.LastExec)
	}
	if fd.LastExec["timeout"] != "10s" {
		t.Fatalf("exec payload timeout: %v", fd.LastExec["timeout"])
	}
}

func TestExecFailure(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.Exec = wsdfake.ExecBehavior{Stdout: "boom\n", ExitCode: 3}
	res, err := c.Exec(context.Background(), "p1", "dev", wsd.ExecOptions{Command: []string{"false"}})
	if err == nil {
		t.Fatal("expected error")
	}
	if res.ExitCode != 3 || res.Stdout != "boom\n" {
		t.Fatalf("result: %+v", res)
	}
}

func TestAPIError(t *testing.T) {
	c, _ := wsdfake.New(t)
	_, err := c.SdkInfo(context.Background(), "missing")
	var apiErr *wsd.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected APIError, got %v", err)
	}
	if apiErr.Kind != "not-found" || apiErr.StatusCode != 404 {
		t.Fatalf("api error: %+v", apiErr)
	}
}

func TestFindSdks(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.Sdks = []wsd.SdkSummary{{Name: "opencode", Summary: "AI coding agent", Channel: "latest/stable"}}
	sdks, err := c.FindSdks(context.Background(), "opencode")
	if err != nil || len(sdks) != 1 || sdks[0].Name != "opencode" {
		t.Fatalf("find: %v %v", sdks, err)
	}
}
