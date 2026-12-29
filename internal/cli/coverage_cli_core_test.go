package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

type coreRawCall struct {
	method string
	params any
}

// coreCoverageBackend is an in-memory wire.Backend double for the core command
// families. It also implements rawCaller so approval/client administration
// commands can be exercised without a daemon.
type coreCoverageBackend struct {
	wire.Backend
	fail error

	connectReqs []wire.ConnectRequest
	execReqs    []wire.ExecRequest
	execTask    *wire.TaskInfo
	execErr     error

	taskWaitCalls []string
	taskWaitTask  *wire.TaskInfo
	taskWaitErr   error

	session         *wire.SessionInfo
	sessionErr      error
	sessionStatuses []string
	sessionGets     int

	outputs     map[string]*wire.TaskOutput
	outputErr   error
	outputSpecs []wire.OutputSpec

	terminalScreens []*wire.TerminalScreen
	terminalErr     error
	terminalBlock   bool
	terminalReqs    []wire.TerminalRequest

	handoverReqs      []wire.HandoverRequest
	handoverCancelled []string
	taskFilter        wire.TaskFilter
	taskCancels       []wire.CancelRequest
	taskInputs        []wire.TaskInputRequest
	approval          wire.ApprovalInfo

	rawCalls []coreRawCall
	rawErr   error
}

func (b *coreCoverageBackend) Call(_ context.Context, method string, params, out any) error {
	b.rawCalls = append(b.rawCalls, coreRawCall{method: method, params: params})
	if b.rawErr != nil {
		return b.rawErr
	}
	switch method {
	case "client.list":
		if p, ok := out.(*[]map[string]any); ok {
			*p = []map[string]any{{"id": "c1", "name": "cli", "kind": "cli", "human": true}}
		}
	case "client.pause":
		if p, ok := out.(*map[string]any); ok {
			*p = map[string]any{"client": "c1", "paused": true, "changed": true, "reason": "r"}
		}
	case "client.resume":
		if p, ok := out.(*map[string]any); ok {
			*p = map[string]any{"client": "c1", "resumed": true, "changed": true}
		}
	default:
		if p, ok := out.(*wire.ApprovalInfo); ok {
			*p = wire.ApprovalInfo{ID: "ap-1", Status: "approved", Approver: "me", DecisionReason: "ok"}
		}
	}
	return nil
}

func (b *coreCoverageBackend) sessionInfo() *wire.SessionInfo {
	if b.session != nil {
		return b.session
	}
	return &wire.SessionInfo{ID: "sess-1", Name: "n", Host: "node", User: "ops", Status: "running", Client: "c1", Control: "c1"}
}

func (b *coreCoverageBackend) Connect(_ context.Context, req wire.ConnectRequest) (*wire.SessionInfo, error) {
	b.connectReqs = append(b.connectReqs, req)
	if b.fail != nil {
		return nil, b.fail
	}
	return b.sessionInfo(), nil
}

func (b *coreCoverageBackend) Exec(_ context.Context, req wire.ExecRequest) (*wire.TaskInfo, error) {
	b.execReqs = append(b.execReqs, req)
	if b.fail != nil {
		return nil, b.fail
	}
	if b.execErr != nil {
		return nil, b.execErr
	}
	if b.execTask != nil {
		return b.execTask, nil
	}
	return &wire.TaskInfo{ID: "task-1", Status: "succeeded", Target: req.Target, Command: req.Command}, nil
}

func (b *coreCoverageBackend) TaskWait(_ context.Context, id string, _ time.Duration) (*wire.TaskInfo, error) {
	b.taskWaitCalls = append(b.taskWaitCalls, id)
	if b.fail != nil {
		return nil, b.fail
	}
	if b.taskWaitErr != nil {
		return nil, b.taskWaitErr
	}
	if b.taskWaitTask != nil {
		return b.taskWaitTask, nil
	}
	return &wire.TaskInfo{ID: id, Status: "succeeded"}, nil
}

func (b *coreCoverageBackend) HostList(context.Context) ([]wire.HostInfo, error) {
	if b.fail != nil {
		return nil, b.fail
	}
	return []wire.HostInfo{{Name: "node", Address: "127.0.0.1", Port: 22, User: "ops", Groups: []string{"g"}, Profile: "app"}}, nil
}

func (b *coreCoverageBackend) CredentialList(context.Context) ([]wire.CredentialInfo, error) {
	if b.fail != nil {
		return nil, b.fail
	}
	return []wire.CredentialInfo{{Name: "node-pw", Kind: "password", Target: "node", User: "ops", Stage: "ssh"}}, nil
}

