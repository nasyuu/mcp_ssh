package task

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestCancelBeforeDispatch(t *testing.T) {
	fx := newFakeExec()
	e, rec := newTestEngine(t, fx, func(o *Options) { o.Limits.GlobalRunning = 1 })

	first := mustSubmit(t, e, approved(shellSpec("sleep")))
	if !fx.WaitStarted(first.ID) {
		t.Fatalf("first task did not start")
	}
	second := mustSubmit(t, e, approved(shellSpec("ls")))
	waitStatus(t, e, second.ID, StatusQueued)

	got, err := e.Cancel(context.Background(), second.ID, ModeInterrupt)
	if err != nil {
		t.Fatalf("Cancel queued task: %v", err)
	}
	if got.Status != StatusCancelled || got.RemoteState != RemoteNotStarted {
		t.Errorf("status/remote = %s/%q, want cancelled/%s", got.Status, got.RemoteState, RemoteNotStarted)
	}
	if fx.CallsFor(second.ID) != 0 {
		t.Errorf("cancelled task reached the executor")
	}
	if len(fx.Interrupts()) != 0 {
		t.Errorf("Interrupt was called for a task that was not running: %v", fx.Interrupts())
	}
	fx.Complete(first.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, first.ID, StatusSucceeded)
	if kinds := eventKindsFor(rec, second.ID); kinds[len(kinds)-1] != EventCancelled {
		t.Errorf("events = %v, want to end with task.cancelled", kinds)
	}
	if _, err := e.Cancel(context.Background(), second.ID, ModeInterrupt); !errors.Is(err, ErrNotCancellable) {
		t.Errorf("Cancel of a cancelled task: err = %v, want ErrNotCancellable", err)
	}
}

func TestCancelModes(t *testing.T) {
	tests := []struct {
		name    string
		mode    string
		confirm bool
		receipt Result
		want    Status
		remote  string
		wantErr error // error returned by Cancel itself
	}{
		{"interrupt confirmed by executor", ModeInterrupt, true, Result{}, StatusCancelled, RemoteStopped, nil},
		{"terminate confirmed by receipt", ModeTerminate, false, Result{ConfirmedStop: true}, StatusCancelled, RemoteStopped, nil},
		{"kill unconfirmed", ModeKill, false, Result{Unknown: true}, StatusUnknown, RemoteUnconfirmed, nil},
		{"unconfirmed with no receipt", ModeInterrupt, false, Result{}, StatusUnknown, RemoteUnconfirmed, nil},
		{"finished before the stop: exit code", ModeTerminate, false, Result{ExitCode: intPtr(0)}, StatusSucceeded, RemoteExited, nil},
		{"finished before the stop: failure", ModeTerminate, false, Result{ExitCode: intPtr(2)}, StatusFailed, RemoteExited, nil},
		{"unknown mode", "explode", false, Result{}, "", "", ErrInvalidSpec},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fx := newFakeExec()
			fx.onInterrupt = &tt.receipt
			e, _ := newTestEngine(t, fx, nil)
			task := mustSubmit(t, e, approved(shellSpec("sleep 100")))
			if !fx.WaitStarted(task.ID) {
				t.Fatalf("task did not start")
			}
			fx.ConfirmInterrupt(task.ID, tt.confirm)

			got, err := e.Cancel(context.Background(), task.ID, tt.mode)
			if !errorMatches(err, tt.wantErr) {
				t.Fatalf("Cancel err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr != nil {
				if len(fx.Interrupts()) != 0 {
					t.Errorf("Interrupt called with an invalid mode")
				}
				return
			}
			if got.Status != tt.want || got.RemoteState != tt.remote {
				t.Errorf("status/remote = %s/%q, want %s/%q", got.Status, got.RemoteState, tt.want, tt.remote)
			}
			if got.Receipt == "" {
				t.Errorf("Receipt is empty; want the cancel reason")
			}
			if len(fx.Interrupts()) != 1 || fx.Interrupts()[0].mode != tt.mode {
				t.Errorf("interrupts = %v, want one %q", fx.Interrupts(), tt.mode)
			}
			stored, _ := e.Get(task.ID)
			if stored.Status != got.Status {
				t.Errorf("Get after Cancel = %s, want %s", stored.Status, got.Status)
			}
		})
	}
}

