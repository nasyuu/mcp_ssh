package task

import (
	"context"
	"errors"
	"testing"
)

func TestEmergencyStopFreezesDispatchAndReportsUnconfirmed(t *testing.T) {
	fx := newFakeExec()
	// Interrupt does not deliver a receipt and does not confirm the stop.
	e, _ := newTestEngine(t, fx, func(o *Options) { o.Limits.GlobalRunning = 1 })

	running := mustSubmit(t, e, approved(shellSpec("sleep 100")))
	if !fx.WaitStarted(running.ID) {
		t.Fatal("running task did not start")
	}
	queued := mustSubmit(t, e, approved(shellSpec("ls")))
	waitStatus(t, e, queued.ID, StatusQueued)
	waiting := mustSubmit(t, e, Request{Spec: shellSpec("id"), Client: "c1"})
	waitStatus(t, e, waiting.ID, StatusWaitingApproval)

	got, err := e.EmergencyStop(context.Background(), "operator emergency stop")
	if err != nil {
		t.Fatalf("EmergencyStop: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("affected tasks = %d (%+v), want 3", len(got), got)
	}
	byID := map[ID]Task{}
	for _, task := range got {
		byID[task.ID] = task
	}
	if task := byID[running.ID]; task.Status != StatusUnknown || task.RemoteState != RemoteUnconfirmed {
		t.Errorf("running task = %s/%s, want unknown/unconfirmed", task.Status, task.RemoteState)
	}
	for _, id := range []ID{queued.ID, waiting.ID} {
		if task := byID[id]; task.Status != StatusCancelled || task.RemoteState != RemoteNotStarted {
			t.Errorf("not-dispatched task %s = %s/%s, want cancelled/not_started", id, task.Status, task.RemoteState)
		}
	}
	if interrupts := fx.Interrupts(); len(interrupts) != 1 || interrupts[0].id != running.ID || interrupts[0].mode != ModeTerminate {
		t.Errorf("interrupts = %+v, want one terminate for the running task", interrupts)
	}
	if _, err := e.Submit(context.Background(), approved(shellSpec("id"))); !errors.Is(err, ErrHalted) {
		t.Errorf("Submit while halted err = %v, want ErrHalted", err)
	}
	if !e.Resume() {
		t.Error("Resume reported no change after EmergencyStop")
	}
	if e.Halted() {
		t.Error("Halted still true after Resume")
	}
	frozen := mustSubmit(t, e, approved(shellSpec("sleep 100")))
	if !fx.WaitStarted(frozen.ID) {
		t.Fatal("resumed task did not start")
	}
	got2, err := e.EmergencyStop(context.Background(), "second emergency")
	if err != nil {
		t.Fatalf("second EmergencyStop: %v", err)
	}
	if len(got2) != 1 || got2[0].ID != frozen.ID || got2[0].Status != StatusUnknown || got2[0].RemoteState != RemoteUnconfirmed {
		t.Errorf("second EmergencyStop affected %+v, want the new task unknown/unconfirmed", got2)
	}
}

func TestStopClientStopsOnlyThatClientsTasks(t *testing.T) {
	fx := newFakeExec()
	fx.onInterrupt = &Result{ConfirmedStop: true}
	e, _ := newTestEngine(t, fx, func(o *Options) { o.Limits.GlobalRunning = 2 })

	ownRunning := mustSubmit(t, e, approved(shellSpec("sleep 100")))
	if !fx.WaitStarted(ownRunning.ID) {
		t.Fatal("owning task did not start")
	}
	otherRunning := mustSubmit(t, e, Request{Spec: shellSpec("sleep 100"), Client: "c2", Approved: true})
	if !fx.WaitStarted(otherRunning.ID) {
		t.Fatal("other task did not start")
	}
	ownWaiting := mustSubmit(t, e, Request{Spec: shellSpec("id"), Client: "c1"})
	waitStatus(t, e, ownWaiting.ID, StatusWaitingApproval)
	fx.ConfirmInterrupt(ownRunning.ID, true)

	got, err := e.StopClient(context.Background(), "c1", "client revoked")
	if err != nil {
		t.Fatalf("StopClient: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("affected = %+v, want running and waiting tasks", got)
	}
	for _, task := range got {
		switch task.ID {
		case ownRunning.ID:
			if task.Status != StatusCancelled || task.RemoteState != RemoteStopped {
				t.Errorf("own running = %s/%s, want cancelled/stopped", task.Status, task.RemoteState)
			}
		case ownWaiting.ID:
			if task.Status != StatusCancelled || task.RemoteState != RemoteNotStarted {
				t.Errorf("own waiting = %s/%s, want cancelled/not_started", task.Status, task.RemoteState)
			}
		default:
			t.Errorf("StopClient affected a task of another client: %+v", task)
		}
	}
	if interrupts := fx.Interrupts(); len(interrupts) != 1 || interrupts[0].id != ownRunning.ID || interrupts[0].mode != ModeTerminate {
		t.Errorf("interrupts = %+v, want only the revoked client's running task", interrupts)
	}
	if task, _ := e.Get(otherRunning.ID); task.Status != StatusRunning {
		t.Errorf("other client's running task = %s, want running", task.Status)
	}
	if e.Halted() {
		t.Error("StopClient must not halt the whole engine")
	}
	if _, err := e.Submit(context.Background(), approved(shellSpec("id"))); err != nil {
		t.Errorf("Submit after StopClient: %v", err)
	}
	fx.Complete(otherRunning.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, otherRunning.ID, StatusSucceeded)
}

func TestStopClientCancelsQueuedTaskOfClient(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, func(o *Options) { o.Limits.GlobalRunning = 1 })
	blocker := mustSubmit(t, e, Request{Spec: shellSpec("sleep 100"), Client: "c2", Approved: true})
	if !fx.WaitStarted(blocker.ID) {
		t.Fatal("blocker did not start")
	}
	queued := mustSubmit(t, e, approved(shellSpec("ls")))
	waitStatus(t, e, queued.ID, StatusQueued)
	if _, err := e.StopClient(context.Background(), "c1", "revoked"); err != nil {
		t.Fatalf("StopClient: %v", err)
	}
	got, _ := e.Get(queued.ID)
	if got.Status != StatusCancelled || got.RemoteState != RemoteNotStarted {
		t.Errorf("queued task = %s/%s, want cancelled/not_started", got.Status, got.RemoteState)
	}
	fx.Complete(blocker.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, blocker.ID, StatusSucceeded)
}
