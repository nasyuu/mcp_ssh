package task

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newTestEngine builds an engine around fx with a recording publisher and
// shuts it down when the test ends.
func newTestEngine(t *testing.T, fx Executor, tune func(*Options)) (*Engine, *eventRecorder) {
	t.Helper()
	rec := &eventRecorder{}
	opts := Options{Executor: fx, Logger: discardLogger(), Events: rec}
	if tune != nil {
		tune(&opts)
	}
	e, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		e.Shutdown(ctx)
	})
	return e, rec
}

func shellSpec(cmd string) Spec {
	return Spec{Kind: "shell", Command: cmd, Target: "h1"}
}

func approved(spec Spec) Request {
	return Request{Spec: spec, Client: "c1", Approved: true}
}

func mustSubmit(t *testing.T, e *Engine, req Request) *Task {
	t.Helper()
	task, err := e.Submit(context.Background(), req)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	return task
}

// waitStatus polls until the task has one of the wanted statuses.
func waitStatus(t *testing.T, e *Engine, id ID, want ...Status) Task {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		task, ok := e.Get(id)
		if ok {
			for _, w := range want {
				if task.Status == w {
					return task
				}
			}
		}
		time.Sleep(time.Millisecond)
	}
	task, _ := e.Get(id)
	t.Fatalf("task %s is %s, want one of %v", id, task.Status, want)
	return Task{}
}

func hasStatus(t *testing.T, e *Engine, id ID, want ...Status) bool {
	t.Helper()
	task, ok := e.Get(id)
	if !ok {
		return false
	}
	for _, w := range want {
		if task.Status == w {
			return true
		}
	}
	return false
}

func TestNewRejectsBadOptions(t *testing.T) {
	if _, err := New(Options{}); !errors.Is(err, ErrInvalidOptions) {
		t.Errorf("New without executor: err = %v, want ErrInvalidOptions", err)
	}
	if _, err := New(Options{Executor: newFakeExec(), MaxOutputBytes: -1}); !errors.Is(err, ErrInvalidOptions) {
		t.Errorf("New with negative MaxOutputBytes: err = %v, want ErrInvalidOptions", err)
	}
}

func TestSubmitAsyncRunsToCompletion(t *testing.T) {
	fx := newFakeExec()
	e, rec := newTestEngine(t, fx, nil)

	task := mustSubmit(t, e, approved(shellSpec("echo hi")))
	if !task.ID.IsValid() {
		t.Fatalf("id %q is not valid", task.ID)
	}
	if !hasStatus(t, e, task.ID, StatusPending, StatusQueued, StatusRunning) {
		got, _ := e.Get(task.ID)
		t.Fatalf("status after async submit = %s", got.Status)
	}
	if !fx.WaitStarted(task.ID) {
		t.Fatalf("task %s did not start", task.ID)
	}
	running, _ := e.Get(task.ID)
	if running.Status != StatusRunning {
		t.Fatalf("status while executing = %s, want running", running.Status)
	}
	if running.StartedAt.IsZero() || running.CreatedAt.IsZero() {
		t.Errorf("StartedAt/CreatedAt not set: %v / %v", running.StartedAt, running.CreatedAt)
	}
	fx.Complete(task.ID, Result{Output: []byte("hi\n"), Duration: time.Second, ExitCode: intPtr(0)})

	done := waitStatus(t, e, task.ID, StatusSucceeded)
	if done.ExitCode == nil || *done.ExitCode != 0 {
		t.Errorf("ExitCode = %v, want 0", done.ExitCode)
	}
	if done.RemoteState != RemoteExited {
		t.Errorf("RemoteState = %q, want %q", done.RemoteState, RemoteExited)
	}
	if done.FinishedAt.Before(done.StartedAt) {
		t.Errorf("FinishedAt %v before StartedAt %v", done.FinishedAt, done.StartedAt)
	}
	if done.OutputBytes != 3 || done.OutputTruncated {
		t.Errorf("OutputBytes/OutputTruncated = %d/%v, want 3/false", done.OutputBytes, done.OutputTruncated)
	}
	if done.Client != "c1" || done.Spec.Target != "h1" {
		t.Errorf("Client/Target = %q/%q, want c1/h1", done.Client, done.Spec.Target)
	}

	kinds := eventKindsFor(rec, task.ID)
	want := []string{EventSubmitted, EventQueued, EventStarted, EventCompleted}
	if len(kinds) != len(want) {
		t.Fatalf("events = %v, want %v", kinds, want)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("events = %v, want %v", kinds, want)
		}
	}
	var started, completed recordedEvent
	for _, ev := range rec.For(task.ID) {
		switch ev.kind {
		case EventStarted:
			started = ev
		case EventCompleted:
			completed = ev
		}
	}
	if started.fields[FieldStatus] != string(StatusRunning) {
		t.Errorf("started.status = %v, want running", started.fields[FieldStatus])
	}
	if code, ok := completed.fields[FieldExitCode].(*int); !ok || code == nil || *code != 0 {
		t.Errorf("completed.exit_code = %v, want *0", completed.fields[FieldExitCode])
	}
	if completed.fields[FieldClient] != "c1" || completed.fields[FieldTarget] != "h1" {
		t.Errorf("completed fields = %v", completed.fields)
	}
	if _, ok := completed.fields[FieldDuration]; !ok {
		t.Errorf("completed has no duration_ms: %v", completed.fields)
	}
	if _, duplicate := e.Get(task.ID); !duplicate {
		t.Errorf("Get(%s) after completion: task missing", task.ID)
	}
}

