package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/wire"
)

type covCli2CoreCall struct {
	method string
	params any
}

type covCli2CoreBackend struct {
	wire.Backend
	calls        []covCli2CoreCall
	err          error
	task         *wire.TaskInfo
	taskOutput   *wire.TaskOutput
	tasks        []wire.TaskInfo
	taskFilter   wire.TaskFilter
	taskCancel   wire.CancelRequest
	taskInput    wire.TaskInputRequest
	waitTimeout  time.Duration
	handover     wire.HandoverRequest
	sessionEnter wire.EnterRequest
	sessionID    string
	hostChange   wire.HostChangeRequest
	hostChangeAp bool
	terminal     *wire.TerminalScreen
	terminalReqs []wire.TerminalRequest
	approvals    []wire.ApprovalInfo
	hosts        []wire.HostInfo
	creds        []wire.CredentialInfo
	sessions     []wire.SessionInfo
	status       string
}

func (b *covCli2CoreBackend) Call(_ context.Context, method string, params, out any) error {
	b.calls = append(b.calls, covCli2CoreCall{method: method, params: params})
	if b.err != nil {
		return b.err
	}
	switch method {
	case "approval.decide":
		if p, ok := out.(*wire.ApprovalInfo); ok {
			*p = wire.ApprovalInfo{ID: "ap1", Status: "approved", Approver: "alice", DecisionReason: "ok"}
		}
	case "client.list":
		if p, ok := out.(*[]map[string]any); ok {
			*p = []map[string]any{{"id": "cl1", "name": "laptop", "kind": "cli", "human": true}}
		}
	case "client.pause", "client.resume":
		if p, ok := out.(*map[string]any); ok {
			*p = map[string]any{"client": "cl1", "paused": true, "changed": 2, "reason": "maintenance"}
		}
	case "client.revoke", "daemon.stop":
		// no response payload
	}
	return nil
}

func (b *covCli2CoreBackend) SessionList(_ context.Context, _ wire.SessionFilter) ([]wire.SessionInfo, error) {
	if b.err != nil {
		return nil, b.err
	}
	if b.sessions != nil {
		return b.sessions, nil
	}
	return []wire.SessionInfo{{ID: "s1", Name: "dev", Host: "h1", User: "u", Status: "ready", Client: "cl1", Control: "cl1"}}, nil
}

func (b *covCli2CoreBackend) SessionGet(_ context.Context, id string) (*wire.SessionInfo, error) {
	b.sessionID = id
	if b.err != nil {
		return nil, b.err
	}
	status := b.status
	if status == "" {
		status = "ready"
	}
	return &wire.SessionInfo{ID: id, Name: "dev", Host: "h1", User: "u", Status: status, Client: "cl1", Control: "cl1", ControlHuman: true, CanWrite: true}, nil
}

func (b *covCli2CoreBackend) SessionClose(_ context.Context, id string) error {
	b.sessionID = id
	return b.err
}

func (b *covCli2CoreBackend) SessionRelease(_ context.Context, id string) (*wire.SessionInfo, error) {
	b.sessionID = id
	if b.err != nil {
		return nil, b.err
	}
	return &wire.SessionInfo{ID: id, Status: "ready", Control: "", CanWrite: false}, nil
}

func (b *covCli2CoreBackend) SessionEnter(_ context.Context, req wire.EnterRequest) (*wire.SessionInfo, error) {
	b.sessionEnter = req
	if b.err != nil {
		return nil, b.err
	}
	return &wire.SessionInfo{ID: req.SessionID, Status: "ready", User: req.User, Control: "cl1"}, nil
}

func (b *covCli2CoreBackend) SessionExit(_ context.Context, id string) (*wire.SessionInfo, error) {
	b.sessionID = id
	if b.err != nil {
		return nil, b.err
	}
	return &wire.SessionInfo{ID: id, Status: "ready", User: "u", Control: "cl1"}, nil
}

func (b *covCli2CoreBackend) Terminal(_ context.Context, req wire.TerminalRequest) (*wire.TerminalScreen, error) {
	b.terminalReqs = append(b.terminalReqs, req)
	if b.err != nil {
		return nil, b.err
	}
	if b.terminal != nil {
		return b.terminal, nil
	}
	return &wire.TerminalScreen{}, nil
}