func TestCancelRunningBoundByContext(t *testing.T) {
	fx := newFakeExec() // Interrupt delivers nothing: the executor never returns
	e, _ := newTestEngine(t, fx, nil)
	task := mustSubmit(t, e, approved(shellSpec("sleep 100")))
	if !fx.WaitStarted(task.ID) {
		t.Fatalf("task did not start")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	got, err := e.Cancel(ctx, task.ID, ModeTerminate)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Cancel err = %v, want context.DeadlineExceeded", err)
	}
	if got.Status != StatusRunning {
		t.Errorf("status = %s, want running (the stop is still unconfirmed)", got.Status)
	}
	if len(fx.Interrupts()) != 1 {
		t.Errorf("interrupts = %v, want one", fx.Interrupts())
	}
}

func TestCancelDetachKeepsStatus(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)
	running := mustSubmit(t, e, approved(shellSpec("sleep 100")))
	if !fx.WaitStarted(running.ID) {
		t.Fatalf("task did not start")
	}
	queued := mustSubmit(t, e, Request{Spec: shellSpec("ls"), Approved: false})

	got, err := e.Cancel(context.Background(), running.ID, ModeDetach)
	if err != nil {
		t.Fatalf("Cancel detach: %v", err)
	}
	if got.Status != StatusRunning || !got.Detached {
		t.Errorf("running task after detach = %s detached=%v, want running/true", got.Status, got.Detached)
	}
	if len(fx.Interrupts()) != 0 {
		t.Errorf("detach called Interrupt: %v", fx.Interrupts())
	}
	got, err = e.Cancel(context.Background(), queued.ID, ModeDetach)
	if err != nil || got.Status != StatusWaitingApproval || !got.Detached {
		t.Errorf("waiting task after detach = %+v err=%v", got, err)
	}
	fx.Complete(running.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, running.ID, StatusSucceeded)
	if _, err := e.Cancel(context.Background(), running.ID, ModeDetach); !errors.Is(err, ErrNotCancellable) {
		t.Errorf("detach of a terminal task: err = %v, want ErrNotCancellable", err)
	}
	if _, err := e.Cancel(context.Background(), "t-000000000000", ModeKill); !errors.Is(err, ErrNotFound) {
		t.Errorf("Cancel unknown task: err = %v, want ErrNotFound", err)
	}
}

func TestTimeoutStopsTaskWhenConfirmed(t *testing.T) {
	fx := newFakeExec()
	fx.onInterrupt = &Result{ConfirmedStop: true}
	e, rec := newTestEngine(t, fx, nil)
	spec := shellSpec("sleep 1000")
	spec.Timeout = 30 * time.Millisecond

	task := mustSubmit(t, e, approved(spec))
	if !fx.WaitStarted(task.ID) {
		t.Fatalf("task did not start")
	}
	start := time.Now()
	got := waitStatus(t, e, task.ID, StatusTimedOut)
	if time.Since(start) > 2*time.Second {
		t.Errorf("timeout took too long")
	}
	if got.RemoteState != RemoteStopped {
		t.Errorf("RemoteState = %q, want %q", got.RemoteState, RemoteStopped)
	}
	if got.Receipt != "remote deadline 30ms exceeded" {
		t.Errorf("Receipt = %q, want the deadline", got.Receipt)
	}
	if len(fx.Interrupts()) != 1 || fx.Interrupts()[0].mode != ModeTerminate {
		t.Errorf("interrupts = %v, want one terminate", fx.Interrupts())
	}
	kinds := eventKindsFor(rec, task.ID)
	if kinds[len(kinds)-1] != EventFailed {
		t.Errorf("events = %v, want to end with task.failed", kinds)
	}
	last := rec.For(task.ID)[len(kinds)-1]
	if last.fields[FieldStatus] != string(StatusTimedOut) {
		t.Errorf("event status = %v, want timed_out", last.fields[FieldStatus])
	}
}

