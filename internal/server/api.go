package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"

	"workshop-spawner/internal/config"
	"workshop-spawner/internal/inventory"
	"workshop-spawner/internal/oc"
	"workshop-spawner/internal/spawn"
)

type bulkTarget struct {
	ProjectID string `json:"projectId"`
	Name      string `json:"name"`
}

func (s *Server) resolveTargets(targets []bulkTarget) ([]inventory.Entry, error) {
	entries := make([]inventory.Entry, 0, len(targets))
	seen := make(map[string]bool, len(targets))
	for _, t := range targets {
		key := t.ProjectID + "/" + t.Name
		if seen[key] {
			continue
		}
		seen[key] = true
		e, ok := s.findEntry(t.ProjectID, t.Name)
		if !ok {
			return nil, errNotFound
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func (s *Server) apiSnapshot(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Agg.Snapshot())
}

func (s *Server) apiRefresh(w http.ResponseWriter, r *http.Request) {
	// A disconnecting leader must not cancel the shared run for waiters;
	// refresh applies its own 60s cap.
	s.Agg.Refresh(context.WithoutCancel(r.Context()))
	writeJSON(w, http.StatusOK, s.Agg.Snapshot())
}

func (s *Server) apiWorkshop(w http.ResponseWriter, r *http.Request) {
	pid, name := r.PathValue("pid"), r.PathValue("name")
	entry, ok := s.findEntry(pid, name)
	if !ok {
		writeError(w, http.StatusNotFound, "workshop not found in inventory")
		return
	}
	resp := map[string]any{"entry": entry}
	if entry.Launched {
		if actions, err := s.Client.WorkshopActions(r.Context(), pid, name); err == nil {
			resp["actions"] = actions
		}
	}
	if entry.DefinitionPath != "" {
		if data, err := os.ReadFile(entry.DefinitionPath); err == nil {
			resp["definition"] = string(data)
		}
	}
	writeOK(w, resp)
}

func (s *Server) apiTerminal(w http.ResponseWriter, r *http.Request) {
	pid, name := r.PathValue("pid"), r.PathValue("name")
	entry, ok := s.findEntry(pid, name)
	if !ok {
		writeError(w, http.StatusNotFound, "workshop not found in inventory")
		return
	}
	if err := s.LaunchTerminal(s.Cfg.UID, s.Cfg.GID, s.Cfg.Groups, entry.ProjectPath, entry.Name); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w, nil)
}

var allowedActions = map[string]bool{
	"start": true, "stop": true, "launch": true, "refresh": true, "restore": true, "remove": true,
}

func (s *Server) apiAction(w http.ResponseWriter, r *http.Request) {
	pid, name := r.PathValue("pid"), r.PathValue("name")
	var body struct {
		Action  string `json:"action"`
		Confirm string `json:"confirm"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !allowedActions[body.Action] {
		writeError(w, http.StatusBadRequest, "unknown action")
		return
	}
	if body.Action == "remove" && body.Confirm != name {
		writeError(w, http.StatusBadRequest, "remove requires confirmation with the workshop name")
		return
	}
	if _, ok := s.findEntry(pid, name); !ok {
		writeError(w, http.StatusNotFound, "workshop not found in inventory")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	names := []string{name}
	var changeID string
	var err error
	switch body.Action {
	case "start":
		changeID, err = s.Client.Start(ctx, pid, names)
	case "stop":
		changeID, err = s.Client.Stop(ctx, pid, names)
	case "launch":
		changeID, err = s.Client.Launch(ctx, pid, names)
	case "refresh":
		changeID, err = s.Client.Refresh(ctx, pid, names)
	case "restore":
		changeID, err = s.Client.Restore(ctx, pid, names)
	case "remove":
		changeID, err = s.Client.Remove(ctx, pid, names)
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeOK(w, map[string]any{"changeId": changeID})
}

func (s *Server) apiChange(w http.ResponseWriter, r *http.Request) {
	chg, err := s.Client.Change(r.Context(), r.PathValue("id"), true)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeOK(w, map[string]any{"change": chg})
}

func (s *Server) apiAbortChange(w http.ResponseWriter, r *http.Request) {
	chg, err := s.Client.AbortChange(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeOK(w, map[string]any{"change": chg})
}

func (s *Server) apiFindSdks(w http.ResponseWriter, r *http.Request) {
	sdks, err := s.Client.FindSdks(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeOK(w, map[string]any{"sdks": sdks})
}

func (s *Server) apiSdkInfo(w http.ResponseWriter, r *http.Request) {
	info, err := s.Client.SdkInfo(r.Context(), r.PathValue("name"))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeOK(w, map[string]any{"sdk": info})
}

func (s *Server) apiSpawn(w http.ResponseWriter, r *http.Request) {
	var req spawn.Request
	if err := decodeBody(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := spawn.Validate(s.Cfg, req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	job := s.Jobs.New("spawn", []string{"prepare", "register", "launch", "config", "opencode", "squad"})
	ctx, cancel := context.WithCancel(context.Background())
	s.Jobs.RegisterCancel(job.ID, cancel)
	go s.runSpawnJob(ctx, job.ID, req)
	writeOK(w, map[string]any{"jobId": job.ID})
}

func (s *Server) runSpawnJob(ctx context.Context, jobID string, req spawn.Request) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	fail := func(step string, err error) {
		s.Jobs.Step(jobID, step, "error", err.Error())
		s.Jobs.Finish(jobID, err)
	}
	stopped := func() bool {
		if err := ctx.Err(); err != nil {
			s.Jobs.Finish(jobID, err)
			return true
		}
		return false
	}

	if stopped() {
		return
	}
	s.Jobs.Step(jobID, "prepare", "running", "")
	defPath, err := spawn.Prepare(s.Cfg, req)
	if err != nil {
		fail("prepare", err)
		return
	}
	s.Jobs.Step(jobID, "prepare", "done", defPath)

	if stopped() {
		return
	}
	s.Jobs.Step(jobID, "register", "running", "")
	project, err := s.Client.EnsureProject(ctx, req.Path)
	if err != nil {
		fail("register", err)
		return
	}
	s.Jobs.Step(jobID, "register", "done", project.ID)

	if stopped() {
		return
	}
	s.Jobs.Step(jobID, "launch", "running", "")
	changeID, err := s.Client.Launch(ctx, project.ID, []string{req.Name})
	if err != nil {
		fail("launch", err)
		return
	}
	s.Jobs.SetResult(jobID, map[string]any{"changeId": changeID, "projectId": project.ID, "name": req.Name})
	chg, err := s.Client.WaitChange(ctx, changeID, 0)
	if err != nil {
		fail("launch", err)
		return
	}
	if chg.Err != "" {
		fail("launch", fmt.Errorf("launch failed: %s", chg.Err))
		return
	}
	s.Jobs.Step(jobID, "launch", "done", "")

	hasOC := false
	for _, sdk := range req.SDKs {
		if sdk.Name == "opencode" {
			hasOC = true
		}
	}

	if stopped() {
		return
	}
	if req.CentralConfig && hasOC {
		s.Jobs.Step(jobID, "config", "running", "stop → remount → start")
		if err := s.OC.ApplyConfig(ctx, project.ID, req.Name, true); err != nil {
			fail("config", err)
			return
		}
		s.Jobs.Step(jobID, "config", "done", s.OC.Store.Dir)
	} else {
		s.Jobs.Step(jobID, "config", "skipped", "")
	}

	if stopped() {
		return
	}
	if req.LatestOpencode && hasOC {
		s.Jobs.Step(jobID, "opencode", "running", "")
		res, err := s.OC.Upgrade(ctx, project.ID, req.Name)
		if err != nil {
			detail := err.Error()
			if res != nil && res.Stderr != "" {
				detail = res.Stderr
			}
			fail("opencode", fmt.Errorf("opencode upgrade: %s", detail))
			return
		}
		s.Jobs.Step(jobID, "opencode", "done", "upgraded to latest")
	} else {
		s.Jobs.Step(jobID, "opencode", "skipped", "")
	}

	if stopped() {
		return
	}
	if req.CodingSquad && hasOC {
		s.Jobs.Step(jobID, "squad", "running", "")
		res, err := s.installSquad(ctx, project.ID, req.Name, req.Path, true)
		if err != nil {
			fail("squad", err)
			return
		}
		s.Jobs.Step(jobID, "squad", "done", res)
	} else {
		s.Jobs.Step(jobID, "squad", "skipped", "")
	}

	s.Jobs.Finish(jobID, nil)
}

func (s *Server) apiJob(w http.ResponseWriter, r *http.Request) {
	job, ok := s.Jobs.Get(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	writeOK(w, map[string]any{"job": job})
}

func (s *Server) apiJobs(w http.ResponseWriter, r *http.Request) {
	writeOK(w, map[string]any{"jobs": s.Jobs.List()})
}

func (s *Server) apiCancelJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.Jobs.Get(id); !ok {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	s.Jobs.Cancel(id)
	writeOK(w, nil)
}

const starterConfig = `{
  "$schema": "https://opencode.ai/config.json",
  "provider": {}
}
`

func (s *Server) apiGetOCConfig(w http.ResponseWriter, r *http.Request) {
	resp := map[string]any{
		"path":   s.OC.Store.Path(),
		"exists": s.OC.Store.Exists(),
		"latest": s.OC.Latest(r.Context()),
	}
	raw, err := s.OC.Store.Load()
	if err != nil {
		resp["config"] = starterConfig
	} else {
		masked, maskErr := oc.Mask(raw)
		if !json.Valid(raw) || maskErr != nil {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				"ok":      false,
				"error":   "stored config is not valid JSON",
				"invalid": true,
			})
			return
		}
		resp["config"] = string(masked)
	}
	writeOK(w, resp)
}

func (s *Server) apiPutOCConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Config string `json:"config"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	old, _ := s.OC.Store.Load()
	raw, err := oc.RestoreSentinels([]byte(body.Config), old)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.OC.Store.Save(raw); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeOK(w, map[string]any{"path": s.OC.Store.Path()})
}

func (s *Server) apiApplyOCConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProjectID string       `json:"projectId"`
		Name      string       `json:"name"`
		All       bool         `json:"all"`
		Targets   []bulkTarget `json:"targets"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	type target struct {
		pid, name, path string
		running         bool
	}
	var targets []target
	if len(body.Targets) > 0 {
		entries, err := s.resolveTargets(body.Targets)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		for _, e := range entries {
			if e.Launched && e.HasSdk("opencode") {
				targets = append(targets, target{e.ProjectID, e.Name, e.ProjectPath, e.Running})
			}
		}
	} else if body.All {
		for _, e := range s.Agg.Snapshot().Entries {
			if e.Launched && e.HasSdk("opencode") {
				targets = append(targets, target{e.ProjectID, e.Name, e.ProjectPath, e.Running})
			}
		}
	} else {
		if body.ProjectID == "" || body.Name == "" {
			writeError(w, http.StatusBadRequest, "projectId and name required (or all=true)")
			return
		}
		e, ok := s.findEntry(body.ProjectID, body.Name)
		if !ok {
			writeError(w, http.StatusNotFound, "workshop not found in inventory")
			return
		}
		targets = append(targets, target{e.ProjectID, e.Name, e.ProjectPath, e.Running})
	}
	if len(targets) == 0 {
		writeError(w, http.StatusBadRequest, "no workshops with the opencode SDK found")
		return
	}
	steps := stepLabels(targets, func(t target) (string, string) { return t.name, t.path })
	job := s.Jobs.New("apply-config", steps)
	ctx, cancel := context.WithCancel(context.Background())
	s.Jobs.RegisterCancel(job.ID, cancel)
	go func() {
		ctx, cancel := context.WithTimeout(ctx, time.Duration(len(targets))*5*time.Minute)
		defer cancel()
		var firstErr error
		for i, t := range targets {
			if ctx.Err() != nil {
				break
			}
			s.Jobs.Step(job.ID, steps[i], "running", "stop → remount → start")
			if err := s.OC.ApplyConfig(ctx, t.pid, t.name, t.running); err != nil {
				s.Jobs.Step(job.ID, steps[i], "error", err.Error())
				if firstErr == nil {
					firstErr = fmt.Errorf("%s: %w", steps[i], err)
				}
				continue
			}
			s.Jobs.Step(job.ID, steps[i], "done", "central config mounted")
		}
		if firstErr == nil {
			firstErr = ctx.Err()
		}
		s.Jobs.Finish(job.ID, firstErr)
	}()
	writeOK(w, map[string]any{"jobId": job.ID})
}

func (s *Server) apiUpgradeOpencode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProjectID string       `json:"projectId"`
		Name      string       `json:"name"`
		All       bool         `json:"all"`
		Targets   []bulkTarget `json:"targets"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	type target struct{ pid, name, path string }
	var targets []target
	if len(body.Targets) > 0 {
		entries, err := s.resolveTargets(body.Targets)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		for _, e := range entries {
			if e.Launched && e.HasSdk("opencode") && e.Running {
				targets = append(targets, target{e.ProjectID, e.Name, e.ProjectPath})
			}
		}
	} else if body.All {
		for _, e := range s.Agg.Snapshot().Entries {
			if e.Launched && e.HasSdk("opencode") && e.Running {
				targets = append(targets, target{e.ProjectID, e.Name, e.ProjectPath})
			}
		}
	} else {
		if body.ProjectID == "" || body.Name == "" {
			writeError(w, http.StatusBadRequest, "projectId and name required (or all=true)")
			return
		}
		e, ok := s.findEntry(body.ProjectID, body.Name)
		if !ok {
			writeError(w, http.StatusNotFound, "workshop not found in inventory")
			return
		}
		targets = append(targets, target{e.ProjectID, e.Name, e.ProjectPath})
	}
	if len(targets) == 0 {
		writeError(w, http.StatusBadRequest, "no running workshops with the opencode SDK found")
		return
	}
	steps := stepLabels(targets, func(t target) (string, string) { return t.name, t.path })
	job := s.Jobs.New("upgrade-opencode", steps)
	ctx, cancel := context.WithCancel(context.Background())
	s.Jobs.RegisterCancel(job.ID, cancel)
	go func() {
		ctx, cancel := context.WithTimeout(ctx, time.Duration(len(targets))*12*time.Minute)
		defer cancel()
		var firstErr error
		for i, t := range targets {
			if ctx.Err() != nil {
				break
			}
			s.Jobs.Step(job.ID, steps[i], "running", "")
			res, err := s.OC.Upgrade(ctx, t.pid, t.name)
			if err != nil {
				detail := err.Error()
				if res != nil && res.Stderr != "" {
					detail = res.Stderr
				}
				s.Jobs.Step(job.ID, steps[i], "error", detail)
				if firstErr == nil {
					firstErr = fmt.Errorf("%s: %s", steps[i], detail)
				}
				continue
			}
			version, _ := s.OC.InstalledVersion(ctx, t.pid, t.name)
			s.Jobs.Step(job.ID, steps[i], "done", version)
		}
		if firstErr == nil {
			firstErr = ctx.Err()
		}
		s.Jobs.Finish(job.ID, firstErr)
	}()
	writeOK(w, map[string]any{"jobId": job.ID})
}

func (s *Server) apiGetSettings(w http.ResponseWriter, r *http.Request) {
	tokenSet := s.Cfg.AuthToken != ""
	writeOK(w, map[string]any{"settings": map[string]any{
		"port":              s.Cfg.Port,
		"workshopSocket":    s.Cfg.WorkshopSocket,
		"lxdSocket":         s.Cfg.LXDSocket,
		"refreshInterval":   s.Cfg.RefreshInterval.String(),
		"user":              s.Cfg.User,
		"opencodeConfigDir": s.Cfg.OpencodeConfigDir,
		"spawnRoot":         s.Cfg.SpawnRoot,
		"gitEnabled":        s.Cfg.GitEnabled,
		"lxdEnabled":        s.Cfg.LXDEnabled,
		"authTokenSet":      tokenSet,
		"inSnap":            os.Getenv("SNAP_INSTANCE_NAME") != "",
	}})
}

func (s *Server) apiPutSettings(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	allowed := map[string]bool{
		"refresh-interval": true, "git-enabled": true, "lxd-enabled": true,
		"auth-token": true, "opencode-config-dir": true, "spawn-root": true, "user": true,
	}
	for key := range body {
		if !allowed[key] {
			writeError(w, http.StatusBadRequest, "setting not editable here: "+key)
			return
		}
	}
	if err := config.ValidateSettings(body); err != nil {
		errs, ok := err.(config.SettingsErrors)
		if !ok {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid settings", "errors": errs})
		return
	}
	if err := config.SetAll(body); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeOK(w, map[string]any{"restartRequired": true})
}
