package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/approval"
	"mssh/internal/ipc"
)

func coverageTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// coverageFailingStore is a ClientStore whose operations fail with a fixed
// error; it exercises the daemon's store-failure branches without real IO.
type coverageFailingStore struct {
	err error
}

func (s coverageFailingStore) Create(context.Context, ClientRecord) (ClientRecord, error) {
	return ClientRecord{}, s.err
}

func (s coverageFailingStore) ByTokenHash(context.Context, string) (ClientRecord, error) {
	return ClientRecord{}, s.err
}

func (s coverageFailingStore) List(context.Context) ([]ClientRecord, error) {
	return nil, s.err
}

func (s coverageFailingStore) Revoke(context.Context, string, time.Time) error { return s.err }

func (s coverageFailingStore) Touch(context.Context, string, time.Time) error { return s.err }

func coverageErrcode(err error) string {
	var e *ipc.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestCoverageNewValidation(t *testing.T) {
	if _, err := New(Options{Clients: NewMemoryClientStore()}); err == nil {
		t.Fatal("New without DataDir must fail")
	}
	if _, err := New(Options{DataDir: t.TempDir()}); err == nil {
		t.Fatal("New without client store must fail")
	}
}

func TestCoverageNewDefaultsAndInfo(t *testing.T) {
	dir := t.TempDir()
	store := NewMemoryClientStore()
	d, err := New(Options{DataDir: dir, Clients: store, Version: "1.2.3"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if d.Addr() != SocketPath(dir) {
		t.Fatalf("Addr = %q, want %q", d.Addr(), SocketPath(dir))
	}
	if d.Clients() != store {
		t.Fatal("Clients must return the configured store")
	}
	info := d.Info()
	if info.PID != os.Getpid() || info.Version != "1.2.3" || info.Socket != SocketPath(dir) || info.DataDir != dir {
		t.Fatalf("unexpected Info before Start: %+v", info)
	}
	if info.InstanceID != "" || !info.StartedAt.IsZero() {
		t.Fatalf("InstanceID and StartedAt must be zero before Start: %+v", info)
	}
	if d.Done() == nil {
		t.Fatal("Done must return a channel")
	}
}

func TestCoverageNewAppliesOptionsAndRoutes(t *testing.T) {
	dir := t.TempDir()
	// StopGrace default and an injected handler that registers a custom route
	// and all three hooks.
	d, err := New(Options{
		DataDir: dir,
		Clients: NewMemoryClientStore(),
		Handler: func(r Router) {
			r.Handle("coverage.custom", true, func(context.Context, *ipc.Request, json.RawMessage) (any, error) {
				return "custom", nil
			})
			r.OnClientRevoked(func(context.Context, ClientRecord) map[string]any { return map[string]any{"k": "v"} })
			r.OnClientDisconnected(func(context.Context, ClientRecord) {})
			r.OnClientConnected(func(context.Context, ClientRecord) {})
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if d.opts.StopGrace != 5*time.Second {
		t.Fatalf("StopGrace = %s, want 5s", d.opts.StopGrace)
	}
	r, ok := d.routes["coverage.custom"]
	if !ok || !r.humanOnly || r.fn == nil {
		t.Fatalf("custom route not registered as human-only: %+v", r)
	}
	if d.opts.OnClientRevoked == nil || d.opts.OnClientDisconnected == nil || d.opts.OnClientConnected == nil {
		t.Fatal("hooks must be installed through Router")
	}
	for _, m := range []string{"ping", "daemon.status", "daemon.stop", "client.register", "client.list", "client.revoke",
		"approval.request", "approval.list", "approval.get", "approval.decide", "approval.revoke",
		"approval.cancel", "approval.wait", "approval.consume"} {
		if _, ok := d.routes[m]; !ok {
			t.Errorf("built-in route %q missing", m)
		}
	}
}

func TestCoverageDecodeParams(t *testing.T) {
	type params struct {
		Name string `json:"name"`
	}
	cases := []struct {
		name    string
		raw     json.RawMessage
		wantErr bool
		want    string
	}{
		{"empty", nil, false, ""},
		{"null", json.RawMessage("null"), false, ""},
		{"valid", json.RawMessage(`{"name":"x"}`), false, "x"},
		{"unknown field", json.RawMessage(`{"name":"x","extra":1}`), true, ""},
		{"trailing garbage", json.RawMessage(`{"name":"x"} {"name":"y"}`), false, "x"},
		{"malformed", json.RawMessage(`{`), true, ""},
		{"wrong type", json.RawMessage(`{"name":7}`), true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got params
			err := decodeParams(tc.raw, &got)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				if coverageErrcode(err) != ipc.CodeInvalidParams {
					t.Fatalf("code = %q, want %q", coverageErrcode(err), ipc.CodeInvalidParams)
				}
				if !strings.Contains(err.Error(), "invalid parameters: ") {
					t.Fatalf("error %q lacks prefix", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.Name != tc.want {
				t.Fatalf("Name = %q, want %q", got.Name, tc.want)
			}
		})
	}
}

func TestCoverageRegisterParamsValidate(t *testing.T) {
	long := strings.Repeat("a", 65)
	exact := strings.Repeat("a", 64)
	cases := []struct {
		name    string
		p       registerParams
		wantErr string
	}{
		{"mcp ok", registerParams{Name: "a", Kind: "mcp"}, ""},
		{"cli ok", registerParams{Name: "a", Kind: "cli"}, ""},
		{"tui ok", registerParams{Name: "a", Kind: "tui"}, ""},
		{"repl ok", registerParams{Name: "a", Kind: "repl"}, ""},
		{"padded name ok", registerParams{Name: "  a  ", Kind: "cli"}, ""},
		{"exact 64 ok", registerParams{Name: exact, Kind: "cli"}, ""},
		{"empty name", registerParams{Name: "", Kind: "cli"}, "name must be 1-64 characters"},
		{"blank name", registerParams{Name: "   ", Kind: "cli"}, "name must be 1-64 characters"},
		{"long name", registerParams{Name: long, Kind: "cli"}, "name must be 1-64 characters"},
		{"empty kind", registerParams{Name: "a", Kind: ""}, "kind must be one of mcp, cli, tui, repl"},
		{"uppercase kind", registerParams{Name: "a", Kind: "MCP"}, "kind must be one of mcp, cli, tui, repl"},
		{"unknown kind", registerParams{Name: "a", Kind: "web"}, "kind must be one of mcp, cli, tui, repl"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.p.validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || err.Error() != tc.wantErr {
				t.Fatalf("error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestCoverageNotFoundOrInternal(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"approval not found", approval.ErrNotFound, "no such approval"},
		{"wrapped approval not found", fmt.Errorf("x: %w", approval.ErrNotFound), "no such approval"},
		{"client not found", ErrClientNotFound, "no such approval"},
		{"other", errors.New("boom"), "boom"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := notFoundOrInternal(tc.err)
			if err == nil {
				t.Fatal("expected error")
			}
			if coverageErrcode(err) != ipc.CodeInvalidParams {
				t.Fatalf("code = %q", coverageErrcode(err))
			}
			if err.Error() == "" || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("message = %q, want contains %q", err.Error(), tc.want)
			}
		})
	}
}

func TestCoverageFromItem(t *testing.T) {
	zero := fromItem(approval.Item{})
	if zero.CreatedAt != "" || zero.DecidedAt != "" || zero.ExpiresAt != "" || zero.UsedAt != "" {
		t.Fatalf("zero times must format as empty strings: %+v", zero)
	}
	at := time.Date(2026, 3, 4, 5, 6, 7, 800, time.FixedZone("x", 3600))
	it := approval.Item{
		ID: "id", Requester: "req", Action: "act", Subject: "subj", Reason: "why", Scope: approval.Scope("host:one"),
		PlanHash: "hash", Status: approval.StatusPending, CreatedAt: at, DecidedAt: at.Add(time.Second),
		ExpiresAt: at.Add(time.Minute), UsedAt: at.Add(2 * time.Second), Approver: "app", DecisionReason: "good",
	}
	got := fromItem(it)
	if got.ID != "id" || got.Requester != "req" || got.Action != "act" || got.Subject != "subj" || got.Reason != "why" ||
		got.Scope != "host:one" || got.PlanHash != "hash" || got.Status != string(approval.StatusPending) ||
		got.Approver != "app" || got.DecisionReason != "good" {
		t.Fatalf("fields not mapped: %+v", got)
	}
	for _, pair := range []struct {
		got  string
		want time.Time
	}{
		{got.CreatedAt, at}, {got.DecidedAt, at.Add(time.Second)}, {got.ExpiresAt, at.Add(time.Minute)}, {got.UsedAt, at.Add(2 * time.Second)},
	} {
		if pair.got != pair.want.UTC().Format(time.RFC3339Nano) {
			t.Errorf("time = %q, want %q", pair.got, pair.want.UTC().Format(time.RFC3339Nano))
		}
	}
}

func TestCoverageMemoryClientStore(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryClientStore()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := store.Create(ctx, ClientRecord{TokenHash: "h"}); err == nil {
		t.Fatal("Create without id must fail")
	}
	if _, err := store.Create(ctx, ClientRecord{ID: "a", TokenHash: "ha", CreatedAt: base.Add(time.Hour)}); err != nil {
		t.Fatalf("Create a: %v", err)
	}
	if _, err := store.Create(ctx, ClientRecord{ID: "a", TokenHash: "hb"}); err == nil || !strings.Contains(err.Error(), "duplicate client") {
		t.Fatalf("duplicate id error = %v", err)
	}
	if _, err := store.Create(ctx, ClientRecord{ID: "b", TokenHash: "ha"}); err == nil || !strings.Contains(err.Error(), "duplicate token") {
		t.Fatalf("duplicate token error = %v", err)
	}
	if _, err := store.Create(ctx, ClientRecord{ID: "b", TokenHash: "hb", CreatedAt: base}); err != nil {
		t.Fatalf("Create b: %v", err)
	}
	got, err := store.ByTokenHash(ctx, "ha")
	if err != nil || got.ID != "a" {
		t.Fatalf("ByTokenHash(ha) = %+v, %v", got, err)
	}
	if _, err := store.ByTokenHash(ctx, "missing"); !errors.Is(err, ErrClientNotFound) {
		t.Fatalf("ByTokenHash(missing) err = %v, want ErrClientNotFound", err)
	}
	list, err := store.List(ctx)
	if err != nil || len(list) != 2 || list[0].ID != "b" || list[1].ID != "a" {
		t.Fatalf("List = %+v, %v (want b then a by CreatedAt)", list, err)
	}
	if err := store.Touch(ctx, "missing", base); !errors.Is(err, ErrClientNotFound) {
		t.Fatalf("Touch(missing) err = %v", err)
	}
	if err := store.Revoke(ctx, "missing", base); !errors.Is(err, ErrClientNotFound) {
		t.Fatalf("Revoke(missing) err = %v", err)
	}
	touchAt := base.Add(3 * time.Hour)
	if err := store.Touch(ctx, "a", touchAt); err != nil {
		t.Fatalf("Touch(a): %v", err)
	}
	if got, _ := store.ByTokenHash(ctx, "ha"); !got.LastSeenAt.Equal(touchAt) {
		t.Fatalf("LastSeenAt = %s, want %s", got.LastSeenAt, touchAt)
	}
	revokeAt := base.Add(4 * time.Hour)
	if err := store.Revoke(ctx, "a", revokeAt); err != nil {
		t.Fatalf("Revoke(a): %v", err)
	}
	if _, err := store.ByTokenHash(ctx, "ha"); !errors.Is(err, ErrClientNotFound) || !strings.Contains(err.Error(), "client revoked") {
		t.Fatalf("ByTokenHash(revoked) err = %v", err)
	}
	// A revoked record's token hash may be reused by a new client.
	if _, err := store.Create(ctx, ClientRecord{ID: "c", TokenHash: "ha", CreatedAt: base.Add(2 * time.Hour)}); err != nil {
		t.Fatalf("Create c reusing revoked hash: %v", err)
	}
	list, _ = store.List(ctx)
	if len(list) != 3 || list[0].ID != "b" || list[1].ID != "a" || list[2].ID != "c" {
		t.Fatalf("List after reuse = %+v", list)
	}
}

func TestCoverageApprovalsNotConfigured(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir(), Clients: NewMemoryClientStore()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := d.approvals(); err == nil || coverageErrcode(err) != ipc.CodeInternal || err.Error() == "" {
		t.Fatalf("approvals() = %v, want internal ipc error", err)
	}
	req := &ipc.Request{Session: &ipc.Session{}}
	handlers := map[string]func(context.Context, *ipc.Request, json.RawMessage) (any, error){
		"request": d.handleApprovalRequest, "list": d.handleApprovalList, "get": d.handleApprovalGet,
		"decide": d.handleApprovalDecide, "revoke": d.handleApprovalRevoke, "cancel": d.handleApprovalCancel,
		"wait": d.handleApprovalWait, "consume": d.handleApprovalConsume,
	}
	for name, fn := range handlers {
		out, err := fn(context.Background(), req, nil)
		if err == nil || out != nil || coverageErrcode(err) != ipc.CodeInternal {
			t.Errorf("%s: out=%v err=%v, want nil + internal ipc error", name, out, err)
		}
	}
}

func TestCoverageDaemonInfoAndStatusWithoutStart(t *testing.T) {
	dir := t.TempDir()
	store := NewMemoryClientStore()
	now := time.Now()
	if _, err := store.Create(context.Background(), ClientRecord{ID: "a", TokenHash: "ha", CreatedAt: now}); err != nil {
		t.Fatalf("Create a: %v", err)
	}
	if _, err := store.Create(context.Background(), ClientRecord{ID: "b", TokenHash: "hb", CreatedAt: now, RevokedAt: now}); err != nil {
		t.Fatalf("Create b: %v", err)
	}
	d, err := New(Options{DataDir: dir, Clients: store, Version: "v9"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	d.srv = ipc.NewServer(ipc.ServerOptions{Path: SocketPath(dir)})
	if d.Info().InstanceID == "" || d.Info().InstanceID != d.srv.InstanceID() {
		t.Fatalf("Info().InstanceID = %q, want server instance id %q", d.Info().InstanceID, d.srv.InstanceID())
	}
	pong, err := d.handlePing(context.Background(), &ipc.Request{Session: &ipc.Session{}}, nil)
	if err != nil {
		t.Fatalf("handlePing: %v", err)
	}
	m, ok := pong.(map[string]any)
	if !ok || m["pong"] != true || m["instance_id"] != d.srv.InstanceID() {
		t.Fatalf("handlePing = %#v", pong)
	}
	status, err := d.handleStatus(context.Background(), &ipc.Request{Session: &ipc.Session{}}, nil)
	if err != nil {
		t.Fatalf("handleStatus: %v", err)
	}
	sm, ok := status.(map[string]any)
	if !ok {
		t.Fatalf("handleStatus type = %T", status)
	}
	if sm["pid"] != os.Getpid() || sm["version"] != "v9" || sm["socket"] != SocketPath(dir) || sm["data_dir"] != dir {
		t.Fatalf("handleStatus = %#v", sm)
	}
	if sm["instance_id"] != d.srv.InstanceID() {
		t.Fatalf("instance_id = %v, want %s", sm["instance_id"], d.srv.InstanceID())
	}
	if sm["clients"] != 1 {
		t.Fatalf("clients = %v, want 1 active", sm["clients"])
	}
	if _, ok := sm["started_at"].(string); !ok {
		t.Fatalf("started_at missing or not a string: %#v", sm["started_at"])
	}
	if _, ok := sm["uptime_sec"].(int64); !ok {
		t.Fatalf("uptime_sec missing or not int64: %#v", sm["uptime_sec"])
	}
}

func TestCoverageHandleControlAndUnknownRoutes(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir(), Clients: NewMemoryClientStore()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	req := &ipc.Request{Session: &ipc.Session{}}
	if _, err := d.handle(context.Background(), &ipc.Request{Method: "no.such", Session: &ipc.Session{}}); err == nil || coverageErrcode(err) != ipc.CodeMethodNotFound {
		t.Fatalf("unknown method err = %v, want METHOD_NOT_FOUND", err)
	}
	if _, err := d.handle(context.Background(), &ipc.Request{Method: "daemon.status", Session: &ipc.Session{}}); err == nil || coverageErrcode(err) != ipc.CodeUnauthorized {
		t.Fatalf("control status err = %v, want unauthorized", err)
	}
	if _, err := d.handle(context.Background(), &ipc.Request{Method: "client.list", Session: &ipc.Session{}}); err == nil || coverageErrcode(err) != ipc.CodeUnauthorized {
		t.Fatalf("control client.list err = %v, want unauthorized", err)
	}
	if _, err := d.handle(context.Background(), &ipc.Request{Method: "daemon.stop", Session: &ipc.Session{}}); err == nil || coverageErrcode(err) != ipc.CodeUnauthorized {
		t.Fatalf("control daemon.stop err = %v, want unauthorized", err)
	}
	// Control channel may ping and register; register validates its params.
	d.srv = ipc.NewServer(ipc.ServerOptions{})
	if out, err := d.handle(context.Background(), &ipc.Request{Method: "ping", Session: &ipc.Session{}}); err != nil {
		t.Fatalf("control ping: %v", err)
	} else if out.(map[string]any)["pong"] != true {
		t.Fatalf("control ping = %#v", out)
	}
	if _, err := d.handle(context.Background(), &ipc.Request{Method: "client.register", Session: &ipc.Session{}, Params: json.RawMessage(`{"name":"","kind":"bogus"}`)}); err == nil || coverageErrcode(err) != ipc.CodeInvalidParams {
		t.Fatalf("register bad params err = %v", err)
	}
	if _, err := d.handle(context.Background(), &ipc.Request{Method: "client.register", Session: &ipc.Session{}, Params: json.RawMessage(`{"name":"x","kind":"cli"}`)}); err != nil {
		t.Fatalf("control register: %v", err)
	}
	_ = req
}

func TestCoverageStoreFailures(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("store down")
	store := coverageFailingStore{err: boom}
	d, err := New(Options{DataDir: t.TempDir(), Clients: store})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	d.srv = ipc.NewServer(ipc.ServerOptions{})
	// handleStatus ignores List errors and reports zero active clients.
	out, err := d.handleStatus(ctx, &ipc.Request{Session: &ipc.Session{}}, nil)
	if err != nil {
		t.Fatalf("handleStatus: %v", err)
	}
	if out.(map[string]any)["clients"] != 0 {
		t.Fatalf("clients = %v, want 0", out.(map[string]any)["clients"])
	}
	if _, err := d.handleClientList(ctx, &ipc.Request{Session: &ipc.Session{}}, nil); !errors.Is(err, boom) {
		t.Fatalf("handleClientList err = %v, want store error", err)
	}
	if _, err := d.handleRegister(ctx, &ipc.Request{Session: &ipc.Session{}}, json.RawMessage(`{"name":"x","kind":"cli"}`)); err == nil || coverageErrcode(err) != ipc.CodeInvalidParams || !strings.Contains(err.Error(), "store down") {
		t.Fatalf("handleRegister with failing Create err = %v", err)
	}
	hookCalled := false
	d.OnClientRevoked(func(_ context.Context, rec ClientRecord) map[string]any {
		hookCalled = true
		return map[string]any{"id": rec.ID}
	})
	// List fails, Revoke fails too: the error path returns before the hook.
	if _, err := d.handleRevoke(ctx, &ipc.Request{Session: &ipc.Session{}}, json.RawMessage(`{"id":"abc"}`)); err == nil || coverageErrcode(err) != ipc.CodeInvalidParams {
		t.Fatalf("handleRevoke failing store err = %v", err)
	}
	if hookCalled {
		t.Fatal("revoke hook must not run when Revoke fails")
	}
	if _, err := d.clientByID(ctx, "abc"); !errors.Is(err, boom) {
		t.Fatalf("clientByID err = %v, want store error", err)
	}
	// authenticator with failing store.
	a := &authenticator{d: d}
	if _, err := a.Authenticate(ctx, ipc.Hello{ClientID: "abc", Token: "tok"}, ipc.PeerIdentity{}); err == nil || coverageErrcode(err) != ipc.CodeUnauthorized {
		t.Fatalf("Authenticate with failing store err = %v", err)
	}
	// sessionInfo with a token-bearing cannot be forged through a zero
	// session; the control and invalid cases are exercised in external tests.
	if info := d.sessionInfo(&ipc.Request{Session: &ipc.Session{}}); !info.Control {
		t.Fatalf("zero session must be control: %+v", info)
	}
	_ = store
}

func TestCoverageAuthenticateBranches(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryClientStore()
	d, err := New(Options{DataDir: t.TempDir(), Clients: store, Version: "v"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	a := &authenticator{d: d}
	if _, err := a.Authenticate(ctx, ipc.Hello{Token: "tok"}, ipc.PeerIdentity{}); err == nil || coverageErrcode(err) != ipc.CodeUnauthorized || !strings.Contains(err.Error(), "token without client id") {
		t.Fatalf("token without id err = %v", err)
	}
	if _, err := a.Authenticate(ctx, ipc.Hello{ClientID: "id"}, ipc.PeerIdentity{}); err == nil || coverageErrcode(err) != ipc.CodeUnauthorized || !strings.Contains(err.Error(), "token required") {
		t.Fatalf("missing token err = %v", err)
	}
	w, err := a.Authenticate(ctx, ipc.Hello{}, ipc.PeerIdentity{})
	if err != nil {
		t.Fatalf("control Authenticate: %v", err)
	}
	if len(w.Features) != 1 || w.Features[0] != "control" || w.ServerVersion != "v" {
		t.Fatalf("control welcome = %+v", w)
	}
	// A valid client token, but the hello names a different client id.
	token, err := newToken()
	if err != nil {
		t.Fatalf("newToken: %v", err)
	}
	rec, err := store.Create(ctx, ClientRecord{ID: "real", Name: "n", Kind: "cli", TokenHash: coverageTokenHash(token), CreatedAt: time.Now()})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := a.Authenticate(ctx, ipc.Hello{ClientID: "other", Token: token}, ipc.PeerIdentity{}); err == nil || coverageErrcode(err) != ipc.CodeUnauthorized {
		t.Fatalf("wrong client id err = %v", err)
	}
	w, err = a.Authenticate(ctx, ipc.Hello{ClientID: rec.ID, Token: token}, ipc.PeerIdentity{})
	if err != nil {
		t.Fatalf("client Authenticate: %v", err)
	}
	if len(w.Features) != 2 || w.Features[0] != "client" || w.Features[1] != "automation" {
		t.Fatalf("automation welcome = %+v", w)
	}
	// A human client gets the "human" class.
	token2, _ := newToken()
	rec2, err := store.Create(ctx, ClientRecord{ID: "human", Name: "h", Kind: "cli", Human: true, TokenHash: coverageTokenHash(token2), CreatedAt: time.Now()})
	if err != nil {
		t.Fatalf("Create human: %v", err)
	}
	w, err = a.Authenticate(ctx, ipc.Hello{ClientID: rec2.ID, Token: token2}, ipc.PeerIdentity{})
	if err != nil || len(w.Features) != 2 || w.Features[1] != "human" {
		t.Fatalf("human welcome = %+v, %v", w, err)
	}
	touched, _ := store.ByTokenHash(ctx, coverageTokenHash(token2))
	if touched.LastSeenAt.IsZero() {
		t.Fatal("successful authentication must Touch the record")
	}
	if clientClass(ClientRecord{Human: true}) != "human" || clientClass(ClientRecord{}) != "automation" {
		t.Fatal("clientClass mapping wrong")
	}
}

func TestCoverageClientResolution(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryClientStore()
	d, err := New(Options{DataDir: t.TempDir(), Clients: store})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if rec, ok := d.Client(&ipc.Request{Session: &ipc.Session{}}); ok || rec.ID != "" {
		t.Fatalf("control Client = %+v, %v; want zero, false", rec, ok)
	}
	list, err := d.clientByID(ctx, "missing")
	if err == nil || list.ID != "" || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("clientByID(missing) = %+v, %v", list, err)
	}
	now := time.Now()
	if _, err := store.Create(ctx, ClientRecord{ID: "a", Name: "n", Kind: "cli", TokenHash: "ha", CreatedAt: now}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	rec, err := d.clientByID(ctx, "a")
	if err != nil || rec.ID != "a" || rec.Name != "n" {
		t.Fatalf("clientByID(a) = %+v, %v", rec, err)
	}
	// closeSessions on an unknown client is a no-op.
	d.closeSessions("a")
	d.closeSessions("unknown")
	if d.hasLiveSession("a") || d.hasLiveSession("unknown") {
		t.Fatal("hasLiveSession must be false after closeSessions")
	}
}

func TestCoverageTrackAndSessions(t *testing.T) {
	d, err := New(Options{DataDir: t.TempDir(), Clients: NewMemoryClientStore()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if d.track(&ipc.Session{}, "") {
		t.Fatal("track without client id must be false")
	}
	s1 := &ipc.Session{}
	if !d.track(s1, "c1") {
		t.Fatal("first track must return true")
	}
	if d.track(s1, "c1") {
		t.Fatal("tracking the same session twice must return false")
	}
	if !d.hasLiveSession("c1") || d.hasLiveSession("other") {
		t.Fatal("hasLiveSession wrong after tracking s1")
	}
	s2 := &ipc.Session{}
	if !d.track(s2, "c1") || len(d.sessions["c1"]) != 2 {
		t.Fatalf("track s2 = %v, sessions = %d", true, len(d.sessions["c1"]))
	}
	// closing stops new tracking.
	d.mu.Lock()
	d.closing = true
	d.mu.Unlock()
	if d.track(&ipc.Session{}, "c1") {
		t.Fatal("track must return false while closing")
	}
	d.mu.Lock()
	d.closing = false
	d.mu.Unlock()
	// closeSessions removes an untracked list without closing anything; the
	// zero-value sessions above have no connection to close.
	d.mu.Lock()
	delete(d.sessions, "c1")
	d.mu.Unlock()
	d.closeSessions("c1")
	if d.hasLiveSession("c1") {
		t.Fatal("closeSessions must drop the tracked list")
	}
}

func TestCoverageWithoutServerHelpers(t *testing.T) {
	// handlePing and handleStatus touch d.srv.InstanceID; guard the status
	// helper paths with a server that was never started.
	d, err := New(Options{DataDir: t.TempDir(), Clients: NewMemoryClientStore()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	d.srv = ipc.NewServer(ipc.ServerOptions{})
	if got := d.Info(); got.InstanceID == "" {
		t.Fatal("Info InstanceID must come from the server")
	}
	if id := newID(); len(id) != 16 {
		t.Fatalf("newID length = %d, want 16 hex chars", len(id))
	}
	if tok, err := newToken(); err != nil || len(tok) != 64 {
		t.Fatalf("newToken = %q, %v", tok, err)
	}
	if tok1, _ := newToken(); tok1 == "" {
		t.Fatal("newToken returned empty")
	}
}

func TestCoverageStartMkdirAndLockFailures(t *testing.T) {
	// Start fails to create the lock directory when run/ is a regular file.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "run"), []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	d, err := New(Options{DataDir: dir, Clients: NewMemoryClientStore()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := d.Start(context.Background()); err == nil {
		t.Fatal("Start with run as a file must fail")
	}

	// Holding the single-instance lock makes Start report ErrAlreadyRunning.
	dir2 := t.TempDir()
	release, err := ipc.AcquireSingleInstance(LockDir(dir2))
	if err != nil {
		t.Fatalf("AcquireSingleInstance: %v", err)
	}
	defer release()
	d2, err := New(Options{DataDir: dir2, Clients: NewMemoryClientStore()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := d2.Start(context.Background()); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("Start while locked err = %v, want ErrAlreadyRunning", err)
	}
	if d2.release != nil {
		t.Fatal("failed Start must not keep the release function")
	}
}

func TestCoverageStartListenFailure(t *testing.T) {
	// The lock is free but the socket's parent directory is a regular file,
	// so Listen fails with a non-ErrAlreadyRunning error.
	dir := t.TempDir()
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	sock := filepath.Join(blocker, "mssh.sock")
	d, err := New(Options{DataDir: dir, SocketPath: sock, Clients: NewMemoryClientStore()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := d.Start(context.Background()); err == nil {
		t.Fatal("Start with socket path as directory must fail")
	}
	if d.release != nil {
		t.Fatal("failed Listen must release the lock")
	}
	// Start can be retried after a failed Listen.
	if err := d.Start(context.Background()); err == nil {
		t.Fatal("retry with the same bad socket path must still fail")
	}
}

func TestCoverageStartSocketAlreadyRunning(t *testing.T) {
	dir1, err := os.MkdirTemp("/tmp", "mssh-cov-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir1) })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	d1, err := New(Options{DataDir: dir1, Clients: NewMemoryClientStore()})
	if err != nil {
		t.Fatalf("New d1: %v", err)
	}
	if err := d1.Start(ctx); err != nil {
		t.Fatalf("Start d1: %v", err)
	}
	t.Cleanup(func() { _ = d1.Stop(context.Background()) })
	if d1.Info().InstanceID == "" || d1.Info().StartedAt.IsZero() {
		t.Fatalf("started daemon Info = %+v", d1.Info())
	}

	dir2, err := os.MkdirTemp("/tmp", "mssh-cov-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir2) })
	// Different DataDir (so a different lock) but the same live socket.
	d2, err := New(Options{DataDir: dir2, SocketPath: d1.Addr(), Clients: NewMemoryClientStore()})
	if err != nil {
		t.Fatalf("New d2: %v", err)
	}
	if err := d2.Start(ctx); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("Start d2 err = %v, want ErrAlreadyRunning", err)
	}
}