func TestTimeoutWithoutConfirmationIsUnknown(t *testing.T) {
	fx := newFakeExec()
	fx.onInterrupt = &Result{Unknown: true}
	e, _ := newTestEngine(t, fx, nil)
	spec := shellSpec("sleep 1000")
	spec.Timeout = 20 * time.Millisecond

	task := mustSubmit(t, e, approved(spec))
	got := waitStatus(t, e, task.ID, StatusUnknown)
	if got.RemoteState != RemoteUnconfirmed || got.Receipt != "remote deadline 20ms exceeded" {
		t.Errorf("status/remote/receipt = %s/%q/%q, want unknown/unconfirmed/deadline", got.Status, got.RemoteState, got.Receipt)
	}
}

func TestTimeoutWithLateDefiniteReceiptIsTimedOut(t *testing.T) {
	// The executor ignores the interrupt but returns an exit code once its
	// context is cancelled: the deadline still wins, the remote state is
	// not confirmed.
	fx := newFakeExec()
	fx.onCancel = &Result{ExitCode: intPtr(0)}
	e, _ := newTestEngine(t, fx, nil)
	spec := shellSpec("sleep 1000")
	spec.Timeout = 20 * time.Millisecond

	task := mustSubmit(t, e, approved(spec))
	got := waitStatus(t, e, task.ID, StatusTimedOut)
	if got.RemoteState != RemoteUnconfirmed || got.ExitCode == nil || *got.ExitCode != 0 {
		t.Errorf("got remote=%q exit=%v, want unconfirmed and the late exit code", got.RemoteState, got.ExitCode)
	}
}

func TestTimeoutIsNotArmedWithoutDeadline(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)
	task := mustSubmit(t, e, approved(shellSpec("sleep 100")))
	if !fx.WaitStarted(task.ID) {
		t.Fatalf("task did not start")
	}
	time.Sleep(50 * time.Millisecond)
	if got, _ := e.Get(task.ID); got.Status != StatusRunning {
		t.Errorf("status = %s, want running without a deadline", got.Status)
	}
	if len(fx.Interrupts()) != 0 {
		t.Errorf("interrupts = %v, want none", fx.Interrupts())
	}
}

func TestResolveUnknownTask(t *testing.T) {
	fx := newFakeExec()
	e, rec := newTestEngine(t, fx, nil)
	task := mustSubmit(t, e, approved(shellSpec("x")))
	if !fx.WaitStarted(task.ID) {
		t.Fatalf("task did not start")
	}
	fx.Complete(task.ID, Result{Unknown: true, Error: errors.New("connection lost")})
	waitStatus(t, e, task.ID, StatusUnknown)

	if err := e.Resolve(context.Background(), task.ID, StatusCancelled, nil, "x"); !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("Resolve to cancelled: err = %v, want ErrInvalidSpec", err)
	}
	if err := e.Resolve(context.Background(), "t-000000000000", StatusSucceeded, nil, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Resolve unknown id: err = %v, want ErrNotFound", err)
	}
	if err := e.Resolve(context.Background(), task.ID, StatusSucceeded, intPtr(0), "receipt 42 verified by operator"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	got, _ := e.Get(task.ID)
	if got.Status != StatusSucceeded || got.ExitCode == nil || *got.ExitCode != 0 || got.RemoteState != RemoteExited {
		t.Errorf("resolved task = %s exit=%v remote=%q", got.Status, got.ExitCode, got.RemoteState)
	}
	if got.Error != "receipt 42 verified by operator" || got.Receipt != got.Error {
		t.Errorf("Error/Receipt = %q/%q, want the receipt in both", got.Error, got.Receipt)
	}
	if err := e.Resolve(context.Background(), task.ID, StatusFailed, nil, "again"); !errors.Is(err, ErrNotResolvable) {
		t.Errorf("Resolve twice: err = %v, want ErrNotResolvable", err)
	}
	kinds := eventKindsFor(rec, task.ID)
	if kinds[len(kinds)-1] != EventCompleted {
		t.Errorf("events = %v, want to end with task.completed", kinds)
	}
	last := rec.For(task.ID)[len(kinds)-1]
	if last.fields[FieldResolved] != true {
		t.Errorf("resolved event lacks resolved=true: %v", last.fields)
	}
}