func eventKindsFor(rec *eventRecorder, id ID) []string {
	var out []string
	for _, ev := range rec.For(id) {
		out = append(out, ev.kind)
	}
	return out
}

func TestSubmitSyncReturnsTerminalTask(t *testing.T) {
	fx := newFakeExec()
	fx.auto = &Result{ExitCode: intPtr(3), Output: []byte("boom\n")}
	e, _ := newTestEngine(t, fx, nil)

	task, err := e.Submit(context.Background(), Request{Spec: shellSpec("false"), Approved: true, Schedule: ScheduleSync})
	if err != nil {
		t.Fatalf("Submit sync: %v", err)
	}
	if task.Status != StatusFailed {
		t.Fatalf("status = %s, want failed", task.Status)
	}
	if task.ExitCode == nil || *task.ExitCode != 3 {
		t.Errorf("ExitCode = %v, want 3", task.ExitCode)
	}
	if task.Error != "exit code 3" {
		t.Errorf("Error = %q, want %q", task.Error, "exit code 3")
	}
	if task.RemoteState != RemoteExited {
		t.Errorf("RemoteState = %q, want exited", task.RemoteState)
	}
}

func TestSubmitSyncWaitsForApproval(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)

	task, err := e.Submit(context.Background(), Request{Spec: shellSpec("rm -rf /"), Client: "c1", Schedule: ScheduleSync})
	if err != nil {
		t.Fatalf("Submit sync unapproved: %v", err)
	}
	if task.Status != StatusWaitingApproval {
		t.Fatalf("status = %s, want waiting_approval", task.Status)
	}
	if len(fx.Calls()) != 0 {
		t.Fatalf("executor was called %d times before approval", len(fx.Calls()))
	}
}

func TestApproveDispatchesWaitingTask(t *testing.T) {
	fx := newFakeExec()
	e, rec := newTestEngine(t, fx, nil)

	task := mustSubmit(t, e, Request{Spec: shellSpec("make"), Approved: false})
	waitStatus(t, e, task.ID, StatusWaitingApproval)
	if err := e.Approve(context.Background(), task.ID); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if !fx.WaitStarted(task.ID) {
		t.Fatalf("task did not start after Approve")
	}
	fx.Complete(task.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, task.ID, StatusSucceeded)
	if err := e.Approve(context.Background(), task.ID); !errors.Is(err, ErrInvalidState) {
		t.Errorf("Approve after completion: err = %v, want ErrInvalidState", err)
	}
	kinds := eventKindsFor(rec, task.ID)
	if len(kinds) < 4 || kinds[1] != EventWaitingApproval || kinds[2] != EventQueued {
		t.Errorf("events = %v, want submitted, waiting_approval, queued, started, ...", kinds)
	}
	if err := e.Approve(context.Background(), "t-000000000000"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Approve unknown: err = %v, want ErrNotFound", err)
	}
}

