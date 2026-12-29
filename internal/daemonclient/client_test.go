package daemonclient_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mssh/internal/app"
	"mssh/internal/config"
	"mssh/internal/daemon"
	"mssh/internal/daemon/api"
	"mssh/internal/daemonclient"
	"mssh/internal/errcode"
	"mssh/internal/mcpserver"
	"mssh/internal/policy"
	"mssh/internal/sshtest"
	"mssh/internal/vault"
	"mssh/internal/wire"
)

const masterPass = "master-passphrase"

type harness struct {
	dataDir string
	d       *daemon.Daemon
	app     *app.App
	api     *api.API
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
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{
		Hostname: "node",
		Users:    []sshtest.User{{Name: "ops", Password: "ops-pass"}},
		Su: map[string]sshtest.SuProfile{
			"appuser": {Password: "app-secret", Home: filepath.Join(env.Root(), "home", "appuser"), Prompt: "[appuser@node]$ "},
		},
	})
	dataDir, err := os.MkdirTemp("/tmp", "mssh-dc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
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
`, srv.Port()))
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
	h := &harness{dataDir: dataDir, d: d, app: a, api: api.Register(d, a)}
	t.Cleanup(h.api.Close)
	t.Cleanup(func() { _ = d.Stop(context.Background()) })
	if err := d.Start(ctx); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	return h
}

type savedCredential struct {
	ClientID string `json:"client_id"`
	Token    string `json:"token"`
}

func TestDaemonClientRegistersPersistsAndCallsBackend(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	opts := daemonclient.Options{DataDir: h.dataDir, Name: "agent-a", Kind: "mcp", Human: true, Version: "test", Timeout: 3 * time.Second}
	c, err := daemonclient.New(ctx, opts)
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })

	credPath, err := daemonclient.CredentialPath(opts)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(credPath)
	if err != nil {
		t.Fatalf("credential file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("credential mode = %o, want 600", info.Mode().Perm())
	}
	st, err := c.Status(ctx)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if st.Clients != 1 || st.Version != "test" || st.Locked {
		t.Fatalf("status = %+v", st)
	}
	first, err := os.ReadFile(credPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved savedCredential
	if err := json.Unmarshal(first, &saved); err != nil {
		t.Fatal(err)
	}

	// A second process with the same options reuses the stored credential and
	// does not register a new client.
	_ = c.Close()
	c, err = daemonclient.New(ctx, opts)
	if err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	st, err = c.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Clients != 1 {
		t.Fatalf("clients after reconnect = %d, want 1", st.Clients)
	}
	again, err := os.ReadFile(credPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, again) {
		t.Fatalf("credential changed after reconnect")
	}

	hosts, err := c.HostList(ctx)
	if err != nil || len(hosts) != 1 || hosts[0].Name != "node" || hosts[0].Port <= 0 {
		t.Fatalf("hosts = %+v, err = %v", hosts, err)
	}
	creds, err := c.CredentialList(ctx)
	// MCP cannot claim Human by setting the client option. The second
	// reference requires su approval and is not visible to this client.
	if err != nil || len(creds) != 1 || creds[0].Name != "node-pw" || creds[0].Stage != "ssh" {
		t.Fatalf("credentials = %+v, err = %v", creds, err)
	}
	approvals, err := c.ApprovalList(ctx)
	if err != nil || len(approvals) != 0 {
		t.Fatalf("approvals = %+v, err = %v", approvals, err)
	}

	sess, err := c.Connect(ctx, wire.ConnectRequest{Spec: "node", Name: "web", Purpose: "daemonclient test"})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if sess.Client != "agent-a" || sess.Status != "ready" || sess.Host != "node" {
		t.Fatalf("session = %+v", sess)
	}
	// An automation client is never human even if it asked to be (Q151).
	if sess.ControlHuman {
		t.Fatalf("automation session reported ControlHuman")
	}

	task, err := c.Exec(ctx, wire.ExecRequest{Session: sess.ID, Command: "whoami", Mode: "sync"})
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if task.Status != "succeeded" || task.ExitCode == nil || *task.ExitCode != 0 {
		t.Fatalf("task = %+v", task)
	}
	out, err := c.TaskOutput(ctx, task.ID, wire.OutputSpec{Mode: "tail"})
	if err != nil || !out.Done || !bytes.Contains(out.Bytes, []byte("ops")) {
		t.Fatalf("output = %+v, err = %v", out, err)
	}
	got, err := c.TaskGet(ctx, task.ID)
	if err != nil || got.ID != task.ID {
		t.Fatalf("task get = %+v, err = %v", got, err)
	}
	list, err := c.TaskList(ctx, wire.TaskFilter{Client: "agent-a"})
	if err != nil || len(list) != 1 {
		t.Fatalf("task list = %+v, err = %v", list, err)
	}

	screen, err := c.Terminal(ctx, wire.TerminalRequest{SessionID: sess.ID})
	if err != nil || screen.Lease == "" || screen.Holder != "agent-a" {
		t.Fatalf("screen = %+v, err = %v", screen, err)
	}
	afterInput, err := c.TerminalInput(ctx, wire.TerminalRequest{SessionID: sess.ID, Lease: screen.Lease}, []byte("echo client-e2e\n"))
	if err != nil {
		t.Fatalf("terminal input: %v", err)
	}
	afterKey, err := c.TerminalKey(ctx, wire.TerminalRequest{SessionID: sess.ID, Lease: screen.Lease}, "enter")
	if err != nil {
		t.Fatalf("terminal key: %v", err)
	}
	afterResize, err := c.TerminalResize(ctx, wire.TerminalRequest{SessionID: sess.ID, Lease: screen.Lease, Rows: 40, Cols: 120})
	if err != nil {
		t.Fatalf("terminal resize: %v", err)
	}
	if afterResize.Cursor < afterKey.Cursor || afterKey.Cursor < afterInput.Cursor || afterInput.Cursor < screen.Cursor {
		t.Fatalf("cursor did not advance: %d -> %d -> %d -> %d", screen.Cursor, afterInput.Cursor, afterKey.Cursor, afterResize.Cursor)
	}

	// Privileged step by automation requires an approval; the pending id is
	// carried through the transport so the MCP envelope can expose it.
	_, err = c.SessionEnter(ctx, wire.EnterRequest{SessionID: sess.ID, Kind: "su", User: "appuser", Credential: "app-pw"})
	var approvalErr *daemonclient.ApprovalIDError
	if !errors.As(err, &approvalErr) {
		t.Fatalf("session.enter error = %v, want ApprovalIDError", err)
	}
	if errcode.Code(err) != errcode.CodeApprovalRequired || approvalErr.ID == "" || approvalErr.ApprovalID() != approvalErr.ID {
		t.Fatalf("approval error = %v (id %q)", err, approvalErr.ID)
	}
	item, err := c.ApprovalGet(ctx, approvalErr.ID)
	if err != nil || item.ID != approvalErr.ID || item.Requester != "agent-a" || item.Action != "privilege.su" {
		t.Fatalf("approval = %+v, err = %v", item, err)
	}

	// Errors keep their stable code across the transport.
	_, err = c.SessionGet(ctx, "s-missing")
	if errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("session.get missing code = %q, want NOT_FOUND (err %v)", errcode.Code(err), err)
	}
	unknown := &struct{}{}
	if err := c.Call(ctx, "no.such.method", nil, &unknown); errcode.Code(err) == "" {
		t.Fatalf("unknown method error = %v, want coded error", err)
	}

	// Human-only methods refuse the automation client and work for a person.
	human, err := daemonclient.New(ctx, daemonclient.Options{DataDir: h.dataDir, Name: "tester", Kind: "cli", Human: true, Version: "test", Timeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("human client: %v", err)
	}
	t.Cleanup(func() { _ = human.Close() })
	if err := c.Unlock(ctx, wire.UnlockRequest{Passphrase: masterPass}); err == nil {
		t.Fatalf("automation unlock succeeded")
	}
	if err := human.Lock(ctx, "idle"); err != nil {
		t.Fatalf("lock: %v", err)
	}
	if st, err := c.Status(ctx); err != nil || !st.Locked {
		t.Fatalf("status after lock = %+v, err = %v", st, err)
	}
	if err := human.Unlock(ctx, wire.UnlockRequest{Passphrase: masterPass}); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	if st, err := c.Status(ctx); err != nil || st.Locked {
		t.Fatalf("status after unlock = %+v, err = %v", st, err)
	}

	// Events page exposes the task lifecycle.
	page, err := c.Events(ctx, "", 500)
	if err != nil || len(page.Events) == 0 || page.Cursor == "" {
		t.Fatalf("events = %+v, err = %v", page, err)
	}
	sawStarted, sawCompleted := false, false
	for _, ev := range page.Events {
		if ev.Kind == "task.started" {
			sawStarted = true
		}
		if ev.Kind == "task.completed" {
			sawCompleted = true
		}
	}
	if !sawStarted || !sawCompleted {
		t.Fatalf("task lifecycle events missing: started=%v completed=%v", sawStarted, sawCompleted)
	}

	// The MCP server speaks to the same daemon through this backend.
	srv, err := mcpserver.New(mcpserver.Options{Backend: c, Preset: mcpserver.PresetFull, Version: "test"})
	if err != nil {
		t.Fatalf("mcp server: %v", err)
	}
	ct, stT := mcp.NewInMemoryTransports()
	ss, err := srv.SDKServer().Connect(ctx, stT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "dc-test", Version: "1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "mssh_exec", Arguments: map[string]any{
		"session_id": sess.ID, "command": "whoami", "mode": "sync",
	}})
	if err != nil {
		t.Fatalf("mcp exec: %v", err)
	}
	if res.IsError {
		raw, _ := json.Marshal(res.StructuredContent)
		t.Fatalf("mcp exec returned error: %s", raw)
	}
	sc, _ := res.StructuredContent.(map[string]any)
	if sc["ok"] != true {
		t.Fatalf("mcp exec result = %s", sc)
	}

	// Revoking the client is not undone by a reconnect: the stored token is
	// rejected and the user must remove the credential file explicitly.
	var revoked struct{}
	if err := human.Call(ctx, "client.revoke", map[string]any{"id": saved.ClientID}, &revoked); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	_ = c.Close()
	if _, err := daemonclient.New(ctx, opts); errcode.Code(err) != errcode.CodeAuthFailed {
		t.Fatalf("reconnect after revoke code = %q, want AUTH_FAILED (err %v)", errcode.Code(err), err)
	}
}