func (b *covCli2CoreBackend) HandoverRequest(_ context.Context, req wire.HandoverRequest) (*wire.ControlRequestInfo, error) {
	b.handover = req
	if b.err != nil {
		return nil, b.err
	}
	return &wire.ControlRequestInfo{ID: "cr1", Session: req.SessionID, Requester: "cl1", Status: "pending", Mode: req.Mode, Reason: req.Reason}, nil
}

func (b *covCli2CoreBackend) HandoverStatus(_ context.Context, sessionID string) ([]wire.ControlRequestInfo, error) {
	b.sessionID = sessionID
	if b.err != nil {
		return nil, b.err
	}
	return []wire.ControlRequestInfo{{ID: "cr1", Session: sessionID, Requester: "cl1", Status: "pending"}}, nil
}

func (b *covCli2CoreBackend) HandoverCancel(_ context.Context, requestID string) error {
	b.sessionID = requestID
	return b.err
}

func (b *covCli2CoreBackend) TaskList(_ context.Context, f wire.TaskFilter) ([]wire.TaskInfo, error) {
	b.taskFilter = f
	if b.err != nil {
		return nil, b.err
	}
	return b.tasks, nil
}

func (b *covCli2CoreBackend) TaskGet(_ context.Context, id string) (*wire.TaskInfo, error) {
	b.sessionID = id
	if b.err != nil {
		return nil, b.err
	}
	return &wire.TaskInfo{ID: id, Status: "succeeded", Command: "uptime", Target: "h1"}, nil
}

func (b *covCli2CoreBackend) TaskOutput(_ context.Context, id string, _ wire.OutputSpec) (*wire.TaskOutput, error) {
	b.sessionID = id
	if b.err != nil {
		return nil, b.err
	}
	if b.taskOutput != nil {
		return b.taskOutput, nil
	}
	return &wire.TaskOutput{Bytes: []byte("task-out"), NextCursor: 7, Done: true, Truncated: false}, nil
}

func (b *covCli2CoreBackend) TaskCancel(_ context.Context, req wire.CancelRequest) (*wire.TaskInfo, error) {
	b.taskCancel = req
	if b.err != nil {
		return nil, b.err
	}
	return &wire.TaskInfo{ID: req.TaskID, Status: "cancelled"}, nil
}

func (b *covCli2CoreBackend) TaskInput(_ context.Context, req wire.TaskInputRequest) (*wire.TaskInfo, error) {
	b.taskInput = req
	if b.err != nil {
		return nil, b.err
	}
	return &wire.TaskInfo{ID: req.TaskID, Status: "running", RemoteState: "ok", CompletedBy: "cl1"}, nil
}

func (b *covCli2CoreBackend) TaskWait(_ context.Context, id string, timeout time.Duration) (*wire.TaskInfo, error) {
	b.sessionID = id
	b.waitTimeout = timeout
	if b.err != nil {
		return nil, b.err
	}
	if b.task != nil {
		return b.task, nil
	}
	return &wire.TaskInfo{ID: id, Status: "succeeded"}, nil
}

func (b *covCli2CoreBackend) ApprovalList(_ context.Context) ([]wire.ApprovalInfo, error) {
	if b.err != nil {
		return nil, b.err
	}
	return b.approvals, nil
}

func (b *covCli2CoreBackend) ApprovalGet(_ context.Context, id string) (*wire.ApprovalInfo, error) {
	b.sessionID = id
	if b.err != nil {
		return nil, b.err
	}
	return &wire.ApprovalInfo{ID: id, Action: "host.change", Status: "pending"}, nil
}

func (b *covCli2CoreBackend) HostList(_ context.Context) ([]wire.HostInfo, error) {
	if b.err != nil {
		return nil, b.err
	}
	return b.hosts, nil
}

func (b *covCli2CoreBackend) CredentialList(_ context.Context) ([]wire.CredentialInfo, error) {
	if b.err != nil {
		return nil, b.err
	}
	return b.creds, nil
}

