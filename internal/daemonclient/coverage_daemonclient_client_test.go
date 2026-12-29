package daemonclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/ipc"
	"mssh/internal/wire"
)

func TestCoverageDaemonClientSafeNamesAndCredentialPath(t *testing.T) {
	good := []string{"a", "mssh", "agent-1_2.3", strings.Repeat("x", 64)}
	for _, name := range good {
		if !safeName(name) {
			t.Fatalf("safeName(%q) = false", name)
		}
	}
	bad := []string{"", ".", "..", strings.Repeat("x", 65), "bad/name", "bad name", "näme", "semi;colon", "a\\b"}
	for _, name := range bad {
		if safeName(name) {
			t.Fatalf("safeName(%q) = true", name)
		}
	}

	if _, err := CredentialPath(Options{}); !errors.Is(err, errcode.ErrInvalidArgument) {
		t.Fatalf("CredentialPath(no data dir) = %v", err)
	}
	if _, err := CredentialPath(Options{DataDir: "/tmp/x", Kind: "bot"}); !errors.Is(err, errcode.ErrInvalidArgument) {
		t.Fatalf("CredentialPath(bad kind) = %v", err)
	}
	if _, err := CredentialPath(Options{DataDir: "/tmp/x", Kind: "mcp", Name: "bad name"}); !errors.Is(err, errcode.ErrInvalidArgument) {
		t.Fatalf("CredentialPath(bad name) = %v", err)
	}
	for _, kind := range []string{"", "mcp", "cli", "tui", "repl"} {
		got, err := CredentialPath(Options{DataDir: "/data", Kind: kind})
		if err != nil {
			t.Fatalf("CredentialPath(%q): %v", kind, err)
		}
		wantKind := kind
		if wantKind == "" {
			wantKind = "cli"
		}
		want := filepath.Join("/data", "clients", wantKind+"-"+DefaultClientName+".json")
		if got != want {
			t.Fatalf("CredentialPath(%q) = %q, want %q", kind, got, want)
		}
	}
	named, err := CredentialPath(Options{DataDir: "/data", Kind: "tui", Name: "my-tui"})
	if err != nil || named != filepath.Join("/data", "clients", "tui-my-tui.json") {
		t.Fatalf("CredentialPath(named) = %q %v", named, err)
	}
}

