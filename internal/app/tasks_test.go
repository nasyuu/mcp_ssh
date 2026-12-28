package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/approval"
	"mssh/internal/audit"
	"mssh/internal/errcode"
	"mssh/internal/task"
)

// waitTask polls a task until it reaches one of the wanted statuses.
func waitTask(t *testing.T, a *app.App, id task.ID, want ...task.Status) task.Task {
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
		wctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		_, err := a.Tasks().Wait(wctx, id)
		cancel()
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("wait task %s: %v", id, err)
		}
	}
	got, _ := a.Tasks().Get(id)
	t.Fatalf("task %s never reached %v (now %s)", id, want, got.Status)
	return task.Task{}
}

func taskOutput(t *testing.T, a *app.App, id task.ID) string {
	t.Helper()
	v, err := a.Tasks().Output(id, task.ViewSpec{Mode: task.ViewFull})
	if err != nil {
		t.Fatalf("output: %v", err)
	}
	return string(v.Bytes)
}

func auditHas(t *testing.T, a *app.App, action, decision string) bool {
	t.Helper()
	var sb strings.Builder
	if err := a.Audit().Export(context.Background(), &sb, audit.FormatMarkdown, audit.Filter{}); err != nil {
		t.Fatal(err)
	}
	return strings.Contains(sb.String(), action) && strings.Contains(sb.String(), decision)
}

func TestSubmitTaskRunsExecThroughPolicyAndPool(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	tsk, err := a.SubmitTask(context.Background(), f.agent, app.TaskRequest{Request: task.Request{
		Spec:     task.Spec{Command: "whoami", Target: "node"},
		Schedule: task.ScheduleAsync,
	}})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	got := waitTask(t, a, tsk.ID, task.StatusSucceeded, task.StatusFailed, task.StatusUnknown)
	if got.Status != task.StatusSucceeded || strings.TrimSpace(taskOutput(t, a, got.ID)) != "ops" {
		t.Fatalf("task = %s output=%q error=%v", got.Status, taskOutput(t, a, got.ID), got.Error)
	}
	if !auditHas(t, a, "task.exec", "allow") {
		t.Fatal("task decision not audited")
	}
}

func TestSubmitTaskIsDeniedInReadonlyMode(t *testing.T) {
	f := newFixtureWith(t, "", "readonly")
	a := openApp(t, f)
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	// Readonly mode still runs read-only commands…
	read, err := a.SubmitTask(context.Background(), f.agent, app.TaskRequest{Request: task.Request{
		Spec: task.Spec{Command: "whoami", Target: "node"}, Schedule: task.ScheduleAsync,
	}})
	if err != nil {
		t.Fatalf("readonly read-only command: %v", err)
	}
	waitTask(t, a, read.ID, task.StatusSucceeded, task.StatusFailed, task.StatusUnknown)
	// …but refuses anything that changes the host, and records nothing.
	_, err = a.SubmitTask(context.Background(), f.agent, app.TaskRequest{Request: task.Request{
		Spec: task.Spec{Command: "touch /tmp/mssh-readonly-probe", Target: "node"},
	}})
	if err == nil || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("readonly mutation must be denied, got %v", err)
	}
	if n := len(a.Tasks().List(task.Filter{})); n != 1 {
		t.Fatalf("denied task must not be recorded, got %d tasks", n)
	}
}