func (b *coreCoverageBackend) SessionList(context.Context, wire.SessionFilter) ([]wire.SessionInfo, error) {
	if b.fail != nil {
		return nil, b.fail
	}
	return []wire.SessionInfo{*b.sessionInfo()}, nil
}

func (b *coreCoverageBackend) SessionGet(context.Context, string) (*wire.SessionInfo, error) {
	if b.fail != nil {
		return nil, b.fail
	}
	if b.sessionErr != nil {
		return nil, b.sessionErr
	}
	s := *b.sessionInfo()
	if len(b.sessionStatuses) > 0 {
		st := b.sessionStatuses[min(b.sessionGets, len(b.sessionStatuses)-1)]
		b.sessionGets++
		s.Status = st
	}
	return &s, nil
}

func (b *coreCoverageBackend) SessionClose(context.Context, string) error {
	return b.fail
}

func (b *coreCoverageBackend) SessionRelease(context.Context, string) (*wire.SessionInfo, error) {
	if b.fail != nil {
		return nil, b.fail
	}
	return b.sessionInfo(), nil
}

func (b *coreCoverageBackend) SessionEnter(context.Context, wire.EnterRequest) (*wire.SessionInfo, error) {
	if b.fail != nil {
		return nil, b.fail
	}
	return b.sessionInfo(), nil
}

func (b *coreCoverageBackend) SessionExit(context.Context, string) (*wire.SessionInfo, error) {
	if b.fail != nil {
		return nil, b.fail
	}
	return b.sessionInfo(), nil
}

func (b *coreCoverageBackend) HandoverRequest(_ context.Context, req wire.HandoverRequest) (*wire.ControlRequestInfo, error) {
	b.handoverReqs = append(b.handoverReqs, req)
	if b.fail != nil {
		return nil, b.fail
	}
	return &wire.ControlRequestInfo{ID: "cr-1", Session: req.SessionID, Requester: "me", Status: "pending", Mode: req.Mode}, nil
}

func (b *coreCoverageBackend) HandoverStatus(context.Context, string) ([]wire.ControlRequestInfo, error) {
	if b.fail != nil {
		return nil, b.fail
	}
	return []wire.ControlRequestInfo{{ID: "cr-1", Session: "sess-1", Requester: "me", Status: "pending"}}, nil
}

func (b *coreCoverageBackend) HandoverCancel(_ context.Context, id string) error {
	b.handoverCancelled = append(b.handoverCancelled, id)
	return b.fail
}

func (b *coreCoverageBackend) TaskList(_ context.Context, f wire.TaskFilter) ([]wire.TaskInfo, error) {
	b.taskFilter = f
	if b.fail != nil {
		return nil, b.fail
	}
	return []wire.TaskInfo{{ID: "task-1", Status: "succeeded", Target: "node", Command: "echo"}}, nil
}

func (b *coreCoverageBackend) TaskGet(context.Context, string) (*wire.TaskInfo, error) {
	if b.fail != nil {
		return nil, b.fail
	}
	return &wire.TaskInfo{ID: "task-1", Status: "succeeded"}, nil
}

func (b *coreCoverageBackend) TaskOutput(_ context.Context, id string, spec wire.OutputSpec) (*wire.TaskOutput, error) {
	b.outputSpecs = append(b.outputSpecs, spec)
	if b.fail != nil {
		return nil, b.fail
	}
	if b.outputErr != nil {
		return nil, b.outputErr
	}
	if out := b.outputs[id]; out != nil {
		return out, nil
	}
	return &wire.TaskOutput{}, nil
}

func (b *coreCoverageBackend) TaskCancel(_ context.Context, req wire.CancelRequest) (*wire.TaskInfo, error) {
	b.taskCancels = append(b.taskCancels, req)
	if b.fail != nil {
		return nil, b.fail
	}
	return &wire.TaskInfo{ID: req.TaskID, Status: "cancelled"}, nil
}

func (b *coreCoverageBackend) TaskInput(_ context.Context, req wire.TaskInputRequest) (*wire.TaskInfo, error) {
	b.taskInputs = append(b.taskInputs, req)
	if b.fail != nil {
		return nil, b.fail
	}
	return &wire.TaskInfo{ID: req.TaskID, Status: "running"}, nil
}

func (b *coreCoverageBackend) ApprovalList(context.Context) ([]wire.ApprovalInfo, error) {
	if b.fail != nil {
		return nil, b.fail
	}
	return []wire.ApprovalInfo{{ID: "ap-1", Requester: "me", Action: "exec", Subject: "node", Status: "pending"}}, nil
}

func (b *coreCoverageBackend) ApprovalGet(_ context.Context, id string) (*wire.ApprovalInfo, error) {
	if b.fail != nil {
		return nil, b.fail
	}
	out := b.approval
	if out.ID == "" {
		out = wire.ApprovalInfo{ID: id, Requester: "me", Action: "exec", Subject: "node", Status: "pending"}
	}
	return &out, nil
}

