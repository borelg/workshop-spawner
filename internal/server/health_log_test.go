package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"workshop-spawner/internal/config"
	"workshop-spawner/internal/enrich"
	"workshop-spawner/internal/inventory"
	"workshop-spawner/internal/server"
	"workshop-spawner/internal/wsd"
)

func healthz(t *testing.T, h http.Handler) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest("GET", "/healthz", nil)
	req.Host = "127.0.0.1"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("healthz body %q: %v", rec.Body.String(), err)
	}
	return rec.Code, body
}

// healthServer wires a server whose backends are missing sockets, so the
// first refresh records workshopd (and, when enabled, LXD) as unreachable.
func healthServer(t *testing.T, lxdEnabled, refresh bool) http.Handler {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{Port: 8484, User: "tester", Home: dir, SpawnRoot: dir, LXDEnabled: lxdEnabled}
	client := wsd.New(filepath.Join(dir, "missing-workshop.socket"))
	var lxd *enrich.LXD
	if lxdEnabled {
		lxd = enrich.NewLXD(filepath.Join(dir, "missing-lxd.socket"), "")
	}
	agg := inventory.New(client, nil, lxd, nil, false, lxdEnabled)
	if refresh {
		agg.Refresh(context.Background())
	}
	srv, err := server.New(cfg, client, agg, nil, lxd)
	if err != nil {
		t.Fatal(err)
	}
	return srv.Handler()
}

func TestHealthzOKWhenBackendsHealthy(t *testing.T) {
	env := newTestEnv(t, nil)
	code, body := healthz(t, env.srv.Handler())
	if code != 200 || body["status"] != "ok" || body["workshopd"] != true {
		t.Fatalf("healthy env: %d %v", code, body)
	}
	if body["lxdEnabled"] != false || body["lxd"] != false {
		t.Fatalf("lxd disabled in this env must read lxdEnabled=false lxd=false: %v", body)
	}
}

func TestHealthzDegradedWhenWorkshopdDown(t *testing.T) {
	code, body := healthz(t, healthServer(t, false, true))
	if code != 503 || body["status"] != "degraded" || body["workshopd"] != false {
		t.Fatalf("workshopd down: %d %v", code, body)
	}
}

func TestHealthzDegradedWhenEnabledLXDDown(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.LXDEnabled = true })
	// the env's fake LXD answers, so the enabled backend is healthy...
	if code, body := healthz(t, env.srv.Handler()); code != 200 || body["lxd"] != true {
		t.Fatalf("enabled healthy lxd: %d %v", code, body)
	}
	// ...while an unreachable LXD degrades health although workshopd is up.
	badLXD := enrich.NewLXD(filepath.Join(t.TempDir(), "missing-lxd.socket"), "")
	agg := inventory.New(env.client, nil, badLXD, nil, false, true)
	agg.Refresh(context.Background())
	srv, err := server.New(env.cfg, env.client, agg, nil, badLXD)
	if err != nil {
		t.Fatal(err)
	}
	code, body := healthz(t, srv.Handler())
	if code != 503 || body["status"] != "degraded" || body["workshopd"] != true || body["lxd"] != false {
		t.Fatalf("lxd down: %d %v", code, body)
	}
}

func TestHealthzStartingBeforeFirstRefresh(t *testing.T) {
	code, body := healthz(t, healthServer(t, false, false))
	if code != 200 || body["status"] != "starting" || body["workshopd"] != false {
		t.Fatalf("before first refresh: %d %v", code, body)
	}
}

func TestHealthzNeedsNoToken(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.AuthToken = "s3cret-token" })
	if code, _ := healthz(t, env.srv.Handler()); code != 200 {
		t.Fatalf("healthz with auth enabled: %d", code)
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestRequestLogNeverContainsTokens(t *testing.T) {
	const token = "secret" // the bearer testEnv.do sends when auth is true
	env := newTestEnv(t, func(c *config.Config) { c.AuthToken = token })
	var buf syncBuf
	env.srv.SetLogger(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))

	env.do(t, "GET", "/api/snapshot", "", true)                           // authorized read
	env.do(t, "GET", "/api/snapshot?token="+token, "", false)             // token in query (rejected)
	env.do(t, "POST", "/api/refresh", "{}", true)                         // mutation with bearer + CSRF
	env.do(t, "PUT", "/api/settings", `{"auth-token":"`+token+`"}`, true) // token in a body

	out := buf.String()
	if strings.Contains(out, token) || strings.Contains(out, env.csrf) {
		t.Fatalf("request log leaked a secret:\n%s", out)
	}
	var lines []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("log line is not JSON: %q", l)
		}
		lines = append(lines, m)
	}
	if len(lines) != 4 {
		t.Fatalf("want one line per request, got %d:\n%s", len(lines), out)
	}
	first := lines[0]
	if first["method"] != "GET" || first["path"] != "/api/snapshot" || first["status"] != float64(200) || first["ms"] == nil {
		t.Fatalf("log line fields: %v", first)
	}
	if lines[1]["path"] != "/api/snapshot" || lines[1]["status"] != float64(401) || lines[1]["level"] != "INFO" {
		t.Fatalf("rejected request should log path without query at INFO: %v", lines[1])
	}
	if lines[0]["level"] != "DEBUG" || lines[2]["level"] != "INFO" {
		t.Fatalf("successful GET logs at DEBUG, mutation at INFO: %v / %v", lines[0], lines[2])
	}
}