func TestShellTaskRunsOnlyForTheSessionOwner(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	s, err := a.NewSession(context.Background(), app.SessionRequest{Spec: "node", Client: f.human})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	// Another client may not use the owner's shell.
	_, err = a.SubmitTask(context.Background(), f.agent, app.TaskRequest{Request: task.Request{
		Spec: task.Spec{Backend: task.BackendShell, Command: "whoami", Session: string(s.ID)},
	}})
	if err == nil || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("foreign shell task must be denied, got %v", err)
	}
	tsk, err := a.SubmitTask(context.Background(), f.human, app.TaskRequest{Request: task.Request{
		Spec:     task.Spec{Backend: task.BackendShell, Command: "whoami", Session: string(s.ID)},
		Schedule: task.ScheduleAsync,
	}})
	if err != nil {
		t.Fatalf("owner shell task: %v", err)
	}
	got := waitTask(t, a, tsk.ID, task.StatusSucceeded, task.StatusFailed, task.StatusUnknown)
	if got.Status != task.StatusSucceeded || strings.TrimSpace(taskOutput(t, a, got.ID)) != "ops" {
		t.Fatalf("shell task = %s output=%q error=%v", got.Status, taskOutput(t, a, got.ID), got.Error)
	}
}

func TestSubmitTaskWithAskQueuesApprovalAndRunsAfterApproval(t *testing.T) {
	f := newFixture(t, "policies:\n  - name: ask-exec\n    effect: ask\n    match:\n      actions: [task.exec]\n")
	a := openApp(t, f)
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	_, err := a.SubmitTask(context.Background(), f.agent, app.TaskRequest{Request: task.Request{
		Spec: task.Spec{Command: "whoami", Target: "node"},
	}})
	var need *app.ApprovalRequiredError
	if !errors.As(err, &need) {
		t.Fatalf("expected approval requirement, got %v", err)
	}
	if _, err := a.Approvals().Decide(context.Background(), need.ApprovalID, approval.Approver{ID: "boss", Human: true}, true, "ok"); err != nil {
		t.Fatal(err)
	}
	tsk, err := a.SubmitTask(context.Background(), f.agent, app.TaskRequest{
		Request:    task.Request{Spec: task.Spec{Command: "whoami", Target: "node"}, Schedule: task.ScheduleAsync},
		ApprovalID: need.ApprovalID,
	})
	if err != nil {
		t.Fatalf("submit after approval: %v", err)
	}
	got := waitTask(t, a, tsk.ID, task.StatusSucceeded, task.StatusFailed, task.StatusUnknown)
	if got.Status != task.StatusSucceeded {
		t.Fatalf("approved task = %s error=%v", got.Status, got.Error)
	}
	// A once-scoped approval is consumed.
	_, err = a.SubmitTask(context.Background(), f.agent, app.TaskRequest{
		Request:    task.Request{Spec: task.Spec{Command: "whoami", Target: "node"}},
		ApprovalID: need.ApprovalID,
	})
	if err == nil || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("reused approval must be refused, got %v", err)
	}
}

func TestSubmitTaskAnalysesCommandsForRiskAndPrivilege(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// A read-only pipeline needs no approval.
	tsk, err := a.SubmitTask(ctx, f.agent, app.TaskRequest{Request: task.Request{Spec: task.Spec{Command: "ls / | sort", Target: "node"}, Schedule: task.ScheduleAsync}})
	if err != nil {
		t.Fatalf("read-only pipeline: %v", err)
	}
	waitTask(t, a, tsk.ID, task.StatusSucceeded, task.StatusFailed, task.StatusUnknown)
	// A critical-risk command is never allowed unconditionally, even in
	// operations mode (Q127).
	_, err = a.SubmitTask(ctx, f.agent, app.TaskRequest{Request: task.Request{Spec: task.Spec{Command: "rm -rf /etc", Target: "node"}, Schedule: task.ScheduleAsync}})
	var need *app.ApprovalRequiredError
	if !errors.As(err, &need) {
		t.Fatalf("critical risk must queue an approval, got %v", err)
	}
	// sudo is a separate authorisation (Q128).
	_, err = a.SubmitTask(ctx, f.agent, app.TaskRequest{Request: task.Request{Spec: task.Spec{Command: "sudo -n systemctl status nginx", Target: "node"}, Schedule: task.ScheduleAsync}})
	if !errors.As(err, &need) {
		t.Fatalf("sudo must queue an approval, got %v", err)
	}
}
