package wsd_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsdfake"
)

// Independent T5 probes (tester). Spec: exec output capped at 1 MiB PER
// stream with a truncation note; reader goroutines joined before buffers
// are read; ctx deadlines bound the call; pid/name URL segments escaped.

// patterned builds a size-byte payload of repeating 1024-byte blocks whose
// first bytes encode the block index, so "kept the FIRST 1 MiB" is checkable
// beyond mere length. Expected prefixes are derived here, not by the code
// under test.
func patterned(size int, seed byte) string {
	block := make([]byte, 1024)
	for i := range block {
		block[i] = seed + byte(i%26)
	}
	var b strings.Builder
	for n := 0; n < size/1024; n++ {
		blk := make([]byte, 1024)
		copy(blk, block)
		copy(blk, []byte{seed, byte(n), byte(n >> 8), '|'})
		b.Write(blk)
	}
	return b.String()
}

// Break caught: cap removed, cap shared across streams, or tail kept instead
// of head. 4 MiB on BOTH streams at once.
func TestExecEdgeFourMiBPerStreamCappedWithNote(t *testing.T) {
	c, fd := wsdfake.New(t)
	out4 := patterned(4<<20, 'a')
	err4 := patterned(4<<20, 'A')
	fd.Exec = wsdfake.ExecBehavior{Stdout: out4, Stderr: err4, ExitCode: 0}
	res, err := c.Exec(context.Background(), "p1", "dev", wsd.ExecOptions{Command: []string{"chatty"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Stdout) != 1<<20 {
		t.Fatalf("stdout cap: got %d bytes, want %d", len(res.Stdout), 1<<20)
	}
	if len(res.Stderr) != 1<<20 {
		t.Fatalf("stderr cap: got %d bytes, want %d", len(res.Stderr), 1<<20)
	}
	if res.Stdout != out4[:1<<20] {
		t.Fatal("stdout must keep the FIRST 1 MiB, not the tail")
	}
	if res.Stderr != err4[:1<<20] {
		t.Fatal("stderr must keep the FIRST 1 MiB, not the tail")
	}
	if !res.Truncated {
		t.Fatal("truncation note missing")
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit code: got %d, want 0", res.ExitCode)
	}
}

// Break caught: off-by-one at the cap (>= instead of >). Exactly 1 MiB is
// NOT truncated and must survive byte-for-byte.
func TestExecEdgeExactlyOneMiBNotTruncated(t *testing.T) {
	c, fd := wsdfake.New(t)
	exact := patterned(1<<20, 'a')
	fd.Exec = wsdfake.ExecBehavior{Stdout: exact, Stderr: "warn\n", ExitCode: 0}
	res, err := c.Exec(context.Background(), "p1", "dev", wsd.ExecOptions{Command: []string{"true"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Truncated {
		t.Fatal("exactly 1 MiB must not be flagged truncated")
	}
	if res.Stdout != exact || res.Stderr != "warn\n" {
		t.Fatalf("exact-cap output altered: stdout %d bytes, stderr %q", len(res.Stdout), res.Stderr)
	}
}

// Break caught: off-by-one the other way; 1 MiB + 1 must truncate and keep
// the first 1 MiB.
func TestExecEdgeOneByteOverCapTruncated(t *testing.T) {
	c, fd := wsdfake.New(t)
	over := patterned(1<<20, 'a') + "X"
	fd.Exec = wsdfake.ExecBehavior{Stdout: over, ExitCode: 0}
	res, err := c.Exec(context.Background(), "p1", "dev", wsd.ExecOptions{Command: []string{"true"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated || len(res.Stdout) != 1<<20 || res.Stdout != over[:1<<20] {
		t.Fatalf("1 MiB+1: truncated=%v len=%d prefix-ok=%v", res.Truncated, len(res.Stdout), res.Stdout == over[:1<<20])
	}
}

// Break caught: truncation flag computed from stdout only (stderr-only
// overflow must still set it) or stdout clobbered by stderr's cap.
func TestExecEdgeStderrOnlyOverflowStillNotes(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.Exec = wsdfake.ExecBehavior{Stdout: "ok\n", Stderr: patterned(4<<20, 'A'), ExitCode: 0}
	res, err := c.Exec(context.Background(), "p1", "dev", wsd.ExecOptions{Command: []string{"true"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Stdout != "ok\n" {
		t.Fatalf("small stdout altered: %q", res.Stdout)
	}
	if !res.Truncated || len(res.Stderr) != 1<<20 {
		t.Fatalf("stderr-only overflow: truncated=%v len=%d", res.Truncated, len(res.Stderr))
	}
}

// Break caught: Exec ignoring ctx cancellation while the stdout stream
// never closes (fake streams for 60s). /wait is held open until the
// caller's ctx dies, so the deadline hits mid-exec: the call must return
// bounded by the ctx deadline, not by the stream or the 5s flush window.
func TestExecEdgeCtxDeadlineNeverClosingStream(t *testing.T) {
	_, fd := wsdfake.New(t)
	fd.Exec = wsdfake.ExecBehavior{StreamFor: 60 * time.Second, ExitCode: 0}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/wait") {
			<-r.Context().Done()
			return
		}
		fd.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	c := wsd.NewWithBaseURL(srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	res, err := c.Exec(ctx, "p1", "dev", wsd.ExecOptions{Command: []string{"chatty"}})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected ctx deadline error, got result (stdout %d bytes, exit %d)", len(res.Stdout), res.ExitCode)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error must wrap context.DeadlineExceeded: %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("Exec not bounded by ctx deadline: %s", elapsed)
	}
}

// Break caught: buffers read while reader goroutines still write (the
// pre-fix race), or an unbounded flush wait. The change is Done immediately
// but stdout keeps streaming past the 5s flush window: Exec must close the
// websockets, JOIN the readers, then read the capped buffers. Run under
// -race -count=3 for the structural no-race guarantee.
func TestExecEdgeFlushTimeoutJoinsReaders(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.Exec = wsdfake.ExecBehavior{StreamFor: 7 * time.Second, ExitCode: 0}
	start := time.Now()
	res, err := c.Exec(context.Background(), "p1", "dev", wsd.ExecOptions{Command: []string{"chatty"}})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if elapsed < 4900*time.Millisecond || elapsed > 6900*time.Millisecond {
		t.Fatalf("flush wait not bounded to ~5s: %s", elapsed)
	}
	if len(res.Stdout) != 1<<20 || !res.Truncated {
		t.Fatalf("chatty output not capped: %d bytes truncated=%v", len(res.Stdout), res.Truncated)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit code: %d", res.ExitCode)
	}
}

// Break caught: path.Join (or unescaped concatenation) collapsing ".."
// inside pid/name into a different endpoint. Hand-derived literals: the
// daemon must see percent-encoded segments, and normal names must be
// untouched.
func TestURLEdgeTraversalSegmentsEscaped(t *testing.T) {
	c, fd := wsdfake.New(t)
	ctx := context.Background()
	_, _ = c.Workshop(ctx, "../x", "a/../b")
	if fd.LastPath != "/v1/projects/..%2Fx/workshops/a%2F..%2Fb" {
		t.Fatalf("workshop pid+name: %q", fd.LastPath)
	}
	_, _ = c.Workshops(ctx, "../x")
	if fd.LastPath != "/v1/projects/..%2Fx/workshops" {
		t.Fatalf("workshops pid: %q", fd.LastPath)
	}
	_, _ = c.WorkshopActions(ctx, "p1", "a/../b")
	if fd.LastPath != "/v1/projects/p1/workshops/a%2F..%2Fb/actions" {
		t.Fatalf("actions name: %q", fd.LastPath)
	}
	_, _ = c.SdkInfo(ctx, "a/../b")
	if fd.LastPath != "/v1/sdks/a%2F..%2Fb" {
		t.Fatalf("sdk name: %q", fd.LastPath)
	}
	_, _ = c.Workshop(ctx, "p1", "dev")
	if fd.LastPath != "/v1/projects/p1/workshops/dev" {
		t.Fatalf("normal name mangled: %q", fd.LastPath)
	}
}
