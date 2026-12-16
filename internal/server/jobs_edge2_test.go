package server_test

// Independent probe for T7 fix rounds 1-2 (fabc15f, 68070a6): struct and
// array Result payloads must be deep-copied by Get/List. Assertions derived
// from the spec ("Get deep-copies Steps and Result"), not the implementation.
// The unexported-field struct case follows the documented aliasing ruling:
// such payloads are accepted and returned as-is; we pin acceptance and
// JSON-encodability, NOT isolation.

import (
	"encoding/json"
	"strings"
	"testing"

	"workshop-spawner/internal/server"
)

type edgeStructResult struct {
	Name string         `json:"name"`
	Tags map[string]any `json:"tags"`
}

type edgeOpaqueResult struct {
	hidden  string
	Visible string `json:"visible"`
}

// Breaks if copyValue does not handle structs (exported map field shared with
// the stored job) or arrays of reference types (element maps shared).
func TestEdgeGetResultStructArrayAliasing(t *testing.T) {
	m := server.NewJobManager()

	// Struct with exported map field: mutate scalar, map value, and add a
	// key through the Get copy; the stored job must be untouched.
	j1 := m.New("spawn", []string{"a"})
	m.SetResult(j1.ID, edgeStructResult{Name: "dev", Tags: map[string]any{"k": "v"}})
	s1, ok := m.Get(j1.ID)
	if !ok {
		t.Fatal("job not found")
	}
	r1 := s1.Result.(edgeStructResult)
	r1.Name = "tampered"
	r1.Tags["k"] = "tampered"
	r1.Tags["extra"] = "tampered"
	s2, _ := m.Get(j1.ID)
	r2 := s2.Result.(edgeStructResult)
	if r2.Name != "dev" || r2.Tags["k"] != "v" {
		t.Fatalf("struct Result leaked via Get: %+v", r2)
	}
	if _, extra := r2.Tags["extra"]; extra {
		t.Fatalf("added map key leaked into stored struct Result: %+v", r2)
	}

	// Same struct probe through List.
	l := m.List()
	for i := range l {
		if l[i].ID == j1.ID {
			l[i].Result.(edgeStructResult).Tags["k"] = "tampered-via-list"
		}
	}
	s3, _ := m.Get(j1.ID)
	if got := s3.Result.(edgeStructResult).Tags["k"]; got != "v" {
		t.Fatalf("struct Result leaked via List: got %q, want %q", got, "v")
	}

	// Top-level array Result with map elements: element mutation through
	// the Get copy must not reach the stored array.
	j2 := m.New("spawn", []string{"a"})
	m.SetResult(j2.ID, [2]map[string]string{{"k": "v"}, {"k2": "v2"}})
	s4, _ := m.Get(j2.ID)
	arr := s4.Result.([2]map[string]string)
	arr[0]["k"] = "tampered"
	arr[1]["k2"] = "tampered"
	s5, _ := m.Get(j2.ID)
	got := s5.Result.([2]map[string]string)
	if got[0]["k"] != "v" || got[1]["k2"] != "v2" {
		t.Fatalf("array Result leaked: %v", got)
	}
}

// Documented ruling: a struct with unexported fields is accepted as a Result
// and must stay JSON-encodable (unexported fields ignored by encoding/json).
// Aliasing of such payloads is explicitly permitted; not tested as a leak.
func TestEdgeResultUnexportedStructAccepted(t *testing.T) {
	m := server.NewJobManager()
	j := m.New("spawn", []string{"a"})
	m.SetResult(j.ID, edgeOpaqueResult{hidden: "secret", Visible: "ok"})

	snap, ok := m.Get(j.ID)
	if !ok {
		t.Fatal("job with unexported-field struct Result not found")
	}
	if got := snap.Result.(edgeOpaqueResult).Visible; got != "ok" {
		t.Fatalf("unexported-field struct Result not preserved: %q", got)
	}
	data, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("unexported-field struct Result not JSON-encodable: %v", err)
	}
	if !strings.Contains(string(data), `"visible":"ok"`) {
		t.Fatalf("exported field missing from JSON: %s", data)
	}
	if strings.Contains(string(data), "secret") {
		t.Fatalf("unexported field leaked into JSON: %s", data)
	}
}
