package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"workshop-spawner/internal/config"
	"workshop-spawner/internal/enrich"
	"workshop-spawner/internal/inventory"
	"workshop-spawner/internal/oc"
	"workshop-spawner/internal/terminal"
	"workshop-spawner/internal/wsd"
)

//go:embed templates static
var content embed.FS

type Server struct {
	Cfg    config.Config
	Client *wsd.Client
	Agg    *inventory.Aggregator
	OC     *oc.Manager
	LXD    *enrich.LXD
	Jobs   *JobManager
	// LaunchTerminal opens a terminal in a project folder; tests replace it
	// so they never spawn a real emulator on the developer's desktop.
	LaunchTerminal func(uid, gid int, groups []uint32, dir, workshop string) error
	logger         atomic.Pointer[slog.Logger]
	csrf           string
	pages          map[string]*template.Template
}

func New(cfg config.Config, client *wsd.Client, agg *inventory.Aggregator, ocm *oc.Manager, lxd *enrich.LXD) (*Server, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	s := &Server{
		Cfg:            cfg,
		Client:         client,
		Agg:            agg,
		OC:             ocm,
		LXD:            lxd,
		Jobs:           NewJobManager(),
		LaunchTerminal: terminal.Launch,
		csrf:           hex.EncodeToString(buf),
		pages:          make(map[string]*template.Template),
	}
	for _, page := range []string{"inventory", "detail", "spawn", "config", "settings"} {
		tpl, err := template.ParseFS(content, "templates/layout.html", "templates/"+page+".html")
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", page, err)
		}
		s.pages[page] = tpl
	}
	return s, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	staticFS, _ := fs.Sub(content, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(staticFS)))

	mux.HandleFunc("GET /{$}", s.page("inventory"))
	mux.HandleFunc("GET /w/{pid}/{name}", s.page("detail"))
	mux.HandleFunc("GET /spawn", s.page("spawn"))
	mux.HandleFunc("GET /config", s.page("config"))
	mux.HandleFunc("GET /settings", s.page("settings"))
	mux.HandleFunc("GET /healthz", s.healthz)

	mux.HandleFunc("GET /api/snapshot", s.apiSnapshot)
	mux.HandleFunc("POST /api/refresh", s.apiRefresh)
	mux.HandleFunc("GET /api/workshops/{pid}/{name}", s.apiWorkshop)
	mux.HandleFunc("POST /api/workshops/{pid}/{name}/actions", s.apiAction)
	mux.HandleFunc("POST /api/workshops/{pid}/{name}/terminal", s.apiTerminal)
	mux.HandleFunc("GET /api/workshops/{pid}/{name}/devices", s.apiDevices)
	mux.HandleFunc("POST /api/workshops/{pid}/{name}/devices/attach", s.apiDeviceAttach)
	mux.HandleFunc("POST /api/workshops/{pid}/{name}/devices/detach", s.apiDeviceDetach)
	mux.HandleFunc("POST /api/workshops/{pid}/{name}/devices/make-safe", s.apiDeviceMakeSafe)
	mux.HandleFunc("POST /api/orphans/{name}/remove", s.apiOrphanRemove)
	mux.HandleFunc("GET /api/changes/{id}", s.apiChange)
	mux.HandleFunc("POST /api/changes/{id}/abort", s.apiAbortChange)
	mux.HandleFunc("GET /api/sdks/find", s.apiFindSdks)
	mux.HandleFunc("GET /api/sdks/{name}", s.apiSdkInfo)
	mux.HandleFunc("POST /api/spawn", s.apiSpawn)
	mux.HandleFunc("GET /api/jobs", s.apiJobs)
	mux.HandleFunc("GET /api/jobs/{id}", s.apiJob)
	mux.HandleFunc("POST /api/jobs/{id}/cancel", s.apiCancelJob)
	mux.HandleFunc("GET /api/opencode/config", s.apiGetOCConfig)
	mux.HandleFunc("PUT /api/opencode/config", s.apiPutOCConfig)
	mux.HandleFunc("POST /api/opencode/apply", s.apiApplyOCConfig)
	mux.HandleFunc("POST /api/opencode/upgrade", s.apiUpgradeOpencode)
	mux.HandleFunc("GET /api/squad", s.apiGetSquad)
	mux.HandleFunc("POST /api/squad/install", s.apiSquadInstall)
	mux.HandleFunc("POST /api/squad/uninstall", s.apiSquadUninstall)
	mux.HandleFunc("GET /api/settings", s.apiGetSettings)
	mux.HandleFunc("PUT /api/settings", s.apiPutSettings)

	return s.logRequests(s.secure(mux))
}

