package wsdproxy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Independent T5 probes (tester). Spec: the supervisor survives repeated
// child deaths (indefinite retry, backoff 1s->30s), keeps the socket
// usable, and cleanup kills only the live child (no orphans, no restart
// after Stop). The fake subprocess modes live in fakeProxyMain.

func edgePids(t *testing.T, path string) []int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var pids []int
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if pid, err := strconv.Atoi(line); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

func edgeWaitPids(t *testing.T, path string, n int, window time.Duration) []int {
	t.Helper()
	deadline := time.Now().Add(window)
	for {
		pids := edgePids(t, path)
		if len(pids) >= n {
			return pids
		}
		if time.Now().After(deadline) {
			t.Fatalf("wanted >=%d proxy runs, got %d (%v)", n, len(pids), pids)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// edgeEchoOnce does one dial+write+read round trip through the proxy.
func edgeEchoOnce(listen string) error {
	conn, err := net.DialTimeout("unix", listen, time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("ping")); err != nil {
		return err
	}
	buf := make([]byte, 4)
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := io.ReadFull(conn, buf); err != nil {
		return err
	}
	if string(buf) != "ping" {
		return fmt.Errorf("echo mismatch: %q", buf)
	}
	return nil
}

func edgeEchoRetry(listen string, window time.Duration) error {
	deadline := time.Now().Add(window)
	var last error
	for time.Now().Before(deadline) {
		if last = edgeEchoOnce(listen); last == nil {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return last
}

func edgeEchoTarget(t *testing.T) string {
	t.Helper()
	target := filepath.Join(t.TempDir(), "target.sock")
	ln, err := net.Listen("unix", target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) { defer c.Close(); io.Copy(c, c) }(conn)
		}
	}()
	return target
}

// edgeAlive reports pids whose /proc cmdline still shows a wsd-proxy
// process (zombies have empty cmdline; PID reuse cannot fake the cmdline).
func edgeAlive(pids []int) []int {
	var alive []int
	for _, pid := range pids {
		cmdline, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
		if err == nil && bytes.Contains(cmdline, []byte("wsd-proxy")) {
			alive = append(alive, pid)
		}
	}
	return alive
}

func edgeWaitAllDead(t *testing.T, pidsPath string, window time.Duration) {
	t.Helper()
	deadline := time.Now().Add(window)
	for {
		alive := edgeAlive(edgePids(t, pidsPath))
		if len(alive) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("orphaned proxy processes still alive: %v", alive)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Break caught: supervisor giving up after N failures, restart racing
// cleanup, or the socket being unusable after a child death. Three
// external SIGKILL cycles; the proxy must serve after every one.
func TestProxyEdgeSurvivesThreeExternalKills(t *testing.T) {
	target := edgeEchoTarget(t)
	pidsPath := filepath.Join(t.TempDir(), "pids")
	t.Setenv("WS_PROXY_TEST_PIDS", pidsPath)
	t.Setenv("WS_PROXY_TEST_MODE", "always-serve")

	listen, cleanup, err := Start(context.Background(), os.Getuid(), os.Getgid(), nil, target)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if err := edgeEchoRetry(listen, 3*time.Second); err != nil {
		t.Fatalf("initial proxy unusable: %v", err)
	}
	for cycle := 1; cycle <= 3; cycle++ {
		pids := edgePids(t, pidsPath)
		victim := pids[len(pids)-1]
		if err := syscall.Kill(victim, syscall.SIGKILL); err != nil {
			t.Fatalf("cycle %d: kill %d: %v", cycle, victim, err)
		}
		edgeWaitPids(t, pidsPath, len(pids)+1, 6*time.Second)
		if err := edgeEchoRetry(listen, 3*time.Second); err != nil {
			t.Fatalf("cycle %d: proxy not serving after restart: %v", cycle, err)
		}
	}
	if pids := edgePids(t, pidsPath); len(pids) < 4 {
		t.Fatalf("retry count: got %d runs, want >=4 (3 restarts)", len(pids))
	}

	cleanup()
	cleanup() // must be idempotent, not panic or double-kill
	edgeWaitAllDead(t, pidsPath, 3*time.Second)
	if _, err := os.Stat(listen); !os.IsNotExist(err) {
		t.Fatalf("socket dir not cleaned up: %v", err)
	}
	count := len(edgePids(t, pidsPath))
	time.Sleep(1300 * time.Millisecond) // longer than the 1s restart delay
	if got := len(edgePids(t, pidsPath)); got != count {
		t.Fatalf("proxy restarted after cleanup: %d -> %d", count, got)
	}
}

// Break caught: the restarted child being unable to rebind the socket the
// dead child left behind (production main.go calls Run directly, without
// unlinking). Spec: after a child death the proxy must serve again.
func TestProxyEdgeProdRunServesAfterKill(t *testing.T) {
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
	pids := edgePids(t, pidsPath)
	if err := syscall.Kill(pids[len(pids)-1], syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if err := edgeEchoRetry(listen, 10*time.Second); err != nil {
		info, statErr := os.Stat(listen)
		t.Fatalf("proxy never served again after child kill: %v (runs=%d, stale socket file present=%v stat=%v)",
			err, len(edgePids(t, pidsPath)), statErr == nil && info.Mode()&os.ModeSocket != 0, statErr)
	}
}

// Break caught: fixed-delay retry (no backoff) or backoff that resets
// while failures continue. Child 0 removes its socket and exits; later
// children exit without a socket, so each restart fails and the delay
// must grow 1s -> 2s -> 4s between observable spawn attempts.
func TestProxyEdgeBackoffGrowsOneToFourSeconds(t *testing.T) {
	// NB: no socketTimeout override here — writing that global while the
	// supervisor reads it (proxy.go:116) is itself a data race. With the
	// default 5s socket wait, failed restarts cost 5s + the backoff delay.
	target := edgeEchoTarget(t)
	pidsPath := filepath.Join(t.TempDir(), "pids")
	t.Setenv("WS_PROXY_TEST_PIDS", pidsPath)
	t.Setenv("WS_PROXY_TEST_MODE", "vanish")

	_, cleanup, err := Start(context.Background(), os.Getuid(), os.Getgid(), nil, target)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()

	var stamps []time.Time
	deadline := time.Now().Add(45 * time.Second)
	for n := 1; n <= 4; n++ {
		for len(edgePids(t, pidsPath)) < n {
			if time.Now().After(deadline) {
				t.Fatalf("only %d runs appeared; backoff stalled (indefinite retry required)", n-1)
			}
			time.Sleep(5 * time.Millisecond)
		}
		stamps = append(stamps, time.Now())
	}
	// Gap = backoff delay + failed-socket wait (default 5s, except before
	// the first restart) + child re-exec startup. Under -race the test
	// binary startup can exceed 1s, so the contract is pinned by lower
	// bounds (the delay MUST elapse) plus a g1 upper bound a fixed 4s
	// delay would violate.
	g1 := stamps[1].Sub(stamps[0])
	g2 := stamps[2].Sub(stamps[1])
	g3 := stamps[3].Sub(stamps[2])
	if g1 < time.Second || g1 > 3500*time.Millisecond {
		t.Fatalf("first retry delay: %s, want ~1s (fixed larger delay is a bug)", g1)
	}
	if g2 < 6900*time.Millisecond || g2 > 12*time.Second {
		t.Fatalf("second retry gap: %s, want ~7s = 5s socket wait + 2s backoff (must grow past 1s)", g2)
	}
	if g3 < 8900*time.Millisecond || g3 > 16*time.Second {
		t.Fatalf("third retry gap: %s, want ~9s = 5s socket wait + 4s backoff (must grow past 2s)", g3)
	}
	cleanup()
	edgeWaitAllDead(t, pidsPath, 3*time.Second)
}

// Break caught: cleanup snapshotting cmd without the mutex and missing a
// freshly restarted child (orphan window), or cleanup panicking when the
// child is already dead. Kill then Stop immediately, during the backoff
// window; nothing may respawn and nothing may stay alive.
func TestProxyEdgeCleanupDuringBackoffNoOrphan(t *testing.T) {
	target := edgeEchoTarget(t)
	for round := 0; round < 3; round++ {
		pidsPath := filepath.Join(t.TempDir(), "pids")
		t.Setenv("WS_PROXY_TEST_PIDS", pidsPath)
		t.Setenv("WS_PROXY_TEST_MODE", "always-serve")
		listen, cleanup, err := Start(context.Background(), os.Getuid(), os.Getgid(), nil, target)
		if err != nil {
			t.Fatal(err)
		}
		if err := edgeEchoRetry(listen, 3*time.Second); err != nil {
			cleanup()
			t.Fatalf("round %d: initial proxy unusable: %v", round, err)
		}
		pids := edgePids(t, pidsPath)
		if err := syscall.Kill(pids[len(pids)-1], syscall.SIGKILL); err != nil {
			cleanup()
			t.Fatal(err)
		}
		cleanup() // races the supervisor's restart decision
		time.Sleep(1600 * time.Millisecond)
		if got := len(edgePids(t, pidsPath)); got != len(pids) {
			cleanup()
			t.Fatalf("round %d: proxy respawned after cleanup: %d -> %d", round, len(pids), got)
		}
		edgeWaitAllDead(t, pidsPath, 3*time.Second)
		if _, err := os.Stat(listen); !os.IsNotExist(err) {
			t.Fatalf("round %d: socket dir survived cleanup: %v", round, err)
		}
	}
}
