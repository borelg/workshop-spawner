package enrich

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMatchInstance(t *testing.T) {
	inst := LXDInstance{Name: "workshop-07d334bd-dev", Config: map[string]string{"user.workshop.name": "dev"}}
	if !MatchInstance(inst, "dev", "07d334bd") {
		t.Fatal("expected match by lock id")
	}
	if !MatchInstance(LXDInstance{Name: "dev"}, "dev", "") {
		t.Fatal("expected match by exact name")
	}
	if !MatchInstance(LXDInstance{Name: "proj-dev"}, "dev", "") {
		t.Fatal("expected match by suffix")
	}
	if !NameMatch(LXDInstance{Name: "dev-ca55507f"}, "dev") {
		t.Fatal("expected match by prefix (real workshop naming)")
	}
	if NameMatch(LXDInstance{Name: "devtools-x"}, "dev") {
		t.Fatal("prefix match must require hyphen boundary")
	}
	if MatchInstance(LXDInstance{Name: "other"}, "dev", "07d334bd") {
		t.Fatal("unexpected match")
	}
}

func TestLooksLikeWorkshop(t *testing.T) {
	if !LooksLikeWorkshop(LXDInstance{Name: "workshop-abc"}) {
		t.Fatal("name prefix")
	}
	if !LooksLikeWorkshop(LXDInstance{Name: "x", Config: map[string]string{"user.workshop.id": "1"}}) {
		t.Fatal("config key")
	}
	if LooksLikeWorkshop(LXDInstance{Name: "random-container"}) {
		t.Fatal("unexpected workshop detection")
	}
}

func TestLXDProjectParam(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "lxd.socket")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/1.0/instances", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("project") != "workshop" {
			t.Errorf("expected project=workshop, got %q", r.URL.Query().Get("project"))
		}
		if r.URL.Query().Get("recursion") != "1" {
			t.Errorf("expected recursion=1")
		}
		json.NewEncoder(w).Encode(map[string]any{
			"type": "sync", "status_code": 200, "metadata": []LXDInstance{},
		})
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close(); ln.Close() })
	lxd := NewLXD(socket, "workshop")
	if _, err := lxd.Instances(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestLXDDeleteInstance(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "lxd.socket")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/1.0/instances/workshop-9-dev", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "DELETE" {
			t.Errorf("expected DELETE, got %s", r.Method)
		}
		if r.URL.Query().Get("project") != "workshop" {
			t.Errorf("expected project=workshop, got %q", r.URL.Query().Get("project"))
		}
		json.NewEncoder(w).Encode(map[string]any{"type": "sync", "status_code": 200})
	})
	mux.HandleFunc("/1.0/instances/gone", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": "Instance not found"})
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close(); ln.Close() })

	lxd := NewLXD(socket, "workshop")
	if err := lxd.DeleteInstance(context.Background(), "workshop-9-dev"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	err = lxd.DeleteInstance(context.Background(), "gone")
	if err == nil || !strings.Contains(err.Error(), "Instance not found") {
		t.Fatalf("LXD error must surface, got %v", err)
	}
}

func TestLXDNameEscaping(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "lxd.socket")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var paths []string
	// Raw handler (no ServeMux) so dot-segments are not cleaned server-side:
	// the exact request path the client sends is what gets recorded.
	h := func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.EscapedPath())
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/state"):
			json.NewEncoder(w).Encode(map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{
				"cpu": map[string]any{"usage": 0}, "memory": map[string]any{"usage": 0, "total": 0}, "disk": map[string]any{},
			}})
		case r.Method == "PATCH":
			json.NewEncoder(w).Encode(map[string]any{"type": "sync", "status_code": 200})
		default:
			json.NewEncoder(w).Encode(map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{"name": "../other", "status": "Stopped"}})
		}
	}
	srv := &http.Server{Handler: http.HandlerFunc(h)}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close(); ln.Close() })

	lxd := NewLXD(socket, "")
	ctx := context.Background()
	if _, err := lxd.GetInstance(ctx, "../other"); err != nil {
		t.Fatal(err)
	}
	if err := lxd.PatchDevices(ctx, "../other", map[string]any{"spawner-x": nil}); err != nil {
		t.Fatal(err)
	}
	lxd.Stats(ctx, LXDInstance{Name: "../other", Status: "Running"})
	mu.Lock()
	defer mu.Unlock()
	want := []string{
		"/1.0/instances/..%2Fother",
		"/1.0/instances/..%2Fother",
		"/1.0/instances/..%2Fother/state",
	}
	if len(paths) != len(want) {
		t.Fatalf("requests: got %v, want %v", paths, want)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("request %d: got %q, want escaped %q", i, paths[i], want[i])
		}
	}
}

func TestLXDClient(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "lxd.socket")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/1.0/instances", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"type": "sync", "status_code": 200,
			"metadata": []LXDInstance{{
				Name: "workshop-1-dev", Status: "Running",
				CreatedAt: time.Now().Add(-time.Hour), LastUsedAt: time.Now(),
			}},
		})
	})
	mux.HandleFunc("/1.0/instances/workshop-1-dev/state", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"type": "sync", "status_code": 200,
			"metadata": map[string]any{
				"cpu":    map[string]any{"usage": 2_000_000_000},
				"memory": map[string]any{"usage": 1024, "total": 4096},
				"disk":   map[string]any{"root": map[string]any{"usage": 8192}},
			},
		})
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close(); ln.Close() })

	lxd := NewLXD(socket, "")
	ctx := context.Background()
	instances, err := lxd.Instances(ctx)
	if err != nil || len(instances) != 1 {
		t.Fatalf("instances: %v %v", instances, err)
	}
	stats := lxd.Stats(ctx, instances[0])
	if stats.MemUsage != 1024 || stats.MemTotal != 4096 || stats.DiskUsage != 8192 {
		t.Fatalf("stats: %+v", stats)
	}
	if stats.CPUPercent != 0 {
		t.Fatalf("first sample should have 0 cpu, got %f", stats.CPUPercent)
	}
}
