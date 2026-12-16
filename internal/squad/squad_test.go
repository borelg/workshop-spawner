package squad_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"workshop-spawner/internal/squad"
)

func install(t *testing.T, dir string, format squad.Format) squad.Result {
	t.Helper()
	res, err := squad.Install(dir, os.Getuid(), os.Getgid(), format)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestFormatForVersion(t *testing.T) {
	cases := map[string]squad.Format{
		"1.19.5": squad.FormatV1,
		"2.0.4":  squad.FormatV2,
		"v2.3.2": squad.FormatV2,
		"":       squad.FormatV1,
		"junk":   squad.FormatV1,
	}
	for v, want := range cases {
		if got := squad.FormatForVersion(v); got != want {
			t.Fatalf("FormatForVersion(%q) = %q, want %q", v, got, want)
		}
	}
}

func TestInstallV1(t *testing.T) {
	dir := t.TempDir()
	res := install(t, dir, squad.FormatV1)
	if res.Written == 0 || res.Version != squad.Version {
		t.Fatalf("result: %+v", res)
	}
	oc := filepath.Join(dir, ".opencode")
	lead := read(t, filepath.Join(oc, "agent", "squad-lead.md"))
	if !strings.Contains(lead, "mode: primary") || !strings.Contains(lead, "permission:\n") {
		t.Fatalf("lead frontmatter:\n%s", lead[:300])
	}
	if !strings.Contains(lead, "task:") || !strings.Contains(lead, `"implementer": allow`) {
		t.Fatalf("lead task rules:\n%s", lead[:400])
	}
	critic := read(t, filepath.Join(oc, "agent", "critic.md"))
	if !strings.Contains(critic, "mode: subagent") || !strings.Contains(critic, "edit: deny") {
		t.Fatalf("critic frontmatter:\n%s", critic[:300])
	}
	if !strings.Contains(critic, `"git diff*": allow`) || !strings.Contains(critic, `"*": ask`) {
		t.Fatalf("critic bash rules:\n%s", critic[:400])
	}
	for _, name := range []string{"implementer", "tester"} {
		body := read(t, filepath.Join(oc, "agent", name+".md"))
		if !strings.Contains(body, "task: deny") {
			t.Fatalf("%s must not dispatch subagents:\n%s", name, body[:300])
		}
	}
	cmd := read(t, filepath.Join(oc, "command", "squad.md"))
	if !strings.Contains(cmd, "agent: squad-lead") || !strings.Contains(cmd, "$ARGUMENTS") {
		t.Fatalf("command:\n%s", cmd)
	}
	for _, skill := range []string{"coding-squad", "test-driven-development", "systematic-debugging",
		"verification-before-completion", "requesting-code-review", "receiving-code-review",
		"brainstorming", "writing-plans", "ui-ux-pro-max", "web-design-guidelines"} {
		if _, err := os.Stat(filepath.Join(oc, "skills", skill, "SKILL.md")); err != nil {
			t.Fatalf("skill %s: %v", skill, err)
		}
	}
	mraw := read(t, filepath.Join(oc, squad.ManifestRel))
	var m squad.Manifest
	if err := json.Unmarshal([]byte(mraw), &m); err != nil {
		t.Fatal(err)
	}
	if m.Bundle != "coding-squad" || m.Version != squad.Version || m.Format != squad.FormatV1 {
		t.Fatalf("manifest: %+v", m)
	}
	if len(m.Files) != res.Written {
		t.Fatalf("manifest files %d != written %d", len(m.Files), res.Written)
	}
	if _, ok := m.Files["agent/critic.md"]; !ok {
		t.Fatal("manifest missing agent/critic.md")
	}
	if !strings.Contains(m.Source, "superpowers") {
		t.Fatalf("attribution missing: %q", m.Source)
	}
}

func TestInstallV2(t *testing.T) {
	dir := t.TempDir()
	install(t, dir, squad.FormatV2)
	lead := read(t, filepath.Join(dir, ".opencode", "agent", "squad-lead.md"))
	if !strings.Contains(lead, "permissions:\n") || !strings.Contains(lead, "- action: subagent") {
		t.Fatalf("lead V2 frontmatter:\n%s", lead[:400])
	}
	if strings.Contains(lead, "permission:\n") {
		t.Fatal("V2 file must not mix V1 permission map")
	}
	critic := read(t, filepath.Join(dir, ".opencode", "agent", "critic.md"))
	if !strings.Contains(critic, "- action: shell") || !strings.Contains(critic, "effect: deny") {
		t.Fatalf("critic V2 frontmatter:\n%s", critic[:400])
	}
}

func TestReinstallIdempotent(t *testing.T) {
	dir := t.TempDir()
	install(t, dir, squad.FormatV1)
	before := read(t, filepath.Join(dir, ".opencode", "agent", "critic.md"))
	res := install(t, dir, squad.FormatV1)
	after := read(t, filepath.Join(dir, ".opencode", "agent", "critic.md"))
	if before != after {
		t.Fatal("reinstall changed content")
	}
	if len(res.Adopted) != 0 {
		t.Fatalf("owned files should not be reported as adopted: %v", res.Adopted)
	}
	if !squad.Status(dir).Installed || squad.Status(dir).Outdated {
		t.Fatalf("status: %+v", squad.Status(dir))
	}
}

func TestUpdateSwitchesFormat(t *testing.T) {
	dir := t.TempDir()
	install(t, dir, squad.FormatV1)
	install(t, dir, squad.FormatV2)
	lead := read(t, filepath.Join(dir, ".opencode", "agent", "squad-lead.md"))
	if !strings.Contains(lead, "permissions:\n") {
		t.Fatal("update did not switch to V2 format")
	}
	if squad.Status(dir).Format != squad.FormatV2 {
		t.Fatalf("status format: %+v", squad.Status(dir))
	}
}

func TestInstallConflict(t *testing.T) {
	dir := t.TempDir()
	oc := filepath.Join(dir, ".opencode")
	if err := os.MkdirAll(filepath.Join(oc, "agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	mine := "my own critic agent\n"
	if err := os.WriteFile(filepath.Join(oc, "agent", "critic.md"), []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := squad.Install(dir, os.Getuid(), os.Getgid(), squad.FormatV1); err == nil || !strings.Contains(err.Error(), "agent/critic.md") {
		t.Fatalf("expected conflict error, got %v", err)
	}
	if got := read(t, filepath.Join(oc, "agent", "critic.md")); got != mine {
		t.Fatal("conflicting file was modified")
	}
	if _, err := os.Stat(filepath.Join(oc, squad.ManifestRel)); err == nil {
		t.Fatal("manifest written despite conflict")
	}
	if _, err := os.Stat(filepath.Join(oc, "agent", "squad-lead.md")); err == nil {
		t.Fatal("partial install despite conflict")
	}
}

func TestAdoptIdenticalUntracked(t *testing.T) {
	dir := t.TempDir()
	res1 := install(t, dir, squad.FormatV1)
	leadPath := filepath.Join(dir, ".opencode", "agent", "squad-lead.md")
	lead := read(t, leadPath)
	if _, err := squad.Uninstall(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".opencode", "agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leadPath, []byte(lead), 0o644); err != nil {
		t.Fatal(err)
	}
	res2 := install(t, dir, squad.FormatV1)
	if res2.Written != res1.Written {
		t.Fatalf("written: %d vs %d", res2.Written, res1.Written)
	}
	found := false
	for _, a := range res2.Adopted {
		if a == "agent/squad-lead.md" {
			found = true
		}
	}
	if !found {
		t.Fatalf("identical untracked file not adopted: %v", res2.Adopted)
	}
}

func TestUninstallKeepsUserFiles(t *testing.T) {
	dir := t.TempDir()
	install(t, dir, squad.FormatV1)
	oc := filepath.Join(dir, ".opencode")
	mine := filepath.Join(oc, "agent", "mine.md")
	if err := os.WriteFile(mine, []byte("user agent"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := squad.Uninstall(dir)
	if err != nil {
		t.Fatal(err)
	}
	if res.Removed == 0 || len(res.Kept) != 0 {
		t.Fatalf("result: %+v", res)
	}
	if _, err := os.Stat(mine); err != nil {
		t.Fatalf("user file removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(oc, "agent", "critic.md")); err == nil {
		t.Fatal("squad agent survived uninstall")
	}
	if _, err := os.Stat(filepath.Join(oc, squad.ManifestRel)); err == nil {
		t.Fatal("manifest survived uninstall")
	}
	if squad.Status(dir).Installed {
		t.Fatal("status still installed")
	}
	if _, err := squad.Uninstall(dir); err == nil {
		t.Fatal("expected error when not installed")
	}
}

func TestUninstallKeepsModified(t *testing.T) {
	dir := t.TempDir()
	install(t, dir, squad.FormatV1)
	critic := filepath.Join(dir, ".opencode", "agent", "critic.md")
	if err := os.WriteFile(critic, []byte("user edits"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := squad.Uninstall(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Kept) != 1 || res.Kept[0] != "agent/critic.md" {
		t.Fatalf("kept: %v", res.Kept)
	}
	if got := read(t, critic); got != "user edits" {
		t.Fatal("modified file was removed")
	}
}

func TestStatusOutdated(t *testing.T) {
	dir := t.TempDir()
	install(t, dir, squad.FormatV1)
	mpath := filepath.Join(dir, ".opencode", squad.ManifestRel)
	var m squad.Manifest
	if err := json.Unmarshal([]byte(read(t, mpath)), &m); err != nil {
		t.Fatal(err)
	}
	m.Version = "0.0.1"
	data, _ := json.Marshal(m)
	if err := os.WriteFile(mpath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	st := squad.Status(dir)
	if !st.Installed || !st.Outdated {
		t.Fatalf("status: %+v", st)
	}
}

func TestBundleInfo(t *testing.T) {
	b := squad.BundleInfo()
	if b.Version != squad.Version || b.Command != "squad" || len(b.Agents) != 4 {
		t.Fatalf("bundle: %+v", b)
	}
	want := map[string]bool{"coding-squad": false, "test-driven-development": false, "ui-ux-pro-max": false}
	for _, s := range b.Skills {
		if _, ok := want[s]; ok {
			want[s] = true
		}
	}
	for s, found := range want {
		if !found {
			t.Fatalf("skill %s missing from bundle info: %v", s, b.Skills)
		}
	}
}

func TestInstallMissingProject(t *testing.T) {
	if _, err := squad.Install(filepath.Join(t.TempDir(), "nope"), os.Getuid(), os.Getgid(), squad.FormatV1); err == nil {
		t.Fatal("expected error for missing project folder")
	}
}

func TestInstallRefusesSymlinkedTarget(t *testing.T) {
	src := t.TempDir()
	install(t, src, squad.FormatV1)
	data := read(t, filepath.Join(src, ".opencode", "agent", "critic.md"))

	dir := t.TempDir()
	outside := filepath.Join(dir, "outside.md")
	if err := os.WriteFile(outside, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".opencode", "agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, ".opencode", "agent", "critic.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := squad.Install(dir, os.Getuid(), os.Getgid(), squad.FormatV1); err == nil {
		t.Fatal("expected refusal for symlinked target file")
	}
	if got := read(t, outside); got != data {
		t.Fatal("symlink target was modified")
	}
}

func TestInstallRefusesSymlinkedIntermediate(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(dir, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(outside, "marker.txt")
	if err := os.WriteFile(marker, []byte("outside marker"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, ".opencode", "agent")); err != nil {
		t.Fatal(err)
	}
	if _, err := squad.Install(dir, os.Getuid(), os.Getgid(), squad.FormatV1); err == nil {
		t.Fatal("expected refusal for symlinked intermediate dir")
	}
	if got := read(t, marker); got != "outside marker" {
		t.Fatal("marker was modified")
	}
	if _, err := os.Stat(filepath.Join(outside, "critic.md")); err == nil {
		t.Fatal("squad file written into symlinked dir")
	}
}

func TestUninstallRefusesTraversal(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	install(t, proj, squad.FormatV1)

	victim := filepath.Join(base, "victim.txt")
	content := []byte("precious")
	if err := os.WriteFile(victim, content, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	hash := hex.EncodeToString(sum[:])

	mpath := filepath.Join(proj, ".opencode", squad.ManifestRel)
	var m squad.Manifest
	if err := json.Unmarshal([]byte(read(t, mpath)), &m); err != nil {
		t.Fatal(err)
	}
	m.Files["../../victim.txt"] = hash
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mpath, data, 0o644); err != nil {
		t.Fatal(err)
	}

	_, err = squad.Uninstall(proj)
	if err == nil {
		t.Fatal("expected refusal for traversal manifest key")
	}
	if !strings.Contains(err.Error(), "../../victim.txt") {
		t.Fatalf("error should name the invalid key: %v", err)
	}
	if got := read(t, victim); got != "precious" {
		t.Fatal("victim file was deleted or modified")
	}
	if _, err := os.Stat(filepath.Join(proj, ".opencode", "agent", "critic.md")); err != nil {
		t.Fatal("squad file deleted despite refusal")
	}
}

func TestUninstallRefusesSymlinkedDir(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	install(t, proj, squad.FormatV1)
	data := read(t, filepath.Join(proj, ".opencode", "agent", "critic.md"))
	if err := os.RemoveAll(filepath.Join(proj, ".opencode", "agent")); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "critic.md"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(proj, ".opencode", "agent")); err != nil {
		t.Fatal(err)
	}
	if _, err := squad.Uninstall(proj); err == nil {
		t.Fatal("expected refusal for symlinked manifest dir")
	}
	if _, err := os.Stat(filepath.Join(outside, "critic.md")); err != nil {
		t.Fatal("outside file deleted through symlink")
	}
}

func TestUninstallCleanupStaysInProject(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	install(t, proj, squad.FormatV1)
	userFile := filepath.Join(proj, "README.md")
	if err := os.WriteFile(userFile, []byte("user"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := squad.Uninstall(proj); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(proj); err != nil {
		t.Fatal("project dir removed by cleanup")
	}
	if _, err := os.Stat(base); err != nil {
		t.Fatal("parent dir removed by cleanup")
	}
	if got := read(t, userFile); got != "user" {
		t.Fatal("user file removed by cleanup")
	}
	if _, err := os.Stat(filepath.Join(proj, ".opencode", "agent")); err == nil {
		t.Fatal("agent dir survived uninstall")
	}
}