func (b *coreCoverageBackend) Terminal(ctx context.Context, req wire.TerminalRequest) (*wire.TerminalScreen, error) {
	b.terminalReqs = append(b.terminalReqs, req)
	if b.terminalBlock {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if b.fail != nil {
		return nil, b.fail
	}
	if b.terminalErr != nil {
		return nil, b.terminalErr
	}
	if len(b.terminalScreens) > 0 {
		s := b.terminalScreens[0]
		b.terminalScreens = b.terminalScreens[1:]
		return s, nil
	}
	return &wire.TerminalScreen{}, nil
}

func runCoreCmdWithStdin(t *testing.T, format string, be wire.Backend, stdin string, build func(*env) *cobra.Command, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut strings.Builder
	e := newEnv(&globalFlags{output: format}, strings.NewReader(stdin), &out, &errOut, be)
	cmd := build(e)
	cmd.SetArgs(args)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

func TestCoverageCLIConnectFlagsAndErrors(t *testing.T) {
	be := &coreCoverageBackend{}
	out, _, err := runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newConnectCmd() },
		"node", "--user", "ops", "--port", "2222", "--jump", "j1", "--jump", "j2",
		"--profile", "app", "--credential", "node-pw", "--name", "sess", "--purpose", "work",
		"--tmux", "tm", "--pinned", "--ttl", "60", "--approval", "ap-1", "--non-interactive")
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if len(be.connectReqs) != 1 {
		t.Fatalf("connect requests = %d, want 1", len(be.connectReqs))
	}
	got := be.connectReqs[0]
	if got.Spec != "node" || got.User != "ops" || got.Port != 2222 || len(got.Jump) != 2 ||
		got.LoginProfile != "app" || got.Credential != "node-pw" || got.Name != "sess" || got.Purpose != "work" ||
		got.Tmux != "tm" || !got.Pinned || got.TTLSeconds != 60 || got.ApprovalID != "ap-1" {
		t.Fatalf("connect request = %+v", got)
	}
	if !strings.Contains(out, `"id": "sess-1"`) {
		t.Fatalf("connect output = %q", out)
	}

	be.fail = errors.New("connect boom")
	if _, _, err := runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newConnectCmd() }, "node"); err == nil || !strings.Contains(err.Error(), "connect boom") {
		t.Fatalf("connect error = %v", err)
	}

	// shell with a failing connect surfaces the backend error before attaching.
	if _, _, err := runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newShellCmd() }, "node"); err == nil {
		t.Fatal("shell with failing connect should fail")
	}
}

func TestCoverageCLIExecRequestConstruction(t *testing.T) {
	be := &coreCoverageBackend{}
	_, _, err := runCoreCmdWithStdin(t, "json", be, "hello",
		func(e *env) *cobra.Command { return e.newExecCmd() },
		"node", "ls", "file", "--argv", "--stdin", "--env", "A=1", "--env", "B=2",
		"--encoding", "utf-8", "--shell", "sh", "--pty", "--timeout", "5",
		"--input-pattern", "pw:", "--complete-pattern", "done", "--interactive",
		"--approval", "ap-1", "--idempotency", "k1", "--mode", "async", "--cwd", "/tmp", "--user", "ops")
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if len(be.execReqs) != 1 {
		t.Fatalf("exec requests = %d", len(be.execReqs))
	}
	got := be.execReqs[0]
	if got.Target != "node" || len(got.Program) != 2 || got.Program[0] != "ls" || got.Program[1] != "file" || got.Command != "" {
		t.Fatalf("exec target/program = %+v", got)
	}
	if got.Stdin != "hello" || len(got.Env) != 2 || got.Encoding != "utf-8" || got.Shell != "sh" || !got.PTY ||
		got.Timeout != 5 || got.InputPattern != "pw:" || got.CompletePattern != "done" || !got.Interactive ||
		got.ApprovalID != "ap-1" || got.Idempotency != "k1" || got.Mode != "async" || got.Cwd != "/tmp" || got.User != "ops" {
		t.Fatalf("exec request = %+v", got)
	}

	// Non-argv command joins remaining args, default mode is sync.
	be = &coreCoverageBackend{}
	if _, _, err := runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newExecCmd() }, "node", "echo", "hi"); err != nil {
		t.Fatalf("exec command: %v", err)
	}
	if got := be.execReqs[0]; got.Command != "echo hi" || got.Mode != "sync" || got.Program != nil {
		t.Fatalf("exec request = %+v", got)
	}

	// Session mode clears the target and joins all args as the command.
	be = &coreCoverageBackend{}
	if _, _, err := runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newExecCmd() }, "--session", "sess-1", "ls", "file"); err != nil {
		t.Fatalf("exec session: %v", err)
	}
	if got := be.execReqs[0]; got.Session != "sess-1" || got.Target != "" || got.Command != "ls file" {
		t.Fatalf("exec session request = %+v", got)
	}

	// Missing command is rejected before calling the backend.
	be = &coreCoverageBackend{}
	if _, _, err := runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newExecCmd() }, "node"); err == nil {
		t.Fatal("exec without command should fail")
	}
	if len(be.execReqs) != 0 {
		t.Fatalf("exec called backend without command")
	}
}

