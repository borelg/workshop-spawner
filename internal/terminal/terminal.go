package terminal

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

type terminalDef struct {
	bin  string
	args func(dir, shellCmd string) []string
}

var terminals = []terminalDef{
	{"gnome-terminal", func(dir, cmd string) []string {
		return []string{"--working-directory=" + dir, "--", "bash", "-lc", cmd}
	}},
	{"konsole", func(dir, cmd string) []string {
		return []string{"--workdir", dir, "-e", "bash", "-lc", cmd}
	}},
	{"xfce4-terminal", func(dir, cmd string) []string {
		return []string{"--working-directory=" + dir, "-x", "bash", "-lc", cmd}
	}},
	{"mate-terminal", func(dir, cmd string) []string {
		return []string{"--working-directory=" + dir, "-x", "bash", "-lc", cmd}
	}},
	{"x-terminal-emulator", xtermArgs},
	{"xterm", xtermArgs},
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func xtermArgs(dir, cmd string) []string {
	return []string{"-e", "bash", "-lc", fmt.Sprintf("cd %s && %s", shellQuote(dir), cmd)}
}

func FindSession(uid int) ([]string, error) {
	return findSession("/proc", uid)
}

func findSession(procRoot string, uid int) ([]string, error) {
	dirs, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, err
	}
	bestScore := -1 << 30
	var bestEnv []string
	for _, d := range dirs {
		if _, err := strconv.Atoi(d.Name()); err != nil {
			continue
		}
		pidPath := filepath.Join(procRoot, d.Name())
		info, err := os.Stat(pidPath)
		if err != nil {
			continue
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || int(st.Uid) != uid {
			continue
		}
		data, err := os.ReadFile(filepath.Join(pidPath, "environ"))
		if err != nil || len(data) == 0 {
			continue
		}
		var env []string
		score := 0
		isSnap := false
		for _, kv := range strings.Split(string(data), "\x00") {
			if !strings.Contains(kv, "=") {
				continue
			}
			env = append(env, kv)
			key := kv[:strings.Index(kv, "=")]
			switch key {
			case "DISPLAY", "WAYLAND_DISPLAY":
				score += 2
			case "DBUS_SESSION_BUS_ADDRESS":
				score += 3
			case "XAUTHORITY", "XDG_RUNTIME_DIR":
				score += 1
			case "SNAP", "SNAP_INSTANCE_NAME", "SNAP_NAME":
				isSnap = true
			}
		}
		if isSnap {
			score -= 20
		}
		if comm, err := os.ReadFile(filepath.Join(pidPath, "comm")); err == nil {
			name := strings.TrimSpace(string(comm))
			if name == "gnome-shell" || name == "gnome-session-b" || name == "plasmashell" || name == "xfce4-session" || name == "mate-session" {
				score += 10
			}
		}
		if score > bestScore {
			bestScore = score
			bestEnv = env
		}
	}
	if bestScore == -1<<30 {
		return nil, fmt.Errorf("no session found for uid %d (is the user logged into a desktop?)", uid)
	}
	return bestEnv, nil
}

var envAllowlist = map[string]bool{
	"DISPLAY": true, "WAYLAND_DISPLAY": true, "XAUTHORITY": true,
	"XDG_RUNTIME_DIR": true, "XDG_SESSION_ID": true, "XDG_SESSION_TYPE": true,
	"XDG_SESSION_CLASS": true, "XDG_SEAT": true, "XDG_VTNR": true,
	"XDG_CURRENT_DESKTOP": true, "XDG_MENU_PREFIX": true,
	"XDG_ACTIVATION_TOKEN": true, "DESKTOP_STARTUP_ID": true,
	"DESKTOP_SESSION": true, "GDMSESSION": true, "GNOME_DESKTOP_SESSION_ID": true,
	"DBUS_SESSION_BUS_ADDRESS": true,
	"XDG_DATA_DIRS":            true, "XDG_CONFIG_DIRS": true,
	"HOME": true, "USER": true, "LOGNAME": true, "SHELL": true,
	"LANG": true, "LANGUAGE": true,
	"GTK_IM_MODULE": true, "QT_IM_MODULE": true, "XMODIFIERS": true,
	"PATH": true,
}

func sanitizeEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		idx := strings.Index(kv, "=")
		if idx < 0 {
			continue
		}
		key, value := kv[:idx], kv[idx+1:]
		if strings.HasPrefix(key, "LC_") {
			out = append(out, kv)
			continue
		}
		if !envAllowlist[key] {
			continue
		}
		if key == "XDG_DATA_DIRS" || key == "XDG_CONFIG_DIRS" {
			var kept []string
			for _, p := range strings.Split(value, ":") {
				if p != "" && !strings.Contains(p, "/snap/") {
					kept = append(kept, p)
				}
			}
			if len(kept) == 0 {
				continue
			}
			value = strings.Join(kept, ":")
		}
		out = append(out, key+"="+value)
	}
	return out
}

func envValue(env []string, key string) string {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return kv[len(prefix):]
		}
	}
	return ""
}

func ensurePath(env []string, extra string) []string {
	path := envValue(env, "PATH")
	if path == "" {
		path = "/usr/local/bin:/usr/bin:/bin"
	}
	if !strings.Contains(path, extra) {
		path = path + ":" + extra
	}
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			out = append(out, "PATH="+path)
			replaced = true
		} else {
			out = append(out, kv)
		}
	}
	if !replaced {
		out = append(out, "PATH="+path)
	}
	return out
}

func lookup(env []string, name string) string {
	path := envValue(env, "PATH")
	if path == "" {
		path = "/usr/local/bin:/usr/bin:/bin"
	}
	for _, dir := range strings.Split(path, ":") {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return candidate
		}
	}
	return ""
}

// Launch opens a terminal in dir running a shell in the named workshop (a
// project folder can hold several workshops, so the name is always passed).
func Launch(uid, gid int, groups []uint32, dir, workshop string) error {
	return launch("/proc", uid, gid, groups, dir, workshop)
}

func launch(procRoot string, uid, gid int, groups []uint32, dir, workshop string) error {
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("project folder not accessible: %w", err)
	}
	env, err := findSession(procRoot, uid)
	if err != nil {
		return err
	}
	env = sanitizeEnv(env)
	env = ensurePath(env, "/snap/bin")
	shellCmd := "workshop shell " + shellQuote(workshop) + "; exec bash"
	for _, t := range terminals {
		bin := lookup(env, t.bin)
		if bin == "" {
			continue
		}
		cmd := exec.Command(bin, t.args(dir, shellCmd)...)
		cmd.Env = env
		cmd.Dir = dir
		if os.Getuid() != uid || os.Getgid() != gid {
			cmd.SysProcAttr = &syscall.SysProcAttr{
				Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: groups},
			}
		}
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("cannot start %s: %w", t.bin, err)
		}
		go cmd.Wait()
		return nil
	}
	return fmt.Errorf("no supported terminal emulator found (looked for gnome-terminal, konsole, xfce4-terminal, mate-terminal, xterm)")
}
