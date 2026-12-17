package wsd

import (
	"testing"
	"time"
)

func TestRequestTimeoutDefault(t *testing.T) {
	c := New("/nonexistent/socket")
	if got := c.requestTimeout(); got != 30*time.Second {
		t.Fatalf("default request timeout = %v, want 30s", got)
	}
	c.SetTimeout(0)
	if got := c.requestTimeout(); got != 30*time.Second {
		t.Fatalf("zero timeout must fall back to 30s, got %v", got)
	}
	c.SetTimeout(5 * time.Second)
	if got := c.requestTimeout(); got != 5*time.Second {
		t.Fatalf("request timeout = %v, want 5s", got)
	}
}
