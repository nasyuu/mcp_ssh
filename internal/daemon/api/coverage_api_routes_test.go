package api_test

import (
	"context"
	"testing"

	"mssh/internal/errcode"
	"mssh/internal/ipc"
	"mssh/internal/wire"
)

// TestCoverageAPIRouteDecodeErrors checks that every decode-based route
// rejects malformed parameters with the transport invalid-params code.
func TestCoverageAPIRouteDecodeErrors(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	methods := []string{
		"task.exec", "task.get", "task.list", "task.output", "task.cancel",
		"task.input", "task.wait",
		"terminal.screen", "terminal.input", "terminal.key", "terminal.resize",
		"session.open", "session.list", "session.get", "session.enter",
		"session.exit", "session.release", "session.close",
		"handover.request", "handover.status", "handover.cancel",
		"daemon.lock", "daemon.unlock", "daemon.emergency_stop",
		"client.pause", "client.resume",
		"approval.get", "events",
		"plan.create", "plan.get", "plan.apply", "plan.cancel",
		"file.delete", "file.edit", "file.history", "file.list", "file.mkdir",
		"file.move", "file.read", "file.restore", "file.search", "file.stat",
		"file.structured_edit",
		"transfer.copy", "transfer.copy_batch", "transfer.extract", "transfer.pack",
		"transfer.jobs", "transfer.job.get", "transfer.job.pause", "transfer.job.resume",
		"transfer.job.cancel",
		"sync.compare", "sync.apply", "sync.execute", "sync.preview",
		"audit.query", "log.query", "log.watch", "host.inspect", "host.apply",
		"host.preview", "capture", "diagnose",
	}
	var out struct{}
	for _, method := range methods {
		err := call(t, h.cli, ctx, method, "not-an-object", &out)
		if err == nil {
			t.Fatalf("%s accepted a non-object payload", method)
		}
		ie, ok := err.(*ipc.Error)
		if !ok || ie.Code != ipc.CodeInvalidParams {
			t.Fatalf("%s decode error = %v", method, err)
		}
	}
}

// TestCoverageAPIAutomationInvalidRequests covers the custom JSON decode
// branches of the automation routes.
func TestCoverageAPIAutomationInvalidRequests(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	for _, method := range []string{
		"command.run", "service.execute", "batch.plan", "batch.execute",
		"workflow.plan", "workflow.run",
	} {
		var out struct{}
		wantCode(t, call(t, h.cli, ctx, method, "not-an-object", &out), errcode.CodeInvalidArgument)
	}
}

