package wsd_test

import (
	"context"
	"testing"
	"time"

	"workshop-spawner/internal/wsdfake"
)

func TestSyncRequestBoundedByClientTimeout(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.Delay = 2 * time.Second
	c.SetTimeout(300 * time.Millisecond)
	start := time.Now()
	_, err := c.SysInfo(context.Background())
	if err == nil {
		t.Fatal("expected timeout error from slow workshopd")
	}
	if elapsed := time.Since(start); elapsed > 1300*time.Millisecond {
		t.Fatalf("request not bounded by client timeout: %v", elapsed)
	}
}

func TestAsyncRequestBoundedByClientTimeout(t *testing.T) {
	c, fd := wsdfake.New(t)
	fd.Delay = 2 * time.Second
	c.SetTimeout(300 * time.Millisecond)
	start := time.Now()
	_, err := c.Launch(context.Background(), "p1", []string{"dev"})
	if err == nil {
		t.Fatal("expected timeout error from slow workshopd")
	}
	if elapsed := time.Since(start); elapsed > 1300*time.Millisecond {
		t.Fatalf("request not bounded by client timeout: %v", elapsed)
	}
}
