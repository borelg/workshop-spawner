package inventory

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"workshop-spawner/internal/enrich"
	"workshop-spawner/internal/squad"
	"workshop-spawner/internal/wsd"
)

type OCInfo struct {
	Installed    string    `json:"installed,omitempty"`
	Latest       string    `json:"latest,omitempty"`
	UpToDate     bool      `json:"upToDate"`
	ConfigSource string    `json:"configSource,omitempty"`
	Centralized  bool      `json:"centralized"`
	CheckedAt    time.Time `json:"checkedAt,omitempty"`
	Error        string    `json:"error,omitempty"`
}

type SquadInfo struct {
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	Outdated  bool   `json:"outdated"`
}

type Entry struct {
	ProjectID      string           `json:"projectId"`
	ProjectPath    string           `json:"projectPath"`
	Name           string           `json:"name"`
	DefinitionPath string           `json:"definitionPath,omitempty"`
	Base           string           `json:"base,omitempty"`
	Runtime        string           `json:"runtime,omitempty"`
	Status         string           `json:"status"`
	Running        bool             `json:"running"`
	Hostname       string           `json:"hostname,omitempty"`
	Notes          []string         `json:"notes,omitempty"`
	SDKs           []*wsd.Sdk       `json:"sdks,omitempty"`
	Launched       bool             `json:"launched"`
	Git            *enrich.GitInfo  `json:"git,omitempty"`
	Stats          *enrich.LXDStats `json:"stats,omitempty"`
	LockID         string           `json:"lockId,omitempty"`
	Orphaned       bool             `json:"orphaned"`
	OC             *OCInfo          `json:"opencode,omitempty"`
	Squad          *SquadInfo       `json:"squad,omitempty"`
}

func IsRunningStatus(status string) bool {
	s := strings.ToLower(status)
	return s == "ready" || s == "running"
}

func (e Entry) HasSdk(name string) bool {
	for _, s := range e.SDKs {
		if s.Name == name {
			return true
		}
	}
	return false
}

type Orphan struct {
	Instance  string    `json:"instance"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"createdAt"`
}

type Snapshot struct {
	Entries         []Entry   `json:"entries"`
	Orphans         []Orphan  `json:"orphans"`
	DaemonVersion   string    `json:"daemonVersion,omitempty"`
	DaemonError     string    `json:"daemonError,omitempty"`
	LXDError        string    `json:"lxdError,omitempty"`
	RefreshInterval float64   `json:"refreshInterval"`
	TakenAt         time.Time `json:"takenAt"`
}

type OCAnnotator interface {
	Annotate(ctx context.Context, projectID, projectPath, name string, sdks []*wsd.Sdk, running bool) *OCInfo
}

type Aggregator struct {
	client *wsd.Client
	git    *enrich.Git
	lxd    *enrich.LXD
	oc     OCAnnotator

	gitEnabled bool
	lxdEnabled bool

	mu       sync.RWMutex
	interval time.Duration
	snap     Snapshot

	flightMu sync.Mutex
	flight   chan struct{}

	// beforeRefresh, when set, runs at the start of refresh (test seam).
	beforeRefresh func()
}

func New(client *wsd.Client, git *enrich.Git, lxd *enrich.LXD, oc OCAnnotator, gitEnabled, lxdEnabled bool) *Aggregator {
	return &Aggregator{
		client: client, git: git, lxd: lxd, oc: oc, gitEnabled: gitEnabled, lxdEnabled: lxdEnabled,
		snap: Snapshot{Entries: []Entry{}, Orphans: []Orphan{}},
	}
}

func (a *Aggregator) Snapshot() Snapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.snap
}

func (a *Aggregator) Run(ctx context.Context, interval time.Duration) {
	a.mu.Lock()
	a.interval = interval
	a.mu.Unlock()
	a.Refresh(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.Refresh(ctx)
		}
	}
}

// Refresh coalesces concurrent callers (ticker + POST /api/refresh) into a
// single run; late callers wait for the in-flight run's snapshot.
func (a *Aggregator) Refresh(ctx context.Context) {
	a.flightMu.Lock()
	if done := a.flight; done != nil {
		a.flightMu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
		}
		return
	}
	done := make(chan struct{})
	a.flight = done
	a.flightMu.Unlock()
	// Deferred so a panic in refresh still releases waiters and the slot.
	defer func() {
		a.flightMu.Lock()
		a.flight = nil
		a.flightMu.Unlock()
		close(done)
	}()

	a.refresh(ctx)
}