func (b *covCli2CoreBackend) HostChangePreview(_ context.Context, req wire.HostChangeRequest) (*wire.HostChangePreview, error) {
	b.hostChange = req
	b.hostChangeAp = false
	if b.err != nil {
		return nil, b.err
	}
	return &wire.HostChangePreview{Kind: req.Kind, Revision: "r1", Hash: "h", Added: 1}, nil
}

func (b *covCli2CoreBackend) HostChangeApply(_ context.Context, req wire.HostChangeRequest) (*wire.HostChangePreview, error) {
	b.hostChange = req
	b.hostChangeAp = true
	if b.err != nil {
		return nil, b.err
	}
	return &wire.HostChangePreview{Kind: req.Kind, Revision: "r2", Applied: true, Updated: 1}, nil
}

func covCli2CoreCLI(t *testing.T, be *covCli2CoreBackend, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	root := NewRootWithBackend(strings.NewReader(stdin), &out, &errOut, be)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errOut.String(), err
}

func TestCovCli2SessionCommands(t *testing.T) {
	be := &covCli2CoreBackend{}
	out, _, err := covCli2CoreCLI(t, be, "", "--output", "json", "session", "list")
	if err != nil || !strings.Contains(out, `"id": "s1"`) || !strings.Contains(out, `"host": "h1"`) {
		t.Fatalf("session list = %q, %v", out, err)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "session", "show", "s1")
	if err != nil || !strings.Contains(out, `"control_human": true`) || !strings.Contains(out, `"can_write": true`) {
		t.Fatalf("session show = %q, %v", out, err)
	}
	if be.sessionID != "s1" {
		t.Fatalf("session show id = %q", be.sessionID)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "session", "close", "s1")
	if err != nil || !strings.Contains(out, `"closed": "s1"`) {
		t.Fatalf("session close = %q, %v", out, err)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "session", "release", "s1")
	if err != nil || !strings.Contains(out, `"can_write": false`) {
		t.Fatalf("session release = %q, %v", out, err)
	}
	// enter requires --as.
	if _, _, err := covCli2CoreCLI(t, be, "", "session", "enter", "s1"); err == nil || !strings.Contains(err.Error(), `"as"`) && !strings.Contains(err.Error(), "as") {
		t.Fatalf("session enter missing --as error = %v", err)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "session", "enter", "s1", "--kind", "sudo", "--as", "root", "--credential", "cred1")
	if err != nil || !strings.Contains(out, `"id": "s1"`) {
		t.Fatalf("session enter = %q, %v", out, err)
	}
	if be.sessionEnter.SessionID != "s1" || be.sessionEnter.Kind != "sudo" || be.sessionEnter.User != "root" || be.sessionEnter.Credential != "cred1" {
		t.Fatalf("enter request = %+v", be.sessionEnter)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "session", "exit", "s1")
	if err != nil || !strings.Contains(out, `"user": "u"`) {
		t.Fatalf("session exit = %q, %v", out, err)
	}
	// Arity errors.
	for _, args := range [][]string{{"session", "show"}, {"session", "close"}, {"session", "release"}, {"session", "enter"}, {"session", "exit"}} {
		if _, _, err := covCli2CoreCLI(t, be, "", args...); err == nil || !strings.Contains(err.Error(), "accepts 1 arg") {
			t.Fatalf("%v arg error = %v", args, err)
		}
	}
	// Backend errors propagate.
	be.err = errors.New("session backend down")
	for _, args := range [][]string{{"session", "list"}, {"session", "show", "s1"}, {"session", "close", "s1"}, {"session", "release", "s1"}, {"session", "enter", "s1", "--as", "root"}, {"session", "exit", "s1"}} {
		if _, _, err := covCli2CoreCLI(t, be, "", args...); err == nil || !strings.Contains(err.Error(), "session backend down") {
			t.Fatalf("%v error = %v", args, err)
		}
	}
	be.err = nil
}

