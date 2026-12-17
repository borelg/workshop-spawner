package wsd_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsdfake"
)

func TestExecOutputCappedPerStream(t *testing.T) {
	c, fd := wsdfake.New(t)
	big := strings.Repeat("o", 2<<20)
	bigErr := strings.Repeat("e", 2<<20)
	fd.Exec = wsdfake.ExecBehavior{Stdout: big, Stderr: bigErr, ExitCode: 0}
	res, err := c.Exec(context.Background(), "p1", "dev", wsd.ExecOptions{Command: []string{"chatty"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Stdout) != 1<<20 {
		t.Fatalf("stdout not capped at 1 MiB: %d bytes", len(res.Stdout))
	}
	if len(res.Stderr) != 1<<20 {
		t.Fatalf("stderr not capped at 1 MiB: %d bytes", len(res.Stderr))
	}
	if !res.Truncated {
		t.Fatal("result must note truncation")
	}
	if res.Stdout != strings.Repeat("o", 1<<20) || res.Stderr != strings.Repeat("e", 1<<20) {
		t.Fatal("capped output must keep the first 1 MiB of each stream")
	}
}

func TestExecSmallOutputNotTruncated(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.Exec = wsdfake.ExecBehavior{Stdout: "ok\n", Stderr: "warn\n", ExitCode: 0}
	res, err := c.Exec(context.Background(), "p1", "dev", wsd.ExecOptions{Command: []string{"true"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Truncated || res.Stdout != "ok\n" || res.Stderr != "warn\n" {
		t.Fatalf("small output altered: %+v", res)
	}
}

// TestExecChattyFlushTimeoutNoRace keeps the stdout reader active past the
// 5s flush timeout: the change is already Done, so Exec must close the
// websockets and join the readers BEFORE reading the buffers. Under -race
// the pre-fix code reports a data race here; the output must also stay capped.
func TestExecChattyFlushTimeoutNoRace(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.Exec = wsdfake.ExecBehavior{StreamFor: 8 * time.Second, ExitCode: 0}
	start := time.Now()
	res, err := c.Exec(context.Background(), "p1", "dev", wsd.ExecOptions{Command: []string{"chatty"}})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 7*time.Second {
		t.Fatalf("Exec did not bound the flush wait: %s", elapsed)
	}
	if len(res.Stdout) != 1<<20 || !res.Truncated {
		t.Fatalf("chatty output not capped: %d bytes, truncated=%v", len(res.Stdout), res.Truncated)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit code: %d", res.ExitCode)
	}
}
