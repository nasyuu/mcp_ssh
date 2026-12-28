package task

import (
	"context"
	"errors"
	"testing"
)

// holdTask submits a task and waits until the executor has been called, so
// the task is running and holds its concurrency slots.
func holdTask(t *testing.T, e *Engine, fx *fakeExec, spec Spec, client string) Task {
	t.Helper()
	task := mustSubmit(t, e, Request{Spec: spec, Client: client, Approved: true})
	if !fx.WaitStarted(task.ID) {
		t.Fatalf("task %s did not start", task.ID)
	}
	return *task
}

func TestGlobalRunningLimitQueuesExcess(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, func(o *Options) { o.Limits.GlobalRunning = 2 })

	a := holdTask(t, e, fx, shellSpec("a"), "c1")
	b := holdTask(t, e, fx, shellSpec("b"), "c1")
	c := mustSubmit(t, e, approved(shellSpec("c")))
	waitStatus(t, e, c.ID, StatusQueued)
	if fx.CallsFor(c.ID) != 0 {
		t.Fatalf("third task started although the global limit is 2")
	}

	// Completing one task frees a slot and the queue is dispatched FIFO.
	fx.Complete(a.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, a.ID, StatusSucceeded)
	if !fx.WaitStarted(c.ID) {
		t.Fatalf("queued task was not dispatched after a slot freed")
	}
	if got, _ := e.Get(c.ID); got.Status != StatusRunning {
		t.Errorf("status = %s, want running", got.Status)
	}
	fx.Complete(b.ID, Result{ExitCode: intPtr(0)})
	fx.Complete(c.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, c.ID, StatusSucceeded)
	if peak := fx.Peak(); peak != 2 {
		t.Errorf("peak concurrency = %d, want 2", peak)
	}
}

func TestPerHostLimit(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, func(o *Options) { o.Limits.PerHost = 1 })

	onH1 := holdTask(t, e, fx, shellSpec("a"), "c1")
	queued := mustSubmit(t, e, approved(shellSpec("b")))
	waitStatus(t, e, queued.ID, StatusQueued)
	other := shellSpec("c")
	other.Target = "h2"
	if fx.CallsFor(queued.ID) != 0 {
		t.Fatalf("second task on h1 started")
	}
	onH2 := holdTask(t, e, fx, other, "c1")

	fx.Complete(onH1.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, onH1.ID, StatusSucceeded)
	if !fx.WaitStarted(queued.ID) {
		t.Fatalf("task on h1 was not dispatched after the host freed")
	}
	fx.Complete(onH2.ID, Result{ExitCode: intPtr(0)})
	fx.Complete(queued.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, queued.ID, StatusSucceeded)
}

func TestPerClientLimit(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, func(o *Options) { o.Limits.PerClient = 1 })

	a := holdTask(t, e, fx, shellSpec("a"), "cli")
	b := mustSubmit(t, e, Request{Spec: shellSpec("b"), Client: "cli", Approved: true})
	waitStatus(t, e, b.ID, StatusQueued)
	other := holdTask(t, e, fx, shellSpec("c"), "mcp")
	if other.Status != StatusRunning {
		t.Errorf("other client's task = %s, want running", other.Status)
	}
	fx.Complete(a.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, a.ID, StatusSucceeded)
	if !fx.WaitStarted(b.ID) {
		t.Fatalf("cli's second task was not dispatched after the first finished")
	}
	fx.Complete(b.ID, Result{ExitCode: intPtr(0)})
	fx.Complete(other.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, b.ID, StatusSucceeded)
}

func TestPerBackendLimitAndQueueFull(t *testing.T) {
	// BackendTransfer executor with a per-backend limit of 1.
	fx := newFakeExec()
	fx.backend = BackendTransfer
	e, _ := newTestEngine(t, fx, func(o *Options) {
		o.Limits.GlobalRunning = 10
		o.Limits.PerBackend = map[Backend]int{BackendTransfer: 1}
		o.Limits.QueueMax = 1
	})

	first := holdTask(t, e, fx, transferSpec("h1"), "c1")
	second := mustSubmit(t, e, Request{Spec: transferSpec("h1"), Client: "c1", Approved: true})
	waitStatus(t, e, second.ID, StatusQueued)
	if _, err := e.Submit(context.Background(), Request{Spec: transferSpec("h1"), Client: "c2", Approved: true}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("Submit with a full queue: err = %v, want ErrQueueFull", err)
	}
	fx.Complete(first.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, first.ID, StatusSucceeded)
	if !fx.WaitStarted(second.ID) {
		t.Fatalf("second transfer was not dispatched after the first finished")
	}
	fx.Complete(second.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, second.ID, StatusSucceeded)
}

func TestChildTasksDoNotCountAgainstGlobalLimit(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, func(o *Options) { o.Limits.GlobalRunning = 1 })

	parent := holdTask(t, e, fx, shellSpec("parent"), "c1")
	child := mustSubmit(t, e, Request{Spec: shellSpec("child"), Client: "c1", Approved: true, Parent: parent.ID})
	if !fx.WaitStarted(child.ID) {
		t.Fatalf("child task was blocked by the parent's global slot")
	}
	// Parent still holds a slot: a second top-level task must queue.
	top := mustSubmit(t, e, approved(shellSpec("top")))
	waitStatus(t, e, top.ID, StatusQueued)
	fx.Complete(child.ID, Result{ExitCode: intPtr(0)})
	fx.Complete(parent.ID, Result{ExitCode: intPtr(0)})
	waitStatus(t, e, parent.ID, StatusSucceeded)
	if !fx.WaitStarted(top.ID) {
		t.Fatalf("top-level task was not dispatched")
	}
	fx.Complete(top.ID, Result{ExitCode: intPtr(0)})
}

func transferSpec(target string) Spec {
	spec := Spec{Backend: BackendTransfer, Target: target, Kind: "program", Argv: []string{"scp", "a", "b"}}
	return spec
}

func TestApproveFailsWhenQueueIsFull(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, func(o *Options) { o.Limits.GlobalRunning = 1; o.Limits.QueueMax = 1 })

	holdTask(t, e, fx, shellSpec("a"), "c1")
	queued := mustSubmit(t, e, approved(shellSpec("b")))
	waitStatus(t, e, queued.ID, StatusQueued)
	waiting := mustSubmit(t, e, Request{Spec: shellSpec("c"), Approved: false})
	if err := e.Approve(context.Background(), waiting.ID); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("Approve with a full queue: err = %v, want ErrQueueFull", err)
	}
	if got, _ := e.Get(waiting.ID); got.Status != StatusWaitingApproval {
		t.Errorf("status = %s, want waiting_approval", got.Status)
	}
}
