package wsdproxy

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Independent T5 fix-round-1 probes (tester, round 2). Spec: a stale socket
// file left at the listen path must never wedge the proxy and must never
// count as readiness. Recovery is exercised WITHOUT killing any child:
// child 0 exits naturally while holding its listener open — process exit
// never unlinks, so the socket file survives exactly as after a SIGKILL.
// The replacement child is prod-faithful (main.go calls Run directly, no
// unlink), so recovery can only come from the supervisor.
//
// The custom child modes below are hooked via init() because TestMain is
// already defined in proxy_restart_test.go (which must stay unmodified).
// init() runs before TestMain in the re-executed child; the guard matches
// only the exact "wsd-proxy <listen> <target>" child invocation plus our
// private modes, so normal test runs and all other modes are untouched.

func init() {
	if len(os.Args) > 3 && os.Args[1] == "wsd-proxy" {
		switch os.Getenv("WS_PROXY_TEST_MODE") {
		case "edge2-stale-serve", "edge2-stale-dead":
			edge2ChildMain(os.Args[2], os.Args[3])
		}
	}
}

func edge2ChildMain(listen, target string) {
	pidsPath := os.Getenv("WS_PROXY_TEST_PIDS")
	if pidsPath == "" {
		os.Exit(2)
	}
	run := 0
	if data, err := os.ReadFile(pidsPath); err == nil {
		run = bytes.Count(data, []byte("\n"))
	}
	f, err := os.OpenFile(pidsPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		os.Exit(2)
	}
	fmt.Fprintf(f, "%d\n", os.Getpid())
	f.Close()
	if run == 0 {
		// Serve briefly so Start's readiness succeeds, then exit naturally
		// WITHOUT closing the listener: the stale socket file is left at
		// the listen path before the replacement's Run. No signal is sent.
		go Run(listen, target)
		time.Sleep(500 * time.Millisecond)
		os.Exit(0)
	}
	if os.Getenv("WS_PROXY_TEST_MODE") == "edge2-stale-serve" {
		// Prod-faithful replacement: Run, no unlink (main.go behavior).
		if err := Run(listen, target); err != nil {
			os.Exit(1)
		}
		return
	}
	// edge2-stale-dead: leave a socket file that nobody listens on, then
	// die. Readiness must never report this as ready.
	os.Remove(listen)
	if ln, err := net.Listen("unix", listen); err == nil {
		_ = ln // never closed; os.Exit leaves the file behind
	}
	os.Exit(1)
}

// Break caught: supervisor not unlinking the dead child's socket before
// respawn (replacement dies on EADDRINUSE, crash-loop, never serves).
// Stale-socket recovery with NO kill: child 0 exits naturally leaving the
// socket file; the prod-faithful replacement must serve again, exactly one
// restart. Pre-fix (24d2b81) the stale file survives every respawn.
func TestProxyEdge2StaleSocketRecoveredWithoutKill(t *testing.T) {
	target := edgeEchoTarget(t)
	pidsPath := filepath.Join(t.TempDir(), "pids")
	t.Setenv("WS_PROXY_TEST_PIDS", pidsPath)
	t.Setenv("WS_PROXY_TEST_MODE", "edge2-stale-serve")

	listen, cleanup, err := Start(context.Background(), os.Getuid(), os.Getgid(), nil, target)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if err := edgeEchoRetry(listen, 3*time.Second); err != nil {
		t.Fatalf("initial proxy unusable: %v", err)
	}
	pids := edgePids(t, pidsPath)
	if len(pids) == 0 {
		t.Fatal("no proxy runs recorded")
	}
	// Child 0 exits on its own; no signal is ever sent by this test.
	deadline := time.Now().Add(5 * time.Second)
	for len(edgeAlive(pids[:1])) > 0 {
		if time.Now().After(deadline) {
			t.Fatal("child 0 did not exit naturally")
		}
		time.Sleep(2 * time.Millisecond)
	}
	// The leftover socket file must exist at the listen path before the
	// replacement's Run (supervisor restart delay is 1s, so this window is
	// deterministic: reap happens before the unlink+respawn).
	info, err := os.Stat(listen)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("stale socket file not left behind before replacement Run: info=%v err=%v", info, err)
	}
	edgeWaitPids(t, pidsPath, 2, 10*time.Second)
	if err := edgeEchoRetry(listen, 8*time.Second); err != nil {
		t.Fatalf("proxy not serving after stale-socket recovery (no kill): %v (runs=%d)",
			err, len(edgePids(t, pidsPath)))
	}
	if got := len(edgePids(t, pidsPath)); got != 2 {
		t.Fatalf("run count: got %d, want 2 (initial + 1 restart, no crash-loop)", got)
	}
	cleanup()
	edgeWaitAllDead(t, pidsPath, 3*time.Second)
}