func TestCovCli2HandoverCommands(t *testing.T) {
	be := &covCli2CoreBackend{}
	out, _, err := covCli2CoreCLI(t, be, "", "--output", "json", "session", "handover", "request", "s1", "--reason", "take over")
	if err != nil || !strings.Contains(out, `"requester": "cl1"`) {
		t.Fatalf("handover request = %q, %v", out, err)
	}
	if be.handover.SessionID != "s1" || be.handover.Reason != "take over" || be.handover.Mode != "queue" {
		t.Fatalf("handover request = %+v", be.handover)
	}
	if _, _, err := covCli2CoreCLI(t, be, "", "--output", "json", "session", "handover", "request", "s1", "--force", "--note", "urgent"); err != nil {
		t.Fatalf("forced handover: %v", err)
	}
	if be.handover.Mode != "force" || be.handover.Reason != "urgent" {
		t.Fatalf("forced handover request = %+v", be.handover)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "session", "handover", "status", "s1")
	if err != nil || !strings.Contains(out, `"session": "s1"`) {
		t.Fatalf("handover status = %q, %v", out, err)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "session", "handover", "cancel", "cr1")
	if err != nil || !strings.Contains(out, `"cancelled": "cr1"`) {
		t.Fatalf("handover cancel = %q, %v", out, err)
	}
	if be.sessionID != "cr1" {
		t.Fatalf("handover cancel id = %q", be.sessionID)
	}
	for _, args := range [][]string{{"session", "handover", "request"}, {"session", "handover", "status"}, {"session", "handover", "cancel"}} {
		if _, _, err := covCli2CoreCLI(t, be, "", args...); err == nil || !strings.Contains(err.Error(), "accepts 1 arg") {
			t.Fatalf("%v arg error = %v", args, err)
		}
	}
	be.err = errors.New("handover backend down")
	for _, args := range [][]string{{"session", "handover", "request", "s1"}, {"session", "handover", "status", "s1"}, {"session", "handover", "cancel", "cr1"}} {
		if _, _, err := covCli2CoreCLI(t, be, "", args...); err == nil || !strings.Contains(err.Error(), "handover backend down") {
			t.Fatalf("%v error = %v", args, err)
		}
	}
	be.err = nil
}

