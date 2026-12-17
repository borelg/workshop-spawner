package squad

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"workshop-spawner/internal/fsafe"
)

//go:embed assets
var assets embed.FS

const (
	Version         = "1.0.0"
	ManifestRel     = "coding-squad.json"
	SuperpowersAttr = "obra/superpowers v7.1.0 (commit 522986d, MIT)"
)

type Format string

const (
	FormatV1 Format = "v1"
	FormatV2 Format = "v2"
)

func FormatForVersion(v string) Format {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if strings.HasPrefix(v, "2.") {
		return FormatV2
	}
	return FormatV1
}

type rule struct{ action, resource, effect string }

type agentSpec struct {
	name        string
	description string
	mode        string
	rules       []rule
}

var agentSpecs = []agentSpec{
	{
		name:        "squad-lead",
		description: "Orchestrates the coding squad: plans, dispatches implementer/tester/critic, enforces review gates. Never edits code itself.",
		mode:        "primary",
		rules: []rule{
			{"edit", "*", "deny"},
			{"edit", "docs/**", "allow"},
			{"shell", "*", "allow"},
			{"subagent", "*", "deny"},
			{"subagent", "implementer", "allow"},
			{"subagent", "tester", "allow"},
			{"subagent", "critic", "allow"},
			{"subagent", "explore", "allow"},
			{"subagent", "general", "allow"},
		},
	},
	{
		name:        "implementer",
		description: "Implements one task test-first (TDD), minimal diffs, repo conventions; reports status, commits and test evidence. Use for writing or fixing code.",
		mode:        "subagent",
		rules: []rule{
			{"edit", "*", "allow"},
			{"shell", "*", "allow"},
			{"subagent", "*", "deny"},
		},
	},
	{
		name:        "tester",
		description: "Independent verification: writes edge-case tests against the spec, runs full suite/lint/typecheck, reports raw evidence. Use after implementation.",
		mode:        "subagent",
		rules: []rule{
			{"edit", "*", "allow"},
			{"shell", "*", "allow"},
			{"subagent", "*", "deny"},
		},
	},
	{
		name:        "critic",
		description: "Adversarial read-only review: spec compliance + code quality verdicts, severity-ordered findings. Use after every task and before merging.",
		mode:        "subagent",
		rules: []rule{
			{"edit", "*", "deny"},
			{"shell", "*", "ask"},
			{"shell", "git diff*", "allow"},
			{"shell", "git log*", "allow"},
			{"shell", "git show*", "allow"},
			{"shell", "git status*", "allow"},
			{"shell", "git rev-parse*", "allow"},
			{"subagent", "*", "deny"},
		},
	},
}

func yamlQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

func v1Action(a string) string {
	switch a {
	case "shell":
		return "bash"
	case "subagent":
		return "task"
	}
	return a
}

func renderPermissions(rules []rule, format Format) string {
	var b strings.Builder
	if format == FormatV2 {
		b.WriteString("permissions:\n")
		for _, r := range rules {
			fmt.Fprintf(&b, "  - action: %s\n    resource: %s\n    effect: %s\n", r.action, yamlQuote(r.resource), r.effect)
		}
		return b.String()
	}
	b.WriteString("permission:\n")
	var order []string
	grouped := map[string][]rule{}
	for _, r := range rules {
		a := v1Action(r.action)
		if _, ok := grouped[a]; !ok {
			order = append(order, a)
		}
		grouped[a] = append(grouped[a], r)
	}
	for _, a := range order {
		rs := grouped[a]
		if len(rs) == 1 && rs[0].resource == "*" {
			fmt.Fprintf(&b, "  %s: %s\n", a, rs[0].effect)
			continue
		}
		fmt.Fprintf(&b, "  %s:\n", a)
		for _, r := range rs {
			fmt.Fprintf(&b, "    %s: %s\n", yamlQuote(r.resource), r.effect)
		}
	}
	return b.String()
}

