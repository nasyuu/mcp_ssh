package task

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestIdempotencyReplaysSameRequest(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)

	req := Request{Spec: shellSpec("date"), Client: "c1", Domain: "exec:h1", IdempotencyKey: "k1", Approved: true}
	req.Spec.Env = []string{"A=1", "B=2"}
	first := mustSubmit(t, e, req)
	if !fx.WaitStarted(first.ID) {
		t.Fatalf("task did not start")
	}
	fx.Complete(first.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, first.ID, StatusSucceeded)

	// Same key, domain and spec (env order differs only): the finished
	// task is returned, nothing runs again.
	replay := req
	replay.Spec.Env = []string{"B=2", "A=1"}
	again, err := e.Submit(context.Background(), replay)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if again.ID != first.ID || again.Status != StatusSucceeded {
		t.Errorf("replay = %s/%s, want %s/succeeded", again.ID, again.Status, first.ID)
	}
	if len(fx.Calls()) != 1 {
		t.Errorf("executor called %d times, want 1", len(fx.Calls()))
	}
	if n := len(e.List(Filter{})); n != 1 {
		t.Errorf("%d tasks registered, want 1", n)
	}
}

func TestIdempotencyRejectsDifferentSpec(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)

	req := Request{Spec: shellSpec("date"), Domain: "exec:h1", IdempotencyKey: "k1", Approved: true}
	first := mustSubmit(t, e, req)

	other := req
	other.Spec = shellSpec("uptime")
	existing, err := e.Submit(context.Background(), other)
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("Submit with the same key and a different spec: err = %v, want ErrIdempotencyConflict", err)
	}
	if existing == nil || existing.ID != first.ID {
		t.Fatalf("conflict returned %+v, want the existing task", existing)
	}
	if n := len(e.List(Filter{})); n != 1 {
		t.Errorf("%d tasks registered, want 1", n)
	}
	// Same key in another domain is a different request.
	other.Domain = "exec:h2"
	if _, err := e.Submit(context.Background(), other); err != nil {
		t.Fatalf("same key in another domain: %v", err)
	}
	if n := len(e.List(Filter{})); n != 2 {
		t.Errorf("%d tasks registered, want 2", n)
	}
}

func TestIdempotencyDoesNotReplayUnknownOrTimedOut(t *testing.T) {
	for _, tt := range []struct {
		name     string
		receipt  Result
		approve  func(t *testing.T, e *Engine, fx *fakeExec, spec Spec)
		wantPrev Status
	}{
		{"unknown", Result{Unknown: true, Error: errors.New("connection lost")}, nil, StatusUnknown},
		{"timed out", Result{}, func(t *testing.T, e *Engine, fx *fakeExec, spec Spec) {
			fx.onInterrupt = &Result{ConfirmedStop: true}
			task := mustSubmit(t, e, Request{Spec: spec, Domain: "exec:h1", IdempotencyKey: "k1", Approved: true})
			waitStatus(t, e, task.ID, StatusTimedOut)
		}, StatusTimedOut},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fx := newFakeExec()
			e, _ := newTestEngine(t, fx, nil)
			req := Request{Spec: shellSpec("date"), Domain: "exec:h1", IdempotencyKey: "k1", Approved: true}
			if tt.wantPrev == StatusTimedOut {
				req.Spec.Timeout = 20 * time.Millisecond
			}
			if tt.approve != nil {
				tt.approve(t, e, fx, req.Spec)
			} else {
				task := mustSubmit(t, e, req)
				if !fx.WaitStarted(task.ID) {
					t.Fatalf("task did not start")
				}
				fx.Complete(task.ID, tt.receipt)
				waitStatus(t, e, task.ID, tt.wantPrev)
			}
			existing, err := e.Submit(context.Background(), req)
			if !errors.Is(err, ErrNotReplayable) {
				t.Fatalf("replay of a %s task: err = %v, want ErrNotReplayable", tt.wantPrev, err)
			}
			if existing == nil || existing.Status != tt.wantPrev {
				t.Fatalf("replay returned %+v, want the %s task", existing, tt.wantPrev)
			}
		})
	}
}

func TestIdempotencyKeyOptional(t *testing.T) {
	fx := newFakeExec()
	fx.auto = &Result{ExitCode: intPtr(0)}
	e, _ := newTestEngine(t, fx, nil)

	a := mustSubmit(t, e, approved(shellSpec("true")))
	b := mustSubmit(t, e, approved(shellSpec("true")))
	if a.ID == b.ID {
		t.Errorf("requests without an idempotency key share id %s", a.ID)
	}
}

