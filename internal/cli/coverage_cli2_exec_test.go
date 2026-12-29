package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

type covCli2ExecBackend struct {
	wire.Backend
	connectReq  wire.ConnectRequest
	connectErr  error
	execReq     wire.ExecRequest
	execTask    *wire.TaskInfo
	execErr     error
	waitID      string
	waitTimeout time.Duration
	waitTask    *wire.TaskInfo
	waitErr     error
	waitCalls   int
	outputSpec  wire.OutputSpec
	outputRes   *wire.TaskOutput
	outputErr   error
}

func (b *covCli2ExecBackend) Connect(_ context.Context, req wire.ConnectRequest) (*wire.SessionInfo, error) {
	b.connectReq = req
	if b.connectErr != nil {
		return nil, b.connectErr
	}
	return &wire.SessionInfo{ID: "sess1", Name: req.Name, Host: req.Spec, User: "u", Status: "ready", Client: "cl1", Control: "cl1"}, nil
}

func (b *covCli2ExecBackend) Exec(_ context.Context, req wire.ExecRequest) (*wire.TaskInfo, error) {
	b.execReq = req
	if b.execErr != nil {
		return nil, b.execErr
	}
	if b.execTask != nil {
		return b.execTask, nil
	}
	code := 0
	return &wire.TaskInfo{ID: "t1", Status: "succeeded", Command: req.Command, ExitCode: &code}, nil
}

func (b *covCli2ExecBackend) TaskWait(_ context.Context, id string, timeout time.Duration) (*wire.TaskInfo, error) {
	b.waitCalls++
	b.waitID = id
	b.waitTimeout = timeout
	if b.waitErr != nil {
		return nil, b.waitErr
	}
	if b.waitTask != nil {
		return b.waitTask, nil
	}
	return &wire.TaskInfo{ID: id, Status: "succeeded"}, nil
}

func (b *covCli2ExecBackend) TaskOutput(_ context.Context, _ string, spec wire.OutputSpec) (*wire.TaskOutput, error) {
	b.outputSpec = spec
	if b.outputErr != nil {
		return nil, b.outputErr
	}
	if b.outputRes != nil {
		return b.outputRes, nil
	}
	return &wire.TaskOutput{Bytes: []byte("output line")}, nil
}

func covCli2ExecCLI(t *testing.T, be wire.Backend, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	root := NewRootWithBackend(strings.NewReader(stdin), &out, &errOut, be)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errOut.String(), err
}

