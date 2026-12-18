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

	// hold keeps new changes in progress for this long (see HoldChanges);
	// pending tracks the changes still being held.
	hold    time.Duration
	pending map[string]*pendingChange

	LastExec    map[string]any
	LastRemount map[string]any
	LastAction  map[string]any
	LastPath    string

	requests       int
	projectFetches int
	nextID         int
}

type pendingChange struct {
	readyAt time.Time
	// apply runs the change's effect on workshop state when it settles
	// successfully; an aborted or failed change never applies.
	apply func()
}

// FailNextChange makes the next change of the given kind (an action such as
// "launch", "stop", "remove", or "remount"/"exec") finish with err as its
// change error. One-shot per kind.
func (d *Daemon) FailNextChange(kind string, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.FailNext == nil {
		d.FailNext = make(map[string]string)
	}
	d.FailNext[kind] = err.Error()
}

// HoldChanges keeps every change created from now on in progress ("Doing",
// not ready) for dur before it settles. Waits block meanwhile, honoring the
// request's timeout query and cancellation; aborting a held change settles it
// as aborted without applying its effect. dur <= 0 restores instant changes.
func (d *Daemon) HoldChanges(dur time.Duration) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.hold = dur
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
	if d.hold > 0 {
		chg := d.Changes[id]
		chg.Status, chg.Ready, chg.ReadyTime = "Doing", false, time.Time{}
		if d.pending == nil {
			d.pending = make(map[string]*pendingChange)
		}
		d.pending[id] = &pendingChange{readyAt: time.Now().Add(d.hold)}
	}
	return id
}

// onSettleLocked runs apply now for an instant change, or when a held change
// settles successfully.
func (d *Daemon) onSettleLocked(id string, apply func()) {
	if pc, ok := d.pending[id]; ok {
		pc.apply = apply
		return
	}
	apply()
}

// settleLocked completes held changes whose hold has elapsed.
func (d *Daemon) settleLocked() {
	now := time.Now()
	for id, pc := range d.pending {
		if now.Before(pc.readyAt) {
			continue
		}
		delete(d.pending, id)
		chg := d.Changes[id]
		chg.Ready, chg.ReadyTime = true, now
		if chg.Err != "" {
			chg.Status = "Error"
			continue
		}
		chg.Status = "Done"
		if pc.apply != nil {
			pc.apply()
		}
	}
}

// serveWait long-polls a change without holding the lock, like workshopd's
// /wait: it returns once the change is ready, errors when the timeout query
// elapses, and stops when the client goes away.
func (d *Daemon) serveWait(w http.ResponseWriter, r *http.Request, id string) {
	var deadline <-chan time.Time
	if t, err := time.ParseDuration(r.URL.Query().Get("timeout")); err == nil && t > 0 {
		timer := time.NewTimer(t)
		defer timer.Stop()
		deadline = timer.C
	}
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		d.mu.Lock()
		d.settleLocked()
		chg, ok := d.Changes[id]
		done := true
		switch {
		case !ok:
			d.apiError(w, 404, "not-found", "change not found")
		case chg.Ready:
			d.sync(w, chg)
		default:
			done = false
		}
		d.mu.Unlock()
		if done {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-deadline:
			d.apiError(w, 504, "timeout", "timeout waiting for change "+id)
			return
		case <-tick.C:
		}
	}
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
	d.settleLocked()
	if strings.HasPrefix(p, "/v1/changes/") && strings.HasSuffix(p, "/wait") && r.Method == "GET" {
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/v1/changes/"), "/wait")
		if chg, ok := d.Changes[id]; ok {
			if msg, ok := d.FailWaitNext[chg.Kind]; ok {
				delete(d.FailWaitNext, chg.Kind)
				d.apiError(w, 500, "internal-error", msg)
				d.mu.Unlock()
				return
			}
		}
		d.mu.Unlock()
		d.serveWait(w, r, id)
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
		// Like the SDK Store: match the query against name and summary.
		q := strings.ToLower(r.URL.Query().Get("q"))
		found := []wsd.SdkSummary{}
		for _, sdk := range d.Sdks {
			if strings.Contains(strings.ToLower(sdk.Name+" "+sdk.Summary), q) {
				found = append(found, sdk)
			}
		}
		d.sync(w, found)

	case strings.HasPrefix(p, "/v1/sdks/") && r.Method == "GET":
		name := strings.TrimPrefix(p, "/v1/sdks/")
		if info, ok := d.SdkInfo[name]; ok {
			d.sync(w, info)
		} else {
			d.apiError(w, 404, "not-found", "sdk not found")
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
			if _, held := d.pending[id]; held {
				delete(d.pending, id)
				chg.Err = "change aborted"
				chg.ReadyTime = time.Now()
			}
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
				names := body["names"]
				d.onSettleLocked(id, func() { d.applyActionStatusLocked(projectID, action, names) })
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
	ws := d.Workshops[projectID]
	if ws == nil {
		return
	}
	list, _ := names.([]any)
	if action == "remove" {
		kept := ws.Workshops[:0]
		for _, wi := range ws.Workshops {
			removed := false
			for _, n := range list {
				if ns, _ := n.(string); ns == wi.Name {
					removed = true
				}
			}
			if !removed {
				kept = append(kept, wi)
			}
		}
		ws.Workshops = kept
		return
	}
	status := ""
	switch action {
	case "stop":
		status = "Stopped"
	case "start", "launch":
		status = "Running"
	default:
		return
	}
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