// TestCoverageAPIRequestValidation exercises argument validation that fails
// before any host connection is attempted.
func TestCoverageAPIRequestValidation(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	var out struct{}
	for _, method := range []string{"credential.add", "credential.rotate", "credential.delete"} {
		wantCode(t, call(t, h.cli, ctx, method, "not-an-object", &out), errcode.CodeInvalidArgument)
	}

	cases := []struct {
		name   string
		method string
		params any
		code   string
	}{
		{"approval get empty", "approval.get", map[string]any{}, errcode.CodeInvalidArgument},
		{"approval get missing", "approval.get", map[string]any{"id": "missing"}, errcode.CodeNotFound},
		{"handover mode", "handover.request", map[string]any{"mode": "bogus", "session_id": "x"}, errcode.CodeInvalidArgument},
		{"handover session", "handover.request", map[string]any{"mode": "queue"}, errcode.CodeInvalidArgument},
		{"handover unknown", "handover.request", map[string]any{"session_id": "missing"}, errcode.CodeNotFound},
		{"handover status empty", "handover.status", map[string]any{}, errcode.CodeInvalidArgument},
		{"handover status unknown", "handover.status", map[string]any{"session_id": "missing"}, errcode.CodeNotFound},
		{"handover cancel empty", "handover.cancel", map[string]any{}, errcode.CodeInvalidArgument},
		{"handover cancel unknown", "handover.cancel", map[string]any{"request_id": "missing"}, errcode.CodeNotFound},
		{"session get empty", "session.get", map[string]any{}, errcode.CodeInvalidArgument},
		{"session get unknown", "session.get", map[string]any{"session_id": "missing"}, errcode.CodeNotFound},
		{"session enter empty", "session.enter", map[string]any{}, errcode.CodeInvalidArgument},
		{"session enter unknown", "session.enter", map[string]any{"session_id": "missing"}, errcode.CodeNotFound},
		{"session exit empty", "session.exit", map[string]any{}, errcode.CodeInvalidArgument},
		{"session exit unknown", "session.exit", map[string]any{"session_id": "missing"}, errcode.CodeNotFound},
		{"session release empty", "session.release", map[string]any{}, errcode.CodeInvalidArgument},
		{"session release unknown", "session.release", map[string]any{"session_id": "missing"}, errcode.CodeNotFound},
		{"session close empty", "session.close", map[string]any{}, errcode.CodeInvalidArgument},
		{"session close unknown", "session.close", map[string]any{"session_id": "missing"}, errcode.CodeNotFound},
		{"terminal screen empty", "terminal.screen", map[string]any{}, errcode.CodeInvalidArgument},
		{"terminal input no lease", "terminal.input", map[string]any{}, errcode.CodePermissionDenied},
		{"terminal input bad lease", "terminal.input", map[string]any{"lease": "abc"}, errcode.CodePermissionDenied},
		{"terminal input no session", "terminal.input", map[string]any{"lease": "1"}, errcode.CodeInvalidArgument},
		{"terminal input unknown session", "terminal.input", map[string]any{"lease": "1", "session_id": "missing"}, errcode.CodeNotFound},
		{"terminal key unknown", "terminal.key", map[string]any{"key": "no-such-key"}, errcode.CodeInvalidArgument},
		{"terminal resize zero", "terminal.resize", map[string]any{"rows": 0, "cols": 10}, errcode.CodeInvalidArgument},
		{"terminal resize huge", "terminal.resize", map[string]any{"rows": 10, "cols": 70000}, errcode.CodeInvalidArgument},
		{"task exec mode", "task.exec", map[string]any{"mode": "bogus"}, errcode.CodeInvalidArgument},
		{"task exec both targets", "task.exec", map[string]any{"session_id": "s", "target": "node", "command": "x"}, errcode.CodeInvalidArgument},
		{"task exec no target", "task.exec", map[string]any{"command": "x"}, errcode.CodeInvalidArgument},
		{"task exec no command", "task.exec", map[string]any{"target": "node"}, errcode.CodeInvalidArgument},
		{"task exec command and program", "task.exec", map[string]any{"target": "node", "command": "x", "program": []string{"x"}}, errcode.CodeInvalidArgument},
		{"task input no task", "task.input", map[string]any{}, errcode.CodeInvalidArgument},
		{"task input no input", "task.input", map[string]any{"task_id": "t"}, errcode.CodeInvalidArgument},
		{"task input unknown", "task.input", map[string]any{"task_id": "missing", "input": "x"}, errcode.CodeNotFound},
		{"task get empty", "task.get", map[string]any{}, errcode.CodeInvalidArgument},
		{"task get unknown", "task.get", map[string]any{"task_id": "missing"}, errcode.CodeNotFound},
		{"task output empty", "task.output", map[string]any{}, errcode.CodeInvalidArgument},
		{"task output unknown", "task.output", map[string]any{"task_id": "missing"}, errcode.CodeNotFound},
		{"task cancel empty", "task.cancel", map[string]any{}, errcode.CodeInvalidArgument},
		{"task cancel unknown", "task.cancel", map[string]any{"task_id": "missing"}, errcode.CodeNotFound},
		{"task wait empty", "task.wait", map[string]any{}, errcode.CodeInvalidArgument},
		{"task wait unknown", "task.wait", map[string]any{"task_id": "missing"}, errcode.CodeNotFound},
		{"plan get empty", "plan.get", map[string]any{}, errcode.CodeInvalidArgument},
		{"plan get unknown", "plan.get", map[string]any{"id": "missing"}, errcode.CodePlanNotFound},
		{"plan apply empty", "plan.apply", map[string]any{}, errcode.CodeInvalidArgument},
		{"plan apply unknown", "plan.apply", map[string]any{"id": "missing"}, errcode.CodePlanNotFound},
		{"plan cancel empty", "plan.cancel", map[string]any{}, errcode.CodeInvalidArgument},
		{"plan cancel unknown", "plan.cancel", map[string]any{"id": "missing"}, errcode.CodePlanNotFound},
		{"client pause empty", "client.pause", map[string]any{}, errcode.CodeInvalidArgument},
		{"client pause unknown", "client.pause", map[string]any{"client": "ghost"}, errcode.CodeInvalidArgument},
		{"client resume empty", "client.resume", map[string]any{}, errcode.CodeInvalidArgument},
		{"client resume unknown", "client.resume", map[string]any{"client": "ghost"}, errcode.CodeInvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantCode(t, call(t, h.cli, ctx, tc.method, tc.params, &out), tc.code)
		})
	}
}