// Break caught: stat-based readiness treating a socket file with no
// listener as ready (false positive resets the backoff; supervisor spins
// at fixed 1s forever). Every run leaves a dead socket file; the loop must
// keep retrying with GROWING delays (1s -> 2s -> 4s) and never serve.
func TestProxyEdge2StaleSocketNeverReady(t *testing.T) {
	target := edgeEchoTarget(t)
	pidsPath := filepath.Join(t.TempDir(), "pids")
	t.Setenv("WS_PROXY_TEST_PIDS", pidsPath)
	t.Setenv("WS_PROXY_TEST_MODE", "edge2-stale-dead")

	listen, cleanup, err := Start(context.Background(), os.Getuid(), os.Getgid(), nil, target)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	var stamps []time.Time
	deadline := time.Now().Add(30 * time.Second)
	for n := 1; n <= 4; n++ {
		for len(edgePids(t, pidsPath)) < n {
			if time.Now().After(deadline) {
				t.Fatalf("only %d runs appeared; restart loop stalled (indefinite retry required)", n-1)
			}
			time.Sleep(2 * time.Millisecond)
		}
		stamps = append(stamps, time.Now())
		// Run 1 (child 0) is a legitimate live listener during its short
		// life; only after it exits (n>=2) must nothing ever serve.
		if n >= 2 {
			if err := edgeEchoOnce(listen); err == nil {
				t.Fatalf("false serve: echo succeeded while nothing listens (run %d)", n)
			}
		}
	}
	// Gap = backoff delay + readiness failure. Correct dial-probe readiness
	// fails fast on the dead socket, so gaps track the growing backoff.
	// Stat-based readiness resets the delay to 1s on every false positive.
	g1 := stamps[1].Sub(stamps[0])
	g2 := stamps[2].Sub(stamps[1])
	g3 := stamps[3].Sub(stamps[2])
	if g1 < 800*time.Millisecond || g1 > 4*time.Second {
		t.Fatalf("first retry gap: %s, want ~1.5s (500ms child life + 1s backoff)", g1)
	}
	if g2 < 1500*time.Millisecond {
		t.Fatalf("second retry gap: %s, want >=2s backoff (stale socket treated as ready?)", g2)
	}
	if g3 < 3*time.Second {
		t.Fatalf("third retry gap: %s, want >=4s backoff (stale socket treated as ready?)", g3)
	}
	if g3 <= g2+500*time.Millisecond {
		t.Fatalf("backoff not growing: g2=%s g3=%s", g2, g3)
	}
	// Precondition held throughout: socket file present, nothing listening.
	time.Sleep(50 * time.Millisecond) // let run 4 leave its dead socket file
	info, err := os.Stat(listen)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("expected stale socket file present: info=%v err=%v", info, err)
	}
	if err := edgeEchoOnce(listen); err == nil {
		t.Fatal("false serve: echo succeeded with a dead socket file at the end")
	}
	cleanup()
	edgeWaitAllDead(t, pidsPath, 3*time.Second)
}

// Flake guard: SIGKILL landing in the readiness window (right after the
// replacement binds, before/around readiness confirmation) must never
// wedge recovery. Five cycles; the proxy must serve within 8s each time.
func TestProxyEdge2KillDuringReadinessFlakeGuard(t *testing.T) {
	target := edgeEchoTarget(t)
	pidsPath := filepath.Join(t.TempDir(), "pids")
	t.Setenv("WS_PROXY_TEST_PIDS", pidsPath)
	t.Setenv("WS_PROXY_TEST_MODE", "prod-run")

	listen, cleanup, err := Start(context.Background(), os.Getuid(), os.Getgid(), nil, target)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if err := edgeEchoRetry(listen, 3*time.Second); err != nil {
		t.Fatalf("initial proxy unusable: %v", err)
	}
	for cycle := 1; cycle <= 5; cycle++ {
		pids := edgePids(t, pidsPath)
		if err := syscall.Kill(pids[len(pids)-1], syscall.SIGKILL); err != nil {
			t.Fatalf("cycle %d: kill serving child: %v", cycle, err)
		}
		// Replacement spawns into its readiness window; kill it the
		// instant its socket file appears (bind done, readiness racing).
		edgeWaitPids(t, pidsPath, len(pids)+1, 6*time.Second)
		fresh := edgePids(t, pidsPath)
		victim := fresh[len(fresh)-1]
		deadline := time.Now().Add(3 * time.Second)
		for {
			info, err := os.Stat(listen)
			if err == nil && info.Mode()&os.ModeSocket != 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("cycle %d: replacement never bound its socket (runs=%d)", cycle, len(fresh))
			}
			time.Sleep(time.Millisecond)
		}
		if err := syscall.Kill(victim, syscall.SIGKILL); err != nil {
			t.Fatalf("cycle %d: kill during readiness window: %v", cycle, err)
		}
		if err := edgeEchoRetry(listen, 8*time.Second); err != nil {
			t.Fatalf("cycle %d: not serving within 8s after readiness-window kill: %v (runs=%d)",
				cycle, err, len(edgePids(t, pidsPath)))
		}
		// Let the supervisor's own readiness poll confirm the live child
		// (resets backoff). Killing it before that confirmation would be
		// counted as a readiness failure and ratchet the backoff — correct
		// crash-loop behavior, but not the scenario under test here.
		time.Sleep(250 * time.Millisecond)
	}
	cleanup()
	edgeWaitAllDead(t, pidsPath, 3*time.Second)
}