func TestCovCli2TaskCommands(t *testing.T) {
	be := &covCli2CoreBackend{}
	be.tasks = []wire.TaskInfo{{ID: "t1", Status: "running", Target: "h1", Command: "uptime"}}
	out, _, err := covCli2CoreCLI(t, be, "", "--output", "json", "task", "list", "--client", "cl1", "--target", "h1", "--status", "running")
	if err != nil || !strings.Contains(out, `"id": "t1"`) {
		t.Fatalf("task list = %q, %v", out, err)
	}
	if be.taskFilter.Client != "cl1" || be.taskFilter.Target != "h1" || be.taskFilter.Status != "running" {
		t.Fatalf("task filter = %+v", be.taskFilter)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "task", "show", "t1")
	if err != nil || !strings.Contains(out, `"command": "uptime"`) {
		t.Fatalf("task show = %q, %v", out, err)
	}
	// task output: json, text (with newline), quiet.
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "task", "output", "t1", "--mode", "tail", "--lines", "5", "--filter", "x", "--cursor", "3", "--max-bytes", "10")
	if err != nil || !strings.Contains(out, `"next_cursor": 7`) {
		t.Fatalf("task output json = %q, %v", out, err)
	}
	out, errOut, err := covCli2CoreCLI(t, be, "", "--output", "text", "task", "output", "t1")
	if err != nil || out != "task-out\n" || !strings.Contains(errOut, "cursor: 7 done: true truncated: false") {
		t.Fatalf("task output text = %q / %q, %v", out, errOut, err)
	}
	out, errOut, err = covCli2CoreCLI(t, be, "", "--output", "quiet", "task", "output", "t1")
	if err != nil || out != "task-out\n" || errOut != "" {
		t.Fatalf("task output quiet = %q / %q, %v", out, errOut, err)
	}
	// Output ending in newline is not doubled.
	be.taskOutput = &wire.TaskOutput{Bytes: []byte("line\n"), Done: true}
	if out, _, err := covCli2CoreCLI(t, be, "", "--output", "text", "task", "output", "t1"); err != nil || out != "line\n" {
		t.Fatalf("task output newline = %q, %v", out, err)
	}
	be.taskOutput = nil

	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "task", "cancel", "t1", "--mode", "terminate")
	if err != nil || !strings.Contains(out, `"status": "cancelled"`) {
		t.Fatalf("task cancel = %q, %v", out, err)
	}
	if be.taskCancel.TaskID != "t1" || be.taskCancel.Mode != "terminate" {
		t.Fatalf("task cancel request = %+v", be.taskCancel)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "task", "input", "t1", "typed input", "--secret")
	if err != nil || !strings.Contains(out, `"remote_state": "ok"`) {
		t.Fatalf("task input text = %q, %v", out, err)
	}
	if be.taskInput.TaskID != "t1" || be.taskInput.Input != "typed input" || !be.taskInput.Secret {
		t.Fatalf("task input request = %+v", be.taskInput)
	}
	_, _, err = covCli2CoreCLI(t, be, "stdin input", "--output", "json", "task", "input", "t1")
	if err != nil {
		t.Fatalf("task input stdin: %v", err)
	}
	if be.taskInput.Input != "stdin input" || be.taskInput.Secret {
		t.Fatalf("task input stdin request = %+v", be.taskInput)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "task", "wait", "t1", "--timeout", "2s")
	if err != nil || !strings.Contains(out, `"status": "succeeded"`) {
		t.Fatalf("task wait = %q, %v", out, err)
	}
	if be.waitTimeout != 2*time.Second {
		t.Fatalf("task wait timeout = %v", be.waitTimeout)
	}
	// Default wait timeout applies when --timeout is omitted.
	be.waitTimeout = 0
	if _, _, err := covCli2CoreCLI(t, be, "", "--output", "json", "task", "wait", "t1"); err != nil {
		t.Fatalf("task wait default: %v", err)
	}
	if be.waitTimeout != 30*time.Second {
		t.Fatalf("default wait timeout = %v", be.waitTimeout)
	}
	// Arity errors.
	for _, args := range [][]string{{"task", "show"}, {"task", "output"}, {"task", "cancel"}, {"task", "input"}, {"task", "wait"}} {
		if _, _, err := covCli2CoreCLI(t, be, "", args...); err == nil || !strings.Contains(err.Error(), "arg") {
			t.Fatalf("%v arg error = %v", args, err)
		}
	}
	// Backend errors propagate.
	be.err = errors.New("task backend down")
	for _, args := range [][]string{{"task", "list"}, {"task", "show", "t1"}, {"task", "output", "t1"}, {"task", "cancel", "t1"}, {"task", "input", "t1", "x"}, {"task", "wait", "t1"}} {
		if _, _, err := covCli2CoreCLI(t, be, "", args...); err == nil || !strings.Contains(err.Error(), "task backend down") {
			t.Fatalf("%v error = %v", args, err)
		}
	}
	be.err = nil
}

