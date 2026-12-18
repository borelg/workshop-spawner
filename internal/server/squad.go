package server

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"workshop-spawner/internal/squad"
)

func (s *Server) apiGetSquad(w http.ResponseWriter, r *http.Request) {
	writeOK(w, map[string]any{"bundle": squad.BundleInfo()})
}

func (s *Server) installSquad(ctx context.Context, pid, name, path string, running bool) (string, error) {
	format := squad.FormatV1
	if running {
		if v, err := s.OC.InstalledVersion(ctx, pid, name); err == nil {
			format = squad.FormatForVersion(v)
		}
	}
	res, err := squad.Install(path, s.Cfg.UID, s.Cfg.GID, format)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("squad %s (%s format, %d files)", res.Version, res.Format, res.Written), nil
}

type squadTarget struct {
	pid, name, path string
	running         bool
}

func (s *Server) squadTargets(all bool, pid, name string, picked []bulkTarget) ([]squadTarget, int, error) {
	if len(picked) > 0 {
		entries, err := s.resolveTargets(picked)
		if err != nil {
			return nil, http.StatusNotFound, err
		}
		var out []squadTarget
		for _, e := range entries {
			if e.Launched && e.HasSdk("opencode") {
				out = append(out, squadTarget{e.ProjectID, e.Name, e.ProjectPath, e.Running})
			}
		}
		if len(out) == 0 {
			return nil, http.StatusBadRequest, fmt.Errorf("no workshops with the opencode SDK found")
		}
		return out, 0, nil
	}
	if all {
		var targets []squadTarget
		for _, e := range s.Agg.Snapshot().Entries {
			if e.Launched && e.HasSdk("opencode") {
				targets = append(targets, squadTarget{e.ProjectID, e.Name, e.ProjectPath, e.Running})
			}
		}
		if len(targets) == 0 {
			return nil, http.StatusBadRequest, fmt.Errorf("no workshops with the opencode SDK found")
		}
		return targets, 0, nil
	}
	if pid == "" || name == "" {
		return nil, http.StatusBadRequest, fmt.Errorf("projectId and name required (or all=true)")
	}
	e, ok := s.findEntry(pid, name)
	if !ok {
		return nil, http.StatusNotFound, fmt.Errorf("workshop not found in inventory")
	}
	if !e.HasSdk("opencode") {
		return nil, http.StatusBadRequest, fmt.Errorf("workshop %s does not include the opencode SDK", name)
	}
	return []squadTarget{{e.ProjectID, e.Name, e.ProjectPath, e.Running}}, 0, nil
}

func (s *Server) apiSquadInstall(w http.ResponseWriter, r *http.Request) {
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
	targets, code, err := s.squadTargets(body.All, body.ProjectID, body.Name, body.Targets)
	if err != nil {
		writeError(w, code, err.Error())
		return
	}
	steps := stepLabels(targets, func(t squadTarget) (string, string) { return t.name, t.path })
	job := s.Jobs.New("install-squad", steps)
	ctx, cancel := context.WithCancel(context.Background())
	s.Jobs.RegisterCancel(job.ID, cancel)
	go func() {
		ctx, cancel := context.WithTimeout(ctx, time.Duration(len(targets))*2*time.Minute)
		defer cancel()
		var firstErr error
		for i, t := range targets {
			if ctx.Err() != nil {
				break
			}
			s.Jobs.Step(job.ID, steps[i], "running", "")
			detail, err := s.installSquad(ctx, t.pid, t.name, t.path, t.running)
			if err != nil {
				s.Jobs.Step(job.ID, steps[i], "error", err.Error())
				if firstErr == nil {
					firstErr = fmt.Errorf("%s: %w", steps[i], err)
				}
				continue
			}
			s.Jobs.Step(job.ID, steps[i], "done", detail)
		}
		if firstErr == nil {
			firstErr = ctx.Err()
		}
		s.Jobs.Finish(job.ID, firstErr)
	}()
	writeOK(w, map[string]any{"jobId": job.ID})
}

func (s *Server) apiSquadUninstall(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ProjectID string `json:"projectId"`
		Name      string `json:"name"`
		All       bool   `json:"all"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	targets, code, err := s.squadTargets(body.All, body.ProjectID, body.Name, nil)
	if err != nil {
		writeError(w, code, err.Error())
		return
	}
	steps := stepLabels(targets, func(t squadTarget) (string, string) { return t.name, t.path })
	job := s.Jobs.New("uninstall-squad", steps)
	ctx, cancel := context.WithCancel(context.Background())
	s.Jobs.RegisterCancel(job.ID, cancel)
	go func() {
		defer cancel()
		var firstErr error
		for i, t := range targets {
			if ctx.Err() != nil {
				break
			}
			s.Jobs.Step(job.ID, steps[i], "running", "")
			res, err := squad.Uninstall(t.path)
			if err != nil {
				s.Jobs.Step(job.ID, steps[i], "error", err.Error())
				if firstErr == nil {
					firstErr = fmt.Errorf("%s: %w", steps[i], err)
				}
				continue
			}
			detail := fmt.Sprintf("removed %d files", res.Removed)
			if len(res.Kept) > 0 {
				detail += fmt.Sprintf(", kept %d modified", len(res.Kept))
			}
			s.Jobs.Step(job.ID, steps[i], "done", detail)
		}
		if firstErr == nil {
			firstErr = ctx.Err()
		}
		s.Jobs.Finish(job.ID, firstErr)
	}()
	writeOK(w, map[string]any{"jobId": job.ID})
}
