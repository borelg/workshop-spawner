package server_test

// Independent round-3 probes for T7 (commit 1495e1c: close the cancel
// registration window, guard terminal jobs, cancel evicted running jobs).
// Manager-level only, exported API only, no helpers from other test files so
// this file also compiles against the pre-fix tree for mutation checking.
// Each probe is constructed to FAIL on 68070a6 and pass on the fixed code.

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"workshop-spawner/internal/server"
)

// edge3Done fails unless ctx is already cancelled (cancel funcs here are
// invoked synchronously by the manager, so a bounded wait is generous).
func edge3Done(t *testing.T, ctx context.Context, label string) {
	t.Helper()
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatalf("%s: context.Done still open; late/evicted cancel was never invoked", label)
	}
}

func edge3Open(t *testing.T, ctx context.Context, label string) {
	t.Helper()
	select {
	case <-ctx.Done():
		t.Fatalf("%s: context cancelled but must not be", label)
	default:
	}
}

// --- 1. RegisterCancel-after-terminal window -------------------------------
//
// Breaks if RegisterCancel stores the cancel without checking job state: a
// worker that registers its cancel after Cancel/Finish raced ahead would leak
// a never-invoked cancel (pre-fix RegisterCancel had no late path).

func TestEdge3RegisterCancelAfterCancelWindow(t *testing.T) {
	m := server.NewJobManager()

	// (a) New -> Cancel -> late RegisterCancel: cancel must fire exactly once
	// and the job must stay error/"cancelled".
	j := m.New("spawn", []string{"a"})
	if !m.Cancel(j.ID) {
		t.Fatal("Cancel of running job returned false")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	m.RegisterCancel(j.ID, func() { calls++; cancel() })
	edge3Done(t, ctx, "RegisterCancel after Cancel")
	if calls != 1 {
		t.Fatalf("late cancel invoked %d times, want exactly 1", calls)
	}
	snap, ok := m.Get(j.ID)
	if !ok || snap.Status != "error" || snap.Error != "cancelled" {
		t.Fatalf("RegisterCancel resurrected cancelled job: %+v", snap)
	}
	if m.Cancel(j.ID) {
		t.Fatal("Cancel after late RegisterCancel must still return false")
	}

	// (b) New -> Finish(done) -> late RegisterCancel: cancel fires, job stays done.
	j2 := m.New("spawn", []string{"a"})
	m.Finish(j2.ID, nil)
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	m.RegisterCancel(j2.ID, cancel2)
	edge3Done(t, ctx2, "RegisterCancel after Finish(done)")
	if s, _ := m.Get(j2.ID); s.Status != "done" {
		t.Fatalf("late RegisterCancel changed done job: %+v", s)
	}

	// (c) New -> Finish(err) -> late RegisterCancel: cancel fires, error kept.
	j3 := m.New("spawn", []string{"a"})
	m.Finish(j3.ID, errors.New("boom"))
	ctx3, cancel3 := context.WithCancel(context.Background())
	defer cancel3()
	m.RegisterCancel(j3.ID, cancel3)
	edge3Done(t, ctx3, "RegisterCancel after Finish(err)")
	if s, _ := m.Get(j3.ID); s.Status != "error" || s.Error != "boom" {
		t.Fatalf("late RegisterCancel changed failed job: %+v", s)
	}

	// (d) Unknown id: cancel fires immediately (nothing will ever call it).
	ctx4, cancel4 := context.WithCancel(context.Background())
	defer cancel4()
	m.RegisterCancel("ghost-never-existed", cancel4)
	edge3Done(t, ctx4, "RegisterCancel for unknown id")
}

// --- 2. Late Step/SetResult after terminal Finish ---------------------------
//
// Breaks if Step/SetResult only check job existence (pre-fix): a worker
// finishing its last step after Finish(done) would rewrite step state and
// clobber the published Result of a terminal job.

func TestEdge3LateStepSetResultAfterFinish(t *testing.T) {
	for _, tc := range []struct {
		name      string
		finishErr error
		status    string
		errText   string
	}{
		{"done", nil, "done", ""},
		{"error", errors.New("boom"), "error", "boom"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := server.NewJobManager()
			j := m.New("spawn", []string{"a", "b"})
			m.Step(j.ID, "a", "running", "in-flight")
			m.SetResult(j.ID, map[string]any{"final": true})
			m.Finish(j.ID, tc.finishErr)

			before, ok := m.Get(j.ID)
			if !ok || before.Status != tc.status || before.Error != tc.errText {
				t.Fatalf("Finish: got %+v, want status=%q error=%q", before, tc.status, tc.errText)
			}

			// Late worker writes after the terminal transition.
			m.Step(j.ID, "a", "done", "late-detail")
			m.Step(j.ID, "b", "error", "late-detail")
			m.SetResult(j.ID, map[string]any{"final": false, "extra": "late"})

			after, _ := m.Get(j.ID)
			if after.Status != tc.status || after.Error != tc.errText {
				t.Fatalf("terminal job mutated: status=%q error=%q", after.Status, after.Error)
			}
			if !reflect.DeepEqual(before.Steps, after.Steps) {
				t.Fatalf("late Step mutated terminal job:\n before=%+v\n after =%+v", before.Steps, after.Steps)
			}
			if !reflect.DeepEqual(before.Result, after.Result) {
				t.Fatalf("late SetResult clobbered terminal Result:\n before=%v\n after =%v", before.Result, after.Result)
			}
		})
	}
}

// --- 3. Cap eviction must cancel the evicted running job --------------------
//
// Breaks if pruneLocked drops a running job's cancel without invoking it
// (pre-fix): 501 running jobs with registered cancels force eviction of the
// oldest; its worker context must be cancelled so the goroutine can exit.

func TestEdge3EvictionCancelsRunningJob(t *testing.T) {
	m := server.NewJobManager()
	base := time.Now().Add(-10 * time.Minute) // all ages < 1h: cap path only
	const n = 501
	ctxs := make([]context.Context, n)
	ids := make([]string, n)
	calls := make([]int, n)
	for i := 0; i < n; i++ {
		j := m.New("spawn", []string{"a"})
		j.CreatedAt = base.Add(time.Duration(i) * time.Millisecond) // deterministic oldest-first
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		idx := i
		m.RegisterCancel(j.ID, func() { calls[idx]++; cancel() })
		ctxs[i], ids[i] = ctx, j.ID
	}

	// The 501st New exceeded maxJobs=500 and evicted the oldest running job.
	edge3Done(t, ctxs[0], "evicted running job at cap")
	if calls[0] != 1 {
		t.Fatalf("evicted job's cancel invoked %d times, want exactly 1", calls[0])
	}
	if _, ok := m.Get(ids[0]); ok {
		t.Fatal("oldest running job not evicted at cap")
	}
	if got := len(m.List()); got != 500 {
		t.Fatalf("cap: got %d jobs, want 500", got)
	}
	for i := 1; i < n; i++ {
		edge3Open(t, ctxs[i], "surviving running job")
		if calls[i] != 0 {
			t.Fatalf("surviving job %d cancel invoked %d times, want 0", i, calls[i])
		}
		if _, ok := m.Get(ids[i]); !ok {
			t.Fatalf("surviving job %d wrongly evicted", i)
		}
	}
}