func TestCoverageCLIExecAutoWaitAndOutput(t *testing.T) {
	// auto mode waits for a running task and renders the finished task.
	be := &coreCoverageBackend{
		execTask:     &wire.TaskInfo{ID: "task-1", Status: "running"},
		taskWaitTask: &wire.TaskInfo{ID: "task-1", Status: "succeeded"},
	}
	out, _, err := runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newExecCmd() }, "node", "--mode", "auto", "sleep", "1")
	if err != nil {
		t.Fatalf("exec auto: %v", err)
	}
	if len(be.taskWaitCalls) != 1 || be.taskWaitCalls[0] != "task-1" {
		t.Fatalf("task waits = %+v", be.taskWaitCalls)
	}
	if !strings.Contains(out, `"status": "succeeded"`) {
		t.Fatalf("auto output = %q", out)
	}

	// A command timeout from TaskWait is ignored and the original task is shown.
	be = &coreCoverageBackend{
		execTask:    &wire.TaskInfo{ID: "task-2", Status: "running"},
		taskWaitErr: errcode.New(errcode.CodeCommandTimeout, "timeout"),
	}
	out, _, err = runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newExecCmd() }, "node", "--mode", "auto", "--wait", "1s", "sleep", "5")
	if err != nil {
		t.Fatalf("exec timeout: %v", err)
	}
	if !strings.Contains(out, `"id": "task-2"`) {
		t.Fatalf("timeout output = %q", out)
	}

	// Other TaskWait errors are returned.
	be = &coreCoverageBackend{
		execTask:    &wire.TaskInfo{ID: "task-3", Status: "queued"},
		taskWaitErr: errors.New("wait failed"),
	}
	if _, _, err := runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newExecCmd() }, "node", "--mode", "auto", "--wait", "1s", "true"); err == nil || !strings.Contains(err.Error(), "wait failed") {
		t.Fatalf("exec wait error = %v", err)
	}

	// Exec backend errors are returned directly.
	be = &coreCoverageBackend{execErr: errors.New("exec failed")}
	if _, _, err := runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newExecCmd() }, "node", "true"); err == nil {
		t.Fatalf("exec error = %v", err)
	}

	// Text output writes raw bytes and reports the remote exit code on stderr.
	code := 5
	be = &coreCoverageBackend{
		execTask: &wire.TaskInfo{ID: "task-1", Status: "succeeded", ExitCode: &code},
		outputs:  map[string]*wire.TaskOutput{"task-1": {Bytes: []byte("out")}},
	}
	stdout, stderr, err := runCoreCmdWithStdin(t, "text", be, "", func(e *env) *cobra.Command { return e.newExecCmd() }, "node", "echo", "out")
	if err != nil {
		t.Fatalf("exec text: %v", err)
	}
	if stdout != "out\n" || !strings.Contains(stderr, "remote exit code: 5 (task task-1, status succeeded)") {
		t.Fatalf("exec text stdout=%q stderr=%q", stdout, stderr)
	}
	if got := be.outputSpecs[0]; got.Mode != "full" {
		t.Fatalf("output spec = %+v", got)
	}

	// Text output that already ends in a newline is not padded; no exit code
	// prints the generic task status line.
	be = &coreCoverageBackend{
		execTask: &wire.TaskInfo{ID: "task-1", Status: "succeeded"},
		outputs:  map[string]*wire.TaskOutput{"task-1": {Bytes: []byte("line\n")}},
	}
	stdout, stderr, err = runCoreCmdWithStdin(t, "text", be, "", func(e *env) *cobra.Command { return e.newExecCmd() }, "node", "echo")
	if err != nil {
		t.Fatalf("exec text newline: %v", err)
	}
	if stdout != "line\n" || !strings.Contains(stderr, "task task-1: succeeded") {
		t.Fatalf("exec text2 stdout=%q stderr=%q", stdout, stderr)
	}

	// Quiet output suppresses the status line and exit-code diagnostics.
	be = &coreCoverageBackend{
		execTask: &wire.TaskInfo{ID: "task-1", Status: "succeeded", ExitCode: &code},
		outputs:  map[string]*wire.TaskOutput{"task-1": {Bytes: []byte("quiet out\n")}},
	}
	stdout, stderr, err = runCoreCmdWithStdin(t, "quiet", be, "", func(e *env) *cobra.Command { return e.newExecCmd() }, "node", "echo")
	if err != nil {
		t.Fatalf("exec quiet: %v", err)
	}
	if stdout != "quiet out\n" || stderr != "" {
		t.Fatalf("exec quiet stdout=%q stderr=%q", stdout, stderr)
	}

	// Output-read errors are surfaced.
	be = &coreCoverageBackend{
		execTask:  &wire.TaskInfo{ID: "task-1", Status: "succeeded"},
		outputErr: errors.New("output failed"),
	}
	if _, _, err := runCoreCmdWithStdin(t, "text", be, "", func(e *env) *cobra.Command { return e.newExecCmd() }, "node", "echo"); err == nil || !strings.Contains(err.Error(), "output failed") {
		t.Fatalf("exec output error = %v", err)
	}

	// Pending statuses become human-required / permission-denied errors.
	be = &coreCoverageBackend{execTask: &wire.TaskInfo{ID: "t", Status: "waiting_input"}}
	_, _, err = runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newExecCmd() }, "node", "true")
	if err == nil || errcode.Code(err) != errcode.CodeHumanRequired {
		t.Fatalf("waiting_input error = %v", err)
	}
	be = &coreCoverageBackend{execTask: &wire.TaskInfo{ID: "t", Status: "denied", Error: "no"}}
	_, _, err = runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newExecCmd() }, "node", "true")
	if err == nil || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("denied error = %v", err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestCoverageCLIExecStdinErrors(t *testing.T) {
	var out, errOut strings.Builder
	e := newEnv(&globalFlags{output: "json"}, failingReader{}, &out, &errOut, &coreCoverageBackend{})
	cmd := e.newExecCmd()
	cmd.SetArgs([]string{"node", "cat", "--stdin"})
	cmd.SetIn(failingReader{})
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := cmd.Execute()
	if err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("exec stdin error = %v", err)
	}

	// Task input from stdin has the same read-error path.
	var out2, errOut2 strings.Builder
	e = newEnv(&globalFlags{output: "json"}, failingReader{}, &out2, &errOut2, &coreCoverageBackend{})
	cmd = e.newTaskCmd()
	cmd.SetArgs([]string{"input", "task-1"})
	cmd.SetIn(failingReader{})
	cmd.SetOut(&out2)
	cmd.SetErr(&errOut2)
	err = cmd.Execute()
	if err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("task input stdin error = %v", err)
	}
}