func TestDenyMarksTaskDenied(t *testing.T) {
	fx := newFakeExec()
	e, rec := newTestEngine(t, fx, nil)

	task := mustSubmit(t, e, Request{Spec: shellSpec("make"), Approved: false})
	waitStatus(t, e, task.ID, StatusWaitingApproval)
	if err := e.Deny(context.Background(), task.ID, "policy: destructive"); err != nil {
		t.Fatalf("Deny: %v", err)
	}
	denied := waitStatus(t, e, task.ID, StatusDenied)
	if denied.Error != "policy: destructive" || !denied.FinishedAt.After(denied.CreatedAt) {
		t.Errorf("denied task = %+v", denied)
	}
	if len(fx.Calls()) != 0 {
		t.Errorf("executor called for a denied task")
	}
	if err := e.Approve(context.Background(), task.ID); !errors.Is(err, ErrInvalidState) {
		t.Errorf("Approve after Deny: err = %v, want ErrInvalidState", err)
	}
	kinds := eventKindsFor(rec, task.ID)
	if got := kinds[len(kinds)-1]; got != EventFailed {
		t.Errorf("last event = %s, want %s (status denied)", got, EventFailed)
	}
	if ev := rec.For(task.ID)[len(kinds)-1]; ev.fields[FieldStatus] != string(StatusDenied) {
		t.Errorf("denied event status = %v", ev.fields[FieldStatus])
	}
}

func TestAutoScheduleWaitsUpToWait(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)

	// Wait 0 (the default) returns right after dispatch.
	task := mustSubmit(t, e, Request{Spec: shellSpec("sleep"), Approved: true})
	if !hasStatus(t, e, task.ID, StatusRunning, StatusQueued) {
		t.Errorf("status = %s, want running or queued", lastStatus(e, task.ID))
	}
	// A positive Wait holds the call until the task finishes or the wait
	// elapses.
	fx.Complete(task.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, task.ID, StatusSucceeded)

	n := 0
	restore := setDeterministicIDs(&n)
	defer restore()
	go func() {
		if fx.WaitStarted("t-000000000001") {
			time.Sleep(20 * time.Millisecond)
			fx.Complete("t-000000000001", Result{ExitCode: intPtr(0)})
		}
	}()
	start := time.Now()
	quick, err := e.Submit(context.Background(), Request{Spec: shellSpec("true"), Approved: true, Wait: time.Second})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Errorf("auto waited %v; the task finished earlier", elapsed)
	}
	if quick.Status != StatusSucceeded {
		t.Errorf("status = %s, want succeeded", quick.Status)
	}

	held := mustSubmit(t, e, Request{Spec: shellSpec("sleep 10"), Approved: true, Wait: 40 * time.Millisecond})
	if elapsed := time.Since(start); elapsed < 30*time.Millisecond {
		t.Errorf("auto returned before its wait elapsed")
	}
	if held.Status != StatusRunning {
		t.Errorf("status = %s, want running", held.Status)
	}
}

func TestSubmitSyncReturnsWhenContextDone(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)
	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		fx.WaitCalls(1)
		cancel()
	}()
	task, err := e.Submit(ctx, Request{Spec: shellSpec("sleep 100"), Approved: true, Schedule: ScheduleSync})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Submit err = %v, want context.Canceled", err)
	}
	if task == nil || task.ID == "" {
		t.Fatalf("Submit returned no task with ctx error")
	}
	if !hasStatus(t, e, task.ID, StatusRunning) {
		t.Errorf("status = %s, want running (the task keeps running)", lastStatus(e, task.ID))
	}
}

func lastStatus(e *Engine, id ID) Status {
	task, _ := e.Get(id)
	return task.Status
}

