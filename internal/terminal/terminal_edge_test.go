package terminal

// Independent tester probes for T4 (S6): hostile folder names must never
// execute as shell code through the generated xterm command, the literal
// directory (including single quotes) must be preserved, and non-xterm
// emulators must keep receiving the raw dir as discrete argv.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEdgeXtermHostileDirsExecuteSafely(t *testing.T) {
	names := []string{
		"x$(touch m)",
		"x`touch m`",
		"x'y",
		"plain path with spaces",
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, name)
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			args := xtermArgs(dir, "pwd")
			if len(args) != 4 || args[0] != "-e" || args[1] != "bash" || args[2] != "-lc" {
				t.Fatalf("unexpected xterm argv shape: %v", args)
			}
			if !strings.Contains(args[3], shellQuote(dir)) {
				t.Fatalf("dir not single-quoted literal in %q", args[3])
			}
			cmd := exec.Command("bash", "-c", args[3])
			cmd.Dir = parent
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("generated command failed: %v", err)
			}
			if got := strings.TrimRight(string(out), "\n"); got != dir {
				t.Fatalf("literal dir not preserved: pwd=%q want %q", got, dir)
			}
			for _, marker := range []string{filepath.Join(parent, "m"), filepath.Join(dir, "m")} {
				if _, err := os.Stat(marker); err == nil {
					t.Fatalf("folder name executed as shell code: %s exists", marker)
				}
			}
		})
	}
}

func TestEdgeShellQuoteRoundTrip(t *testing.T) {
	inputs := []string{
		"",
		"a'b",
		"a'b'c",
		`a"b\c`,
		"x$(touch m)",
		"x`touch m`",
		"$HOME",
		" leading and trailing ",
		"plain path with spaces",
		"!history",
		"a\nb",
	}
	for _, in := range inputs {
		cmd := exec.Command("bash", "-c", "printf '%s' "+shellQuote(in))
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("round trip %q failed: %v", in, err)
		}
		if string(out) != in {
			t.Fatalf("shellQuote round trip %q -> %q", in, out)
		}
	}
	// Exact escaping contract from the plan.
	for _, tc := range []struct{ in, want string }{
		{"", "''"},
		{"abc", "'abc'"},
		{"a'b", `'a'\''b'`},
		{"a'b'c", `'a'\''b'\''c'`},
	} {
		if got := shellQuote(tc.in); got != tc.want {
			t.Fatalf("shellQuote(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestEdgeNonXtermArgvKeepsRawDir(t *testing.T) {
	dir := `/tmp/x$(touch m) y'z`
	for _, td := range terminals {
		if td.bin == "xterm" || td.bin == "x-terminal-emulator" {
			continue
		}
		args := td.args(dir, "workshop shell; exec bash")
		found := false
		for _, a := range args {
			if a == dir || a == "--working-directory="+dir {
				found = true
			}
			if strings.Contains(a, shellQuote(dir)) {
				t.Fatalf("%s: shell quoting leaked into argv: %v", td.bin, args)
			}
		}
		if !found {
			t.Fatalf("%s: raw dir missing from discrete argv: %v", td.bin, args)
		}
	}
}
