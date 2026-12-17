package wsd_test

// Independent T8 probes (tester): WaitChange bounding rules.
//   - timeout > 0: bounded by max(clientTimeout, timeout+5s)
//   - timeout == 0: intentional long-poll, bounded ONLY by the caller ctx
//     (must not inherit the 30s per-request default).

import (
	"context"
	"errors"
	"testing"
	"time"

	"workshop-spawner/internal/wsdfake"
)

// Probe 3a: WaitChange(0) honors a 1s caller deadline (~1s, not 30s, not 5s).
func TestWaitChangeZeroBoundedByCallerDeadline(t *testing.T) {
	c, fd := wsdfake.New(t)
	id := fd.AddChange("start", "launch")
	fd.Delay = 5 * time.Second

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	chg, err := c.WaitChange(ctx, id, 0)
	elapsed := time.Since(start)

	if err == nil || chg != nil {
		t.Fatalf("expected caller-deadline error, got chg=%+v err=%v", chg, err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if elapsed < 900*time.Millisecond || elapsed > 2500*time.Millisecond {
		t.Fatalf("WaitChange(0) returned after %v; caller ctx (1s) not the bound", elapsed)
	}
}

// Probe 3a': caller cancellation (not deadline) also aborts the long-poll.
func TestWaitChangeZeroBoundedByCallerCancel(t *testing.T) {
	c, fd := wsdfake.New(t)
	id := fd.AddChange("stop", "stop")
	fd.Delay = 5 * time.Second

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(500 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := c.WaitChange(ctx, id, 0)
	elapsed := time.Since(start)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("cancel ignored: returned after %v", elapsed)
	}
}

// Probe 3b (discriminator): with the daemon slower than the 30s default,
// WaitChange(0) under a 40s caller ctx must SUCCEED at ~31s. If the
// long-poll wrongly inherited the 30s per-request cap, this errors at 30s.
func TestWaitChangeZeroLongPollExceedsDefaultTimeout(t *testing.T) {
	c, fd := wsdfake.New(t)
	id := fd.AddChange("start", "launch")
	fd.Delay = 31 * time.Second

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	start := time.Now()
	chg, err := c.WaitChange(ctx, id, 0)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("long-poll capped below caller ctx: %v (elapsed %v)", err, elapsed)
	}
	if chg == nil || chg.ID != id || chg.Status != "Done" {
		t.Fatalf("change: %+v", chg)
	}
	if elapsed < 30500*time.Millisecond || elapsed > 37*time.Second {
		t.Fatalf("elapsed %v; expected ~31s daemon delay under a 40s caller ctx", elapsed)
	}
}

// Probe 3c: WaitChange(600s) with a 2s daemon delay succeeds even when the
// client timeout is 1s: bound = max(client, timeout+5s), not client alone.
func TestWaitChangeLargeTimeoutNotCappedByClientTimeout(t *testing.T) {
	c, fd := wsdfake.New(t)
	id := fd.AddChange("start", "launch")
	fd.Delay = 2 * time.Second
	c.SetTimeout(time.Second)

	start := time.Now()
	chg, err := c.WaitChange(context.Background(), id, 600*time.Second)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("WaitChange(600s) failed: %v (elapsed %v)", err, elapsed)
	}
	if chg == nil || chg.Status != "Done" {
		t.Fatalf("change: %+v", chg)
	}
	if elapsed < 1900*time.Millisecond || elapsed > 5*time.Second {
		t.Fatalf("elapsed %v; expected ~2s daemon delay", elapsed)
	}
}

// Probe 3d: a tiny timeout with a tiny client timeout still gets the
// timeout+5s grace: bound = max(1s, 100ms+5s) = 5.1s, so a 6s daemon
// errors at ~5.1s (not at the 1s client timeout, not at 6s).
func TestWaitChangeGraceBoundTimeoutPlusFive(t *testing.T) {
	c, fd := wsdfake.New(t)
	id := fd.AddChange("start", "launch")
	fd.Delay = 6 * time.Second
	c.SetTimeout(time.Second)

	start := time.Now()
	_, err := c.WaitChange(context.Background(), id, 100*time.Millisecond)
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline error at ~5.1s grace bound, got %v (elapsed %v)", err, elapsed)
	}
	if elapsed < 4500*time.Millisecond || elapsed > 5900*time.Millisecond {
		t.Fatalf("elapsed %v; bound must be max(client=1s, timeout+5s=5.1s)", elapsed)
	}
}

// Probe 3e: a small positive timeout does not shrink the wait below the
// default client bound: 1s timeout + 3s daemon delay succeeds (~3s).
func TestWaitChangeSmallTimeoutWaitsForDaemon(t *testing.T) {
	c, fd := wsdfake.New(t)
	id := fd.AddChange("start", "launch")
	fd.Delay = 3 * time.Second

	start := time.Now()
	chg, err := c.WaitChange(context.Background(), id, time.Second)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("WaitChange(1s) errored at %v: %v", elapsed, err)
	}
	if chg == nil || chg.Status != "Done" {
		t.Fatalf("change: %+v", chg)
	}
	if elapsed < 2900*time.Millisecond || elapsed > 6*time.Second {
		t.Fatalf("elapsed %v; expected ~3s daemon delay", elapsed)
	}
}