// SetLogger replaces the request logger (default: slog.Default()).
func (s *Server) SetLogger(l *slog.Logger) { s.logger.Store(l) }

func (s *Server) log() *slog.Logger {
	if l := s.logger.Load(); l != nil {
		return l
	}
	return slog.Default()
}

// healthz reports the last inventory snapshot's view of workshopd and LXD
// (cheap: it never calls either daemon): 200 "ok", or "starting" before the
// first refresh; 503 "degraded" when an enabled backend failed its last refresh.
func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	snap := s.Agg.Snapshot()
	wsdOK := snap.DaemonError == ""
	lxdOK := s.Cfg.LXDEnabled && snap.LXDError == ""
	status, code := "ok", http.StatusOK
	switch {
	case snap.TakenAt.IsZero():
		// alive, but no refresh has completed yet: backends are unknown
		status, wsdOK, lxdOK = "starting", false, false
	case !wsdOK || (s.Cfg.LXDEnabled && !lxdOK):
		status, code = "degraded", http.StatusServiceUnavailable
	}
	writeJSON(w, code, map[string]any{
		"status": status, "workshopd": wsdOK, "lxd": lxdOK, "lxdEnabled": s.Cfg.LXDEnabled,
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// logRequests writes one line per request: method, path (never the query
// string or headers, so no tokens), status and duration. Mutations and
// failures log at Info; routine successful reads (UI polling) at Debug.
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		level := slog.LevelDebug
		if r.Method != http.MethodGet || rec.status >= 400 {
			level = slog.LevelInfo
		}
		s.log().LogAttrs(r.Context(), level, "request",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", rec.status),
			slog.Int64("ms", time.Since(start).Milliseconds()),
		)
	})
}

func (s *Server) secure(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")

		if !s.hostAllowed(r.Host) {
			writeError(w, http.StatusForbidden, "host not allowed")
			return
		}

		if s.Cfg.AuthToken != "" && r.URL.Path != "/healthz" {
			auth := r.Header.Get("Authorization")
			token := auth
			// RFC 7235: the auth scheme is case-insensitive.
			if len(auth) >= 7 && strings.EqualFold(auth[:7], "bearer ") {
				token = auth[7:]
			}
			if subtle.ConstantTimeCompare([]byte(token), []byte(s.Cfg.AuthToken)) != 1 {
				writeError(w, http.StatusUnauthorized, "authentication required")
				return
			}
		}

		if r.Method == "POST" || r.Method == "PUT" || r.Method == "DELETE" {
			if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
				writeError(w, http.StatusForbidden, "cross-origin request rejected")
				return
			}
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(s.csrf)) != 1 {
				writeError(w, http.StatusForbidden, "missing or invalid CSRF token")
				return
			}
		}

		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) hostAllowed(host string) bool {
	hostname, port, err := net.SplitHostPort(host)
	if err != nil {
		hostname, port = host, ""
	}
	if strings.HasPrefix(hostname, "[") && strings.HasSuffix(hostname, "]") {
		hostname = hostname[1 : len(hostname)-1]
	}
	switch strings.ToLower(hostname) {
	case "127.0.0.1", "localhost", "::1":
	default:
		return false
	}
	return port == "" || port == strconv.Itoa(s.Cfg.Port)
}

func (s *Server) page(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{
			Name: "csrf_token", Value: s.csrf, Path: "/", SameSite: http.SameSiteStrictMode, HttpOnly: true,
		})
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		data := map[string]any{
			"Page": name,
			"PID":  r.PathValue("pid"),
			"Name": r.PathValue("name"),
			"CSRF": s.csrf,
		}
		if err := s.pages[name].ExecuteTemplate(w, "layout", data); err != nil {
			log.Printf("template %s: %v", name, err)
		}
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"ok": false, "error": msg})
}

func writeOK(w http.ResponseWriter, v map[string]any) {
	if v == nil {
		v = map[string]any{}
	}
	v["ok"] = true
	writeJSON(w, http.StatusOK, v)
}

func decodeBody(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4<<20))
	return dec.Decode(v)
}

func (s *Server) findEntry(pid, name string) (inventory.Entry, bool) {
	snap := s.Agg.Snapshot()
	for _, e := range snap.Entries {
		if e.ProjectID == pid && e.Name == name {
			return e, true
		}
	}
	return inventory.Entry{}, false
}

func (s *Server) httpServer() *http.Server {
	return &http.Server{
		Addr:              s.Cfg.ListenAddr(),
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

func (s *Server) ListenAndServe(ctx context.Context) error {
	srv := s.httpServer()
	errCh := make(chan error, 1)
	go func() { errCh <- srv.ListenAndServe() }()
	log.Printf("Workshop Spawner listening on http://%s", srv.Addr)
	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		log.Printf("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}
