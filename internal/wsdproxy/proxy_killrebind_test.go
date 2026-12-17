package wsdproxy

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Prod-faithful kill/rebind regression (T5 fix round 1): the child runs Run
// exactly like main.go's wsd-proxy subcommand — no pre-unlink. After each
// external SIGKILL the dead child's socket file survives; the supervisor
// must unlink it before the replacement binds, and the proxy must serve
// again after EVERY cycle. Pre-fix the replacement dies on EADDRINUSE and
// the supervisor crash-loops while stat-based readiness reports the stale
// file as ready.
func TestProxyKillRebindProdRunCycles(t *testing.T) {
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
	for cycle := 1; cycle <= 3; cycle++ {
		pids := edgePids(t, pidsPath)
		victim := pids[len(pids)-1]
		if err := syscall.Kill(victim, syscall.SIGKILL); err != nil {
			t.Fatalf("cycle %d: kill %d: %v", cycle, victim, err)
		}
		edgeWaitPids(t, pidsPath, len(pids)+1, 6*time.Second)
		if err := edgeEchoRetry(listen, 10*time.Second); err != nil {
			t.Fatalf("cycle %d: proxy not serving after kill+rebind: %v (runs=%d)",
				cycle, err, len(edgePids(t, pidsPath)))
		}
	}
	// Exactly one restart per kill: a crash-loop would spawn far more runs.
	if got := len(edgePids(t, pidsPath)); got != 4 {
		t.Fatalf("run count: got %d, want 4 (initial + 3 restarts, no crash-loop)", got)
	}
	cleanup()
	edgeWaitAllDead(t, pidsPath, 3*time.Second)
}
