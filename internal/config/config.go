package config

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Port              int
	WorkshopSocket    string
	LXDSocket         string
	LXDProject        string
	RefreshInterval   time.Duration
	AuthToken         string
	User              string
	OpencodeConfigDir string
	SpawnRoot         string
	GitEnabled        bool
	LXDEnabled        bool
	NPMRegistry       string

	UID    int
	GID    int
	Groups []uint32
	Home   string
}

var workshopSocketCandidates = []string{
	"/var/snap/workshop/common/workshop/workshop.socket",
	"/var/lib/workshop/workshop.socket",
}

func detectWorkshopSocket() string {
	for _, p := range workshopSocketCandidates {
		if info, err := os.Stat(p); err == nil && info.Mode()&os.ModeSocket != 0 {
			return p
		}
	}
	return workshopSocketCandidates[0]
}

func defaults() Config {
	return Config{
		Port:            8484,
		WorkshopSocket:  "",
		LXDSocket:       "/var/snap/lxd/common/lxd/unix.socket",
		LXDProject:      "",
		RefreshInterval: 5 * time.Second,
		User:            "",
		GitEnabled:      true,
		LXDEnabled:      true,
		NPMRegistry:     "https://registry.npmjs.org",
	}
}

func inSnap() bool {
	return os.Getenv("SNAP_INSTANCE_NAME") != ""
}

func snapctlGet(key string) (string, bool) {
	out, err := exec.Command("snapctl", "get", key).Output()
	if err != nil {
		return "", false
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		return "", false
	}
	return v, true
}

func Load() (Config, error) {
	cfg := defaults()
	provided := map[string]string{}
	lookup := func(key, env string) string {
		if inSnap() {
			if v, ok := snapctlGet(key); ok {
				provided[key] = v
				return v
			}
		}
		if v := os.Getenv(env); v != "" {
			provided[key] = v
			return v
		}
		return ""
	}
	cfg.WorkshopSocket = lookup("workshop-socket", "WS_WORKSHOP_SOCKET")
	if cfg.WorkshopSocket == "" {
		cfg.WorkshopSocket = detectWorkshopSocket()
	}
	if v := lookup("lxd-socket", "WS_LXD_SOCKET"); v != "" {
		cfg.LXDSocket = v
	}
	cfg.LXDProject = lookup("lxd-project", "WS_LXD_PROJECT")
	cfg.AuthToken = lookup("auth-token", "WS_AUTH_TOKEN")
	cfg.User = lookup("user", "WS_USER")
	cfg.OpencodeConfigDir = lookup("opencode-config-dir", "WS_OPENCODE_CONFIG_DIR")
	cfg.SpawnRoot = lookup("spawn-root", "WS_SPAWN_ROOT")
	if v := lookup("npm-registry", "WS_NPM_REGISTRY"); v != "" {
		cfg.NPMRegistry = v
	}
	gitEnabled := lookup("git-enabled", "WS_GIT_ENABLED")
	lxdEnabled := lookup("lxd-enabled", "WS_LXD_ENABLED")
	port := lookup("port", "WS_PORT")
	refresh := lookup("refresh-interval", "WS_REFRESH_INTERVAL")

	keys := make([]string, 0, len(provided))
	for k := range provided {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := ValidateValue(k, provided[k]); err != nil {
			return cfg, err
		}
	}
	if gitEnabled != "" {
		cfg.GitEnabled, _ = strconv.ParseBool(gitEnabled)
	}
	if lxdEnabled != "" {
		cfg.LXDEnabled, _ = strconv.ParseBool(lxdEnabled)
	}
	if port != "" {
		cfg.Port, _ = strconv.Atoi(port)
	}
	if refresh != "" {
		cfg.RefreshInterval, _ = time.ParseDuration(refresh)
	}

	if cfg.User == "" {
		u, err := user.Current()
		if err != nil {
			return cfg, fmt.Errorf("cannot determine current user: %w", err)
		}
		cfg.User = u.Username
	}
	u, err := user.Lookup(cfg.User)
	if err != nil {
		return cfg, fmt.Errorf("cannot lookup user %q: %w", cfg.User, err)
	}
	cfg.UID, _ = strconv.Atoi(u.Uid)
	cfg.GID, _ = strconv.Atoi(u.Gid)
	if gids, err := u.GroupIds(); err == nil {
		for _, g := range gids {
			if n, err := strconv.ParseUint(g, 10, 32); err == nil {
				cfg.Groups = append(cfg.Groups, uint32(n))
			}
		}
	}
	cfg.Home = u.HomeDir
	if cfg.LXDProject == "" {
		cfg.LXDProject = "workshop." + cfg.User
	}
	if cfg.OpencodeConfigDir == "" {
		cfg.OpencodeConfigDir = filepath.Join(cfg.Home, ".config", "opencode-workshop")
	}
	if cfg.SpawnRoot == "" {
		cfg.SpawnRoot = cfg.Home
	}
	return cfg, nil
}