func TestCoverageCLISessionHandoverAndTaskCommands(t *testing.T) {
	be := &coreCoverageBackend{}
	cases := []struct {
		name  string
		args  []string
		build func(*env) *cobra.Command
	}{
		{"host list", []string{"list"}, func(e *env) *cobra.Command { return e.newHostCmd() }},
		{"credential list", []string{"list"}, func(e *env) *cobra.Command { return e.newCredentialCmd() }},
		{"session list", []string{"list"}, func(e *env) *cobra.Command { return e.newSessionCmd() }},
		{"session show", []string{"show", "sess-1"}, func(e *env) *cobra.Command { return e.newSessionCmd() }},
		{"session close", []string{"close", "sess-1"}, func(e *env) *cobra.Command { return e.newSessionCmd() }},
		{"session release", []string{"release", "sess-1"}, func(e *env) *cobra.Command { return e.newSessionCmd() }},
		{"session enter", []string{"enter", "sess-1", "--as", "root", "--kind", "sudo", "--credential", "root-pw"}, func(e *env) *cobra.Command { return e.newSessionCmd() }},
		{"session exit", []string{"exit", "sess-1"}, func(e *env) *cobra.Command { return e.newSessionCmd() }},
		{"handover request queue", []string{"handover", "request", "sess-1", "--note", "please"}, func(e *env) *cobra.Command { return e.newSessionCmd() }},
		{"handover request force", []string{"handover", "request", "sess-1", "--force", "--reason", "urgent"}, func(e *env) *cobra.Command { return e.newSessionCmd() }},
		{"handover status", []string{"handover", "status", "sess-1"}, func(e *env) *cobra.Command { return e.newSessionCmd() }},
		{"handover cancel", []string{"handover", "cancel", "cr-1"}, func(e *env) *cobra.Command { return e.newSessionCmd() }},
		{"task list", []string{"list", "--client", "c1", "--target", "node", "--status", "running"}, func(e *env) *cobra.Command { return e.newTaskCmd() }},
		{"task show", []string{"show", "task-1"}, func(e *env) *cobra.Command { return e.newTaskCmd() }},
		{"task output", []string{"output", "task-1", "--mode", "head", "--lines", "3", "--filter", "x", "--cursor", "7", "--max-bytes", "1024"}, func(e *env) *cobra.Command { return e.newTaskCmd() }},
		{"task cancel", []string{"cancel", "task-1", "--mode", "terminate"}, func(e *env) *cobra.Command { return e.newTaskCmd() }},
		{"task input text", []string{"input", "task-1", "yes", "--secret"}, func(e *env) *cobra.Command { return e.newTaskCmd() }},
		{"task wait", []string{"wait", "task-1", "--timeout", "1s"}, func(e *env) *cobra.Command { return e.newTaskCmd() }},
		{"approval list", []string{"list"}, func(e *env) *cobra.Command { return e.newApprovalCmd() }},
		{"approval show", []string{"show", "ap-1"}, func(e *env) *cobra.Command { return e.newApprovalCmd() }},
		{"approval approve", []string{"approve", "ap-1", "--reason", "ok"}, func(e *env) *cobra.Command { return e.newApprovalCmd() }},
		{"approval deny", []string{"deny", "ap-1", "--note", "no"}, func(e *env) *cobra.Command { return e.newApprovalCmd() }},
		{"client list", []string{"list"}, func(e *env) *cobra.Command { return e.newClientCmd() }},
		{"client revoke", []string{"revoke", "c1"}, func(e *env) *cobra.Command { return e.newClientCmd() }},
		{"client pause", []string{"pause", "c1", "--reason", "maintenance"}, func(e *env) *cobra.Command { return e.newClientCmd() }},
		{"client resume", []string{"resume", "c1"}, func(e *env) *cobra.Command { return e.newClientCmd() }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, _, err := runCoreCmdWithStdin(t, "json", be, "", tc.build, tc.args...)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if !strings.HasPrefix(strings.TrimSpace(out), "{") && !strings.HasPrefix(strings.TrimSpace(out), "[") {
				t.Fatalf("%s output is not JSON: %q", tc.name, out)
			}
		})
	}

	if len(be.handoverReqs) != 2 {
		t.Fatalf("handover requests = %+v", be.handoverReqs)
	}
	if be.handoverReqs[0].Mode != "queue" || be.handoverReqs[0].Reason != "please" {
		t.Fatalf("queue handover = %+v", be.handoverReqs[0])
	}
	if be.handoverReqs[1].Mode != "force" || be.handoverReqs[1].Reason != "urgent" {
		t.Fatalf("force handover = %+v", be.handoverReqs[1])
	}
	if len(be.handoverCancelled) != 1 || be.handoverCancelled[0] != "cr-1" {
		t.Fatalf("handover cancelled = %+v", be.handoverCancelled)
	}
	if be.taskFilter.Client != "c1" || be.taskFilter.Target != "node" || be.taskFilter.Status != "running" {
		t.Fatalf("task filter = %+v", be.taskFilter)
	}
	if len(be.taskCancels) != 1 || be.taskCancels[0].Mode != "terminate" {
		t.Fatalf("task cancels = %+v", be.taskCancels)
	}
	if len(be.taskInputs) != 1 || be.taskInputs[0].Input != "yes" || !be.taskInputs[0].Secret {
		t.Fatalf("task inputs = %+v", be.taskInputs)
	}
	if len(be.taskWaitCalls) != 1 {
		t.Fatalf("task waits = %+v", be.taskWaitCalls)
	}
	spec := be.outputSpecs[len(be.outputSpecs)-1]
	if spec.Mode != "head" || spec.Lines != 3 || spec.Filter != "x" || spec.Cursor != 7 || spec.MaxBytes != 1024 {
		t.Fatalf("task output spec = %+v", spec)
	}
	if len(be.rawCalls) != 6 {
		t.Fatalf("raw calls = %+v", be.rawCalls)
	}
	for _, want := range []string{"approval.decide", "client.list", "client.revoke", "client.pause", "client.resume"} {
		found := false
		for _, c := range be.rawCalls {
			if c.method == want {
				found = true
			}
		}
		if !found {
			t.Errorf("raw call %q not recorded: %+v", want, be.rawCalls)
		}
	}
}