func TestResolveWithoutExitCodeKeepsRemoteState(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)
	task := mustSubmit(t, e, approved(shellSpec("x")))
	if !fx.WaitStarted(task.ID) {
		t.Fatalf("task did not start")
	}
	fx.Complete(task.ID, Result{Unknown: true})
	waitStatus(t, e, task.ID, StatusUnknown)
	if err := e.Resolve(context.Background(), task.ID, StatusFailed, nil, "host log shows exit 1"); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	got, _ := e.Get(task.ID)
	if got.Status != StatusFailed || got.ExitCode != nil || got.RemoteState != RemoteUnknown {
		t.Errorf("got %+v", got)
	}
}

func TestWaitReturnsTerminalOrContextError(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)
	task := mustSubmit(t, e, approved(shellSpec("sleep")))
	if !fx.WaitStarted(task.ID) {
		t.Fatalf("task did not start")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	got, err := e.Wait(ctx, task.ID)
	if !errors.Is(err, context.DeadlineExceeded) || got.Status != StatusRunning {
		t.Errorf("Wait with short ctx = %s/%v, want running/deadline exceeded", got.Status, err)
	}
	fx.Complete(task.ID, Result{ExitCode: intPtr(0)})
	got, err = e.Wait(context.Background(), task.ID)
	if err != nil || got.Status != StatusSucceeded {
		t.Errorf("Wait = %s/%v, want succeeded/nil", got.Status, err)
	}
	if _, err := e.Wait(context.Background(), "t-000000000000"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Wait unknown: err = %v, want ErrNotFound", err)
	}
}

func TestListFilters(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)
	a := mustSubmit(t, e, Request{Spec: shellSpec("a"), Client: "cli", Approved: true})
	mustSubmit(t, e, Request{Spec: shellSpec("b"), Client: "mcp", Approved: false})
	other := shellSpec("c")
	other.Target = "h2"
	c := mustSubmit(t, e, Request{Spec: other, Client: "cli", Approved: false, Parent: a.ID})

	if got := e.List(Filter{}); len(got) != 3 || got[0].ID != a.ID || got[2].ID != c.ID {
		t.Errorf("List all = %v, want a, b, c in creation order", ids(got))
	}
	if got := e.List(Filter{Client: "cli"}); len(got) != 2 || got[0].ID != a.ID || got[1].ID != c.ID {
		t.Errorf("List client cli = %v", ids(got))
	}
	if got := e.List(Filter{Target: "h2"}); len(got) != 1 || got[0].ID != c.ID {
		t.Errorf("List target h2 = %v", ids(got))
	}
	if got := e.List(Filter{Status: StatusWaitingApproval}); len(got) != 2 {
		t.Errorf("List waiting_approval = %v", ids(got))
	}
	if got := e.List(Filter{Parent: a.ID}); len(got) != 1 || got[0].ID != c.ID {
		t.Errorf("List children of a = %v", ids(got))
	}
	if got := e.List(Filter{Client: "nobody"}); len(got) != 0 {
		t.Errorf("List nobody = %v", ids(got))
	}
}

// errorMatches reports whether err is nil for a nil target or wraps it.
func errorMatches(err, target error) bool {
	if target == nil {
		return err == nil
	}
	return errors.Is(err, target)
}

func ids(tasks []Task) []ID {
	out := make([]ID, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, t.ID)
	}
	return out
}
