package wsdfake

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsx"
)

type ExecBehavior struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Err      string
	// StreamFor, when positive, makes the stdout websocket stream chunks
	// continuously for that duration instead of sending one message.
	StreamFor time.Duration
}

type Daemon struct {
	t  *testing.T
	mu sync.Mutex

	Projects   []wsd.Project
	Workshops  map[string]*wsd.Workshops
	Changes    map[string]*wsd.Change
	Sdks       []wsd.SdkSummary
	SdkInfo    map[string]*wsd.SdkFullInfo
	Exec       ExecBehavior
	SysVersion string

	// FailNext makes the next change of each kind fail with the mapped
	// error message (one-shot per kind).
	FailNext map[string]string

	// FailWaitNext makes the next wait of a change of each kind fail with
	// an API error, leaving the change outcome unknown (one-shot per kind).
	FailWaitNext map[string]string

	// Delay slows every response by this duration (before taking the lock).
	Delay time.Duration

	LastExec    map[string]any
	LastRemount map[string]any
	LastAction  map[string]any
	LastPath    string

	requests       int
	projectFetches int
	nextID         int
}

func (d *Daemon) RequestCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.requests
}

func (d *Daemon) ProjectFetchCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.projectFetches
}

func New(t *testing.T) (*wsd.Client, *Daemon) {
	t.Helper()
	d := &Daemon{
		t:          t,
		Workshops:  make(map[string]*wsd.Workshops),
		Changes:    make(map[string]*wsd.Change),
		SdkInfo:    make(map[string]*wsd.SdkFullInfo),
		SysVersion: "0.9.9-fake",
	}
	socket := filepath.Join(t.TempDir(), "workshop.socket")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: d}
	go srv.Serve(ln)
	t.Cleanup(func() {
		srv.Close()
		ln.Close()
	})
	return wsd.New(socket), d
}

func (d *Daemon) AddChange(kind, summary string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.newChangeLocked(kind, summary)
}

func (d *Daemon) newChangeLocked(kind, summary string) string {
	d.nextID++
	id := fmt.Sprintf("%d", d.nextID)
	d.Changes[id] = &wsd.Change{
		ID: id, Kind: kind, Summary: summary, Status: "Done", Ready: true,
		SpawnTime: time.Now(), ReadyTime: time.Now(),
	}
	if msg, ok := d.FailNext[kind]; ok {
		d.Changes[id].Err = msg
		delete(d.FailNext, kind)
	}
	return id
}

func (d *Daemon) sync(w http.ResponseWriter, result any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"type": "sync", "status": "OK", "status-code": 200, "result": result,
	})
}

func (d *Daemon) async(w http.ResponseWriter, result any, changeID string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(map[string]any{
		"type": "async", "status": "Accepted", "status-code": 202,
		"result": result, "change": changeID,
	})
}

func (d *Daemon) apiError(w http.ResponseWriter, code int, kind, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{
		"type": "error", "status": http.StatusText(code), "status-code": code,
		"result": map[string]any{"kind": kind, "message": message},
	})
}

