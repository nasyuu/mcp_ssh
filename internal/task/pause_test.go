package task

import (
	"context"
	"errors"
	"testing"
)

func TestPauseClientHoldsQueuedTasksAndResumeDispatches(t *testing.T) {
	fx := newFakeExec()
	e, rec := newTestEngine(t, fx, func(o *Options) { o.Limits.GlobalRunning = 1 })

	blocker := mustSubmit(t, e, Request{Spec: shellSpec("sleep 100"), Client: "c2", Approved: true})
	if !fx.WaitStarted(blocker.ID) {
		t.Fatal("blocker did not start")
	}
	queued := mustSubmit(t, e, approved(shellSpec("ls")))
	waitStatus(t, e, queued.ID, StatusQueued)

	if e.ClientPaused("c1") {
		t.Fatal("c1 is paused before PauseClient")
	}
	got, err := e.PauseClient("c1", "operator pause")
	if err != nil {
		t.Fatalf("PauseClient: %v", err)
	}
	if len(got) != 1 || got[0].ID != queued.ID || got[0].Status != StatusPaused || got[0].Receipt != "operator pause" {
		t.Fatalf("paused tasks = %+v, want the queued c1 task paused with reason", got)
	}
	if !e.ClientPaused("c1") || e.ClientPaused("c2") {
		t.Fatalf("paused state c1=%v c2=%v, want true/false", e.ClientPaused("c1"), e.ClientPaused("c2"))
	}
	if e.PausedReason("c1") != "operator pause" {
		t.Fatalf("pause reason = %q", e.PausedReason("c1"))
	}
	// Pausing again is idempotent and does not duplicate events.
	again, err := e.PauseClient("c1", "different")
	if err != nil || len(again) != 0 {
		t.Fatalf("second PauseClient = %+v, %v; want no new paused tasks", again, err)
	}
	fx.Complete(blocker.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, blocker.ID, StatusSucceeded)
	waitStatus(t, e, blocker.ID, StatusSucceeded)
	if task, _ := e.Get(queued.ID); task.Status != StatusPaused {
		t.Fatalf("queued task after slot freed = %s, want paused", task.Status)
	}
	if fx.CallsFor(queued.ID) != 0 {
		t.Fatalf("paused task reached the executor %d times", fx.CallsFor(queued.ID))
	}
	if _, err := e.Submit(context.Background(), approved(shellSpec("id"))); !errors.Is(err, ErrClientPaused) {
		t.Fatalf("Submit while paused err = %v, want ErrClientPaused", err)
	}

	resumed, err := e.ResumeClient("c1")
	if err != nil {
		t.Fatalf("ResumeClient: %v", err)
	}
	if len(resumed) != 1 || resumed[0].ID != queued.ID {
		t.Fatalf("resumed tasks = %+v, want the paused c1 task", resumed)
	}
	if !fx.WaitStarted(queued.ID) {
		t.Fatal("resumed task did not start")
	}
	if e.ClientPaused("c1") {
		t.Fatal("c1 still paused after ResumeClient")
	}
	if again, err := e.ResumeClient("c1"); err != nil || len(again) != 0 {
		t.Fatalf("second ResumeClient = %+v, %v; want no-op", again, err)
	}
	fx.Complete(queued.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, queued.ID, StatusSucceeded)
	if kinds := eventKindsFor(rec, queued.ID); len(kinds) < 4 || kinds[1] != EventQueued || kinds[2] != EventPaused || kinds[3] != EventQueued {
		t.Fatalf("events = %v, want queued, paused, queued ...", kinds)
	}
	if _, err := e.Submit(context.Background(), approved(shellSpec("id"))); err != nil {
		t.Fatalf("Submit after resume: %v", err)
	}
	if _, err := e.PauseClient("", "x"); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("PauseClient empty client err = %v, want ErrInvalidSpec", err)
	}
}

func TestPauseClientRejectsInputFromPausedOwner(t *testing.T) {
	ex := newInputExec()
	e, err := New(Options{Executor: ex})
	if err != nil {
		t.Fatal(err)
	}
	tk, err := e.Submit(context.Background(), Request{Approved: true, Schedule: ScheduleAsync, Client: "c1", Spec: Spec{Command: "ask", InputPattern: `Password: `, Interactive: true}})
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, e, tk.ID, StatusWaitingInput)
	if _, err := e.PauseClient("c1", "disconnected"); err != nil {
		t.Fatalf("PauseClient: %v", err)
	}
	if err := e.Input(context.Background(), tk.ID, "hunter2\n", true); !errors.Is(err, ErrClientPaused) {
		t.Fatalf("Input while paused = %v, want ErrClientPaused", err)
	}
	if task, _ := e.Get(tk.ID); task.Status != StatusWaitingInput {
		t.Fatalf("waiting task status = %s, want waiting_input", task.Status)
	}
	if _, err := e.ResumeClient("c1"); err != nil {
		t.Fatalf("ResumeClient: %v", err)
	}
	if err := e.Input(context.Background(), tk.ID, "hunter2\n", true); err != nil {
		t.Fatalf("Input after resume: %v", err)
	}
	waitStatus(t, e, tk.ID, StatusSucceeded)
}