func TestCovCli2ExecCommand(t *testing.T) {
	be := &covCli2ExecBackend{}
	out, _, err := covCli2ExecCLI(t, be, "", "--output", "json", "exec", "h1", "echo", "hi")
	if err != nil || !strings.Contains(out, `"id": "t1"`) {
		t.Fatalf("exec json = %q, %v", out, err)
	}
	req := be.execReq
	if req.Target != "h1" || req.Command != "echo hi" || req.Mode != "sync" || len(req.Program) != 0 {
		t.Fatalf("exec request = %+v", req)
	}
	// All flags on one invocation, with stdin and argv.
	code := 7
	be.execTask = &wire.TaskInfo{ID: "t2", Status: "succeeded", ExitCode: &code}
	if _, _, err := covCli2ExecCLI(t, be, "", "exec", "h2", "--port", "2222", "id"); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("exec --port should fail: %v", err)
	}
	if _, _, err := covCli2ExecCLI(t, be, "", "exec", "h2", "--jump", "j1", "id"); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("exec --jump should fail: %v", err)
	}
	out, errOut, err := covCli2ExecCLI(t, be, "piped input", "--output", "text", "exec", "h2", "--user", "bob", "--mode", "async",
		"--cwd", "/tmp", "--timeout", "5", "--input-pattern", "in>", "--complete-pattern", "done", "--interactive",
		"--approval", "ap1", "--idempotency", "key1", "--env", "A=1", "--env", "B=2", "--encoding", "utf-8", "--shell", "/bin/bash",
		"--pty", "--stdin", "--argv", "printf", "%s", "x")
	if err != nil {
		t.Fatalf("exec flags: %v", err)
	}
	if out != "output line\n" {
		t.Fatalf("exec text out = %q", out)
	}
	if !strings.Contains(errOut, "remote exit code: 7 (task t2, status succeeded)") {
		t.Fatalf("exec text stderr = %q", errOut)
	}
	if be.outputSpec.Mode != "full" {
		t.Fatalf("exec output spec = %+v", be.outputSpec)
	}
	req = be.execReq
	if req.Target != "h2" || req.User != "bob" || req.Mode != "async" || req.Cwd != "/tmp" || req.Timeout != 5 ||
		req.InputPattern != "in>" || req.CompletePattern != "done" || !req.Interactive || req.ApprovalID != "ap1" ||
		req.Idempotency != "key1" || req.Encoding != "utf-8" || req.Shell != "/bin/bash" || !req.PTY {
		t.Fatalf("exec flagged request = %+v", req)
	}
	if req.Stdin != "piped input" {
		t.Fatalf("exec stdin = %q", req.Stdin)
	}
	if len(req.Env) != 2 || !strings.Contains(strings.Join(req.Env, ","), "A=1") || !strings.Contains(strings.Join(req.Env, ","), "B=2") {
		t.Fatalf("exec env = %+v", req.Env)
	}
	if len(req.Program) != 3 || req.Program[0] != "printf" || req.Program[2] != "x" || req.Command != "" {
		t.Fatalf("exec program = %+v command=%q", req.Program, req.Command)
	}

	// Quiet mode suppresses stderr but still writes output.
	be.execTask = &wire.TaskInfo{ID: "t2", Status: "succeeded", ExitCode: &code}
	out, errOut, err = covCli2ExecCLI(t, be, "", "--output", "quiet", "exec", "h1", "true")
	if err != nil || out != "output line\n" || errOut != "" {
		t.Fatalf("exec quiet = %q / %q, %v", out, errOut, err)
	}
	// Text output without exit code reports status; existing trailing newline is kept.
	be.execTask = &wire.TaskInfo{ID: "t3", Status: "succeeded"}
	be.outputRes = &wire.TaskOutput{Bytes: []byte("done\n")}
	out, errOut, err = covCli2ExecCLI(t, be, "", "--output", "text", "exec", "h1", "true")
	if err != nil || out != "done\n" || errOut != "task t3: succeeded\n" {
		t.Fatalf("exec text no exit code = %q / %q, %v", out, errOut, err)
	}
	// Empty output prints nothing to stdout.
	be.execTask = &wire.TaskInfo{ID: "t3", Status: "succeeded"}
	be.outputRes = &wire.TaskOutput{}
	if out, _, err := covCli2ExecCLI(t, be, "", "--output", "text", "exec", "h1", "true"); err != nil || out != "" {
		t.Fatalf("exec empty output = %q, %v", out, err)
	}
	be.outputRes = nil
	be.execTask = nil

	// Session shell mode: target is cleared and the command is joined from all args.
	out, _, err = covCli2ExecCLI(t, be, "", "--output", "json", "exec", "--session", "s1", "--", "ls", "-la")
	if err != nil || !strings.Contains(out, `"id": "t1"`) {
		t.Fatalf("exec session = %q, %v", out, err)
	}
	if be.execReq.Session != "s1" || be.execReq.Target != "" || be.execReq.Command != "ls -la" {
		t.Fatalf("exec session request = %+v", be.execReq)
	}

	// Auto mode waits for a running task with the default 30s wait.
	be.execTask = &wire.TaskInfo{ID: "t1", Status: "running"}
	be.waitTask = &wire.TaskInfo{ID: "t1", Status: "succeeded"}
	be.waitCalls = 0
	out, _, err = covCli2ExecCLI(t, be, "", "--output", "json", "exec", "h1", "sleep", "1", "--mode", "auto")
	if err != nil || !strings.Contains(out, `"status": "succeeded"`) {
		t.Fatalf("exec auto wait = %q, %v", out, err)
	}
	if be.waitCalls != 1 || be.waitID != "t1" || be.waitTimeout != 30*time.Second {
		t.Fatalf("exec auto wait call = calls %d id %q timeout %v", be.waitCalls, be.waitID, be.waitTimeout)
	}
	// Explicit wait duration is honoured.
	be.waitCalls = 0
	be.waitTask = nil
	if _, _, err := covCli2ExecCLI(t, be, "", "--output", "json", "exec", "h1", "sleep", "1", "--mode", "auto", "--wait", "50ms"); err != nil {
		t.Fatalf("exec auto wait duration: %v", err)
	}
	if be.waitCalls != 1 || be.waitTimeout != 50*time.Millisecond {
		t.Fatalf("exec wait duration = calls %d timeout %v", be.waitCalls, be.waitTimeout)
	}
	// Timeout during wait is tolerated; the task stays as returned.
	be.waitCalls = 0
	be.execTask = &wire.TaskInfo{ID: "t1", Status: "running"}
	be.waitErr = errcode.New(errcode.CodeCommandTimeout, "timeout")
	out, _, err = covCli2ExecCLI(t, be, "", "--output", "json", "exec", "h1", "sleep", "9", "--mode", "auto")
	if err != nil || !strings.Contains(out, `"status": "running"`) {
		t.Fatalf("exec wait timeout = %q, %v", out, err)
	}
	// Other wait errors propagate.
	be.waitErr = errors.New("wait failed")
	if _, _, err := covCli2ExecCLI(t, be, "", "exec", "h1", "sleep", "9", "--mode", "auto"); err == nil || !strings.Contains(err.Error(), "wait failed") {
		t.Fatalf("exec wait error = %v", err)
	}
	be.waitErr = nil
	be.execTask = nil
	be.waitTask = nil

	// A command is required when there is no session and no additional args.
	if _, _, err := covCli2ExecCLI(t, be, "", "exec", "h1"); err == nil || !strings.Contains(err.Error(), "a command is required") {
		t.Fatalf("exec missing command = %v", err)
	}
	if _, _, err := covCli2ExecCLI(t, be, "", "exec"); err == nil {
		t.Fatalf("exec without args should fail")
	}

	// Human-required and denied task states become CLI errors.
	be.execTask = &wire.TaskInfo{ID: "t5", Status: "waiting_approval"}
	if _, _, err := covCli2ExecCLI(t, be, "", "exec", "h1", "true"); err == nil || !strings.Contains(err.Error(), "waiting_approval") || errcode.Code(err) != errcode.CodeHumanRequired {
		t.Fatalf("exec waiting_approval = %v", err)
	}
	be.execTask = &wire.TaskInfo{ID: "t6", Status: "denied", Error: "policy denied"}
	if _, _, err := covCli2ExecCLI(t, be, "", "exec", "h1", "true"); err == nil || !strings.Contains(err.Error(), "policy denied") || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("exec denied = %v", err)
	}
	be.execTask = nil

	// Backend errors propagate at each stage.
	be.execErr = errors.New("exec backend down")
	if _, _, err := covCli2ExecCLI(t, be, "", "exec", "h1", "true"); err == nil || !strings.Contains(err.Error(), "exec backend down") {
		t.Fatalf("exec error = %v", err)
	}
	be.execErr = nil
	be.outputErr = errors.New("output backend down")
	if _, _, err := covCli2ExecCLI(t, be, "", "--output", "text", "exec", "h1", "true"); err == nil || !strings.Contains(err.Error(), "output backend down") {
		t.Fatalf("exec output error = %v", err)
	}
	be.outputErr = nil
}