func TestCoverageDaemonClientConvertError(t *testing.T) {
	if ConvertError(nil) != nil {
		t.Fatal("ConvertError(nil) must be nil")
	}
	if transportError(nil) != nil {
		t.Fatal("transportError(nil) must be nil")
	}
	// An *errcode.Error passes through untouched.
	existing := errcode.New(errcode.CodeConfigInvalid, "already coded")
	if got := ConvertError(existing); got != existing {
		t.Fatalf("ConvertError(coded) = %v", got)
	}
	if got := transportError(existing); errcode.Code(got) != errcode.CodeUnavailable || !strings.Contains(got.Error(), "cannot reach the MSSH daemon") {
		t.Fatalf("transportError(coded) = %v", got)
	}

	cases := []struct {
		name string
		ipc  *ipc.Error
		want string
	}{
		{"invalid params", &ipc.Error{Code: ipc.CodeInvalidParams, Message: "bad"}, errcode.CodeInvalidArgument},
		{"method not found", &ipc.Error{Code: ipc.CodeMethodNotFound, Message: "none"}, errcode.CodeUnavailable},
		{"timeout", &ipc.Error{Code: ipc.CodeTimeout, Message: "slow"}, errcode.CodeCommandTimeout},
		{"closed", &ipc.Error{Code: ipc.CodeClosed, Message: "gone"}, errcode.CodeUnavailable},
		{"canceled", &ipc.Error{Code: ipc.CodeCanceled, Message: "stop"}, errcode.CodeUnavailable},
		{"unknown code passes through", &ipc.Error{Code: "CUSTOM_CODE", Message: "x", Retryable: true}, "CUSTOM_CODE"},
		{"approval without data", &ipc.Error{Code: errcode.CodeApprovalRequired, Message: "needs approval"}, errcode.CodeApprovalRequired},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ConvertError(tc.ipc)
			if errcode.Code(got) != tc.want {
				t.Fatalf("ConvertError = %s, want %s", errcode.Code(got), tc.want)
			}
			if tc.want != errcode.CodeApprovalRequired {
				if _, ok := got.(*errcode.Error); !ok {
					t.Fatalf("ConvertError returned %T, want *errcode.Error", got)
				}
			}
			// Converting an already coded error returns it unchanged.
			if again := ConvertError(got); again != got {
				t.Fatalf("ConvertError(coded) changed the error")
			}
		})
	}

	// Approval errors carry the pending identifier and still unwrap to their code.
	approval := &ipc.Error{Code: errcode.CodeApprovalRequired, Message: "needs approval", Data: map[string]any{"approval_id": "apr-42"}}
	got := ConvertError(approval)
	var aide *ApprovalIDError
	if !errors.As(got, &aide) {
		t.Fatalf("ConvertError(approval) = %T, want *ApprovalIDError", got)
	}
	if aide.ApprovalID() != "apr-42" || !strings.Contains(aide.Error(), "needs approval") || !errors.Is(aide, errcode.ErrApprovalRequired) || aide.Unwrap() != aide.Coded {
		t.Fatalf("ApprovalIDError = %q id=%q", aide.Error(), aide.ApprovalID())
	}
	// Non-string approval ids are ignored.
	got = ConvertError(&ipc.Error{Code: errcode.CodeApprovalRequired, Message: "m", Data: map[string]any{"approval_id": 7}})
	if !errors.As(got, &aide) || aide.ApprovalID() != "" {
		t.Fatalf("non-string approval id = %+v", aide)
	}
	// Non-object data is ignored as well.
	got = ConvertError(&ipc.Error{Code: errcode.CodeApprovalRequired, Message: "m", Data: "not-a-map"})
	if !errors.As(got, &aide) || aide.ApprovalID() != "" {
		t.Fatalf("non-map approval data = %+v", aide)
	}

	// Context errors and plain errors map to stable codes.
	if c := ConvertError(fmt.Errorf("wrapped: %w", context.DeadlineExceeded)); errcode.Code(c) != errcode.CodeCommandTimeout || !strings.Contains(c.Error(), "request timed out") {
		t.Fatalf("deadline conversion = %v", c)
	}
	if c := ConvertError(context.Canceled); errcode.Code(c) != errcode.CodeUnavailable || !strings.Contains(c.Error(), "request canceled") {
		t.Fatalf("canceled conversion = %v", c)
	}
	plain := errors.New("boom")
	if c := ConvertError(plain); errcode.Code(c) != errcode.CodeUnavailable || !strings.Contains(c.Error(), "daemon connection failed") || !errors.Is(c, plain) {
		t.Fatalf("plain conversion = %v", c)
	}
	if c := transportError(plain); errcode.Code(c) != errcode.CodeUnavailable || !strings.Contains(c.Error(), "daemon connection failed") || !errors.Is(c, plain) {
		t.Fatalf("transportError(plain) = %v", c)
	}
	ipcErr := &ipc.Error{Code: ipc.CodeInvalidParams, Message: "bad"}
	if c := transportError(ipcErr); errcode.Code(c) != errcode.CodeInvalidArgument {
		t.Fatalf("transportError(ipc) = %v", c)
	}

	// A disconnected client reports UNAVAILABLE from every call.
	var nilClient *Client
	if err := nilClient.call(context.Background(), "m", nil, nil); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("nil client call = %v", err)
	}
	if err := (&Client{}).call(context.Background(), "m", nil, nil); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("zero client call = %v", err)
	}
	if err := nilClient.Call(context.Background(), "m", nil, nil); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("nil client Call = %v", err)
	}
	if err := nilClient.Close(); err != nil {
		t.Fatalf("nil client Close = %v", err)
	}
	if err := (&Client{}).Close(); err != nil {
		t.Fatalf("zero client Close = %v", err)
	}
}

