package oc

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

	"workshop-spawner/internal/inventory"
	"workshop-spawner/internal/wsd"
)

var versionRe = regexp.MustCompile(`\d+\.\d+\.\d+`)

const opencodeBin = "/var/lib/workshop/sdk/opencode/bin/opencode"

type Manager struct {
	Client *wsd.Client
	Store  *Store
	Npm    *Npm

	mu       sync.Mutex
	versions map[string]versionEntry
}

type versionEntry struct {
	version string
	err     string
	at      time.Time
}

func NewManager(client *wsd.Client, store *Store, npm *Npm) *Manager {
	return &Manager{Client: client, Store: store, Npm: npm, versions: make(map[string]versionEntry)}
}

func HasOpencode(sdks []*wsd.Sdk) bool {
	for _, s := range sdks {
		if s.Name == "opencode" {
			return true
		}
	}
	return false
}

func (m *Manager) InstalledVersion(ctx context.Context, projectID, name string) (string, error) {
	key := projectID + "/" + name
	m.mu.Lock()
	if e, ok := m.versions[key]; ok && time.Since(e.at) < 5*time.Minute {
		m.mu.Unlock()
		if e.err != "" {
			return "", errString(e.err)
		}
		return e.version, nil
	}
	m.mu.Unlock()

	root := 0
	res, err := m.Client.Exec(ctx, projectID, name, wsd.ExecOptions{
		Command: []string{opencodeBin, "--version"},
		UserID:  &root,
		GroupID: &root,
		Timeout: 30 * time.Second,
	})
	version := ""
	if res != nil {
		version = versionRe.FindString(res.Stdout)
	}
	e := versionEntry{version: version, at: time.Now()}
	if err != nil && version == "" {
		e.err = err.Error()
	}
	m.mu.Lock()
	m.versions[key] = e
	m.mu.Unlock()
	if e.err != "" {
		return "", errString(e.err)
	}
	return version, nil
}

type errString string

func (e errString) Error() string { return string(e) }

func (m *Manager) invalidate(projectID, name string) {
	m.mu.Lock()
	delete(m.versions, projectID+"/"+name)
	m.mu.Unlock()
}

func (m *Manager) Upgrade(ctx context.Context, projectID, name string) (*wsd.ExecResult, error) {
	root := 0
	res, err := m.Client.Exec(ctx, projectID, name, wsd.ExecOptions{
		Command: []string{opencodeBin, "upgrade"},
		UserID:  &root,
		GroupID: &root,
		Timeout: 10 * time.Minute,
	})
	m.invalidate(projectID, name)
	return res, err
}

func (m *Manager) Latest(ctx context.Context) string {
	v, _ := m.Npm.Latest(ctx)
	return v
}

func (m *Manager) Annotate(ctx context.Context, projectID, projectPath, name string, sdks []*wsd.Sdk, running bool) *inventory.OCInfo {
	if !HasOpencode(sdks) {
		return nil
	}
	info := &inventory.OCInfo{CheckedAt: time.Now()}
	info.Latest = m.Latest(ctx)
	for _, s := range sdks {
		if s.Name != "opencode" {
			continue
		}
		for _, mount := range s.Mounts {
			if mount.Plug.Name == "opencode-config" && mount.HostSource != "" {
				info.ConfigSource = mount.HostSource
				info.Centralized = mount.HostSource == m.Store.Dir
			}
		}
	}
	if running {
		version, err := m.InstalledVersion(ctx, projectID, name)
		if err != nil {
			info.Error = err.Error()
		}
		info.Installed = version
		info.UpToDate = version != "" && info.Latest != "" && version == info.Latest
	}
	return info
}

func (m *Manager) waitChange(ctx context.Context, changeID, what string) error {
	chg, err := m.Client.WaitChange(ctx, changeID, 0)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	if chg.Err != "" {
		return fmt.Errorf("%s: %s", what, chg.Err)
	}
	return nil
}

func (m *Manager) ApplyConfig(ctx context.Context, projectID, name string, running bool) error {
	if err := m.Store.EnsureDir(); err != nil {
		return fmt.Errorf("central config dir: %w", err)
	}
	if running {
		changeID, err := m.Client.Stop(ctx, projectID, []string{name})
		if err != nil {
			return fmt.Errorf("stop: %w", err)
		}
		chg, err := m.Client.WaitChange(ctx, changeID, 0)
		if err != nil {
			// The stop may still complete asynchronously, so the workshop
			// must not be left stopped on an unknown outcome.
			return m.recoverStopped(ctx, projectID, name, true, fmt.Errorf("stop wait: %w", err))
		}
		if chg.Err != "" {
			return fmt.Errorf("stop: %s", chg.Err)
		}
	}
	plug := &wsd.PlugRef{ProjectID: projectID, Workshop: name, Sdk: "opencode", Name: "opencode-config"}
	changeID, err := m.Client.Remount(ctx, plug, m.Store.Dir)
	if err != nil {
		return m.recoverStopped(ctx, projectID, name, running, fmt.Errorf("remount: %w", err))
	}
	if err := m.waitChange(ctx, changeID, "remount"); err != nil {
		return m.recoverStopped(ctx, projectID, name, running, err)
	}
	if running {
		if err := m.startWorkshop(ctx, projectID, name); err != nil {
			return m.recoverStopped(ctx, projectID, name, running, err)
		}
		root := 0
		res, err := m.Client.Exec(ctx, projectID, name, wsd.ExecOptions{
			Command: []string{"sh", "-c", "test -s /home/workshop/.config/opencode/opencode.json"},
			UserID:  &root,
			GroupID: &root,
			Timeout: 30 * time.Second,
		})
		if err != nil || (res != nil && res.ExitCode != 0) {
			return fmt.Errorf("remount completed but opencode.json is not visible inside the workshop (check the job error and the workshop's mounts)")
		}
	}
	return nil
}

func (m *Manager) startWorkshop(ctx context.Context, projectID, name string) error {
	changeID, err := m.Client.Start(ctx, projectID, []string{name})
	if err != nil {
		return fmt.Errorf("start: %w", err)
	}
	return m.waitChange(ctx, changeID, "start")
}

// recoverStopped attempts a best-effort restart of a workshop stopped for
// apply, so a failed apply never leaves it stopped, and reports the outcome
// alongside the original failure.
func (m *Manager) recoverStopped(ctx context.Context, projectID, name string, running bool, cause error) error {
	if !running {
		return cause
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if err := m.startWorkshop(rctx, projectID, name); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "already running") {
			log.Printf("apply config %s/%s: %v; workshop already running", projectID, name, cause)
			return fmt.Errorf("%w; workshop already running", cause)
		}
		log.Printf("apply config %s/%s: %v; restart failed: %v", projectID, name, cause, err)
		return fmt.Errorf("%w; restart failed (%v), workshop left stopped", cause, err)
	}
	log.Printf("apply config %s/%s: %v; workshop restarted", projectID, name, cause)
	return fmt.Errorf("%w; workshop restarted", cause)
}

func ConfigSource(sdks []*wsd.Sdk) string {
	for _, s := range sdks {
		if s.Name != "opencode" {
			continue
		}
		for _, mount := range s.Mounts {
			if mount.Plug.Name == "opencode-config" {
				return mount.HostSource
			}
		}
	}
	return ""
}

func NormalizeVersion(v string) string {
	return strings.TrimPrefix(strings.TrimSpace(v), "v")
}