func TestCoverageCLITaskOutputFormats(t *testing.T) {
	out := &wire.TaskOutput{Bytes: []byte("abc"), NextCursor: 3, Truncated: true, Done: true}

	// Text default branch pads a missing newline and reports cursor metadata.
	be := &coreCoverageBackend{outputs: map[string]*wire.TaskOutput{"task-1": out}}
	stdout, stderr, err := runCoreCmdWithStdin(t, "table", be, "", func(e *env) *cobra.Command { return e.newTaskCmd() }, "output", "task-1")
	if err != nil {
		t.Fatalf("task output text: %v", err)
	}
	if stdout != "abc\n" || !strings.Contains(stderr, "cursor: 3 done: true truncated: true") {
		t.Fatalf("task output text stdout=%q stderr=%q", stdout, stderr)
	}

	// Quiet suppresses the cursor metadata.
	stdout, stderr, err = runCoreCmdWithStdin(t, "quiet", be, "", func(e *env) *cobra.Command { return e.newTaskCmd() }, "output", "task-1")
	if err != nil {
		t.Fatalf("task output quiet: %v", err)
	}
	if stdout != "abc\n" || stderr != "" {
		t.Fatalf("task output quiet stdout=%q stderr=%q", stdout, stderr)
	}

	// Newline-terminated output is not padded.
	be = &coreCoverageBackend{outputs: map[string]*wire.TaskOutput{"task-1": {Bytes: []byte("abc\n")}}}
	stdout, _, err = runCoreCmdWithStdin(t, "table", be, "", func(e *env) *cobra.Command { return e.newTaskCmd() }, "output", "task-1")
	if err != nil || stdout != "abc\n" {
		t.Fatalf("task output newline stdout=%q err=%v", stdout, err)
	}

	// JSON mode renders the output struct.
	be = &coreCoverageBackend{outputs: map[string]*wire.TaskOutput{"task-1": out}}
	stdout, _, err = runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newTaskCmd() }, "output", "task-1")
	if err != nil || !strings.Contains(stdout, `"done": true`) {
		t.Fatalf("task output json stdout=%q err=%v", stdout, err)
	}
}