func (d *Daemon) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	d.requests++
	delay := d.Delay
	d.mu.Unlock()
	if delay > 0 {
		time.Sleep(delay)
	}
	d.mu.Lock()
	d.LastPath = r.URL.EscapedPath()
	p := r.URL.Path
	if strings.HasPrefix(p, "/v1/tasks/") && strings.Contains(p, "/websocket/") {
		behavior := d.Exec
		d.mu.Unlock()
		d.serveTaskWS(w, r, behavior)
		return
	}
	defer d.mu.Unlock()

	switch {
	case p == "/v1/system-info" && r.Method == "GET":
		d.sync(w, wsd.SysInfo{Version: d.SysVersion, BootID: "boot-1"})

	case p == "/v1/projects" && r.Method == "GET":
		d.projectFetches++
		d.sync(w, d.Projects)

	case p == "/v1/projects" && r.Method == "POST":
		var body struct {
			Path string `json:"path"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		for _, pr := range d.Projects {
			if pr.Path == body.Path {
				d.sync(w, pr)
				return
			}
		}
		pr := wsd.Project{ID: fmt.Sprintf("proj%d", len(d.Projects)+1), Path: body.Path}
		d.Projects = append(d.Projects, pr)
		d.sync(w, pr)

	case p == "/v1/find" && r.Method == "GET":
		d.sync(w, d.Sdks)

	case strings.HasPrefix(p, "/v1/sdks/") && r.Method == "GET":
		name := strings.TrimPrefix(p, "/v1/sdks/")
		if info, ok := d.SdkInfo[name]; ok {
			d.sync(w, info)
		} else {
			d.apiError(w, 404, "not-found", "sdk not found")
		}

	case strings.HasPrefix(p, "/v1/changes/") && strings.HasSuffix(p, "/wait") && r.Method == "GET":
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/v1/changes/"), "/wait")
		if chg, ok := d.Changes[id]; ok {
			if msg, ok := d.FailWaitNext[chg.Kind]; ok {
				delete(d.FailWaitNext, chg.Kind)
				d.apiError(w, 500, "internal-error", msg)
				return
			}
			d.sync(w, chg)
		} else {
			d.apiError(w, 404, "not-found", "change not found")
		}

	case strings.HasPrefix(p, "/v1/changes/") && r.Method == "GET":
		id := strings.TrimPrefix(p, "/v1/changes/")
		if chg, ok := d.Changes[id]; ok {
			d.sync(w, chg)
		} else {
			d.apiError(w, 404, "not-found", "change not found")
		}

	case strings.HasPrefix(p, "/v1/changes/") && r.Method == "POST":
		id := strings.TrimPrefix(p, "/v1/changes/")
		if chg, ok := d.Changes[id]; ok {
			chg.Status = "Abort"
			chg.Ready = true
			d.sync(w, chg)
		} else {
			d.apiError(w, 404, "not-found", "change not found")
		}

	case p == "/v1/changes" && r.Method == "GET":
		var chgs []*wsd.Change
		for _, c := range d.Changes {
			chgs = append(chgs, c)
		}
		d.sync(w, chgs)

	default:
		d.serveProjects(w, r, p)
	}
}

func (d *Daemon) serveProjects(w http.ResponseWriter, r *http.Request, p string) {
	parts := strings.Split(strings.Trim(p, "/"), "/")
	if len(parts) < 4 || parts[0] != "v1" || parts[1] != "projects" {
		d.apiError(w, 404, "not-found", "no such endpoint: "+p)
		return
	}
	projectID := parts[2]

	if len(parts) == 4 && parts[3] == "workshops" {
		switch r.Method {
		case "GET":
			ws := d.Workshops[projectID]
			if ws == nil {
				ws = &wsd.Workshops{}
			}
			d.sync(w, ws)
		case "POST":
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			d.LastAction = body
			action, _ := body["action"].(string)
			id := d.newChangeLocked(action, action)
			chgErr := d.Changes[id].Err
			if chgErr == "" || (action == "start" && strings.Contains(strings.ToLower(chgErr), "already running")) {
				d.applyActionStatusLocked(projectID, action, body["names"])
			}
			d.async(w, nil, id)
		default:
			d.apiError(w, 405, "method-not-allowed", "bad method")
		}
		return
	}
	if len(parts) >= 5 && parts[3] == "workshops" {
		name := parts[4]
		if len(parts) == 5 && r.Method == "GET" {
			ws := d.Workshops[projectID]
			if ws != nil {
				for _, wi := range ws.Workshops {
					if wi.Name == name {
						d.sync(w, wsd.Workshop{WorkshopInfo: *wi, Path: "/p/" + name + "/workshop.yaml"})
						return
					}
				}
			}
			d.apiError(w, 404, "not-found", "workshop not found")
			return
		}
		if len(parts) == 6 && parts[5] == "actions" && r.Method == "GET" {
			d.sync(w, map[string]wsd.Action{"analyzer": {Script: "go vet ./..."}})
			return
		}
		if len(parts) == 6 && parts[5] == "mounts" && r.Method == "POST" {
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			d.LastRemount = body
			id := d.newChangeLocked("remount", "remount")
			d.async(w, nil, id)
			return
		}
		if len(parts) == 6 && parts[5] == "exec" && r.Method == "POST" {
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			d.LastExec = body
			id := d.newChangeLocked("exec", "exec")
			d.Changes[id].Tasks = []*wsd.Task{{
				ID: "t1", Kind: "exec", Summary: "exec", Status: "Done",
				Data: map[string]any{"exit-code": float64(d.Exec.ExitCode)},
			}}
			if d.Exec.Err != "" {
				d.Changes[id].Err = d.Exec.Err
			}
			d.async(w, map[string]string{"task-id": "task-" + id}, id)
			return
		}
	}
	d.apiError(w, 404, "not-found", "no such endpoint: "+p)
}

func (d *Daemon) applyActionStatusLocked(projectID, action string, names any) {
	status := ""
	switch action {
	case "stop":
		status = "Stopped"
	case "start":
		status = "Running"
	default:
		return
	}
	ws := d.Workshops[projectID]
	if ws == nil {
		return
	}
	list, _ := names.([]any)
	for _, wi := range ws.Workshops {
		for _, n := range list {
			if ns, _ := n.(string); ns == wi.Name {
				wi.Status = status
			}
		}
	}
}

func (d *Daemon) serveTaskWS(w http.ResponseWriter, r *http.Request, behavior ExecBehavior) {
	conn, err := wsx.Accept(w, r)
	if err != nil {
		d.t.Logf("ws accept: %v", err)
		return
	}
	kind := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	switch kind {
	case "stdout":
		if behavior.StreamFor > 0 {
			chunk := []byte(behavior.Stdout)
			if len(chunk) == 0 {
				chunk = []byte(strings.Repeat("x", 64<<10))
			}
			deadline := time.Now().Add(behavior.StreamFor)
			for time.Now().Before(deadline) {
				if err := conn.WriteMessage(1, chunk); err != nil {
					break
				}
			}
		} else if behavior.Stdout != "" {
			conn.WriteMessage(1, []byte(behavior.Stdout))
		}
		conn.Close()
	case "stderr":
		if behavior.Stderr != "" {
			conn.WriteMessage(1, []byte(behavior.Stderr))
		}
		conn.Close()
	default:
		conn.Close()
	}
}
