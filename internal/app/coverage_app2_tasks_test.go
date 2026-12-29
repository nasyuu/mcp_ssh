package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/errcode"
	"mssh/internal/task"
)

func covApp2WaitStatus(t *testing.T, a *app.App, id task.ID, want ...task.Status) task.Task {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		got, ok := a.Tasks().Get(id)
		if !ok {
			t.Fatalf("task %s vanished", id)
		}
		for _, w := range want {
			if got.Status == w {
				return got
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	got, _ := a.Tasks().Get(id)
	t.Fatalf("task %s never reached %v (now %s)", id, want, got.Status)
	return task.Task{}
}

func covApp2SendInput(t *testing.T, a *app.App, id task.ID, data string, secret bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := a.Tasks().Input(context.Background(), id, data, secret)
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("send input to %s: %v", id, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestCovApp2TaskExecutorDirect(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	ctx := context.Background()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	x := app.NewTaskExecutor(a)
	clientCtx := app.WithClient(ctx, f.human)

	// Exec on the exec backend runs to completion and returns output.
	res, err := x.Exec(clientCtx, task.Spec{Command: "echo direct-exec", Target: "node"})
	if err != nil {
		t.Fatalf("exec backend: %v", err)
	}
	if !strings.Contains(string(res.Output), "direct-exec") || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("unexpected exec result: %+v", res)
	}

	// A transfer task cannot be served by the router yet.
	if _, err := x.Exec(ctx, task.Spec{Backend: task.BackendTransfer, Target: "node"}); errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("transfer task: %v", err)
	}
	if _, err := x.ExecStream(ctx, task.Spec{Backend: task.BackendTransfer}, &strings.Builder{}); errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("transfer stream: %v", err)
	}

	// Shell backend dispatches to a persistent session owned by the client.
	s, err := a.NewSession(ctx, app.SessionRequest{Spec: "node", Client: f.human})
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	res, err = x.Exec(clientCtx, task.Spec{Backend: task.BackendShell, Command: "echo direct-shell", Session: string(s.ID)})
	if err != nil {
		t.Fatalf("shell backend: %v", err)
	}
	if !strings.Contains(string(res.Output), "direct-shell") {
		t.Fatalf("unexpected shell result: %+v", res)
	}

	// Routing input for an unknown task fails with ErrNotFound.
	if err := x.SendInput(task.ID("ghost-task"), []byte("x"), false); !errors.Is(err, task.ErrNotFound) {
		t.Fatalf("SendInput unknown id: %v", err)
	}
	if err := x.SendSecret(task.ID("ghost-task"), []byte("x")); !errors.Is(err, task.ErrNotFound) {
		t.Fatalf("SendSecret unknown id: %v", err)
	}
	if confirmed, err := x.Interrupt(task.ID("ghost-task"), task.ModeInterrupt); err != nil || confirmed {
		t.Fatalf("Interrupt unknown id = (%v, %v), want (false, nil)", confirmed, err)
	}
}

func TestCovApp2TaskInputAndInterrupt(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	ctx := context.Background()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	s, err := a.NewSession(ctx, app.SessionRequest{Spec: "node", Client: f.human})
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	// Plain input reaches a shell task waiting on stdin.
	tsk, err := a.SubmitTask(ctx, f.human, app.TaskRequest{Request: task.Request{
		Spec:     task.Spec{Backend: task.BackendShell, Command: "sleep 1; echo input-task-done", Session: string(s.ID)},
		Schedule: task.ScheduleAsync,
	}})
	if err != nil {
		t.Fatalf("submit input task: %v", err)
	}
	covApp2WaitStatus(t, a, tsk.ID, task.StatusRunning, task.StatusWaitingInput)
	covApp2SendInput(t, a, tsk.ID, "hello\n", false)
	got := waitTask(t, a, tsk.ID, task.StatusSucceeded, task.StatusFailed, task.StatusUnknown)
	if got.Status != task.StatusSucceeded || !strings.Contains(taskOutput(t, a, got.ID), "input-task-done") {
		t.Fatalf("input task = %s output=%q error=%v", got.Status, taskOutput(t, a, got.ID), got.Error)
	}

	// Secret input is scrubbed from the observable output.
	secretTask, err := a.SubmitTask(ctx, f.human, app.TaskRequest{Request: task.Request{
		Spec:     task.Spec{Backend: task.BackendShell, Command: "sleep 1; echo secret-task-finished", Session: string(s.ID)},
		Schedule: task.ScheduleAsync,
	}})
	if err != nil {
		t.Fatalf("submit secret task: %v", err)
	}
	covApp2WaitStatus(t, a, secretTask.ID, task.StatusRunning, task.StatusWaitingInput)
	covApp2SendInput(t, a, secretTask.ID, "topsecret-value\n", true)
	got = waitTask(t, a, secretTask.ID, task.StatusSucceeded, task.StatusFailed, task.StatusUnknown)
	out := taskOutput(t, a, got.ID)
	if got.Status != task.StatusSucceeded || strings.Contains(out, "topsecret-value") || !strings.Contains(out, "secret-task-finished") {
		t.Fatalf("secret task = %s output=%q", got.Status, out)
	}

	// Cancelling a running exec task routes through the router; the shell
	// executor reports no ownership and the exec executor signals the job.
	long, err := a.SubmitTask(ctx, f.human, app.TaskRequest{Request: task.Request{
		Spec:     task.Spec{Command: "sleep 5", Target: "node"},
		Schedule: task.ScheduleAsync,
	}})
	if err != nil {
		t.Fatalf("submit long task: %v", err)
	}
	covApp2WaitStatus(t, a, long.ID, task.StatusRunning)
	cancelCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cancelled, err := a.Tasks().Cancel(cancelCtx, long.ID, task.ModeInterrupt)
	if err != nil {
		t.Fatalf("cancel shell task: %v", err)
	}
	if !cancelled.Status.Terminal() {
		t.Fatalf("cancelled status = %s, want a terminal status", cancelled.Status)
	}
}