func TestCoverageCLIWatchStreamsAndStops(t *testing.T) {
	// Two terminal polls: first delivers bytes, second is empty; session status
	// becomes closed after the first poll.
	be := &coreCoverageBackend{
		terminalScreens: []*wire.TerminalScreen{{Bytes: []byte("screen"), Cursor: 6}, {}},
		sessionStatuses: []string{"running", "closed"},
	}
	stdout, _, err := runCoreCmdWithStdin(t, "text", be, "", func(e *env) *cobra.Command { return e.newWatchCmd() }, "sess-1")
	if err != nil {
		t.Fatalf("watch: %v", err)
	}
	if stdout != "screen" {
		t.Fatalf("watch stdout = %q", stdout)
	}
	if len(be.terminalReqs) != 2 || be.terminalReqs[0].Since != 0 || be.terminalReqs[1].Since != 6 {
		t.Fatalf("terminal requests = %+v", be.terminalReqs)
	}

	// Session status error ends the watch cleanly.
	be = &coreCoverageBackend{sessionErr: errors.New("gone")}
	if _, _, err := runCoreCmdWithStdin(t, "text", be, "", func(e *env) *cobra.Command { return e.newWatchCmd() }, "sess-1"); err != nil {
		t.Fatalf("watch status error = %v", err)
	}

	// Terminal error without a cancelled context is returned.
	be = &coreCoverageBackend{terminalErr: errors.New("terminal failed")}
	if _, _, err := runCoreCmdWithStdin(t, "text", be, "", func(e *env) *cobra.Command { return e.newWatchCmd() }, "sess-1"); err == nil || !strings.Contains(err.Error(), "terminal failed") {
		t.Fatalf("watch terminal error = %v", err)
	}

	// Cancellation through --timeout stops the poll loop with a nil error.
	be = &coreCoverageBackend{terminalBlock: true}
	if _, _, err := runCoreCmdWithStdin(t, "text", be, "", func(e *env) *cobra.Command { return e.newWatchCmd() }, "sess-1", "--timeout", "20ms"); err != nil {
		t.Fatalf("watch timeout = %v", err)
	}

	// A failed raw call is surfaced for approval and client commands.
	be = &coreCoverageBackend{rawErr: errors.New("raw failed")}
	if _, _, err := runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newApprovalCmd() }, "approve", "ap-1"); err == nil {
		t.Fatal("approval approve raw error not returned")
	}
	if _, _, err := runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newClientCmd() }, "list"); err == nil {
		t.Fatal("client list raw error not returned")
	}
}

