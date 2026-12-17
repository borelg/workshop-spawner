package wsd_test

import (
	"context"
	"testing"

	"workshop-spawner/internal/wsdfake"
)

// TestURLSegmentsEscaped pins that pid/name segments reach the daemon as
// escaped literals: path.Join must not collapse ".." inside a name into a
// different endpoint.
func TestURLSegmentsEscaped(t *testing.T) {
	c, fd := wsdfake.New(t)
	ctx := context.Background()
	_, _ = c.Workshop(ctx, "p1", "../other")
	if fd.LastPath != "/v1/projects/p1/workshops/..%2Fother" {
		t.Fatalf("workshop name not escaped: %q", fd.LastPath)
	}
	_, _ = c.WorkshopActions(ctx, "p1", "../other")
	if fd.LastPath != "/v1/projects/p1/workshops/..%2Fother/actions" {
		t.Fatalf("actions name not escaped: %q", fd.LastPath)
	}
	_, _ = c.Workshops(ctx, "../proj")
	if fd.LastPath != "/v1/projects/..%2Fproj/workshops" {
		t.Fatalf("project id not escaped: %q", fd.LastPath)
	}
}