func TestCovCli2ApprovalHostCredentialCommands(t *testing.T) {
	be := &covCli2CoreBackend{
		approvals: []wire.ApprovalInfo{{ID: "ap1", Requester: "cl1", Action: "host.change", Subject: "h1", Status: "pending"}},
		hosts:     []wire.HostInfo{{Name: "h1", Address: "10.0.0.1", Port: 22, User: "u", Groups: []string{"prod"}, Profile: "default"}},
		creds:     []wire.CredentialInfo{{Name: "c1", Kind: "password", Target: "h1", User: "u", Stage: "prod"}},
	}
	out, _, err := covCli2CoreCLI(t, be, "", "--output", "json", "approval", "list")
	if err != nil || !strings.Contains(out, `"id": "ap1"`) || !strings.Contains(out, `"action": "host.change"`) {
		t.Fatalf("approval list = %q, %v", out, err)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "approval", "show", "ap1")
	if err != nil || !strings.Contains(out, `"status": "pending"`) {
		t.Fatalf("approval show = %q, %v", out, err)
	}
	if be.sessionID != "ap1" {
		t.Fatalf("approval show id = %q", be.sessionID)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "approval", "approve", "ap1", "--reason", "looks good")
	if err != nil || !strings.Contains(out, `"status": "approved"`) || !strings.Contains(out, `"decision_reason": "ok"`) {
		t.Fatalf("approval approve = %q, %v", out, err)
	}
	call := be.calls[len(be.calls)-1]
	params, _ := call.params.(map[string]any)
	if call.method != "approval.decide" || params["id"] != "ap1" || params["approve"] != true || params["reason"] != "looks good" {
		t.Fatalf("approve call = %+v (%+v)", call, params)
	}
	if _, _, err := covCli2CoreCLI(t, be, "", "--output", "json", "approval", "deny", "ap1", "--note", "no"); err != nil {
		t.Fatalf("approval deny: %v", err)
	}
	call = be.calls[len(be.calls)-1]
	params, _ = call.params.(map[string]any)
	if params["approve"] != false || params["reason"] != "no" {
		t.Fatalf("deny params = %+v", params)
	}
	for _, args := range [][]string{{"approval", "show"}, {"approval", "approve"}, {"approval", "deny"}} {
		if _, _, err := covCli2CoreCLI(t, be, "", args...); err == nil || !strings.Contains(err.Error(), "accepts 1 arg") {
			t.Fatalf("%v arg error = %v", args, err)
		}
	}

	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "host", "list")
	if err != nil || !strings.Contains(out, `"name": "h1"`) || !strings.Contains(out, `"address": "10.0.0.1"`) {
		t.Fatalf("host list = %q, %v", out, err)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "credential", "list")
	if err != nil || !strings.Contains(out, `"kind": "password"`) || !strings.Contains(out, `"stage": "prod"`) {
		t.Fatalf("credential list = %q, %v", out, err)
	}
	// Permission-denied style backend errors propagate for all three families.
	be.err = errors.New("raw backend down")
	for _, args := range [][]string{{"approval", "list"}, {"approval", "show", "ap1"}, {"approval", "approve", "ap1"}, {"host", "list"}, {"credential", "list"}} {
		if _, _, err := covCli2CoreCLI(t, be, "", args...); err == nil || !strings.Contains(err.Error(), "raw backend down") {
			t.Fatalf("%v error = %v", args, err)
		}
	}
	be.err = nil
}

func TestCovCli2ClientCommands(t *testing.T) {
	be := &covCli2CoreBackend{}
	out, _, err := covCli2CoreCLI(t, be, "", "--output", "json", "client", "list")
	if err != nil || !strings.Contains(out, `"id": "cl1"`) || !strings.Contains(out, `"name": "laptop"`) {
		t.Fatalf("client list = %q, %v", out, err)
	}
	if be.calls[len(be.calls)-1].method != "client.list" {
		t.Fatalf("client list call = %+v", be.calls[len(be.calls)-1])
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "client", "revoke", "cl1")
	if err != nil || !strings.Contains(out, `"revoked": "cl1"`) {
		t.Fatalf("client revoke = %q, %v", out, err)
	}
	call := be.calls[len(be.calls)-1]
	params, _ := call.params.(map[string]any)
	if call.method != "client.revoke" || params["id"] != "cl1" {
		t.Fatalf("revoke call = %+v", call)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "client", "pause", "cl1", "--reason", "maintenance")
	if err != nil || !strings.Contains(out, `"paused": true`) || !strings.Contains(out, `"changed": 2`) {
		t.Fatalf("client pause = %q, %v", out, err)
	}
	call = be.calls[len(be.calls)-1]
	params, _ = call.params.(map[string]any)
	if call.method != "client.pause" || params["client"] != "cl1" || params["reason"] != "maintenance" {
		t.Fatalf("pause call = %+v", call)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "client", "resume", "cl1")
	if err != nil || !strings.Contains(out, `"client": "cl1"`) {
		t.Fatalf("client resume = %q, %v", out, err)
	}
	if be.calls[len(be.calls)-1].method != "client.resume" {
		t.Fatalf("resume call = %+v", be.calls[len(be.calls)-1])
	}
	be.err = errors.New("client call failed")
	for _, args := range [][]string{{"client", "list"}, {"client", "revoke", "cl1"}, {"client", "pause", "cl1"}, {"client", "resume", "cl1"}} {
		if _, _, err := covCli2CoreCLI(t, be, "", args...); err == nil || !strings.Contains(err.Error(), "client call failed") {
			t.Fatalf("%v error = %v", args, err)
		}
	}
	be.err = nil
	// Backends without rawCaller support fail with a clear message.
	plain := struct{ wire.Backend }{}
	var outBuf, errBuf bytes.Buffer
	root := NewRootWithBackend(strings.NewReader(""), &outBuf, &errBuf, plain)
	root.SetArgs([]string{"client", "list"})
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "daemon connection") {
		t.Fatalf("client list without rawCaller error = %v", err)
	}
}