// TestCoverageAPIHandoverCancel opens a session, queues a control request and
// cancels it, covering the request cancellation scan.
func TestCoverageAPIHandoverCancel(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	var sess wire.SessionInfo
	mustCall(t, h.cli, ctx, "session.open", wire.ConnectRequest{Spec: "node", Name: "cov", Purpose: "handover-cancel"}, &sess)

	// The session owner must hold an active writer lease before another
	// client may queue behind it.
	var screen wire.TerminalScreen
	mustCall(t, h.cli, ctx, "terminal.screen", wire.TerminalRequest{SessionID: sess.ID}, &screen)
	if screen.Lease == "" {
		t.Fatalf("screen = %+v, want a writer lease", screen)
	}

	var req wire.ControlRequestInfo
	mustCall(t, h.mcp, ctx, "handover.request", wire.HandoverRequest{SessionID: sess.ID, Reason: "queue", Mode: "queue"}, &req)
	if req.ID == "" || req.Status != "pending" {
		t.Fatalf("request = %+v", req)
	}
	var reqs []wire.ControlRequestInfo
	mustCall(t, h.cli, ctx, "handover.status", map[string]any{"session_id": sess.ID}, &reqs)
	if len(reqs) != 1 || reqs[0].ID != req.ID || reqs[0].Status != "pending" {
		t.Fatalf("status = %+v", reqs)
	}
	mustCall(t, h.mcp, ctx, "handover.cancel", map[string]any{"request_id": req.ID}, nil)
	mustCall(t, h.cli, ctx, "handover.status", map[string]any{"session_id": sess.ID}, &reqs)
	if len(reqs) != 1 || reqs[0].Status != "cancelled" {
		t.Fatalf("status after cancel = %+v", reqs)
	}
}

// TestCoverageAPIClientPauseResume covers the human-only client pause and
// resume routes by both client name and client id.
func TestCoverageAPIClientPauseResume(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	var fields map[string]any
	mustCall(t, h.cli, ctx, "client.pause", map[string]any{"client": "agent-a", "reason": "test pause"}, &fields)
	if fields["client"] != "agent-a" || fields["paused"] != true {
		t.Fatalf("pause = %+v", fields)
	}
	// Pausing an already-paused client is reported as unchanged.
	mustCall(t, h.cli, ctx, "client.pause", map[string]any{"client": h.mcpID, "reason": "again"}, &fields)
	if fields["client"] != "agent-a" || fields["changed"] != false {
		t.Fatalf("second pause = %+v", fields)
	}
	if _, ok := fields["affected_tasks"]; !ok {
		t.Fatalf("pause fields missing affected_tasks: %+v", fields)
	}
	if _, ok := fields["unconfirmed_tasks"]; !ok {
		t.Fatalf("pause fields missing unconfirmed_tasks: %+v", fields)
	}
	mustCall(t, h.cli, ctx, "client.resume", map[string]any{"client": "agent-a"}, &fields)
	if fields["client"] != "agent-a" || fields["paused"] != false {
		t.Fatalf("resume = %+v", fields)
	}
	mustCall(t, h.cli, ctx, "client.resume", map[string]any{"client": h.mcpID}, &fields)
	if fields["client"] != "agent-a" || fields["resumed"] != false {
		t.Fatalf("second resume = %+v", fields)
	}
	// A human may not pause itself through the client route? The tester is a
	// registered client and pausing it locally needs no host connection.
	mustCall(t, h.cli, ctx, "client.pause", map[string]any{"client": "tester", "reason": "self"}, &fields)
	mustCall(t, h.cli, ctx, "client.resume", map[string]any{"client": "tester"}, &fields)
}

// TestCoverageAPILockReasons covers the lock reason validation and the
// already-locked branch, then unlocks again.
func TestCoverageAPILockReasons(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	var out struct{}
	wantCode(t, call(t, h.cli, ctx, "daemon.lock", map[string]any{"reason": "bogus"}, &out), errcode.CodeInvalidArgument)
	mustCall(t, h.cli, ctx, "daemon.lock", map[string]any{}, nil)
	// Locking twice is idempotent.
	mustCall(t, h.cli, ctx, "daemon.lock", map[string]any{"reason": "manual"}, nil)
	mustCall(t, h.cli, ctx, "daemon.unlock", wire.UnlockRequest{Passphrase: masterPass}, nil)
}