func TestCovCli2ConnectAndShellCommands(t *testing.T) {
	be := &covCli2ExecBackend{}
	out, _, err := covCli2ExecCLI(t, be, "", "--output", "json", "connect", "h1", "--user", "bob", "--port", "2222", "--jump", "j1", "--jump", "j2",
		"--profile", "p", "--credential", "c", "--name", "n", "--purpose", "u", "--tmux", "tm", "--pinned", "--ttl", "60", "--approval", "ap", "--non-interactive")
	if err != nil || !strings.Contains(out, `"id": "sess1"`) || !strings.Contains(out, `"status": "ready"`) {
		t.Fatalf("connect = %q, %v", out, err)
	}
	req := be.connectReq
	if req.Spec != "h1" || req.User != "bob" || req.Port != 2222 || len(req.Jump) != 2 || req.Jump[0] != "j1" || req.Jump[1] != "j2" ||
		req.LoginProfile != "p" || req.Credential != "c" || req.Name != "n" || req.Purpose != "u" || req.Tmux != "tm" ||
		!req.Pinned || req.TTLSeconds != 60 || req.ApprovalID != "ap" {
		t.Fatalf("connect request = %+v", req)
	}
	if _, _, err := covCli2ExecCLI(t, be, "", "connect"); err == nil {
		t.Fatalf("connect without target should fail")
	}
	be.connectErr = errors.New("connect failed")
	if _, _, err := covCli2ExecCLI(t, be, "", "connect", "h1"); err == nil || !strings.Contains(err.Error(), "connect failed") {
		t.Fatalf("connect error = %v", err)
	}
	be.connectErr = nil

	// shell connects first, then fails to attach because stdin is not a terminal.
	_, _, err = covCli2ExecCLI(t, be, "", "shell", "h9", "--port", "2200", "--jump", "j1", "--profile", "p", "--credential", "c", "--name", "n", "--tmux", "tm")
	if err == nil || !strings.Contains(err.Error(), "interactive shell requires a terminal") {
		t.Fatalf("shell non-terminal error = %v", err)
	}
	req = be.connectReq
	if req.Spec != "h9" || req.Port != 2200 || len(req.Jump) != 1 || req.Jump[0] != "j1" || req.LoginProfile != "p" ||
		req.Credential != "c" || req.Name != "n" || req.Tmux != "tm" {
		t.Fatalf("shell connect request = %+v", req)
	}
	be.connectErr = errors.New("shell connect failed")
	if _, _, err := covCli2ExecCLI(t, be, "", "shell", "h9"); err == nil || !strings.Contains(err.Error(), "shell connect failed") {
		t.Fatalf("shell connect error = %v", err)
	}
	if _, _, err := covCli2ExecCLI(t, be, "", "shell"); err == nil {
		t.Fatalf("shell without target should fail")
	}
}