func TestRecoverReRegistersRecords(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)

	makeTask := func(id ID, status Status, bytes int64, key string) Task {
		return Task{ID: id, Spec: shellSpec("x"), Client: "c1", Domain: "exec:h1", IdempotencyKey: key,
			Status: status, RemoteState: RemoteUnknown, OutputBytes: bytes, OutputTruncated: bytes > 3}
	}
	records := []Task{
		makeTask("t-000000000001", StatusRunning, 0, ""),
		makeTask("t-000000000002", StatusQueued, 0, ""),
		makeTask("t-000000000003", StatusWaitingInput, 0, ""),
		makeTask("t-000000000004", StatusSucceeded, 5, "k1"),
		makeTask("t-000000000005", StatusWaitingApproval, 0, ""),
	}
	if err := e.Recover(records); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	want := map[ID]Status{
		"t-000000000001": StatusUnknown,
		"t-000000000002": StatusPending,
		"t-000000000003": StatusUnknown,
		"t-000000000004": StatusSucceeded,
		"t-000000000005": StatusWaitingApproval,
	}
	for id, st := range want {
		got, ok := e.Get(id)
		if !ok || got.Status != st {
			t.Errorf("task %s = %v/%s, want %s", id, ok, got.Status, st)
		}
		if st == StatusUnknown && (got.RemoteState != RemoteUnconfirmed || got.Error == "") {
			t.Errorf("task %s remote/error = %q/%q, want unconfirmed and a reason", id, got.RemoteState, got.Error)
		}
	}
	// Recovered tasks do not run on their own; a recovered pending task is
	// admitted only after Approve.
	if len(fx.Calls()) != 0 {
		t.Fatalf("recovered tasks were dispatched")
	}
	if err := e.Approve(context.Background(), "t-000000000002"); err != nil {
		t.Fatalf("Approve recovered task: %v", err)
	}
	if !fx.WaitStarted("t-000000000002") {
		t.Fatalf("recovered pending task did not start after Approve")
	}
	// Output bytes survive recovery as dropped output.
	view, err := e.Output("t-000000000004", ViewSpec{Mode: ViewFull})
	if err != nil {
		t.Fatalf("Output: %v", err)
	}
	if view.Total != 5 || !view.Dropped || len(view.Bytes) != 0 {
		t.Errorf("view = %+v, want total 5 dropped", view)
	}
	// The idempotency index is restored too.
	again, err := e.Submit(context.Background(), Request{Spec: shellSpec("x"), Domain: "exec:h1", IdempotencyKey: "k1", Approved: true})
	if err != nil || again.ID != "t-000000000004" {
		t.Errorf("replay after Recover = %s/%v, want t-000000000004", again.ID, err)
	}
}

func TestRecoverRejectsInvalidRecordsAtomically(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)
	base := Task{ID: "t-000000000001", Spec: shellSpec("x"), Status: StatusRunning}

	tests := []struct {
		name   string
		mutate func(r []Task) []Task
	}{
		{"bad id", func(r []Task) []Task { r[1].ID = "nonsense"; return r }},
		{"duplicate id", func(r []Task) []Task { r[1].ID = r[0].ID; return r }},
		{"unknown status", func(r []Task) []Task { r[1].Status = Status("zombie"); return r }},
		{"idempotency key owned by another task", func(r []Task) []Task {
			r[0].Domain, r[0].IdempotencyKey = "d", "k"
			r[1].Domain, r[1].IdempotencyKey = "d", "k"
			return r
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			records := []Task{base, {ID: "t-000000000002", Spec: shellSpec("y"), Status: StatusQueued}}
			records = tt.mutate(records)
			if err := e.Recover(records); !errors.Is(err, ErrInvalidRecord) {
				t.Fatalf("Recover: err = %v, want ErrInvalidRecord", err)
			}
			for _, id := range []ID{"t-000000000001", "t-000000000002"} {
				if _, ok := e.Get(id); ok {
					t.Errorf("task %s registered although recovery failed", id)
				}
			}
		})
	}
	// A recovered id must not collide with a live task.
	live := mustSubmit(t, e, approved(shellSpec("x")))
	if err := e.Recover([]Task{{ID: live.ID, Spec: shellSpec("x"), Status: StatusSucceeded}}); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("Recover with a live id: err = %v, want ErrInvalidRecord", err)
	}
}

func TestRecoverAfterShutdown(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)
	e.Shutdown(context.Background())
	if err := e.Recover([]Task{{ID: "t-000000000001", Spec: shellSpec("x"), Status: StatusPending}}); !errors.Is(err, ErrClosed) {
		t.Errorf("Recover after Shutdown: err = %v, want ErrClosed", err)
	}
}