// ValidateValue checks one settings key/value pair. Root-path settings
// (spawn-root, opencode-config-dir) fail closed: the path must exist and
// resolve without traversing any symlink, so an unresolvable or symlinked
// path is rejected rather than accepted on faith.
func ValidateValue(key, value string) error {
	switch key {
	case "user":
		u, err := user.Lookup(value)
		if err != nil {
			return fmt.Errorf("user %q does not exist", value)
		}
		if u.Uid == "0" {
			return fmt.Errorf("user must not be root")
		}
	case "port":
		p, err := strconv.Atoi(value)
		if err != nil || p < 1 || p > 65535 {
			return fmt.Errorf("port must be an integer between 1 and 65535")
		}
	case "refresh-interval":
		d, err := time.ParseDuration(value)
		if err != nil || d < 2*time.Second {
			return fmt.Errorf("refresh-interval must be a duration of at least 2s")
		}
	case "spawn-root", "opencode-config-dir":
		if !filepath.IsAbs(value) {
			return fmt.Errorf("%s must be an absolute path", key)
		}
		clean := filepath.Clean(value)
		if clean == "/" {
			return fmt.Errorf("%s must not be /", key)
		}
		resolved, err := filepath.EvalSymlinks(clean)
		if err != nil {
			return fmt.Errorf("%s cannot be resolved: %w", key, err)
		}
		if !filepath.IsAbs(resolved) || resolved == "/" || resolved != clean {
			return fmt.Errorf("%s must not traverse symlinks", key)
		}
	case "workshop-socket", "lxd-socket":
		if !filepath.IsAbs(value) {
			return fmt.Errorf("%s must be an absolute path", key)
		}
	case "lxd-project":
		if value == "" {
			return fmt.Errorf("lxd-project must not be empty")
		}
	case "git-enabled", "lxd-enabled":
		if _, err := strconv.ParseBool(value); err != nil {
			return fmt.Errorf("%s must be a boolean", key)
		}
	case "npm-registry":
		u, err := url.Parse(value)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("npm-registry must be an http or https URL with a host")
		}
	case "auth-token":
	default:
		return fmt.Errorf("unknown setting %q", key)
	}
	return nil
}

// SettingsErrors maps each invalid settings key to its validation error.
type SettingsErrors map[string]string

func (e SettingsErrors) Error() string {
	keys := make([]string, 0, len(e))
	for k := range e {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+": "+e[k])
	}
	return strings.Join(parts, "; ")
}

// ValidateSettings validates every key before any is applied; it returns
// SettingsErrors listing all invalid keys, or nil when all are valid.
func ValidateSettings(vals map[string]string) error {
	errs := SettingsErrors{}
	for k, v := range vals {
		if err := ValidateValue(k, v); err != nil {
			errs[k] = err.Error()
		}
	}
	if len(errs) > 0 {
		return errs
	}
	return nil
}

// SetAll applies every pair in ONE snapctl set call, which snapd treats as
// a single transaction: on failure nothing is persisted. Keys are sorted
// for a deterministic command line. An empty map is a no-op, even outside
// a snap.
func SetAll(vals map[string]string) error {
	if len(vals) == 0 {
		return nil
	}
	if !inSnap() {
		return fmt.Errorf("not running inside a snap; use environment variables instead")
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	args := make([]string, 0, len(keys)+1)
	args = append(args, "set")
	for _, k := range keys {
		args = append(args, k+"="+vals[k])
	}
	out, err := exec.Command("snapctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("snapctl set %s: %v: %s", strings.Join(keys, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (c Config) ListenAddr() string {
	return "127.0.0.1:" + strconv.Itoa(c.Port)
}