func TestCovCli2WatchCommand(t *testing.T) {
	be := &covCli2CoreBackend{terminal: &wire.TerminalScreen{Bytes: []byte("hello-screen")}, status: "closed"}
	out, _, err := covCli2CoreCLI(t, be, "", "session", "watch", "s1")
	if err != nil || out != "hello-screen" {
		t.Fatalf("watch = %q, %v", out, err)
	}
	if len(be.terminalReqs) == 0 || be.terminalReqs[0].SessionID != "s1" {
		t.Fatalf("terminal requests = %+v", be.terminalReqs)
	}
	// Timeout path returns nil once ctx expires while session stays open.
	be.terminal = nil
	be.status = "ready"
	start := time.Now()
	if _, _, err := covCli2CoreCLI(t, be, "", "session", "watch", "s1", "--timeout", "20ms"); err != nil {
		t.Fatalf("watch timeout: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("watch timeout took too long: %v", time.Since(start))
	}
	// Terminal error is returned when the context is still active.
	be.err = errors.New("terminal down")
	if _, _, err := covCli2CoreCLI(t, be, "", "session", "watch", "s1"); err == nil || !strings.Contains(err.Error(), "terminal down") {
		t.Fatalf("watch terminal error = %v", err)
	}
	be.err = nil
	// Session closed immediately ends the watch without error.
	be.status = "closed"
	if _, _, err := covCli2CoreCLI(t, be, "", "session", "watch", "s1"); err != nil {
		t.Fatalf("watch closed: %v", err)
	}
	// Session status error also ends the watch quietly.
	be.status = "ready"
	var outBuf, errBuf bytes.Buffer
	be2 := &covCli2CoreBackend{}
	// Use a backend whose SessionGet errors: the watch loop returns nil.
	root := NewRootWithBackend(strings.NewReader(""), &outBuf, &errBuf, covCli2WatchErrBackend{be2})
	root.SetArgs([]string{"session", "watch", "s1"})
	if err := root.Execute(); err != nil {
		t.Fatalf("watch status error should end quietly: %v", err)
	}
	if _, _, err := covCli2CoreCLI(t, be, "", "session", "watch", "s1", "extra"); err == nil || !strings.Contains(err.Error(), "accepts 1 arg") {
		t.Fatalf("watch arg error = %v", err)
	}
}

type covCli2WatchErrBackend struct{ *covCli2CoreBackend }

func (b covCli2WatchErrBackend) SessionGet(context.Context, string) (*wire.SessionInfo, error) {
	return nil, errors.New("status unavailable")
}

func TestCovCli2HostChangeCommands(t *testing.T) {
	dir := t.TempDir()
	hostFile := filepath.Join(dir, "host.yaml")
	if err := os.WriteFile(hostFile, []byte("name: h9\naddress: 10.0.0.9\nport: 22\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	importFile := filepath.Join(dir, "import.yaml")
	if err := os.WriteFile(importFile, []byte("hosts:\n  - name: h1\n    address: 10.0.0.1\n  - name: h2\n    address: 10.0.0.2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	be := &covCli2CoreBackend{}
	out, _, err := covCli2CoreCLI(t, be, "", "--output", "json", "host", "import", importFile)
	if err != nil || !strings.Contains(out, `"kind": "import"`) || !strings.Contains(out, `"added": 1`) {
		t.Fatalf("host import preview = %q, %v", out, err)
	}
	if be.hostChangeAp || be.hostChange.Kind != "import" || len(be.hostChange.Hosts) != 2 || be.hostChange.Hosts[0].Name != "h1" {
		t.Fatalf("host import request = %+v", be.hostChange)
	}
	out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "host", "import", importFile, "--approval", "ap1")
	if err != nil || !strings.Contains(out, `"applied": true`) {
		t.Fatalf("host import apply = %q, %v", out, err)
	}
	if !be.hostChangeAp || be.hostChange.ApprovalID != "ap1" {
		t.Fatalf("host import apply request = %+v", be.hostChange)
	}
	for _, kind := range []string{"add", "update"} {
		out, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "host", kind, hostFile)
		if err != nil || !strings.Contains(out, `"kind": "`+kind+`"`) {
			t.Fatalf("host %s preview = %q, %v", kind, out, err)
		}
		if be.hostChange.Kind != kind || be.hostChange.Host == nil || be.hostChange.Host.Name != "h9" || be.hostChange.Host.Address != "10.0.0.9" {
			t.Fatalf("host %s request = %+v", kind, be.hostChange)
		}
		if _, _, err := covCli2CoreCLI(t, be, "", "--output", "json", "host", kind, hostFile, "--approval", "ap2"); err != nil {
			t.Fatalf("host %s apply: %v", kind, err)
		}
		if !be.hostChangeAp {
			t.Fatalf("host %s apply did not call apply", kind)
		}
	}
	_, _, err = covCli2CoreCLI(t, be, "", "--output", "json", "host", "delete", "h9")
	if err != nil {
		t.Fatalf("host delete preview: %v", err)
	}
	if be.hostChangeAp || be.hostChange.Kind != "delete" || be.hostChange.Name != "h9" {
		t.Fatalf("host delete request = %+v", be.hostChange)
	}
	if _, _, err := covCli2CoreCLI(t, be, "", "--output", "json", "host", "delete", "h9", "--approval", "ap3"); err != nil {
		t.Fatalf("host delete apply: %v", err)
	}
	if !be.hostChangeAp || be.hostChange.ApprovalID != "ap3" {
		t.Fatalf("host delete apply request = %+v", be.hostChange)
	}

	// Validation errors.
	if _, _, err := covCli2CoreCLI(t, be, "", "host", "import", filepath.Join(dir, "missing.yaml")); err == nil || !strings.Contains(err.Error(), "read host file") {
		t.Fatalf("missing file error = %v", err)
	}
	emptyFile := filepath.Join(dir, "empty.yaml")
	_ = os.WriteFile(emptyFile, []byte("hosts: []\n"), 0o600)
	if _, _, err := covCli2CoreCLI(t, be, "", "host", "import", emptyFile); err == nil || !strings.Contains(err.Error(), "contains no hosts") {
		t.Fatalf("empty import error = %v", err)
	}
	badFile := filepath.Join(dir, "bad.yaml")
	_ = os.WriteFile(badFile, []byte("bogus_field: 1\n"), 0o600)
	if _, _, err := covCli2CoreCLI(t, be, "", "host", "add", badFile); err == nil || !strings.Contains(err.Error(), "invalid host file") {
		t.Fatalf("unknown field error = %v", err)
	}
	noName := filepath.Join(dir, "noname.yaml")
	_ = os.WriteFile(noName, []byte("address: 10.0.0.1\n"), 0o600)
	if _, _, err := covCli2CoreCLI(t, be, "", "host", "add", noName); err == nil || !strings.Contains(err.Error(), "requires a name") {
		t.Fatalf("missing name error = %v", err)
	}
	if _, _, err := covCli2CoreCLI(t, be, "", "host", "delete"); err == nil || !strings.Contains(err.Error(), "accepts 1 arg") {
		t.Fatalf("delete arg error = %v", err)
	}
	be.err = errors.New("host change failed")
	if _, _, err := covCli2CoreCLI(t, be, "", "host", "add", hostFile); err == nil || !strings.Contains(err.Error(), "host change failed") {
		t.Fatalf("host change preview error = %v", err)
	}
	if _, _, err := covCli2CoreCLI(t, be, "", "host", "delete", "h9", "--approval", "ap"); err == nil || !strings.Contains(err.Error(), "host change failed") {
		t.Fatalf("host change apply error = %v", err)
	}
	be.err = nil
}
