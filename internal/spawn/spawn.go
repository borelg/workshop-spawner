package spawn

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"workshop-spawner/internal/config"
	"workshop-spawner/internal/fsafe"
)

var (
	nameRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	baseRe    = regexp.MustCompile(`^[a-z0-9@._/-]+$`)
	sdkNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	channelRe = regexp.MustCompile(`^[a-z0-9][a-z0-9./-]*$`)
)

type SDKRef struct {
	Name    string `json:"name"`
	Channel string `json:"channel,omitempty"`
}

type Request struct {
	Path           string   `json:"path"`
	Name           string   `json:"name"`
	Base           string   `json:"base"`
	SDKs           []SDKRef `json:"sdks"`
	Overwrite      bool     `json:"overwrite"`
	CentralConfig  bool     `json:"centralConfig"`
	LatestOpencode bool     `json:"latestOpencode"`
	CodingSquad    bool     `json:"codingSquad"`
}

func Validate(cfg config.Config, req Request) error {
	if !nameRe.MatchString(req.Name) {
		return fmt.Errorf("invalid workshop name %q: use lowercase letters, digits and hyphens", req.Name)
	}
	if req.Path == "" || !filepath.IsAbs(req.Path) {
		return fmt.Errorf("project path must be absolute")
	}
	root, err := resolveSymlinks(filepath.Clean(cfg.SpawnRoot))
	if err != nil {
		return fmt.Errorf("spawn root must be accessible; symlinked components are refused: %w", err)
	}
	clean, err := resolveSymlinks(filepath.Clean(req.Path))
	if err != nil {
		return fmt.Errorf("project path must be accessible; symlinked components are refused: %w", err)
	}
	rel, err := filepath.Rel(root, clean)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("project path must be inside %s; symlinked components are refused", cfg.SpawnRoot)
	}
	if req.Base != "" && !baseRe.MatchString(req.Base) {
		return fmt.Errorf("invalid base %q", req.Base)
	}
	for _, s := range req.SDKs {
		if !sdkNameRe.MatchString(s.Name) {
			return fmt.Errorf("invalid SDK name %q", s.Name)
		}
		if s.Channel != "" && !channelRe.MatchString(s.Channel) {
			return fmt.Errorf("invalid channel %q for SDK %q", s.Channel, s.Name)
		}
	}
	return nil
}

func resolveSymlinks(path string) (string, error) {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return "", fmt.Errorf("path not accessible: %s", path)
	}
	resolvedParent, err := resolveSymlinks(parent)
	if err != nil {
		return "", err
	}
	return filepath.Join(resolvedParent, filepath.Base(path)), nil
}

func RenderYAML(req Request) string {
	base := req.Base
	if base == "" {
		base = "ubuntu@24.04"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "name: %s\n", req.Name)
	fmt.Fprintf(&b, "base: %s\n", base)
	if len(req.SDKs) == 0 {
		b.WriteString("sdks: []\n")
	} else {
		b.WriteString("sdks:\n")
		for _, s := range req.SDKs {
			fmt.Fprintf(&b, "  - name: %s\n", s.Name)
			if s.Channel != "" {
				fmt.Fprintf(&b, "    channel: %s\n", s.Channel)
			}
		}
	}
	return b.String()
}

func Prepare(cfg config.Config, req Request) (string, error) {
	if err := Validate(cfg, req); err != nil {
		return "", err
	}
	dir := filepath.Clean(req.Path)
	defPath := filepath.Join(dir, "workshop.yaml")
	if !req.Overwrite {
		if _, err := os.Stat(defPath); err == nil {
			return "", fmt.Errorf("%s already exists (enable overwrite to replace)", defPath)
		}
		if _, err := os.Stat(filepath.Join(dir, ".workshop")); err == nil {
			return "", fmt.Errorf("%s/.workshop already exists (enable overwrite to replace)", dir)
		}
	}
	if err := fsafe.MkdirAll(dir, cfg.UID, cfg.GID); err != nil {
		return "", err
	}
	if err := fsafe.WriteFile(defPath, []byte(RenderYAML(req)), 0o644, cfg.UID, cfg.GID); err != nil {
		return "", err
	}
	if err := ensureGitignore(dir, cfg.UID, cfg.GID); err != nil {
		return "", err
	}
	return defPath, nil
}

func ensureGitignore(dir string, uid, gid int) error {
	path := filepath.Join(dir, ".gitignore")
	data, _ := os.ReadFile(path)
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == ".workshop.lock" {
			return nil
		}
	}
	updated := string(data)
	if updated != "" && !strings.HasSuffix(updated, "\n") {
		updated += "\n"
	}
	updated += ".workshop.lock\n"
	return fsafe.WriteFile(path, []byte(updated), 0o644, uid, gid)
}