func TestReceiptClassification(t *testing.T) {
	tests := []struct {
		name   string
		res    Result
		want   Status
		remote string
		errMsg string
	}{
		{"unknown", Result{Unknown: true, Error: errors.New("connection lost")}, StatusUnknown, RemoteUnknown, "completion unknown: connection lost"},
		{"signaled", Result{Signaled: true, Signal: "KILL"}, StatusFailed, RemoteSignaled, "killed by signal KILL"},
		{"exit zero", Result{ExitCode: intPtr(0)}, StatusSucceeded, RemoteExited, ""},
		{"exit non-zero", Result{ExitCode: intPtr(7)}, StatusFailed, RemoteExited, "exit code 7"},
		{"stopped without exit", Result{ConfirmedStop: true}, StatusFailed, RemoteStopped, "stopped: "},
		{"error only", Result{Error: errors.New("dial tcp: refused")}, StatusFailed, RemoteUnknown, "dial tcp: refused"},
		{"empty receipt", Result{}, StatusUnknown, RemoteUnknown, "no exit code or completion marker"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fx := newFakeExec()
			e, _ := newTestEngine(t, fx, nil)
			task := mustSubmit(t, e, approved(shellSpec("x")))
			if !fx.WaitStarted(task.ID) {
				t.Fatalf("task did not start")
			}
			fx.Complete(task.ID, tt.res)
			got := waitStatus(t, e, task.ID, tt.want)
			if got.Status != tt.want || got.RemoteState != tt.remote || got.Error != tt.errMsg {
				t.Errorf("got status=%s remote=%q err=%q, want %s/%q/%q", got.Status, got.RemoteState, got.Error, tt.want, tt.remote, tt.errMsg)
			}
		})
	}
}

func TestSubmitRejectsBadRequests(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)
	tests := []struct {
		name string
		req  Request
		err  error
	}{
		{"empty command", approved(Spec{}), ErrInvalidSpec},
		{"unknown schedule", Request{Spec: shellSpec("x"), Approved: true, Schedule: "later"}, ErrInvalidSpec},
		{"wrong backend", approved(Spec{Backend: BackendTransfer, Target: "h1"}), ErrInvalidSpec},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := e.Submit(context.Background(), tt.req)
			if !errors.Is(err, tt.err) {
				t.Errorf("err = %v, want %v", err, tt.err)
			}
		})
	}
	if n := len(e.List(Filter{})); n != 0 {
		t.Errorf("%d tasks registered by rejected requests", n)
	}
}

func TestShutdownClosesEngine(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)
	fx.onCancel = &Result{ExitCode: intPtr(0), Output: []byte("late\n")}
	task := mustSubmit(t, e, approved(shellSpec("sleep")))
	if !fx.WaitStarted(task.ID) {
		t.Fatalf("task did not start")
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	e.Shutdown(ctx)
	if _, err := e.Submit(context.Background(), approved(shellSpec("ls"))); !errors.Is(err, ErrClosed) {
		t.Errorf("Submit after Shutdown: err = %v, want ErrClosed", err)
	}
	if err := e.Approve(context.Background(), task.ID); !errors.Is(err, ErrClosed) {
		t.Errorf("Approve after Shutdown: err = %v, want ErrClosed", err)
	}
	got, _ := e.Get(task.ID)
	if got.Status != StatusUnknown || got.Receipt != "daemon stopping" {
		t.Errorf("running task after shutdown = %s (%q), want unknown (daemon stopping)", got.Status, got.Receipt)
	}
	if _, ok := e.Get(task.ID); !ok {
		t.Errorf("Get stopped working after Shutdown")
	}
	// The fake's receipt on cancellation keeps its output but cannot
	// change the status (the caller may Resolve it with evidence).
	if !fx.waitDone(func() bool { g, _ := e.Get(task.ID); return g.OutputBytes == 5 }) {
		t.Fatalf("late output was not kept: %+v", got)
	}
	got, _ = e.Get(task.ID)
	if got.Status != StatusUnknown {
		t.Errorf("status after late receipt = %s, want unknown", got.Status)
	}
	e.Shutdown(context.Background()) // idempotent
}

func intPtr(n int) *int { return &n }