func TestCoverageDaemonClientSaveCredentialEdges(t *testing.T) {
	dir := t.TempDir()

	// A plain file where the credential directory should be makes MkdirAll fail.
	blocker := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := saveCredential(filepath.Join(blocker, "clients", "cli-mssh.json"), credential{ClientID: "c", Token: "t"})
	if errcode.Code(err) != errcode.CodeInternal || !strings.Contains(err.Error(), "creating client credential directory") {
		t.Fatalf("saveCredential(mkdir failure) = %v", err)
	}

	// A directory at the destination makes the atomic rename fail.
	targetDir := filepath.Join(dir, "clients", "cli-mssh.json")
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		t.Fatal(err)
	}
	err = saveCredential(targetDir, credential{ClientID: "c", Token: "t"})
	if errcode.Code(err) != errcode.CodeInternal || !strings.Contains(err.Error(), "installing client credential") {
		t.Fatalf("saveCredential(rename failure) = %v", err)
	}

	// A read-only credential directory makes CreateTemp fail (skipped as root).
	if os.Geteuid() != 0 {
		roDir := filepath.Join(dir, "clients-ro")
		if err := os.MkdirAll(roDir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(roDir, 0o700) })
		err = saveCredential(filepath.Join(roDir, "cli-mssh.json"), credential{ClientID: "c", Token: "t"})
		if errcode.Code(err) != errcode.CodeInternal || !strings.Contains(err.Error(), "writing client credential") {
			t.Fatalf("saveCredential(create temp failure) = %v", err)
		}
	}

	// The happy path writes a 0600 file with no leftover temp files.
	goodPath := filepath.Join(dir, "fresh", "clients", "cli-mssh.json")
	if err := saveCredential(goodPath, credential{ClientID: "c", Token: "t", Name: "mssh"}); err != nil {
		t.Fatalf("saveCredential: %v", err)
	}
	info, err := os.Stat(goodPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("credential mode = %o, want 0600", info.Mode().Perm())
	}
	data, err := os.ReadFile(goodPath)
	if err != nil {
		t.Fatal(err)
	}
	var c credential
	if err := json.Unmarshal(data, &c); err != nil || c.ClientID != "c" || c.Token != "t" || c.Name != "mssh" {
		t.Fatalf("credential file = %s (%v)", data, err)
	}
	entries, err := os.ReadDir(filepath.Dir(goodPath))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "cli-mssh.json" {
		t.Fatalf("leftover temp files: %v", entries)
	}
}

// coverageAuth accepts the unauthenticated control handshake (used to
// register) and then only the token issued by the test handler.
type coverageAuth struct {
	mu    sync.Mutex
	token string
}

func (a *coverageAuth) Authenticate(_ context.Context, hello ipc.Hello, _ ipc.PeerIdentity) (ipc.Welcome, error) {
	if hello.ClientID == "" && hello.Token == "" {
		return ipc.Welcome{}, nil
	}
	a.mu.Lock()
	want := a.token
	a.mu.Unlock()
	if want != "" && hello.Token == want {
		return ipc.Welcome{}, nil
	}
	return ipc.Welcome{}, &ipc.Error{Code: ipc.CodeUnauthorized, Message: "not authorized"}
}

type coverageIPCHandler struct {
	fn func(ctx context.Context, req *ipc.Request) (any, error)
}

func (h *coverageIPCHandler) Handle(ctx context.Context, req *ipc.Request) (any, error) {
	return h.fn(ctx, req)
}

func coverageStartServer(t *testing.T, auth ipc.Authenticator, fn func(ctx context.Context, req *ipc.Request) (any, error)) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "mssh-dccov-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "mssh.sock")
	srv := ipc.NewServer(ipc.ServerOptions{Path: socket, Authenticator: auth, Handler: &coverageIPCHandler{fn: fn}, AuthTimeout: 2 * time.Second})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	go func() { _ = srv.Serve(context.Background()) }()
	return socket
}

