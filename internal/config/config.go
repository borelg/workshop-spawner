package config

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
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

func lookup(key, env, def string) string {
	if inSnap() {
		if v, ok := snapctlGet(key); ok {
			return v
		}
	}
	if v := os.Getenv(env); v != "" {
		return v
	}
	return def
}

func lookupBool(key, env string, def bool) bool {
	v := lookup(key, env, strconv.FormatBool(def))
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func Load() (Config, error) {
	cfg := defaults()
	cfg.WorkshopSocket = lookup("workshop-socket", "WS_WORKSHOP_SOCKET", "")
	if cfg.WorkshopSocket == "" {
		cfg.WorkshopSocket = detectWorkshopSocket()
	}
	cfg.LXDSocket = lookup("lxd-socket", "WS_LXD_SOCKET", cfg.LXDSocket)
	cfg.LXDProject = lookup("lxd-project", "WS_LXD_PROJECT", "")
	cfg.AuthToken = lookup("auth-token", "WS_AUTH_TOKEN", "")
	cfg.User = lookup("user", "WS_USER", "")
	cfg.OpencodeConfigDir = lookup("opencode-config-dir", "WS_OPENCODE_CONFIG_DIR", "")
	cfg.SpawnRoot = lookup("spawn-root", "WS_SPAWN_ROOT", "")
	cfg.NPMRegistry = lookup("npm-registry", "WS_NPM_REGISTRY", cfg.NPMRegistry)
	cfg.GitEnabled = lookupBool("git-enabled", "WS_GIT_ENABLED", true)
	cfg.LXDEnabled = lookupBool("lxd-enabled", "WS_LXD_ENABLED", true)

	if v := lookup("port", "WS_PORT", strconv.Itoa(cfg.Port)); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return cfg, fmt.Errorf("invalid port %q", v)
		}
		cfg.Port = p
	}
	if v := lookup("refresh-interval", "WS_REFRESH_INTERVAL", ""); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Second {
			return cfg, fmt.Errorf("invalid refresh-interval %q (minimum 1s)", v)
		}
		cfg.RefreshInterval = d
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

func Set(key, value string) error {
	if !inSnap() {
		return fmt.Errorf("not running inside a snap; use environment variables instead")
	}
	out, err := exec.Command("snapctl", "set", key+"="+value).CombinedOutput()
	if err != nil {
		return fmt.Errorf("snapctl set %s: %v: %s", key, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (c Config) ListenAddr() string {
	return "127.0.0.1:" + strconv.Itoa(c.Port)
}