func TestCoverageCLICoreBackendErrorBranches(t *testing.T) {
	be := &coreCoverageBackend{fail: errors.New("boom")}
	cases := []struct {
		name  string
		build func(*env) *cobra.Command
		args  []string
	}{
		{"connect", func(e *env) *cobra.Command { return e.newConnectCmd() }, []string{"node"}},
		{"exec", func(e *env) *cobra.Command { return e.newExecCmd() }, []string{"node", "true"}},
		{"host list", func(e *env) *cobra.Command { return e.newHostCmd() }, []string{"list"}},
		{"credential list", func(e *env) *cobra.Command { return e.newCredentialCmd() }, []string{"list"}},
		{"session list", func(e *env) *cobra.Command { return e.newSessionCmd() }, []string{"list"}},
		{"session show", func(e *env) *cobra.Command { return e.newSessionCmd() }, []string{"show", "s"}},
		{"session close", func(e *env) *cobra.Command { return e.newSessionCmd() }, []string{"close", "s"}},
		{"session release", func(e *env) *cobra.Command { return e.newSessionCmd() }, []string{"release", "s"}},
		{"session enter", func(e *env) *cobra.Command { return e.newSessionCmd() }, []string{"enter", "s", "--as", "root"}},
		{"session exit", func(e *env) *cobra.Command { return e.newSessionCmd() }, []string{"exit", "s"}},
		{"handover request", func(e *env) *cobra.Command { return e.newSessionCmd() }, []string{"handover", "request", "s"}},
		{"handover status", func(e *env) *cobra.Command { return e.newSessionCmd() }, []string{"handover", "status", "s"}},
		{"handover cancel", func(e *env) *cobra.Command { return e.newSessionCmd() }, []string{"handover", "cancel", "r"}},
		{"task list", func(e *env) *cobra.Command { return e.newTaskCmd() }, []string{"list"}},
		{"task show", func(e *env) *cobra.Command { return e.newTaskCmd() }, []string{"show", "t"}},
		{"task output", func(e *env) *cobra.Command { return e.newTaskCmd() }, []string{"output", "t"}},
		{"task cancel", func(e *env) *cobra.Command { return e.newTaskCmd() }, []string{"cancel", "t"}},
		{"task input", func(e *env) *cobra.Command { return e.newTaskCmd() }, []string{"input", "t", "x"}},
		{"task wait", func(e *env) *cobra.Command { return e.newTaskCmd() }, []string{"wait", "t"}},
		{"approval list", func(e *env) *cobra.Command { return e.newApprovalCmd() }, []string{"list"}},
		{"approval show", func(e *env) *cobra.Command { return e.newApprovalCmd() }, []string{"show", "a"}},
		{"watch", func(e *env) *cobra.Command { return e.newWatchCmd() }, []string{"s"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := runCoreCmdWithStdin(t, "json", be, "", tc.build, tc.args...); err == nil || !strings.Contains(err.Error(), "boom") {
				t.Fatalf("%s error = %v", tc.name, err)
			}
		})
	}
}

func TestCoverageCLIValidationErrors(t *testing.T) {
	be := &coreCoverageBackend{}
	// enter requires --as.
	if _, _, err := runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newSessionCmd() }, "enter", "s"); err == nil {
		t.Fatal("enter without --as should fail")
	}
	// wrong argument counts are rejected before hitting the backend
	bad := []struct {
		name  string
		build func(*env) *cobra.Command
		args  []string
	}{
		{"connect extra", func(e *env) *cobra.Command { return e.newConnectCmd() }, []string{"a", "b"}},
		{"connect none", func(e *env) *cobra.Command { return e.newConnectCmd() }, nil},
		{"session show none", func(e *env) *cobra.Command { return e.newSessionCmd() }, []string{"show"}},
		{"handover request none", func(e *env) *cobra.Command { return e.newSessionCmd() }, []string{"handover", "request"}},
		{"task wait none", func(e *env) *cobra.Command { return e.newTaskCmd() }, []string{"wait"}},
		{"task input none", func(e *env) *cobra.Command { return e.newTaskCmd() }, []string{"input"}},
		{"approval approve none", func(e *env) *cobra.Command { return e.newApprovalCmd() }, []string{"approve"}},
		{"client revoke none", func(e *env) *cobra.Command { return e.newClientCmd() }, []string{"revoke"}},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := runCoreCmdWithStdin(t, "json", be, "", tc.build, tc.args...); err == nil {
				t.Fatalf("%s should fail", tc.name)
			}
		})
	}
	// Task input reads from stdin when no text argument is given.
	if _, _, err := runCoreCmdWithStdin(t, "json", be, "from stdin", func(e *env) *cobra.Command { return e.newTaskCmd() }, "input", "t"); err != nil {
		t.Fatalf("task input stdin: %v", err)
	}
	if len(be.taskInputs) != 1 || be.taskInputs[0].Input != "from stdin" {
		t.Fatalf("task input = %+v", be.taskInputs)
	}
	// Task wait uses the default 30s timeout when unset.
	if _, _, err := runCoreCmdWithStdin(t, "json", be, "", func(e *env) *cobra.Command { return e.newTaskCmd() }, "wait", "t"); err != nil {
		t.Fatalf("task wait default: %v", err)
	}
}