func coverageWriteCredential(t *testing.T, opts Options, body string) string {
	t.Helper()
	path, err := CredentialPath(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCoverageDaemonClientNewFailurePaths(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	base := Options{DataDir: dir, Name: "agent", Kind: "cli", Timeout: 2 * time.Second}

	// Invalid options never reach the socket.
	if _, err := New(ctx, Options{Name: "agent"}); !errors.Is(err, errcode.ErrInvalidArgument) {
		t.Fatalf("New(no data dir) = %v", err)
	}
	if _, err := New(ctx, Options{DataDir: dir, Kind: "bogus"}); !errors.Is(err, errcode.ErrInvalidArgument) {
		t.Fatalf("New(bad kind) = %v", err)
	}

	// A malformed credential file is CONFIG_INVALID, not silently replaced.
	opts := base
	opts.DataDir = filepath.Join(dir, "malformed")
	credPath := coverageWriteCredential(t, opts, "{not json")
	if _, err := New(ctx, opts); errcode.Code(err) != errcode.CodeConfigInvalid || !strings.Contains(err.Error(), "malformed") {
		t.Fatalf("New(malformed) = %v", err)
	}
	if data, rerr := os.ReadFile(credPath); rerr != nil || string(data) != "{not json" {
		t.Fatalf("malformed credential was modified: %q %v", data, rerr)
	}
	opts.DataDir = filepath.Join(dir, "empty-cred")
	opts.SocketPath = filepath.Join(dir, "never.sock")
	coverageWriteCredential(t, opts, `{"client_id":"","token":"t"}`)
	if _, err := New(ctx, opts); errcode.Code(err) != errcode.CodeConfigInvalid {
		t.Fatalf("New(empty client id) = %v", err)
	}

	// An unreadable credential path (a directory) is an internal read error.
	opts = base
	opts.DataDir = filepath.Join(dir, "unreadable")
	opts.SocketPath = filepath.Join(dir, "never.sock")
	credPath, _ = CredentialPath(opts)
	if err := os.MkdirAll(credPath, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := New(ctx, opts); errcode.Code(err) != errcode.CodeInternal || !strings.Contains(err.Error(), "reading client credential") {
		t.Fatalf("New(unreadable credential) = %v", err)
	}

	// A stored token the daemon rejects is AUTH_FAILED and the file stays.
	opts = base
	opts.DataDir = filepath.Join(dir, "revoked")
	socket := coverageStartServer(t, ipc.NewTokenAuthenticator(), func(context.Context, *ipc.Request) (any, error) {
		return map[string]any{}, nil
	})
	opts.SocketPath = socket
	credPath = coverageWriteCredential(t, opts, `{"client_id":"revoked","token":"stale-token"}`)
	if _, err := New(ctx, opts); !errors.Is(err, errcode.ErrAuthFailed) || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("New(revoked credential) = %v", err)
	}
	if data, rerr := os.ReadFile(credPath); rerr != nil || !strings.Contains(string(data), "stale-token") {
		t.Fatalf("revoked credential was replaced: %q %v", data, rerr)
	}

	// A stored token the daemon accepts connects normally.
	auth := ipc.NewTokenAuthenticator()
	token := auth.Register("good")
	opts.DataDir = filepath.Join(dir, "valid")
	socket = coverageStartServer(t, auth, func(context.Context, *ipc.Request) (any, error) {
		return map[string]any{}, nil
	})
	opts.SocketPath = socket
	coverageWriteCredential(t, opts, fmt.Sprintf(`{"client_id":"good","token":%q}`, token))
	c, err := New(ctx, opts)
	if err != nil {
		t.Fatalf("New(valid credential): %v", err)
	}
	if c.Socket() != socket || c.CredentialPath() == "" || c.name != "agent" {
		t.Fatalf("client fields = %q %q %q", c.Socket(), c.CredentialPath(), c.name)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Without any credential the client registers, persists the issued token
	// with mode 0600, and then connects with it.
	regAuth := &coverageAuth{}
	var registeredName, registeredKind string
	var registeredHuman bool
	regSocket := coverageStartServer(t, regAuth, func(_ context.Context, req *ipc.Request) (any, error) {
		if req.Method == "client.register" {
			var p struct {
				Name  string `json:"name"`
				Kind  string `json:"kind"`
				Human bool   `json:"human"`
			}
			_ = json.Unmarshal(req.Params, &p)
			registeredName, registeredKind, registeredHuman = p.Name, p.Kind, p.Human
			regAuth.mu.Lock()
			regAuth.token = "issued-token-123"
			regAuth.mu.Unlock()
			return map[string]any{"client_id": "cli-1", "token": "issued-token-123"}, nil
		}
		return map[string]any{}, nil
	})
	opts = Options{DataDir: filepath.Join(dir, "register"), Name: "agent", Kind: "mcp", Human: true, Version: "v9", SocketPath: regSocket, Timeout: 2 * time.Second}
	c, err = New(ctx, opts)
	if err != nil {
		t.Fatalf("New(register): %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close after register: %v", err)
	}
	path, _ := CredentialPath(opts)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("credential not persisted at %s: %v", path, err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("issued credential mode = %o", info.Mode().Perm())
	}
	data, _ := os.ReadFile(path)
	var saved credential
	if err := json.Unmarshal(data, &saved); err != nil || saved.ClientID != "cli-1" || saved.Token != "issued-token-123" || saved.Kind != "mcp" || saved.Socket != regSocket {
		t.Fatalf("saved credential = %s (%v)", data, err)
	}
	if registeredName != "agent" || registeredKind != "mcp" || !registeredHuman {
		t.Fatalf("registration params = %q %q %v", registeredName, registeredKind, registeredHuman)
	}

	// A registration response without credentials is an internal error and
	// does not leave a credential file behind.
	emptySocket := coverageStartServer(t, &coverageAuth{}, func(_ context.Context, req *ipc.Request) (any, error) {
		return map[string]any{"client_id": "", "token": ""}, nil
	})
	opts = Options{DataDir: filepath.Join(dir, "reg-empty"), SocketPath: emptySocket, Timeout: 2 * time.Second}
	if _, err := New(ctx, opts); errcode.Code(err) != errcode.CodeInternal || !strings.Contains(err.Error(), "no credential") {
		t.Fatalf("New(empty registration) = %v", err)
	}
	path, _ = CredentialPath(opts)
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("empty registration wrote a credential file: %v", statErr)
	}

	// A failed registration RPC is translated to its stable code.
	errSocket := coverageStartServer(t, &coverageAuth{}, func(_ context.Context, req *ipc.Request) (any, error) {
		return nil, &ipc.Error{Code: ipc.CodeInvalidParams, Message: "name taken"}
	})
	opts = Options{DataDir: filepath.Join(dir, "reg-err"), SocketPath: errSocket, Timeout: 2 * time.Second}
	if _, err := New(ctx, opts); errcode.Code(err) != errcode.CodeInvalidArgument || !strings.Contains(err.Error(), "name taken") {
		t.Fatalf("New(registration error) = %v", err)
	}

	// A registration that succeeds followed by a rejected dial reports AUTH_FAILED.
	issuedAuth := &coverageAuth{}
	dialFailSocket := coverageStartServer(t, issuedAuth, func(_ context.Context, req *ipc.Request) (any, error) {
		if req.Method == "client.register" {
			return map[string]any{"client_id": "cli-2", "token": "issued-but-revoked"}, nil
		}
		return map[string]any{}, nil
	})
	opts = Options{DataDir: filepath.Join(dir, "reg-dial"), SocketPath: dialFailSocket, Timeout: 2 * time.Second}
	if _, err := New(ctx, opts); errcode.Code(err) != ipc.CodeUnauthorized || !strings.Contains(err.Error(), "not authorized") {
		t.Fatalf("New(register then rejected dial) = %v", err)
	}

	// Dial failure when registering maps to the "cannot reach daemon" message.
	opts = Options{DataDir: filepath.Join(dir, "unreachable"), SocketPath: filepath.Join(dir, "absent.sock"), Timeout: 150 * time.Millisecond}
	if _, err := New(ctx, opts); errcode.Code(err) != errcode.CodeUnavailable || !strings.Contains(err.Error(), "daemon connection failed") {
		t.Fatalf("New(unreachable socket) = %v", err)
	}
}

func TestCoverageDaemonClientErrorBranchesForEveryMethod(t *testing.T) {
	dir := t.TempDir()
	auth := ipc.NewTokenAuthenticator()
	token := auth.Register("cli")
	socket := coverageStartServer(t, auth, func(_ context.Context, req *ipc.Request) (any, error) {
		if req.Method == "client.register" {
			return map[string]any{"client_id": "cli", "token": token}, nil
		}
		return nil, &ipc.Error{Code: ipc.CodeInvalidParams, Message: "rejected " + req.Method}
	})
	opts := Options{DataDir: dir, SocketPath: socket, Name: "agent", Kind: "cli", Timeout: 2 * time.Second}
	coverageWriteCredential(t, opts, fmt.Sprintf(`{"client_id":"cli","token":%q}`, token))
	c, err := New(context.Background(), opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	ctx := context.Background()

	calls := []struct {
		method string
		call   func() error
	}{
		{"audit.query", func() error { _, err := c.AuditQuery(ctx, wire.AuditQueryRequest{}); return err }},
		{"command.list", func() error { _, err := c.CommandList(ctx); return err }},
		{"command.run", func() error { _, err := c.CommandRun(ctx, wire.CommandRunRequest{}); return err }},
		{"service.list", func() error { _, err := c.ServiceList(ctx); return err }},
		{"service.execute", func() error { _, err := c.ServiceExecute(ctx, wire.ServiceRequest{}); return err }},
		{"batch.plan", func() error { _, err := c.BatchPlan(ctx, wire.BatchRequest{}); return err }},
		{"batch.execute", func() error { _, err := c.BatchExecute(ctx, wire.BatchRequest{}); return err }},
		{"workflow.list", func() error { _, err := c.WorkflowList(ctx); return err }},
		{"workflow.plan", func() error { _, err := c.WorkflowPlan(ctx, wire.WorkflowPlanRequest{}); return err }},
		{"workflow.run", func() error { _, err := c.WorkflowRun(ctx, wire.WorkflowRequest{}); return err }},
		{"daemon.status", func() error { _, err := c.Status(ctx); return err }},
		{"daemon.lock", func() error { return c.Lock(ctx, "maintenance") }},
		{"daemon.unlock", func() error { return c.Unlock(ctx, wire.UnlockRequest{}) }},
		{"host.list", func() error { _, err := c.HostList(ctx); return err }},
		{"credential.list", func() error { _, err := c.CredentialList(ctx); return err }},
		{"approval.list", func() error { _, err := c.ApprovalList(ctx); return err }},
		{"approval.get", func() error { _, err := c.ApprovalGet(ctx, "a1"); return err }},
		{"session.open", func() error { _, err := c.Connect(ctx, wire.ConnectRequest{}); return err }},
		{"session.list", func() error { _, err := c.SessionList(ctx, wire.SessionFilter{}); return err }},
		{"session.get", func() error { _, err := c.SessionGet(ctx, "s1"); return err }},
		{"session.enter", func() error { _, err := c.SessionEnter(ctx, wire.EnterRequest{}); return err }},
		{"session.exit", func() error { _, err := c.SessionExit(ctx, "s1"); return err }},
		{"session.release", func() error { _, err := c.SessionRelease(ctx, "s1"); return err }},
		{"session.close", func() error { return c.SessionClose(ctx, "s1") }},
		{"terminal.screen", func() error { _, err := c.Terminal(ctx, wire.TerminalRequest{}); return err }},
		{"terminal.input", func() error { _, err := c.TerminalInput(ctx, wire.TerminalRequest{}, []byte("ls\n")); return err }},
		{"terminal.key", func() error { _, err := c.TerminalKey(ctx, wire.TerminalRequest{}, "Enter"); return err }},
		{"terminal.resize", func() error { _, err := c.TerminalResize(ctx, wire.TerminalRequest{}); return err }},
		{"handover.request", func() error { _, err := c.HandoverRequest(ctx, wire.HandoverRequest{}); return err }},
		{"handover.status", func() error { _, err := c.HandoverStatus(ctx, "s1"); return err }},
		{"handover.cancel", func() error { return c.HandoverCancel(ctx, "r1") }},
		{"task.exec", func() error { _, err := c.Exec(ctx, wire.ExecRequest{}); return err }},
		{"task.get", func() error { _, err := c.TaskGet(ctx, "t1"); return err }},
		{"task.list", func() error { _, err := c.TaskList(ctx, wire.TaskFilter{}); return err }},
		{"task.output", func() error { _, err := c.TaskOutput(ctx, "t1", wire.OutputSpec{}); return err }},
		{"task.cancel", func() error { _, err := c.TaskCancel(ctx, wire.CancelRequest{}); return err }},
		{"task.input", func() error { _, err := c.TaskInput(ctx, wire.TaskInputRequest{}); return err }},
		{"task.wait", func() error { _, err := c.TaskWait(ctx, "t1", time.Second); return err }},
		{"events", func() error { _, err := c.Events(ctx, "", 10); return err }},
		{"cluster.execute", func() error { _, err := c.ClusterExecute(ctx, wire.ClusterRequest{}); return err }},
		{"forward.execute", func() error { _, err := c.ForwardExecute(ctx, wire.ForwardRequest{}); return err }},
		{"container.execute", func() error { _, err := c.ContainerExecute(ctx, wire.ContainerRequest{}); return err }},
		{"host.inspect", func() error { _, err := c.Inspect(ctx, wire.InspectRequest{}); return err }},
		{"log.query", func() error { _, err := c.LogQuery(ctx, wire.LogQueryRequest{}); return err }},
		{"log.watch", func() error { _, err := c.LogWatch(ctx, wire.LogWatchRequest{}); return err }},
		{"capture", func() error { _, err := c.Capture(ctx, wire.CaptureRequest{}); return err }},
		{"diagnose", func() error { _, err := c.Diagnose(ctx, wire.DiagnoseRequest{}); return err }},
		{"file.list", func() error { _, err := c.FileList(ctx, wire.FileListRequest{}); return err }},
		{"file.stat", func() error { _, err := c.FileStat(ctx, wire.FileStatRequest{}); return err }},
		{"file.read", func() error { _, err := c.FileRead(ctx, wire.FilePreviewRequest{}); return err }},
		{"file.edit", func() error { _, err := c.FileEdit(ctx, wire.FileEditRequest{}); return err }},
		{"file.structured_edit", func() error { _, err := c.FileStructuredEdit(ctx, wire.FileStructuredEditRequest{}); return err }},
		{"file.delete", func() error { return c.FileDelete(ctx, wire.FileDeleteRequest{}) }},
		{"file.mkdir", func() error { return c.FileMkdir(ctx, wire.FileMkdirRequest{}) }},
		{"file.move", func() error { return c.FileMove(ctx, wire.FileMoveRequest{}) }},
		{"file.search", func() error { _, err := c.FileSearch(ctx, wire.FileSearchRequest{}); return err }},
		{"file.history", func() error { _, err := c.FileHistory(ctx, wire.FileHistoryRequest{}); return err }},
		{"file.restore", func() error { _, err := c.FileRestore(ctx, wire.FileRestoreRequest{}); return err }},
		{"host.preview", func() error { _, err := c.HostChangePreview(ctx, wire.HostChangeRequest{}); return err }},
		{"host.apply", func() error { _, err := c.HostChangeApply(ctx, wire.HostChangeRequest{}); return err }},
		{"plan.create", func() error { _, err := c.PlanCreate(ctx, wire.PlanCreateRequest{}); return err }},
		{"plan.get", func() error { _, err := c.PlanGet(ctx, "p1"); return err }},
		{"plan.list", func() error { _, err := c.PlanList(ctx); return err }},
		{"plan.apply", func() error { _, err := c.PlanApply(ctx, "p1"); return err }},
		{"plan.cancel", func() error { _, err := c.PlanCancel(ctx, "p1"); return err }},
		{"transfer.copy", func() error { _, err := c.TransferCopy(ctx, wire.TransferCopyRequest{}); return err }},
		{"transfer.copy_batch", func() error { _, err := c.TransferBatch(ctx, wire.TransferBatchRequest{}); return err }},
		{"transfer.pack", func() error { _, err := c.TransferPack(ctx, wire.TransferPackRequest{}); return err }},
		{"transfer.extract", func() error { _, err := c.TransferExtract(ctx, wire.TransferExtractRequest{}); return err }},
		{"transfer.jobs", func() error { _, err := c.TransferJobs(ctx, "running"); return err }},
		{"transfer.job", func() error { _, err := c.TransferJob(ctx, "j1"); return err }},
		{"transfer.job.pause", func() error { _, err := c.TransferJobPause(ctx, "j1"); return err }},
		{"transfer.job.resume", func() error { _, err := c.TransferJobResume(ctx, "j1"); return err }},
		{"transfer.job.cancel", func() error { _, err := c.TransferJobCancel(ctx, "j1"); return err }},
		{"sync.compare", func() error { _, err := c.SyncCompare(ctx, wire.SyncRequest{}); return err }},
		{"sync.apply", func() error { _, err := c.SyncApply(ctx, wire.SyncRequest{}); return err }},
		{"sync.preview", func() error { _, err := c.SyncPreview(ctx, wire.SyncRequest{}); return err }},
		{"sync.execute", func() error { _, err := c.SyncExecute(ctx, wire.SyncPlan{}); return err }},
	}
	for _, tc := range calls {
		err := tc.call()
		if errcode.Code(err) != errcode.CodeInvalidArgument || !strings.Contains(err.Error(), "rejected "+tc.method) {
			t.Fatalf("%s error = %v, want translated INVALID_ARGUMENT from the daemon", tc.method, err)
		}
	}
}

func TestCoverageDaemonClientNullResultsNormalize(t *testing.T) {
	dir := t.TempDir()
	auth := ipc.NewTokenAuthenticator()
	token := auth.Register("cli")
	socket := coverageStartServer(t, auth, func(context.Context, *ipc.Request) (any, error) {
		// A JSON null result decodes into zero values; list methods must
		// normalise nil slices so callers can range over them safely.
		return json.RawMessage("null"), nil
	})
	opts := Options{DataDir: dir, SocketPath: socket, Name: "agent", Kind: "cli", Timeout: 2 * time.Second}
	coverageWriteCredential(t, opts, fmt.Sprintf(`{"client_id":"cli","token":%q}`, token))
	c, err := New(context.Background(), opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	ctx := context.Background()

	if got, err := c.HostList(ctx); err != nil || got == nil {
		t.Fatalf("HostList = %v %v", got, err)
	}
	if got, err := c.CredentialList(ctx); err != nil || got == nil {
		t.Fatalf("CredentialList = %v %v", got, err)
	}
	if got, err := c.ApprovalList(ctx); err != nil || got == nil {
		t.Fatalf("ApprovalList = %v %v", got, err)
	}
	if got, err := c.SessionList(ctx, wire.SessionFilter{}); err != nil || got == nil {
		t.Fatalf("SessionList = %v %v", got, err)
	}
	if got, err := c.TaskList(ctx, wire.TaskFilter{}); err != nil || got == nil {
		t.Fatalf("TaskList = %v %v", got, err)
	}
	if got, err := c.HandoverStatus(ctx, "s1"); err != nil || got == nil {
		t.Fatalf("HandoverStatus = %v %v", got, err)
	}
	if got, err := c.CommandList(ctx); err != nil || got == nil {
		t.Fatalf("CommandList = %v %v", got, err)
	}
	if got, err := c.ServiceList(ctx); err != nil || got == nil {
		t.Fatalf("ServiceList = %v %v", got, err)
	}
	if got, err := c.WorkflowList(ctx); err != nil || got == nil {
		t.Fatalf("WorkflowList = %v %v", got, err)
	}
	if got, err := c.FileHistory(ctx, wire.FileHistoryRequest{}); err != nil || got == nil {
		t.Fatalf("FileHistory = %v %v", got, err)
	}
	if got, err := c.TransferJobs(ctx, ""); err != nil || got == nil {
		t.Fatalf("TransferJobs = %v %v", got, err)
	}
	if got, err := c.SyncCompare(ctx, wire.SyncRequest{}); err != nil || got == nil {
		t.Fatalf("SyncCompare = %v %v", got, err)
	}
	if got, err := c.PlanList(ctx); err != nil || got == nil {
		t.Fatalf("PlanList = %v %v", got, err)
	}
	if got, err := c.AuditQuery(ctx, wire.AuditQueryRequest{}); err != nil || got == nil || got.Records == nil {
		t.Fatalf("AuditQuery = %+v %v", got, err)
	}
}
