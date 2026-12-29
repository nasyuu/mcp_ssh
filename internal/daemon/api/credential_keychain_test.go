package api_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"mssh/internal/app"
	"mssh/internal/audit"
	"mssh/internal/config"
	"mssh/internal/daemon"
	"mssh/internal/daemon/api"
	"mssh/internal/errcode"
	"mssh/internal/ipc"
	"mssh/internal/policy"
	"mssh/internal/vault"
)

// fakeKeychainOps simulates an operating system keychain in process. It is
// never wired to the real macOS Keychain, Secret Service or Credential
// Manager, so no personal keychain is touched.
type fakeKeychainOps struct {
	mu    sync.Mutex
	items map[string][]byte
	puts  int
	gets  int
}

func newFakeKeychainOps() *fakeKeychainOps {
	return &fakeKeychainOps{items: map[string][]byte{}}
}

func (f *fakeKeychainOps) Available() bool { return true }

func (f *fakeKeychainOps) Put(_ context.Context, account string, payload []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items[account] = append([]byte(nil), payload...)
	f.puts++
	return nil
}

func (f *fakeKeychainOps) Get(_ context.Context, account string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gets++
	payload, ok := f.items[account]
	if !ok {
		return nil, vault.ErrNotFound
	}
	return append([]byte(nil), payload...), nil
}

func (f *fakeKeychainOps) Delete(_ context.Context, account string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.items[account]; !ok {
		return vault.ErrNotFound
	}
	delete(f.items, account)
	return nil
}

func (f *fakeKeychainOps) List(_ context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	accounts := make([]string, 0, len(f.items))
	for account := range f.items {
		accounts = append(accounts, account)
	}
	return accounts, nil
}

func (f *fakeKeychainOps) count() (puts, gets int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.puts, f.gets
}

// keychainOperator is the simulated operator at the OS consent prompt.
type keychainOperator struct {
	mu       sync.Mutex
	err      error
	requests []vault.OperatorRequest
}

func (o *keychainOperator) Verify(_ context.Context, req vault.OperatorRequest) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.requests = append(o.requests, req)
	return o.err
}

func (o *keychainOperator) set(err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.err = err
}

func (o *keychainOperator) calls() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.requests)
}

func (o *keychainOperator) last() (vault.OperatorRequest, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.requests) == 0 {
		return vault.OperatorRequest{}, false
	}
	return o.requests[len(o.requests)-1], true
}

