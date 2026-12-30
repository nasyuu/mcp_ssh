package api_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/config"
	"mssh/internal/daemon"
	"mssh/internal/daemon/api"
	"mssh/internal/errcode"
	"mssh/internal/ipc"
	"mssh/internal/policy"
	"mssh/internal/sshtest"
	"mssh/internal/vault"
	"mssh/internal/wire"
)

const masterPass = "master-passphrase"

// harness is a daemon backed by a real application core and a stub SSH host.
type harness struct {
	d     *daemon.Daemon
	app   *app.App
	api   *api.API
	cli   *ipc.Client // human client "tester"
	mcp   *ipc.Client // automation client "agent-a"
	cliID string
	cliTk string
	mcpID string
	mcpTk string
	root  string
}

func shortDataDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "mssh-api-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func seedVault(t *testing.T, dataDir string) {
	t.Helper()
	ctx := context.Background()
	st, err := vault.Open(ctx, dataDir, vault.BackendFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Unlock(ctx, []byte(masterPass)); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []struct {
		name, target, user, stage, secret string
	}{
		{"node-pw", "node", "ops", "ssh", "ops-pass"},
		{"app-pw", "node", "appuser", "su", "app-secret"},
	} {
		if err := st.Put(ctx, vault.Ref{Name: ref.name, Kind: vault.KindPassword, Target: ref.target, User: ref.user, Stage: ref.stage}, []byte(ref.secret)); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func startHarness(t *testing.T) *harness {
	t.Helper()
	return startHarnessWithPolicy(t, "")
}

func startHarnessWithPolicy(t *testing.T, extra string) *harness {
	t.Helper()
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{
		Hostname: "node",
		Users:    []sshtest.User{{Name: "ops", Password: "ops-pass"}},
		Su: map[string]sshtest.SuProfile{
			"appuser": {Password: "app-secret", Home: filepath.Join(env.Root(), "home", "appuser"), Prompt: "[appuser@node]$ "},
		},
	})
	dataDir := shortDataDir(t)
	writeFile(t, dataDir, "config.yaml", fmt.Sprintf(`
version: 1
mode: operations
credential_store:
  backend: file
hosts:
  - name: node
    address: 127.0.0.1
    port: %d
    user: ops
    credentials:
      password: node-pw
login_profiles:
  - name: app
    steps:
      - action: su
        user: appuser
        credential: app-pw
`, srv.Port())+extra)
	writeFile(t, dataDir, "known_hosts", strings.Join(env.KnownHostsLines(), "\n")+"\n")
	seedVault(t, dataDir)
	loader := config.NewLoader(config.LoaderOptions{DataDir: dataDir})
	cfg, err := config.NewManager(config.ManagerOptions{Loader: loader})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	ctx := context.Background()
	a, err := app.Open(ctx, app.Options{DataDir: dataDir, Config: cfg})
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	// Humans confirm their own ASK decisions interactively (Q124).
	a.SetConfirmHuman(func(_ context.Context, c policy.ClientInfo, _ app.Subject) (bool, error) { return c.Human, nil })

	d, err := daemon.New(daemon.Options{VerifyHuman: func(context.Context, string, bool) bool { return true },
		DataDir:   dataDir,
		Version:   "test",
		Clients:   daemon.NewMemoryClientStore(),
		Approvals: a.Approvals(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{d: d, app: a, api: api.Register(d, a), root: env.Root()}
	t.Cleanup(h.api.Close)
	t.Cleanup(func() { _ = d.Stop(context.Background()) })
	if err := d.Start(ctx); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	h.cliID, h.cliTk = register(t, d.Addr(), "tester", "cli", true)
	h.mcpID, h.mcpTk = register(t, d.Addr(), "agent-a", "mcp", true)
	h.cli = mustDial(t, d.Addr(), h.cliID, h.cliTk)
	h.mcp = mustDial(t, d.Addr(), h.mcpID, h.mcpTk)
	return h
}

func register(t *testing.T, addr, name, kind string, human bool) (id, token string) {
	t.Helper()
	c, err := ipc.Dial(context.Background(), addr, ipc.Hello{Protocol: ipc.ProtocolVersion, ClientVersion: "test"}, ipc.DialOptions{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("control dial: %v", err)
	}
	defer func() { _ = c.Close() }()
	var res struct {
		ClientID string `json:"client_id"`
		Token    string `json:"token"`
	}
	if err := c.Call(context.Background(), "client.register", map[string]any{"name": name, "kind": kind, "human": human}, &res); err != nil {
		t.Fatalf("register %s: %v", name, err)
	}
	return res.ClientID, res.Token
}

func mustDial(t *testing.T, addr, id, token string) *ipc.Client {
	t.Helper()
	c, err := ipc.Dial(context.Background(), addr, ipc.Hello{Protocol: ipc.ProtocolVersion, ClientVersion: "test", ClientID: id, Token: token}, ipc.DialOptions{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("dial %s: %v", id, err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

//nolint:revive // test helpers keep *testing.T first.
func call(t *testing.T, c *ipc.Client, ctx context.Context, method string, params, result any) error {
	t.Helper()
	return c.Call(ctx, method, params, result)
}

//nolint:revive // test helpers keep *testing.T first.
func mustCall(t *testing.T, c *ipc.Client, ctx context.Context, method string, params, result any) {
	t.Helper()
	if err := call(t, c, ctx, method, params, result); err != nil {
		t.Fatalf("%s: %v", method, err)
	}
}

// wantCode asserts that err carries the given stable code.
func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error %s, got nil", code)
	}
	var ie *ipc.Error
	if !errors.As(err, &ie) {
		t.Fatalf("expected *ipc.Error, got %T: %v", err, err)
	}
	if ie.Code != code {
		t.Fatalf("code = %q, want %q (%v)", ie.Code, code, err)
	}
}

func TestSessionTaskAndHandoverFlow(t *testing.T) {
	h := startHarnessWithPolicy(t, `
policies:
  - name: allow-agent-a-takeover
    effect: allow
    match:
      actions: [session.takeover]
`)
	ctx := context.Background()

	var st wire.DaemonStatus
	mustCall(t, h.cli, ctx, "daemon.status", nil, &st)
	if st.PID != os.Getpid() || st.Locked || st.Mode != "operations" || st.Version != "test" || st.InstanceID == "" || st.Clients != 2 {
		t.Fatalf("status = %+v", st)
	}

	var hosts []wire.HostInfo
	mustCall(t, h.cli, ctx, "host.list", nil, &hosts)
	if len(hosts) != 1 || hosts[0].Name != "node" || hosts[0].Address != "127.0.0.1" || hosts[0].Port == 0 || hosts[0].User != "ops" || hosts[0].Temporary {
		t.Fatalf("hosts = %+v", hosts)
	}

	// Credential metadata only: references, never secrets (Q14).
	var creds []wire.CredentialInfo
	mustCall(t, h.cli, ctx, "credential.list", nil, &creds)
	if len(creds) != 2 || creds[0].Name != "app-pw" || creds[0].Kind != "password" || creds[0].User != "appuser" || creds[1].Name != "node-pw" || creds[1].Kind != "password" || creds[1].User != "ops" {
		t.Fatalf("credential list = %+v", creds)
	}

	// Open a session as the human client.
	var sess wire.SessionInfo
	mustCall(t, h.cli, ctx, "session.open", wire.ConnectRequest{Spec: "node", Name: "web", Purpose: "deploy check"}, &sess)
	if sess.ID == "" || sess.Host != "node" || sess.Client != "tester" || sess.Status != "ready" || len(sess.Layers) != 1 || sess.Layers[0].User != "ops" {
		t.Fatalf("session = %+v", sess)
	}

	var got wire.SessionInfo
	mustCall(t, h.cli, ctx, "session.get", map[string]any{"session_id": sess.ID}, &got)
	if got.ID != sess.ID || got.Name != "web" || got.CanWrite || got.Control != "" {
		t.Fatalf("session.get = %+v", got)
	}

	var list []wire.SessionInfo
	mustCall(t, h.mcp, ctx, "session.list", wire.SessionFilter{Host: "node"}, &list)
	if len(list) != 0 {
		t.Fatalf("cross-agent session.list must be isolated, got %+v", list)
	}
	mustCall(t, h.cli, ctx, "session.list", wire.SessionFilter{Host: "node"}, &list)
	if len(list) != 1 || list[0].ID != sess.ID {
		t.Fatalf("session.list = %+v", list)
	}
	mustCall(t, h.cli, ctx, "session.list", wire.SessionFilter{Status: "closed"}, &list)
	if len(list) != 0 {
		t.Fatalf("closed filter = %+v", list)
	}

	// The first terminal call attaches as the writer and obtains a lease.
	var screen wire.TerminalScreen
	mustCall(t, h.cli, ctx, "terminal.screen", wire.TerminalRequest{SessionID: sess.ID}, &screen)
	if screen.Lease == "" || screen.Holder != "tester" || screen.Waiting {
		t.Fatalf("screen = %+v", screen)
	}
	cursor := screen.Cursor

	mustCall(t, h.cli, ctx, "terminal.input", map[string]any{"session_id": sess.ID, "lease": screen.Lease, "data": "echo hi\n"}, &screen)
	if screen.Cursor < cursor {
		t.Fatalf("cursor went backwards: %d < %d", screen.Cursor, cursor)
	}
	screen = pollScreen(t, h.cli, ctx, sess.ID, cursor, "hi")
	if !strings.Contains(string(screen.Bytes), "echo hi") {
		t.Fatalf("terminal echo missing: %q", screen.Bytes)
	}

	// Input without the lease is refused, with a stale one is a takeover.
	wantCode(t, call(t, h.cli, ctx, "terminal.input", map[string]any{"session_id": sess.ID, "data": "ls\n"}, &screen), errcode.CodePermissionDenied)
	wantCode(t, call(t, h.cli, ctx, "terminal.input", map[string]any{"session_id": sess.ID, "lease": "0", "data": "ls\n"}, &screen), errcode.CodeSessionTakenOver)
	wantCode(t, call(t, h.mcp, ctx, "terminal.input", map[string]any{"session_id": sess.ID, "lease": screen.Lease, "data": "ls\n"}, &screen), errcode.CodePermissionDenied)

	// Resize is a writer-only operation.
	mustCall(t, h.cli, ctx, "terminal.resize", wire.TerminalRequest{SessionID: sess.ID, Lease: screen.Lease, Rows: 40, Cols: 120}, &screen)
	wantCode(t, call(t, h.mcp, ctx, "terminal.resize", wire.TerminalRequest{SessionID: sess.ID, Rows: 40, Cols: 120}, &screen), errcode.CodePermissionDenied)

	// Key names map to control bytes.
	mustCall(t, h.cli, ctx, "terminal.key", map[string]any{"session_id": sess.ID, "lease": screen.Lease, "key": "enter"}, &screen)

	// Synchronous task on the session shell.
	var task wire.TaskInfo
	mustCall(t, h.cli, ctx, "task.exec", wire.ExecRequest{Session: sess.ID, Command: "whoami", Mode: "sync"}, &task)
	if task.ID == "" || task.Client != "tester" || task.Status != "succeeded" || task.Backend != "shell" || task.ExitCode == nil || *task.ExitCode != 0 {
		t.Fatalf("task = %+v", task)
	}
	var out wire.TaskOutput
	mustCall(t, h.cli, ctx, "task.output", map[string]any{"task_id": task.ID, "spec": wire.OutputSpec{Mode: "tail"}}, &out)
	if !out.Done || !strings.Contains(string(out.Bytes), "ops") {
		t.Fatalf("task output = %q done=%v", out.Bytes, out.Done)
	}
	var one wire.TaskInfo
	mustCall(t, h.cli, ctx, "task.get", map[string]any{"task_id": task.ID}, &one)
	if one.ID != task.ID {
		t.Fatalf("task.get = %+v", one)
	}
	mustCall(t, h.cli, ctx, "task.wait", map[string]any{"task_id": task.ID, "timeout_seconds": 1}, &one)
	if one.Status != "succeeded" {
		t.Fatalf("task.wait = %+v", one)
	}
	var tasks []wire.TaskInfo
	mustCall(t, h.cli, ctx, "task.list", wire.TaskFilter{Status: "succeeded"}, &tasks)
	if len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatalf("cli task.list = %+v", tasks)
	}
	// Cross-client isolation (Q33): mcp cannot list, get, read, wait or cancel cli's task.
	mustCall(t, h.mcp, ctx, "task.list", wire.TaskFilter{Status: "succeeded"}, &tasks)
	if len(tasks) != 0 {
		t.Fatalf("mcp must not list cli task: %+v", tasks)
	}
	wantCode(t, call(t, h.mcp, ctx, "task.get", map[string]any{"task_id": task.ID}, &one), errcode.CodePermissionDenied)
	wantCode(t, call(t, h.mcp, ctx, "task.output", map[string]any{"task_id": task.ID, "spec": wire.OutputSpec{Mode: "tail"}}, &out), errcode.CodePermissionDenied)
	wantCode(t, call(t, h.mcp, ctx, "task.wait", map[string]any{"task_id": task.ID, "timeout_seconds": 1}, &one), errcode.CodePermissionDenied)
	wantCode(t, call(t, h.mcp, ctx, "task.cancel", wire.CancelRequest{TaskID: task.ID}, &one), errcode.CodePermissionDenied)
	// Idempotency domain isolation (Q55): reusing cli's key from mcp must not return cli's task.
	var ctask, mtask wire.TaskInfo
	mustCall(t, h.cli, ctx, "task.exec", wire.ExecRequest{Target: "node", Command: "echo idem", Mode: "sync", Idempotency: "shared-idem-key"}, &ctask)
	mustCall(t, h.mcp, ctx, "task.exec", wire.ExecRequest{Target: "node", Command: "echo idem", Mode: "sync", Idempotency: "shared-idem-key"}, &mtask)
	if mtask.ID == ctask.ID {
		t.Fatalf("idempotency key leaked across clients: both returned %s", mtask.ID)
	}
	wantCode(t, call(t, h.cli, ctx, "task.get", map[string]any{"task_id": "t-missing"}, &one), errcode.CodeNotFound)
	wantCode(t, call(t, h.cli, ctx, "task.cancel", wire.CancelRequest{TaskID: task.ID}, &one), errcode.CodeInvalidArgument)

	// Interactive task: the prompt makes it wait for input (Q41/Q42), the
	// reply resumes it, and a secret value is redacted from task output.
	var itask wire.TaskInfo
	mustCall(t, h.cli, ctx, "task.exec", wire.ExecRequest{
		Session: sess.ID, Command: "printf 'Secret: '; read x; echo ok-$x", Mode: "async",
		InputPattern: `Secret: `, Interactive: true,
	}, &itask)
	inputDeadline := time.Now().Add(15 * time.Second)
	for {
		mustCall(t, h.cli, ctx, "task.get", map[string]any{"task_id": itask.ID}, &one)
		if one.Status == "waiting_input" {
			break
		}
		if time.Now().After(inputDeadline) {
			t.Fatalf("task did not wait for input: %+v", one)
		}
		time.Sleep(10 * time.Millisecond)
	}
	wantCode(t, call(t, h.mcp, ctx, "task.input", wire.TaskInputRequest{TaskID: itask.ID}, &one), errcode.CodeInvalidArgument)
	mustCall(t, h.cli, ctx, "task.input", wire.TaskInputRequest{TaskID: itask.ID, Input: "hunter2\n", Secret: true}, &one)
	inputDeadline = time.Now().Add(15 * time.Second)
	for {
		mustCall(t, h.cli, ctx, "task.get", map[string]any{"task_id": itask.ID}, &one)
		if one.Status == "succeeded" || one.Status == "failed" || one.Status == "unknown" {
			break
		}
		if time.Now().After(inputDeadline) {
			t.Fatalf("task did not finish after input: %+v", one)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if one.Status != "succeeded" || one.CompletedBy != "exit" {
		t.Fatalf("interactive task = %+v", one)
	}
	var iout wire.TaskOutput
	mustCall(t, h.cli, ctx, "task.output", map[string]any{"task_id": itask.ID, "spec": wire.OutputSpec{Mode: "full"}}, &iout)
	if !strings.Contains(string(iout.Bytes), "ok-[input hidden]") || strings.Contains(string(iout.Bytes), "hunter2") {
		t.Fatalf("interactive output = %q", iout.Bytes)
	}
	wantCode(t, call(t, h.cli, ctx, "task.input", wire.TaskInputRequest{TaskID: itask.ID, Input: "late\n"}, &one), errcode.CodeInvalidArgument)
	wantCode(t, call(t, h.cli, ctx, "task.input", wire.TaskInputRequest{TaskID: "t-missing", Input: "x"}, &one), errcode.CodeNotFound)

	// An agent cannot act on another client's session.
	wantCode(t, call(t, h.mcp, ctx, "session.enter", wire.EnterRequest{SessionID: sess.ID, Kind: "su", User: "appuser"}, &got), errcode.CodePermissionDenied)
	wantCode(t, call(t, h.mcp, ctx, "session.exit", map[string]any{"session_id": sess.ID}, &got), errcode.CodePermissionDenied)
	wantCode(t, call(t, h.mcp, ctx, "session.close", map[string]any{"session_id": sess.ID}, nil), errcode.CodePermissionDenied)

	// The human enters the su layer (confirmed interactively) and leaves it.
	mustCall(t, h.cli, ctx, "session.enter", wire.EnterRequest{SessionID: sess.ID, Kind: "su", User: "appuser", Credential: "app-pw"}, &got)
	if len(got.Layers) != 2 || got.Layers[1].User != "appuser" || got.Layers[1].Kind != "su" || !got.Layers[1].IdentityKnown {
		t.Fatalf("layers = %+v", got.Layers)
	}
	mustCall(t, h.cli, ctx, "session.exit", map[string]any{"session_id": sess.ID}, &got)
	if len(got.Layers) != 1 {
		t.Fatalf("layers after exit = %+v", got.Layers)
	}
	wantCode(t, call(t, h.cli, ctx, "session.exit", map[string]any{"session_id": sess.ID}, &got), errcode.CodeInvalidArgument)

	// The approvals queue stayed empty: the human confirmed inline.
	var approvals []wire.ApprovalInfo
	mustCall(t, h.cli, ctx, "approval.list", nil, &approvals)
	if len(approvals) != 0 {
		t.Fatalf("approvals = %+v", approvals)
	}
	var item wire.ApprovalInfo
	wantCode(t, call(t, h.cli, ctx, "approval.get", map[string]any{"id": "ap-missing"}, &item), errcode.CodeNotFound)

	// Cross-agent isolation (Q34): an agent can neither read nor write
	// another client's terminal, but may queue a control request (Q31).
	var view wire.TerminalScreen
	wantCode(t, call(t, h.mcp, ctx, "terminal.screen", wire.TerminalRequest{SessionID: sess.ID}, &view), errcode.CodePermissionDenied)

	var req wire.ControlRequestInfo
	mustCall(t, h.mcp, ctx, "handover.request", wire.HandoverRequest{SessionID: sess.ID, Reason: "run checks"}, &req)
	if req.ID == "" || req.Status != "pending" || req.Requester != "agent-a" || req.Mode != "queue" {
		t.Fatalf("request = %+v", req)
	}
	wantCode(t, call(t, h.mcp, ctx, "terminal.screen", wire.TerminalRequest{SessionID: sess.ID}, &view), errcode.CodePermissionDenied)
	var reqs []wire.ControlRequestInfo
	mustCall(t, h.cli, ctx, "handover.status", map[string]any{"session_id": sess.ID}, &reqs)
	if len(reqs) != 1 || reqs[0].ID != req.ID || reqs[0].Status != "pending" {
		t.Fatalf("requests = %+v", reqs)
	}
	mustCall(t, h.cli, ctx, "session.get", map[string]any{"session_id": sess.ID}, &got)
	if len(got.Pending) != 1 || got.Pending[0] != "agent-a" {
		t.Fatalf("pending = %+v", got.Pending)
	}

	// Releasing control grants the queued request; ownership moves with it.
	mustCall(t, h.cli, ctx, "session.release", map[string]any{"session_id": sess.ID}, &got)
	if got.Control != "agent-a" || got.ControlHuman || got.Client != "agent-a" || got.CanWrite {
		t.Fatalf("released = %+v", got)
	}
	mustCall(t, h.cli, ctx, "handover.status", map[string]any{"session_id": sess.ID}, &reqs)
	if len(reqs) != 1 || reqs[0].Status != "granted" {
		t.Fatalf("requests after release = %+v", reqs)
	}
	wantCode(t, call(t, h.cli, ctx, "session.release", map[string]any{"session_id": sess.ID}, &got), errcode.CodePermissionDenied)

	// The human is now an observer and its old lease no longer works.
	mustCall(t, h.cli, ctx, "terminal.screen", wire.TerminalRequest{SessionID: sess.ID}, &screen)
	if screen.Lease != "" || screen.Holder != "agent-a" || screen.Waiting {
		t.Fatalf("human screen after release = %+v", screen)
	}
	wantCode(t, call(t, h.cli, ctx, "terminal.input", map[string]any{"session_id": sess.ID, "lease": "7", "data": "ls\n"}, &screen), errcode.CodePermissionDenied)
	wantCode(t, call(t, h.cli, ctx, "terminal.input", map[string]any{"session_id": sess.ID, "lease": screen.Lease, "data": "ls\n"}, &screen), errcode.CodePermissionDenied)

	// The agent takes over the terminal.
	mustCall(t, h.mcp, ctx, "terminal.screen", wire.TerminalRequest{SessionID: sess.ID}, &view)
	if view.Lease == "" || view.Holder != "agent-a" || view.Waiting {
		t.Fatalf("agent screen = %+v", view)
	}
	mustCall(t, h.mcp, ctx, "terminal.input", map[string]any{"session_id": sess.ID, "lease": view.Lease, "data_base64": "dW5hbWUgLW4K"}, &view)
	cursor = view.Cursor
	view = pollScreen(t, h.mcp, ctx, sess.ID, cursor, "node")
	if !strings.Contains(string(view.Bytes), "node") {
		t.Fatalf("agent output = %q", view.Bytes)
	}

	wantCode(t, call(t, h.mcp, ctx, "handover.request", wire.HandoverRequest{SessionID: sess.ID, Mode: "force"}, &req), errcode.CodePermissionDenied)
	mustCall(t, h.cli, ctx, "handover.request", wire.HandoverRequest{SessionID: sess.ID, Mode: "queue"}, &req)
	if req.Status != "pending" {
		t.Fatalf("queue preempted holder: %+v", req)
	}
	// A human may force the agent out (Q30).
	mustCall(t, h.cli, ctx, "handover.request", wire.HandoverRequest{SessionID: sess.ID, Mode: "force", Reason: "take back"}, &req)
	if req.Status != "granted" || req.Mode != "force" || req.Requester != "tester" {
		t.Fatalf("forced request = %+v", req)
	}
	wantCode(t, call(t, h.mcp, ctx, "terminal.input", map[string]any{"session_id": sess.ID, "lease": view.Lease, "data": "ls\n"}, &view), errcode.CodeSessionTakenOver)

	// Events: the task lifecycle is visible through the journal.
	var page wire.EventPage
	deadline := time.Now().Add(5 * time.Second)
	kinds := map[string]bool{}
	for len(kinds) == 0 && time.Now().Before(deadline) {
		mustCall(t, h.cli, ctx, "events", map[string]any{"limit": 500}, &page)
		for _, e := range page.Events {
			if strings.HasPrefix(e.Stream, "task:") {
				kinds[e.Kind] = true
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !kinds["task.started"] || !kinds["task.completed"] {
		t.Fatalf("task events missing: %v", kinds)
	}
	if page.Cursor == "" {
		t.Fatalf("cursor missing")
	}
	var next wire.EventPage
	mustCall(t, h.cli, ctx, "events", map[string]any{"cursor": page.Cursor, "limit": 10}, &next)
	if len(next.Events) != 0 || next.Cursor != page.Cursor {
		t.Fatalf("page after cursor = %+v", next)
	}
	wantCode(t, call(t, h.cli, ctx, "events", map[string]any{"cursor": "bogus"}, &next), errcode.CodeInvalidArgument)

	// Errors keep their stable code; the message never carries secrets.
	wantCode(t, call(t, h.cli, ctx, "session.get", map[string]any{"session_id": "s-missing"}, &got), errcode.CodeNotFound)
	wantCode(t, call(t, h.cli, ctx, "terminal.screen", wire.TerminalRequest{SessionID: "s-missing"}, &screen), errcode.CodeNotFound)
	wantCode(t, call(t, h.cli, ctx, "session.open", wire.ConnectRequest{Spec: "ghost"}, &got), errcode.CodeHostNotFound)
	wantCode(t, call(t, h.cli, ctx, "task.exec", wire.ExecRequest{Command: "id", Mode: "bogus"}, &task), errcode.CodeInvalidArgument)
	var ie *ipc.Error
	err := call(t, h.cli, ctx, "session.open", wire.ConnectRequest{Spec: "node", Credential: "not-assigned"}, &got)
	if !errors.As(err, &ie) || ie.Code != errcode.CodePermissionDenied || strings.Contains(ie.Message, "ops-pass") {
		t.Fatalf("credential error = %v", err)
	}

	// Lock and unlock are human-only operator controls (SEC-7).
	wantCode(t, call(t, h.mcp, ctx, "daemon.lock", map[string]any{"reason": "idle"}, nil), ipc.CodeUnauthorized)
	mustCall(t, h.cli, ctx, "daemon.lock", map[string]any{"reason": "idle"}, nil)
	mustCall(t, h.cli, ctx, "daemon.status", nil, &st)
	if !st.Locked {
		t.Fatalf("store must be locked")
	}
	wantCode(t, call(t, h.mcp, ctx, "daemon.unlock", wire.UnlockRequest{Passphrase: masterPass}, nil), ipc.CodeUnauthorized)
	wantCode(t, call(t, h.cli, ctx, "daemon.unlock", wire.UnlockRequest{Passphrase: "wrong"}, nil), errcode.CodeAuthFailed)
	mustCall(t, h.cli, ctx, "daemon.unlock", wire.UnlockRequest{Passphrase: masterPass}, nil)
	mustCall(t, h.cli, ctx, "daemon.status", nil, &st)
	if st.Locked {
		t.Fatalf("store still locked")
	}

	// Close the session.
	mustCall(t, h.cli, ctx, "session.close", map[string]any{"session_id": sess.ID}, nil)
	wantCode(t, call(t, h.cli, ctx, "terminal.screen", wire.TerminalRequest{SessionID: sess.ID}, &screen), errcode.CodeNotFound)
	mustCall(t, h.cli, ctx, "daemon.status", nil, &st)
	if st.Sessions != 0 {
		t.Fatalf("sessions after close = %d", st.Sessions)
	}
}

// pollScreen reads the terminal until want appears in the new output.
//
//nolint:revive // test helpers keep *testing.T first.
func pollScreen(t *testing.T, c *ipc.Client, ctx context.Context, id string, since uint64, want string) wire.TerminalScreen {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var s wire.TerminalScreen
		mustCall(t, c, ctx, "terminal.screen", wire.TerminalRequest{SessionID: id, Since: since}, &s)
		if strings.Contains(string(s.Bytes), want) {
			return s
		}
		if time.Now().After(deadline) {
			t.Fatalf("terminal never showed %q: %q", want, s.Bytes)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestSessionsSurviveReconnectAndLeaseIsRenewed(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()

	var sess wire.SessionInfo
	mustCall(t, h.cli, ctx, "session.open", wire.ConnectRequest{Spec: "node", Name: "ops"}, &sess)
	var screen wire.TerminalScreen
	mustCall(t, h.cli, ctx, "terminal.screen", wire.TerminalRequest{SessionID: sess.ID}, &screen)
	lease := screen.Lease

	// A second connection of the same client shares the holder name and
	// therefore renews the same lease epoch.
	second := mustDial(t, h.d.Addr(), h.cliID, h.cliTk)
	mustCall(t, second, ctx, "terminal.screen", wire.TerminalRequest{SessionID: sess.ID}, &screen)
	if screen.Lease != lease {
		t.Fatalf("lease epoch changed on renew: %q -> %q", lease, screen.Lease)
	}

	// The first connection writes with the shared lease.
	mustCall(t, h.cli, ctx, "terminal.input", map[string]any{"session_id": sess.ID, "lease": lease, "data": "true\n"}, &screen)

	// Unknown methods and malformed parameters are transport errors.
	wantCode(t, call(t, h.cli, ctx, "no.such.method", nil, &screen), ipc.CodeMethodNotFound)
	wantCode(t, call(t, h.cli, ctx, "session.get", map[string]any{"id": sess.ID}, &screen), ipc.CodeInvalidParams)

	// Closing the connection ends its attachments; the session lives on.
	_ = second.Close()
	time.Sleep(100 * time.Millisecond)
	mustCall(t, h.cli, ctx, "session.get", map[string]any{"session_id": sess.ID}, &sess)
	if sess.Status != "ready" {
		t.Fatalf("session status = %s", sess.Status)
	}
}

func TestAgentSessionRequiresApprovalForPrivilegeChange(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()

	var sess wire.SessionInfo
	mustCall(t, h.mcp, ctx, "session.open", wire.ConnectRequest{Spec: "node", Name: "agent"}, &sess)
	if sess.Client != "agent-a" || sess.ControlHuman {
		t.Fatalf("session = %+v", sess)
	}
	var got wire.SessionInfo
	err := call(t, h.mcp, ctx, "session.enter", wire.EnterRequest{SessionID: sess.ID, Kind: "su", User: "appuser", Credential: "app-pw"}, &got)
	wantCode(t, err, errcode.CodeApprovalRequired)
	var ie *ipc.Error
	if !errors.As(err, &ie) {
		t.Fatalf("error type %T", err)
	}
	data, _ := ie.Data.(map[string]any)
	approvalID, _ := data["approval_id"].(string)
	if approvalID == "" {
		t.Fatalf("approval id missing from %v", ie.Data)
	}
	var approvals []wire.ApprovalInfo
	mustCall(t, h.cli, ctx, "approval.list", nil, &approvals)
	if len(approvals) != 1 || approvals[0].ID != approvalID || approvals[0].Requester != "agent-a" || approvals[0].Action != "privilege.su" {
		t.Fatalf("approvals = %+v", approvals)
	}
	var fetched wire.ApprovalInfo
	mustCall(t, h.cli, ctx, "approval.get", map[string]any{"id": approvalID}, &fetched)
	if fetched.ID != approvalID || fetched.Action != "privilege.su" {
		t.Fatalf("approval.get = %+v", fetched)
	}
}

func TestHostListUsesConfigPort(t *testing.T) {
	h := startHarness(t)
	var hosts []wire.HostInfo
	mustCall(t, h.cli, context.Background(), "host.list", nil, &hosts)
	if len(hosts) != 1 {
		t.Fatalf("hosts = %+v", hosts)
	}
	port, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(hosts[0].Port)))
	if err != nil || port <= 0 {
		t.Fatalf("port = %d %v", hosts[0].Port, err)
	}
}

func TestInventoryAccess(t *testing.T) {
	h := startHarnessWithPolicy(t, `
policies:
  - name: hide
    effect: deny
    match:
      actions: [host.read]
      hosts: [node]
      kinds: [mcp]
`)
	var hidden, visible []wire.HostInfo
	mustCall(t, h.mcp, t.Context(), "host.list", nil, &hidden)
	mustCall(t, h.cli, t.Context(), "host.list", nil, &visible)
	if len(hidden) != 0 || len(visible) != 1 {
		t.Fatalf("host counts MCP=%d CLI=%d", len(hidden), len(visible))
	}
}

func TestCredentialInventory(t *testing.T) {
	for _, tc := range []struct {
		name, rule string
		want       int
	}{
		{"allowed", "", 1},
		{"hidden-host", "actions: [host.read]", 0},
		{"hidden-reference", "actions: [session.open]\n      credentials: [\"password:node-pw\"]", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extra := ""
			if tc.rule != "" {
				extra = "policies:\n  - name: restricted\n    effect: deny\n    match:\n      kinds: [mcp]\n      " + tc.rule + "\n"
			}
			h := startHarnessWithPolicy(t, extra)
			var refs []wire.CredentialInfo
			mustCall(t, h.mcp, t.Context(), "credential.list", nil, &refs)
			if len(refs) != tc.want || len(refs) > 0 && refs[0].Name != "node-pw" {
				t.Fatalf("expected %d visible references, got %d", tc.want, len(refs))
			}
			if err := h.app.Lock("manual"); err != nil {
				t.Fatal(err)
			}
			wantCode(t, call(t, h.mcp, t.Context(), "credential.list", nil, &refs), errcode.CodeCredentialLocked)
		})
	}
}