func renderAgent(spec agentSpec, format Format) ([]byte, error) {
	body, err := assets.ReadFile("assets/agents/" + spec.name + ".md")
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "description: %s\n", yamlQuote(spec.description))
	fmt.Fprintf(&b, "mode: %s\n", spec.mode)
	b.WriteString(renderPermissions(spec.rules, format))
	b.WriteString("---\n\n")
	b.Write(body)
	return []byte(b.String()), nil
}

func bundleFiles(format Format) (map[string][]byte, error) {
	files := map[string][]byte{}
	for _, spec := range agentSpecs {
		data, err := renderAgent(spec, format)
		if err != nil {
			return nil, err
		}
		files["agent/"+spec.name+".md"] = data
	}
	err := fs.WalkDir(assets, "assets", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == "assets/agents" {
				return fs.SkipDir
			}
			return nil
		}
		rel := strings.TrimPrefix(path, "assets/")
		if strings.HasPrefix(rel, "agents/") {
			return nil
		}
		data, err := assets.ReadFile(path)
		if err != nil {
			return err
		}
		files[rel] = data
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

type Manifest struct {
	Bundle      string            `json:"bundle"`
	Version     string            `json:"version"`
	Format      Format            `json:"format"`
	InstalledAt time.Time         `json:"installedAt"`
	Source      string            `json:"source,omitempty"`
	Files       map[string]string `json:"files"`
}

type Info struct {
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	Format    Format `json:"format,omitempty"`
	Outdated  bool   `json:"outdated"`
}

type Result struct {
	Written int      `json:"written,omitempty"`
	Removed int      `json:"removed,omitempty"`
	Adopted []string `json:"adopted,omitempty"`
	Kept    []string `json:"kept,omitempty"`
	Format  Format   `json:"format,omitempty"`
	Version string   `json:"version,omitempty"`
}

func sha256hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func readManifest(projectPath string) (*Manifest, error) {
	data, err := os.ReadFile(filepath.Join(projectPath, ".opencode", ManifestRel))
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if m.Bundle != "coding-squad" || m.Files == nil {
		return nil, fmt.Errorf("invalid coding squad manifest")
	}
	return &m, nil
}

func Status(projectPath string) Info {
	m, err := readManifest(projectPath)
	if err != nil {
		return Info{}
	}
	return Info{Installed: true, Version: m.Version, Format: m.Format, Outdated: m.Version != Version}
}

func Install(projectPath string, uid, gid int, format Format) (Result, error) {
	if fi, err := os.Stat(projectPath); err != nil || !fi.IsDir() {
		return Result{}, fmt.Errorf("project folder not accessible: %s", projectPath)
	}
	files, err := bundleFiles(format)
	if err != nil {
		return Result{}, err
	}
	old, _ := readManifest(projectPath)
	root := filepath.Join(projectPath, ".opencode")
	var conflicts, adopted []string
	for rel, data := range files {
		cur, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			continue
		}
		if old != nil {
			if _, owned := old.Files[rel]; owned {
				continue
			}
		}
		if sha256hex(cur) == sha256hex(data) {
			adopted = append(adopted, rel)
			continue
		}
		conflicts = append(conflicts, rel)
	}
	if len(conflicts) > 0 {
		sort.Strings(conflicts)
		return Result{}, fmt.Errorf("refusing to overwrite existing files not owned by the squad: %s (remove or rename them, then retry)", strings.Join(conflicts, ", "))
	}
	written := 0
	for rel, data := range files {
		path := filepath.Join(root, rel)
		if err := fsafe.MkdirAll(filepath.Dir(path), uid, gid); err != nil {
			return Result{}, err
		}
		if err := fsafe.WriteFile(path, data, 0o644, uid, gid); err != nil {
			return Result{}, err
		}
		written++
	}
	m := Manifest{
		Bundle:      "coding-squad",
		Version:     Version,
		Format:      format,
		InstalledAt: time.Now().UTC(),
		Source:      SuperpowersAttr,
		Files:       map[string]string{},
	}
	for rel, data := range files {
		m.Files[rel] = sha256hex(data)
	}
	mdata, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return Result{}, err
	}
	if err := fsafe.WriteFile(filepath.Join(root, ManifestRel), append(mdata, '\n'), 0o644, uid, gid); err != nil {
		return Result{}, err
	}
	sort.Strings(adopted)
	return Result{Written: written, Adopted: adopted, Format: format, Version: Version}, nil
}