// startKeychainHarness builds the real daemon and API over an app whose
// credential store is a KeychainStore backed by simulated backend and
// operator. The configuration still says "file"; the injected store wins.
func startKeychainHarness(t *testing.T, ops *fakeKeychainOps, operator vault.OperatorVerifier) *harness {
	t.Helper()
	dataDir := shortDataDir(t)
	writeFile(t, dataDir, "config.yaml", `
version: 1
mode: operations
credential_store:
  backend: file
hosts:
  - name: node
    address: 127.0.0.1
    port: 1
    user: ops
    credentials:
      password: node-pw
`)
	loader := config.NewLoader(config.LoaderOptions{DataDir: dataDir})
	cfg, err := config.NewManager(config.ManagerOptions{Loader: loader})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	store, err := vault.OpenKeychainStore("mssh-test", vault.WithKeychainBackend(ops), vault.WithKeychainOperator(operator))
	if err != nil {
		t.Fatalf("keychain store: %v", err)
	}
	ctx := context.Background()
	a, err := app.Open(ctx, app.Options{DataDir: dataDir, Config: cfg, Vault: store})
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	a.SetConfirmHuman(func(_ context.Context, c policy.ClientInfo, _ app.Subject) (bool, error) { return c.Human, nil })
	d, err := daemon.New(daemon.Options{VerifyHuman: func(context.Context, string, bool) bool { return true }, DataDir: dataDir, Version: "test", Clients: daemon.NewMemoryClientStore(), Approvals: a.Approvals()})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{d: d, app: a, api: api.Register(d, a), root: dataDir}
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

func keychainRef(name, target, user, stage string) vault.Ref {
	return vault.Ref{Name: name, Kind: vault.KindPassword, Target: target, User: user, Stage: stage}
}

func TestKeychainCredentialChangesRequireOperatorConfirmation(t *testing.T) {
	ops := newFakeKeychainOps()
	operator := &keychainOperator{}
	h := startKeychainHarness(t, ops, operator)
	ctx := t.Context()
	ref := keychainRef("spare", "node", "ops", "ssh")
	req := func() map[string]any {
		return map[string]any{"ref": ref, "secret": []byte("keychain-SENTINEL")}
	}

	// MCP clients never receive credential change methods nor the backend
	// probe: credentials are entered by a human at an interactive terminal.
	wantCode(t, call(t, h.mcp, ctx, "credential.add", req(), nil), ipc.CodeUnauthorized)
	wantCode(t, call(t, h.mcp, ctx, "credential.rotate", req(), nil), ipc.CodeUnauthorized)
	del := map[string]any{"ref": ref, "confirm": true}
	wantCode(t, call(t, h.mcp, ctx, "credential.delete", del, nil), ipc.CodeUnauthorized)
	wantCode(t, call(t, h.mcp, ctx, "credential.backend", nil, nil), ipc.CodeUnauthorized)
	if operator.calls() != 0 {
		t.Fatal("MCP request reached the operator")
	}
	var info struct {
		Backend string `json:"backend"`
	}
	mustCall(t, h.cli, ctx, "credential.backend", nil, &info)
	if info.Backend != "system" {
		t.Fatalf("backend = %q, want system", info.Backend)
	}

	// Non-empty passphrase is not proof of identity on the system keychain.
	withPass := req()
	withPass["passphrase"] = []byte(masterPass)
	err := call(t, h.cli, ctx, "credential.add", withPass, nil)
	wantCode(t, err, errcode.CodeInvalidArgument)
	if !strings.Contains(err.Error(), "passphrase") || operator.calls() != 0 {
		t.Fatalf("passphrase was not rejected before verification: %v", err)
	}

	// Cancelled, unavailable and failed verification all refuse the write.
	for _, tc := range []struct {
		err  error
		code string
	}{
		{vault.ErrOperatorCancelled, errcode.CodePermissionDenied},
		{vault.ErrOperatorUnavailable, errcode.CodeUnavailable},
		{vault.ErrOperatorFailed, errcode.CodeAuthFailed},
	} {
		operator.set(tc.err)
		wantCode(t, call(t, h.cli, ctx, "credential.add", req(), nil), tc.code)
		if puts, _ := ops.count(); puts != 0 {
			t.Fatalf("write happened without operator confirmation: %v", tc.err)
		}
	}
	if operator.calls() != 3 {
		t.Fatalf("operator calls = %d, want 3", operator.calls())
	}

	// Confirmed add stores the secret and records the action and binding.
	operator.set(nil)
	mustCall(t, h.cli, ctx, "credential.add", req(), nil)
	if got, ok := operator.last(); !ok || got.Action != vault.OperatorAdd || got.Ref != ref {
		t.Fatalf("add verification request = %+v", got)
	}
	check := func(name, target, user, stage, want string) {
		t.Helper()
		got, err := h.app.Credentials().ResolveNamed(ctx, target, name, vault.KindPassword, user, stage)
		defer vault.Wipe(got)
		if want == "" {
			if err == nil {
				t.Fatal("deleted credential still resolves")
			}
			return
		}
		if err != nil || string(got) != want {
			t.Fatalf("resolve %s = %q, %v; want %q", name, got, err, want)
		}
	}
	check("spare", "node", "ops", "ssh", "keychain-SENTINEL")
	puts, _ := ops.count()
	if puts != 1 {
		t.Fatalf("puts = %d, want 1", puts)
	}
	// Duplicate add fails without overwriting the stored value.
	dup := req()
	dup["secret"] = []byte("overwrite")
	wantCode(t, call(t, h.cli, ctx, "credential.add", dup, nil), errcode.CodeFileConflict)
	check("spare", "node", "ops", "ssh", "keychain-SENTINEL")

	// Rotation needs verification too; a refusal keeps the old secret.
	rotate := func() map[string]any {
		return map[string]any{"ref": ref, "secret": []byte("rotated-SENTINEL")}
	}
	operator.set(vault.ErrOperatorCancelled)
	wantCode(t, call(t, h.cli, ctx, "credential.rotate", rotate(), nil), errcode.CodePermissionDenied)
	check("spare", "node", "ops", "ssh", "keychain-SENTINEL")
	operator.set(nil)
	mustCall(t, h.cli, ctx, "credential.rotate", rotate(), nil)
	if got, _ := operator.last(); got.Action != vault.OperatorRotate || got.Ref != ref {
		t.Fatalf("rotate verification request = %+v", got)
	}
	check("spare", "node", "ops", "ssh", "rotated-SENTINEL")

	// Deletion confirms interactively, verifies, then protects active
	// configuration references.
	referenced := keychainRef("node-pw", "node", "ops", "ssh")
	mustCall(t, h.cli, ctx, "credential.add", map[string]any{"ref": referenced, "secret": []byte("ops-SENTINEL")}, nil)
	wantCode(t, call(t, h.cli, ctx, "credential.delete", map[string]any{"ref": referenced}, nil), errcode.CodeInvalidArgument)
	operator.set(vault.ErrOperatorCancelled)
	wantCode(t, call(t, h.cli, ctx, "credential.delete", map[string]any{"ref": referenced, "confirm": true}, nil), errcode.CodePermissionDenied)
	operator.set(nil)
	err = call(t, h.cli, ctx, "credential.delete", map[string]any{"ref": referenced, "confirm": true}, nil)
	wantCode(t, err, errcode.CodeFileConflict)
	if !strings.Contains(err.Error(), "1 reference") {
		t.Fatalf("missing impact count: %v", err)
	}
	check("node-pw", "node", "ops", "ssh", "ops-SENTINEL")
	// A non-empty passphrase is refused on delete as well.
	wantCode(t, call(t, h.cli, ctx, "credential.delete", map[string]any{"ref": ref, "confirm": true, "passphrase": []byte(masterPass)}, nil), errcode.CodeInvalidArgument)
	wantCode(t, call(t, h.cli, ctx, "credential.delete", map[string]any{"ref": keychainRef("absent", "node", "ops", "ssh"), "confirm": true}, nil), errcode.CodeNotFound)

	operator.set(vault.ErrOperatorCancelled)
	wantCode(t, call(t, h.cli, ctx, "credential.delete", map[string]any{"ref": ref, "confirm": true}, nil), errcode.CodePermissionDenied)
	check("spare", "node", "ops", "ssh", "rotated-SENTINEL")
	operator.set(nil)
	mustCall(t, h.cli, ctx, "credential.delete", map[string]any{"ref": ref, "confirm": true}, nil)
	if got, _ := operator.last(); got.Action != vault.OperatorRemove || got.Ref != ref {
		t.Fatalf("delete verification request = %+v", got)
	}
	check("spare", "node", "ops", "ssh", "")

	// Audit records the change operations without secrets or passphrases.
	var log strings.Builder
	if err := h.app.Audit().Export(ctx, &log, audit.FormatMarkdown, audit.Filter{}); err != nil {
		t.Fatal(err)
	}
	out := log.String()
	for _, want := range []string{"credential.add", "credential.rotate", "credential.delete"} {
		if !strings.Contains(out, want) {
			t.Fatalf("audit lacks %s", want)
		}
	}
	for _, secret := range []string{"keychain-SENTINEL", "rotated-SENTINEL", "ops-SENTINEL", masterPass} {
		if strings.Contains(out, secret) {
			t.Fatalf("audit leaked %q", secret)
		}
	}
}