func (a *Aggregator) refresh(ctx context.Context) {
	if a.beforeRefresh != nil {
		a.beforeRefresh()
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	snap := Snapshot{TakenAt: time.Now(), Entries: []Entry{}, Orphans: []Orphan{}}

	info, err := a.client.SysInfo(ctx)
	if err != nil {
		log.Printf("workshopd unreachable: %v", err)
		snap.DaemonError = err.Error()
		a.store(snap)
		return
	}
	snap.DaemonVersion = info.Version

	projects, err := a.client.Projects(ctx)
	if err != nil {
		log.Printf("cannot list projects: %v", err)
		snap.DaemonError = err.Error()
		a.store(snap)
		return
	}

	entries := snap.Entries
	for _, p := range projects {
		ws, err := a.client.Workshops(ctx, p.ID)
		if err != nil {
			continue
		}
		base := len(entries)
		for _, wi := range ws.Workshops {
			entries = append(entries, Entry{
				ProjectID:   p.ID,
				ProjectPath: p.Path,
				Name:        wi.Name,
				Base:        wi.Base,
				Runtime:     wi.Runtime,
				Status:      wi.Status,
				Running:     IsRunningStatus(wi.Status),
				Hostname:    wi.Hostname,
				Notes:       wi.Notes,
				SDKs:        wi.Sdks,
				Launched:    true,
			})
		}
		for _, f := range ws.Files {
			found := false
			for i := base; i < len(entries); i++ {
				if entries[i].Name == f.Name {
					entries[i].DefinitionPath = f.Path
					found = true
					break
				}
			}
			if !found {
				entries = append(entries, Entry{
					ProjectID:      p.ID,
					ProjectPath:    p.Path,
					Name:           f.Name,
					DefinitionPath: f.Path,
					Status:         "Not launched",
				})
			}
		}
	}

	lockIDs := make(map[string]string)
	for i := range entries {
		e := &entries[i]
		if _, ok := lockIDs[e.ProjectPath]; !ok {
			data, err := os.ReadFile(filepath.Join(e.ProjectPath, ".workshop.lock"))
			if err == nil {
				lockIDs[e.ProjectPath] = strings.TrimSpace(string(data))
			} else {
				lockIDs[e.ProjectPath] = ""
			}
		}
		e.LockID = lockIDs[e.ProjectPath]
		if e.DefinitionPath == "" {
			candidate := filepath.Join(e.ProjectPath, "workshop.yaml")
			if _, err := os.Stat(candidate); err == nil {
				e.DefinitionPath = candidate
			}
		}
		if st := squad.Status(e.ProjectPath); st.Installed {
			e.Squad = &SquadInfo{Installed: true, Version: st.Version, Outdated: st.Outdated}
		}
	}

	var instances []enrich.LXDInstance
	if a.lxdEnabled && a.lxd != nil {
		instances, err = a.lxd.Instances(ctx)
		if err != nil {
			snap.LXDError = err.Error()
		}
	}

	matched := make(map[string]bool)
	taken := make([]bool, len(entries))
	type statFetch struct {
		entry int
		inst  enrich.LXDInstance
	}
	var fetches []statFetch
	if len(instances) > 0 {
		for i := range entries {
			e := &entries[i]
			if e.LockID == "" {
				continue
			}
			want := e.Name + "-" + e.LockID
			for _, inst := range instances {
				if matched[inst.Name] || inst.Name != want {
					continue
				}
				fetches = append(fetches, statFetch{i, inst})
				matched[inst.Name] = true
				taken[i] = true
				break
			}
		}
		for i := range entries {
			e := &entries[i]
			if taken[i] {
				continue
			}
			for _, inst := range instances {
				if matched[inst.Name] || !enrich.NameMatch(inst, e.Name) {
					continue
				}
				fetches = append(fetches, statFetch{i, inst})
				matched[inst.Name] = true
				taken[i] = true
				break
			}
		}
		for i := range entries {
			e := &entries[i]
			if taken[i] || e.LockID == "" {
				continue
			}
			var candidates []enrich.LXDInstance
			for _, inst := range instances {
				if !matched[inst.Name] && enrich.LockMatch(inst, e.LockID) {
					candidates = append(candidates, inst)
				}
			}
			if len(candidates) == 1 {
				fetches = append(fetches, statFetch{i, candidates[0]})
				matched[candidates[0].Name] = true
				taken[i] = true
			}
		}
	}
	if len(fetches) > 0 {
		results := make([]enrich.LXDStats, len(fetches))
		sem := make(chan struct{}, 8)
		var swg sync.WaitGroup
		for j, f := range fetches {
			swg.Add(1)
			go func(j int, inst enrich.LXDInstance) {
				defer swg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				results[j] = a.lxd.Stats(ctx, inst)
			}(j, f.inst)
		}
		swg.Wait()
		for j, f := range fetches {
			entries[f.entry].Stats = &results[j]
		}
	}

	var wg sync.WaitGroup
	for i := range entries {
		e := &entries[i]
		if a.gitEnabled && a.git != nil {
			wg.Add(1)
			go func(e *Entry) {
				defer wg.Done()
				g := a.git.Info(ctx, e.ProjectPath)
				e.Git = &g
			}(e)
		}
		if a.oc != nil && e.Launched {
			wg.Add(1)
			go func(e *Entry) {
				defer wg.Done()
				e.OC = a.oc.Annotate(ctx, e.ProjectID, e.ProjectPath, e.Name, e.SDKs, e.Running)
			}(e)
		}
	}
	wg.Wait()

	for _, inst := range instances {
		if matched[inst.Name] || !enrich.LooksLikeWorkshop(inst) {
			continue
		}
		snap.Orphans = append(snap.Orphans, Orphan{Instance: inst.Name, Status: inst.Status, CreatedAt: inst.CreatedAt})
	}

	sort.Slice(entries, func(i, j int) bool {
		ti, tj := lastUsed(entries[i]), lastUsed(entries[j])
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		if entries[i].ProjectPath != entries[j].ProjectPath {
			return entries[i].ProjectPath < entries[j].ProjectPath
		}
		return entries[i].Name < entries[j].Name
	})
	snap.Entries = entries
	a.store(snap)
}

func lastUsed(e Entry) time.Time {
	if e.Stats != nil && !e.Stats.LastUsedAt.IsZero() {
		return e.Stats.LastUsedAt
	}
	return time.Time{}
}

func (a *Aggregator) store(snap Snapshot) {
	a.mu.Lock()
	snap.RefreshInterval = a.interval.Seconds()
	a.snap = snap
	a.mu.Unlock()
}