func TestDisconnectAutoPauseClearsOnReconnectButExplicitPausePersists(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, func(o *Options) { o.Limits.GlobalRunning = 1 })

	blocker := mustSubmit(t, e, Request{Spec: shellSpec("sleep 100"), Client: "c2", Approved: true})
	if !fx.WaitStarted(blocker.ID) {
		t.Fatal("blocker did not start")
	}
	queued := mustSubmit(t, e, approved(shellSpec("ls")))
	waitStatus(t, e, queued.ID, StatusQueued)

	got, err := e.PauseClientOnDisconnect("c1", "client disconnected")
	if err != nil {
		t.Fatalf("PauseClientOnDisconnect: %v", err)
	}
	if len(got) != 1 || got[0].ID != queued.ID || got[0].Status != StatusPaused || got[0].Receipt != "client disconnected" {
		t.Fatalf("auto-paused tasks = %+v", got)
	}
	if e.PausedReason("c1") != "client disconnected" {
		t.Fatalf("reason = %q", e.PausedReason("c1"))
	}
	resumed, err := e.ResumeClientAuto("c1")
	if err != nil {
		t.Fatalf("ResumeClientAuto: %v", err)
	}
	if len(resumed) != 1 || resumed[0].ID != queued.ID {
		t.Fatalf("auto-resumed tasks = %+v", resumed)
	}
	// The global slot is still held by blocker; completing it must let the
	// requeued task start.
	fx.Complete(blocker.ID, Result{ExitCode: intPtr(0)})
	if !fx.WaitStarted(queued.ID) {
		cur, _ := e.Get(queued.ID)
		t.Fatalf("auto-resumed task did not start: task=%+v calls=%v", cur, fx.Calls())
	}
	fx.Complete(queued.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, queued.ID, StatusSucceeded)

	// An explicit pause must not be cleared by a reconnect's automatic resume.
	if _, err := e.PauseClient("c1", "operator pause"); err != nil {
		t.Fatalf("PauseClient: %v", err)
	}
	if _, err := e.PauseClientOnDisconnect("c1", "client disconnected"); err != nil {
		t.Fatalf("auto pause while explicit: %v", err)
	}
	if e.PausedReason("c1") != "operator pause" {
		t.Fatalf("explicit reason replaced by auto pause: %q", e.PausedReason("c1"))
	}
	if ts, err := e.ResumeClientAuto("c1"); err != nil || len(ts) != 0 || !e.ClientPaused("c1") {
		t.Fatalf("ResumeClientAuto on explicit pause = %+v, %v, paused=%v; want no-op and still paused", ts, err, e.ClientPaused("c1"))
	}
	if _, err := e.ResumeClient("c1"); err != nil || e.ClientPaused("c1") {
		t.Fatalf("explicit ResumeClient: %v, paused=%v", err, e.ClientPaused("c1"))
	}

	// Explicit pause upgrades a prior automatic pause so a reconnect cannot
	// clear the operator's decision.
	if _, err := e.PauseClientOnDisconnect("c1", "client disconnected"); err != nil {
		t.Fatalf("auto pause: %v", err)
	}
	if _, err := e.PauseClient("c1", "operator pause"); err != nil {
		t.Fatalf("explicit upgrade: %v", err)
	}
	if ts, err := e.ResumeClientAuto("c1"); err != nil || len(ts) != 0 || !e.ClientPaused("c1") {
		t.Fatalf("ResumeClientAuto after upgrade = %+v, %v, paused=%v; want still paused", ts, err, e.ClientPaused("c1"))
	}
	if _, err := e.ResumeClient("c1"); err != nil || e.ClientPaused("c1") {
		t.Fatalf("final ResumeClient: %v, paused=%v", err, e.ClientPaused("c1"))
	}
	if _, err := e.ResumeClientAuto(""); !errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("ResumeClientAuto empty client err = %v, want ErrInvalidSpec", err)
	}
}
