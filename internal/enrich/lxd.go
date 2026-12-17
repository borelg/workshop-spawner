package enrich

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type LXDInstance struct {
	Name       string                       `json:"name"`
	Status     string                       `json:"status"`
	Type       string                       `json:"type"`
	CreatedAt  time.Time                    `json:"created_at"`
	LastUsedAt time.Time                    `json:"last_used_at"`
	Config     map[string]string            `json:"config"`
	Devices    map[string]map[string]string `json:"devices"`
}

type LXDStats struct {
	Instance   string    `json:"instance,omitempty"`
	Status     string    `json:"status"`
	CPUPercent float64   `json:"cpuPercent"`
	MemUsage   uint64    `json:"memUsage"`
	MemTotal   uint64    `json:"memTotal"`
	DiskUsage  uint64    `json:"diskUsage"`
	CreatedAt  time.Time `json:"createdAt"`
	LastUsedAt time.Time `json:"lastUsedAt"`
}

type lxdEnvelope struct {
	Type       string          `json:"type"`
	StatusCode int             `json:"status_code"`
	Status     string          `json:"status"`
	Metadata   json.RawMessage `json:"metadata"`
	Error      string          `json:"error"`
}

type LXD struct {
	socketPath string
	project    string
	http       *http.Client
	mu         sync.Mutex
	cpuPrev    map[string]cpuSample
}

type cpuSample struct {
	usage int64
	at    time.Time
}

func NewLXD(socketPath, project string) *LXD {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socketPath)
		},
	}
	return &LXD{
		socketPath: socketPath,
		project:    project,
		http:       &http.Client{Transport: transport, Timeout: 10 * time.Second},
		cpuPrev:    make(map[string]cpuSample),
	}
}

func (l *LXD) get(ctx context.Context, path string, out any) error {
	return l.do(ctx, "GET", path, nil, out)
}

func (l *LXD) do(ctx context.Context, method, path string, body any, out any) error {
	u, err := url.Parse("http://localhost" + path)
	if err != nil {
		return err
	}
	if l.project != "" && l.project != "default" {
		q := u.Query()
		q.Set("project", l.project)
		u.RawQuery = q.Encode()
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), reader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rsp, err := l.http.Do(req)
	if err != nil {
		return fmt.Errorf("cannot communicate with LXD: %w", err)
	}
	defer rsp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(rsp.Body, 32<<20))
	if err != nil {
		return err
	}
	var env lxdEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return fmt.Errorf("cannot decode LXD response: %w", err)
	}
	if env.Type == "error" {
		return fmt.Errorf("LXD error: %s", env.Error)
	}
	if out != nil && len(env.Metadata) > 0 {
		if err := json.Unmarshal(env.Metadata, out); err != nil {
			return fmt.Errorf("cannot unmarshal LXD metadata: %w", err)
		}
	}
	return nil
}

func (l *LXD) GetInstance(ctx context.Context, name string) (*LXDInstance, error) {
	var inst LXDInstance
	if err := l.get(ctx, "/1.0/instances/"+url.PathEscape(name), &inst); err != nil {
		return nil, err
	}
	return &inst, nil
}

func (l *LXD) DeleteInstance(ctx context.Context, name string) error {
	return l.do(ctx, "DELETE", "/1.0/instances/"+url.PathEscape(name), nil, nil)
}

func (l *LXD) PatchDevices(ctx context.Context, name string, devices map[string]any) error {
	return l.do(ctx, "PATCH", "/1.0/instances/"+url.PathEscape(name), map[string]any{"devices": devices}, nil)
}

func (l *LXD) Instances(ctx context.Context) ([]LXDInstance, error) {
	var instances []LXDInstance
	if err := l.get(ctx, "/1.0/instances?recursion=1", &instances); err != nil {
		return nil, err
	}
	return instances, nil
}

type lxdState struct {
	CPU struct {
		Usage int64 `json:"usage"`
	} `json:"cpu"`
	Memory struct {
		Usage uint64 `json:"usage"`
		Total uint64 `json:"total"`
	} `json:"memory"`
	Disk map[string]struct {
		Usage uint64 `json:"usage"`
	} `json:"disk"`
}

func (l *LXD) Stats(ctx context.Context, inst LXDInstance) LXDStats {
	stats := LXDStats{
		Instance:   inst.Name,
		Status:     inst.Status,
		CreatedAt:  inst.CreatedAt,
		LastUsedAt: inst.LastUsedAt,
	}
	if !strings.EqualFold(inst.Status, "Running") && !strings.EqualFold(inst.Status, "Ready") {
		return stats
	}
	var state lxdState
	if err := l.get(ctx, "/1.0/instances/"+url.PathEscape(inst.Name)+"/state", &state); err != nil {
		return stats
	}
	stats.MemUsage = state.Memory.Usage
	stats.MemTotal = state.Memory.Total
	for _, d := range state.Disk {
		stats.DiskUsage += d.Usage
	}
	now := time.Now()
	l.mu.Lock()
	prev, ok := l.cpuPrev[inst.Name]
	l.cpuPrev[inst.Name] = cpuSample{usage: state.CPU.Usage, at: now}
	l.mu.Unlock()
	if ok && state.CPU.Usage >= prev.usage {
		elapsed := now.Sub(prev.at).Seconds()
		if elapsed > 0 {
			stats.CPUPercent = float64(state.CPU.Usage-prev.usage) / 1e9 / elapsed * 100
		}
	}
	return stats
}

func LooksLikeWorkshop(inst LXDInstance) bool {
	if strings.HasPrefix(inst.Name, "workshop") {
		return true
	}
	for k := range inst.Config {
		if strings.HasPrefix(k, "user.workshop") {
			return true
		}
	}
	return false
}

func NameMatch(inst LXDInstance, name string) bool {
	if name == "" {
		return false
	}
	if inst.Name == name || strings.HasPrefix(inst.Name, name+"-") || strings.HasSuffix(inst.Name, "-"+name) {
		return true
	}
	for _, v := range inst.Config {
		if v == name {
			return true
		}
	}
	return false
}

func LockMatch(inst LXDInstance, lockID string) bool {
	if lockID == "" {
		return false
	}
	if strings.Contains(inst.Name, lockID) {
		return true
	}
	for _, v := range inst.Config {
		if strings.Contains(v, lockID) {
			return true
		}
	}
	return false
}

func MatchInstance(inst LXDInstance, name, lockID string) bool {
	return NameMatch(inst, name) || LockMatch(inst, lockID)
}
