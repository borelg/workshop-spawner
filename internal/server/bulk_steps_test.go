package server_test

import (
	"fmt"
	"path/filepath"
	"testing"

	"workshop-spawner/internal/wsd"
)

// Two projects with a workshop of the same name (the spawn form's default is
// "dev") must each get their own job step, and every step must finish.
func TestBulkJobStepsDistinctForSameNameAcrossProjects(t *testing.T) {
	env := newTestEnv(t, nil)
	env.fd.Projects = append(env.fd.Projects, wsd.Project{ID: "p2", Path: filepath.Join(env.cfg.Home, "other")})
	env.fd.Workshops["p2"] = &wsd.Workshops{Workshops: []*wsd.WorkshopInfo{{
		ProjectID: "p2", Name: "dev", Base: "ubuntu@24.04", Status: "Stopped",
		Sdks: []*wsd.Sdk{{Name: "opencode"}},
	}}}
	env.do(t, "POST", "/api/refresh", "{}", false)

	for _, path := range []string{"/api/opencode/apply", "/api/squad/install"} {
		t.Run(path, func(t *testing.T) {
			rsp, data := env.do(t, "POST", path, `{"all":true}`, false)
			if rsp.StatusCode != 200 {
				t.Fatalf("%d %v", rsp.StatusCode, data)
			}
			job := waitForJob(t, env, data["jobId"].(string))
			steps := job["steps"].([]any)
			if len(steps) != 2 {
				t.Fatalf("want 2 steps, got %v", steps)
			}
			seen := map[string]bool{}
			for _, s := range steps {
				sm := s.(map[string]any)
				name := fmt.Sprint(sm["name"])
				if seen[name] {
					t.Fatalf("duplicate step name %q: %v", name, steps)
				}
				seen[name] = true
				if sm["status"] == "pending" || sm["status"] == "running" {
					t.Fatalf("step %q never finished: %v (job %v)", name, steps, job)
				}
			}
		})
	}
}