func Uninstall(projectPath string) (Result, error) {
	m, err := readManifest(projectPath)
	if err != nil {
		return Result{}, fmt.Errorf("coding squad is not installed in %s", projectPath)
	}
	root := filepath.Join(projectPath, ".opencode")
	paths := make(map[string]string, len(m.Files))
	var invalid []string
	for rel := range m.Files {
		p, err := fsafe.RelContained(root, rel)
		if err != nil {
			invalid = append(invalid, rel)
			continue
		}
		paths[rel] = p
	}
	if len(invalid) > 0 {
		sort.Strings(invalid)
		return Result{}, fmt.Errorf("refusing to uninstall: unsafe manifest paths: %s", strings.Join(invalid, ", "))
	}
	for _, p := range paths {
		if err := fsafe.CheckPath(p); err != nil {
			return Result{}, err
		}
	}
	res := Result{}
	var dirs []string
	for rel, hash := range m.Files {
		path := paths[rel]
		dirfd, base, err := fsafe.OpenParent(path)
		if err != nil {
			if err == syscall.ENOENT {
				continue
			}
			return res, err
		}
		fd, err := syscall.Openat(dirfd, base, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		if err != nil {
			syscall.Close(dirfd)
			if err == syscall.ENOENT {
				continue
			}
			return res, err
		}
		f := os.NewFile(uintptr(fd), base)
		cur, readErr := io.ReadAll(f)
		f.Close()
		if readErr != nil {
			syscall.Close(dirfd)
			return res, readErr
		}
		if sha256hex(cur) != hash {
			syscall.Close(dirfd)
			res.Kept = append(res.Kept, rel)
			continue
		}
		unlinkErr := syscall.Unlinkat(dirfd, base)
		syscall.Close(dirfd)
		if unlinkErr != nil {
			return res, unlinkErr
		}
		res.Removed++
		dirs = append(dirs, filepath.Dir(path))
	}
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	seen := map[string]bool{}
	for _, d := range dirs {
		for d != root && !seen[d] {
			if !strings.HasPrefix(d, root+string(filepath.Separator)) {
				break
			}
			seen[d] = true
			if entries, err := fsafe.ReadDirNames(d); err == nil && len(entries) == 0 {
				_ = fsafe.RemoveDir(d)
			}
			d = filepath.Dir(d)
		}
	}
	if err := fsafe.Remove(filepath.Join(root, ManifestRel)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return res, err
	}
	sort.Strings(res.Kept)
	return res, nil
}

type AgentInfo struct {
	Name        string `json:"name"`
	Mode        string `json:"mode"`
	Description string `json:"description"`
}

type Bundle struct {
	Version string      `json:"version"`
	Agents  []AgentInfo `json:"agents"`
	Skills  []string    `json:"skills"`
	Command string      `json:"command"`
	Source  string      `json:"source"`
}

func BundleInfo() Bundle {
	b := Bundle{Version: Version, Command: "squad", Source: SuperpowersAttr}
	for _, spec := range agentSpecs {
		b.Agents = append(b.Agents, AgentInfo{Name: spec.name, Mode: spec.mode, Description: spec.description})
	}
	_ = fs.WalkDir(assets, "assets/skills", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "SKILL.md" {
			return nil
		}
		rel := strings.TrimPrefix(path, "assets/skills/")
		b.Skills = append(b.Skills, filepath.Dir(rel))
		return nil
	})
	sort.Strings(b.Skills)
	return b
}
