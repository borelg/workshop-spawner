package wsd_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"workshop-spawner/internal/wsd"
	"workshop-spawner/internal/wsdfake"
)

func TestWaitChangeReportsChangeError(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.FailNextChange("stop", errors.New("lxd: instance busy"))
	id, err := c.Stop(context.Background(), "p1", []string{"dev"})
	if err != nil {
		t.Fatal(err)
	}
	chg, err := c.WaitChange(context.Background(), id, 0)
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if !chg.Ready || chg.Err != "lxd: instance busy" {
		t.Fatalf("change = ready %v err %q, want ready with injected error", chg.Ready, chg.Err)
	}
	// one-shot: the next stop succeeds
	id, _ = c.Stop(context.Background(), "p1", []string{"dev"})
	if chg, _ = c.WaitChange(context.Background(), id, 0); chg.Err != "" {
		t.Fatalf("second stop should succeed, got %q", chg.Err)
	}
}

func TestWaitChangeTimeoutOnHeldChange(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.HoldChanges(time.Minute)
	id, err := c.Launch(context.Background(), "p1", []string{"dev"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = c.WaitChange(context.Background(), id, 200*time.Millisecond)
	var apiErr *wsd.APIError
	if !errors.As(err, &apiErr) || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("want timeout API error, got %v", err)
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("timed-out wait took %v", el)
	}
	chg, err := c.Change(context.Background(), id, false)
	if err != nil || chg.Ready || chg.Status != "Doing" {
		t.Fatalf("held change should still be in progress: %+v %v", chg, err)
	}
}

func TestWaitChangeLongPollHonorsCancel(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.HoldChanges(time.Minute)
	id, err := c.Stop(context.Background(), "p1", []string{"dev"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.WaitChange(ctx, id, 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline exceeded from a cancelled long-poll, got %v", err)
	}
	if el := time.Since(start); el > 3*time.Second {
		t.Fatalf("cancelled long-poll took %v", el)
	}
}

func TestHeldChangeSettlesThenWaitReturns(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.HoldChanges(150 * time.Millisecond)
	id, err := c.Stop(context.Background(), "p1", []string{"dev"})
	if err != nil {
		t.Fatal(err)
	}
	chg, err := c.WaitChange(context.Background(), id, 5*time.Second)
	if err != nil || !chg.Ready || chg.Status != "Done" || chg.Err != "" {
		t.Fatalf("held change should settle Done: %+v %v", chg, err)
	}
}

func TestAbortHeldChange(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.HoldChanges(time.Minute)
	id, err := c.Remove(context.Background(), "p1", []string{"dev"})
	if err != nil {
		t.Fatal(err)
	}
	chg, err := c.AbortChange(context.Background(), id)
	if err != nil || !chg.Ready || chg.Status != "Abort" || chg.Err == "" {
		t.Fatalf("aborted held change: %+v %v", chg, err)
	}
	// a waiter on the aborted change returns immediately with its outcome
	chg, err = c.WaitChange(context.Background(), id, 2*time.Second)
	if err != nil || chg.Status != "Abort" {
		t.Fatalf("wait after abort: %+v %v", chg, err)
	}
	if _, err := c.AbortChange(context.Background(), "nope"); err == nil {
		t.Fatal("aborting an unknown change must fail")
	}
}
