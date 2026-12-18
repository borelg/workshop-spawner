package server

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestJobSnapshotRace(t *testing.T) {
	m := NewJobManager()
	job := m.New("spawn", []string{"prepare", "register", "launch"})
	m.SetResult(job.ID, map[string]any{"changeId": "c1"})
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 300; j++ {
				m.Step(job.ID, "prepare", "running", "working")
				m.Step(job.ID, "register", "done", "ok")
				m.SetResult(job.ID, map[string]any{"changeId": "c2", "nested": map[string]any{"k": "v"}})
			}
		}()
	}
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 300; j++ {
				snap, ok := m.Get(job.ID)
				if !ok {
					t.Error("job disappeared")
					return
				}
				if _, err := json.Marshal(snap); err != nil {
					t.Errorf("marshal snapshot: %v", err)
					return
				}
				if _, err := json.Marshal(m.List()); err != nil {
					t.Errorf("marshal list: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
}

func TestJobGetDeepCopy(t *testing.T) {
	m := NewJobManager()
	job := m.New("spawn", []string{"prepare", "launch"})
	m.Step(job.ID, "prepare", "running", "detail")
	m.SetResult(job.ID, map[string]any{"name": "dev", "nested": map[string]any{"k": "v"}})
	snap, ok := m.Get(job.ID)
	if !ok {
		t.Fatal("job not found")
	}
	snap.Steps[0].Status = "tampered"
	snap.Steps[0].Detail = "tampered"
	res := snap.Result.(map[string]any)
	res["name"] = "tampered"
	res["nested"].(map[string]any)["k"] = "tampered"
	again, _ := m.Get(job.ID)
	if again.Steps[0].Status != "running" || again.Steps[0].Detail != "detail" {
		t.Fatalf("Get leaked Steps backing array: %+v", again.Steps)
	}
	againRes := again.Result.(map[string]any)
	if againRes["name"] != "dev" || againRes["nested"].(map[string]any)["k"] != "v" {
		t.Fatalf("Get leaked Result map: %v", againRes)
	}
}

func TestJobGetDeepCopyTypedResult(t *testing.T) {
	m := NewJobManager()
	job := m.New("spawn", []string{"a"})
	m.SetResult(job.ID, map[string]any{
		"typedMap":   map[string]string{"k": "v"},
		"typedSlice": []map[string]string{{"k": "v"}},
		"ptr":        &map[string]string{"k": "v"},
		"iface":      map[int]any{1: map[string]string{"k": "v"}},
	})
	snap, _ := m.Get(job.ID)
	res := snap.Result.(map[string]any)
	res["typedMap"].(map[string]string)["k"] = "tampered"
	res["typedSlice"].([]map[string]string)[0]["k"] = "tampered"
	(*res["ptr"].(*map[string]string))["k"] = "tampered"
	res["iface"].(map[int]any)[1].(map[string]string)["k"] = "tampered"
	again, _ := m.Get(job.ID)
	r2 := again.Result.(map[string]any)
	if r2["typedMap"].(map[string]string)["k"] != "v" {
		t.Fatalf("typed map leaked: %v", r2["typedMap"])
	}
	if r2["typedSlice"].([]map[string]string)[0]["k"] != "v" {
		t.Fatalf("typed slice leaked: %v", r2["typedSlice"])
	}
	if (*r2["ptr"].(*map[string]string))["k"] != "v" {
		t.Fatalf("pointer payload leaked: %v", r2["ptr"])
	}
	if r2["iface"].(map[int]any)[1].(map[string]string)["k"] != "v" {
		t.Fatalf("interface payload leaked: %v", r2["iface"])
	}
	m.SetResult(job.ID, map[string]string(nil))
	snap, _ = m.Get(job.ID)
	if tm, ok := snap.Result.(map[string]string); !ok || tm != nil {
		t.Fatalf("typed nil map not preserved: %#v", snap.Result)
	}
	m.SetResult(job.ID, nil)
	snap, _ = m.Get(job.ID)
	if snap.Result != nil {
		t.Fatalf("nil Result not preserved: %#v", snap.Result)
	}
}

func TestJobGetDeepCopyStructArrayResult(t *testing.T) {
	m := NewJobManager()
	job := m.New("spawn", []string{"a"})
	type payload struct {
		M map[string]string
		A [1]map[string]string
	}
	m.SetResult(job.ID, payload{M: map[string]string{"k": "v"}, A: [1]map[string]string{{"k": "v"}}})
	snap, _ := m.Get(job.ID)
	p := snap.Result.(payload)
	p.M["k"] = "tampered"
	p.A[0]["k"] = "tampered"
	again, _ := m.Get(job.ID)
	p2 := again.Result.(payload)
	if p2.M["k"] != "v" || p2.A[0]["k"] != "v" {
		t.Fatalf("struct/array Result leaked: %+v", p2)
	}
	m.SetResult(job.ID, [1]map[string]string{{"k": "v"}})
	snap, _ = m.Get(job.ID)
	arr := snap.Result.([1]map[string]string)
	arr[0]["k"] = "tampered"
	again, _ = m.Get(job.ID)
	if again.Result.([1]map[string]string)[0]["k"] != "v" {
		t.Fatal("top-level array Result leaked")
	}
	type mixed struct {
		M map[string]string
		x int
	}
	m.SetResult(job.ID, mixed{M: map[string]string{"k": "v"}, x: 1})
	snap, _ = m.Get(job.ID)
	if got := snap.Result.(mixed); got.x != 1 || got.M["k"] != "v" {
		t.Fatalf("unexported-field struct not preserved: %+v", got)
	}
}

func TestJobListOrder(t *testing.T) {
	m := NewJobManager()
	if list := m.List(); list == nil || len(list) != 0 {
		t.Fatalf("empty List should be non-nil empty, got %v", list)
	}
	j1 := m.New("spawn", []string{"a"})
	j2 := m.New("apply-config", []string{"a"})
	j3 := m.New("spawn", []string{"a"})
	now := time.Now()
	m.mu.Lock()
	m.jobs[j1.ID].CreatedAt = now.Add(-2 * time.Hour)
	m.jobs[j2.ID].CreatedAt = now.Add(-time.Hour)
	m.jobs[j3.ID].CreatedAt = now
	m.mu.Unlock()
	list := m.List()
	if len(list) != 3 {
		t.Fatalf("list length: %d", len(list))
	}
	if list[0].ID != j3.ID || list[1].ID != j2.ID || list[2].ID != j1.ID {
		t.Fatalf("List not sorted CreatedAt desc: %s %s %s", list[0].ID, list[1].ID, list[2].ID)
	}
	list[0].Steps[0].Status = "tampered"
	snap, _ := m.Get(j3.ID)
	if snap.Steps[0].Status != "pending" {
		t.Fatal("List leaked Steps backing array")
	}
}

func TestJobCancel(t *testing.T) {
	m := NewJobManager()
	job := m.New("apply-config", []string{"a", "b", "c"})
	m.Step(job.ID, "a", "done", "")
	m.Step(job.ID, "b", "running", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.RegisterCancel(job.ID, cancel)
	if !m.Cancel(job.ID) {
		t.Fatal("Cancel of running job returned false")
	}
	if ctx.Err() == nil {
		t.Fatal("registered cancel func was not invoked")
	}
	snap, _ := m.Get(job.ID)
	if snap.Status != "error" || snap.Error != "cancelled" {
		t.Fatalf("cancelled job: %s %q", snap.Status, snap.Error)
	}
	want := []string{"done", "error", "pending"}
	for i, s := range snap.Steps {
		if s.Status != want[i] {
			t.Fatalf("step %s: got %q, want %q", s.Name, s.Status, want[i])
		}
	}
	m.Finish(job.ID, errors.New("context canceled"))
	snap, _ = m.Get(job.ID)
	if snap.Error != "cancelled" || snap.Status != "error" {
		t.Fatalf("Finish overwrote cancellation: %s %q", snap.Status, snap.Error)
	}
	if m.Cancel(job.ID) {
		t.Fatal("Cancel of finished job should return false")
	}
	if m.Cancel("missing") {
		t.Fatal("Cancel of unknown job should return false")
	}
}

func TestJobRegisterCancelAfterCancel(t *testing.T) {
	m := NewJobManager()
	job := m.New("spawn", []string{"a", "b"})
	if !m.Cancel(job.ID) {
		t.Fatal("Cancel returned false")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.RegisterCancel(job.ID, cancel)
	select {
	case <-ctx.Done():
	default:
		t.Fatal("RegisterCancel on already-cancelled job did not invoke cancel")
	}
	workerStopped := func() bool { return ctx.Err() != nil }
	if !workerStopped() {
		t.Fatal("worker ctx gate did not stop after late RegisterCancel")
	}
	snap, _ := m.Get(job.ID)
	if snap.Status != "error" || snap.Error != "cancelled" {
		t.Fatalf("late RegisterCancel changed job state: %s %q", snap.Status, snap.Error)
	}
	j2 := m.New("spawn", []string{"a"})
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	m.RegisterCancel(j2.ID, cancel2)
	if ctx2.Err() != nil {
		t.Fatal("RegisterCancel on running job invoked cancel")
	}
}

func TestJobStepSetResultAfterTerminal(t *testing.T) {
	m := NewJobManager()
	job := m.New("spawn", []string{"a", "b"})
	m.Step(job.ID, "a", "running", "")
	m.Cancel(job.ID)
	m.Step(job.ID, "a", "done", "late")
	m.Step(job.ID, "b", "running", "")
	m.SetResult(job.ID, map[string]any{"late": true})
	snap, _ := m.Get(job.ID)
	if snap.Steps[0].Status != "error" || snap.Steps[0].Detail != "" {
		t.Fatalf("late Step flipped cancelled step: %+v", snap.Steps[0])
	}
	if snap.Steps[1].Status != "pending" {
		t.Fatalf("late Step started pending step: %+v", snap.Steps[1])
	}
	if snap.Result != nil {
		t.Fatalf("late SetResult stored on cancelled job: %v", snap.Result)
	}
	j2 := m.New("spawn", []string{"a"})
	m.Finish(j2.ID, nil)
	m.Step(j2.ID, "a", "done", "late")
	m.SetResult(j2.ID, "late")
	snap2, _ := m.Get(j2.ID)
	if snap2.Steps[0].Status != "pending" || snap2.Result != nil {
		t.Fatalf("late mutation after Finish: %+v result=%v", snap2.Steps[0], snap2.Result)
	}
}

func TestJobPruneCapRunningCancelInvoked(t *testing.T) {
	m := NewJobManager()
	ctxs := make([]context.Context, 501)
	ids := make([]string, 501)
	for i := 0; i < 501; i++ {
		j := m.New("spawn", []string{"a"})
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		m.RegisterCancel(j.ID, cancel)
		ctxs[i], ids[i] = ctx, j.ID
	}
	if ctxs[0].Err() == nil {
		t.Fatal("evicted running job's cancel was not invoked")
	}
	if _, ok := m.Get(ids[0]); ok {
		t.Fatal("oldest running job not evicted at cap")
	}
	if n := len(m.List()); n != 500 {
		t.Fatalf("hard cap: %d jobs", n)
	}
	for i := 1; i < 501; i++ {
		if ctxs[i].Err() != nil {
			t.Fatalf("non-evicted job %d cancelled", i)
		}
	}
}

func TestJobPrune(t *testing.T) {
	m := NewJobManager()
	oldDone := m.New("spawn", []string{"a"})
	m.Finish(oldDone.ID, nil)
	oldRunning := m.New("spawn", []string{"a"})
	recentDone := m.New("spawn", []string{"a"})
	m.Finish(recentDone.ID, nil)
	m.RegisterCancel(oldDone.ID, func() {})
	m.mu.Lock()
	m.jobs[oldDone.ID].CreatedAt = time.Now().Add(-2 * time.Hour)
	m.jobs[oldRunning.ID].CreatedAt = time.Now().Add(-2 * time.Hour)
	m.mu.Unlock()
	m.New("spawn", []string{"a"})
	if _, ok := m.Get(oldDone.ID); ok {
		t.Fatal("old finished job not evicted")
	}
	if _, ok := m.Get(oldRunning.ID); !ok {
		t.Fatal("running job evicted by age prune")
	}
	if _, ok := m.Get(recentDone.ID); !ok {
		t.Fatal("recent finished job evicted")
	}
	m.mu.Lock()
	_, leaked := m.cancels[oldDone.ID]
	m.mu.Unlock()
	if leaked {
		t.Fatal("cancel func leaked for evicted job")
	}
}

func TestJobPruneHardCap(t *testing.T) {
	m := NewJobManager()
	var first string
	for i := 0; i < 500; i++ {
		j := m.New("spawn", []string{"a"})
		if i == 0 {
			first = j.ID
		}
		m.Finish(j.ID, nil)
	}
	m.New("spawn", []string{"a"})
	if list := m.List(); len(list) != 500 {
		t.Fatalf("hard cap: %d jobs", len(list))
	}
	if _, ok := m.Get(first); ok {
		t.Fatal("oldest job not evicted at hard cap")
	}
}

func TestStepLabelsUnique(t *testing.T) {
	type tg struct{ name, path string }
	got := stepLabels([]tg{
		{"dev", "/home/u/a/app"}, {"web", "/home/u/web"}, {"dev", "/home/u/b/app"}, {"dev", "/home/u/api"},
	}, func(t tg) (string, string) { return t.name, t.path })
	want := []string{"dev (app)", "web", "dev (app 2)", "dev (api)"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("labels = %q, want %q", got, want)
		}
	}
}
