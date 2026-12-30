package daemon_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/approval"
	"mssh/internal/daemon"
	"mssh/internal/ipc"
)

const (
	anyClient = "any-client"
	mcpKind   = "mcp"
)

// shortDataDir keeps the socket path under the 104-byte limit of macOS
// unix sockets (t.TempDir lives under a long /var/folders path).
func shortDataDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "mssh-d-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func startDaemon(t *testing.T, dataDir string, opts ...func(*daemon.Options)) *daemon.Daemon {
	t.Helper()
	o := daemon.Options{VerifyHuman: func(context.Context, string, bool) bool { return true },
		DataDir:   dataDir,
		Version:   "test",
		Clients:   daemon.NewMemoryClientStore(),
		Approvals: approval.NewService(approval.NewMemoryStore()),
	}
	for _, f := range opts {
		f(&o)
	}
	d, err := daemon.New(o)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		_ = d.Stop(context.Background())
	})
	if err := d.Start(ctx); err != nil {
		t.Fatal(err)
	}
	return d
}

func register(t *testing.T, addr, name, kind string, human bool) (id, token string) {
	t.Helper()
	c := control(t, addr)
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

func control(t *testing.T, addr string) *ipc.Client {
	t.Helper()
	c, err := ipc.Dial(context.Background(), addr, ipc.Hello{Protocol: ipc.ProtocolVersion, ClientVersion: "test", ClientID: ""}, ipc.DialOptions{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("control dial: %v", err)
	}
	return c
}

func dialClient(t *testing.T, addr, id, token string) (*ipc.Client, error) {
	t.Helper()
	return ipc.Dial(context.Background(), addr, ipc.Hello{Protocol: ipc.ProtocolVersion, ClientVersion: "test", ClientID: id, Token: token}, ipc.DialOptions{Timeout: 2 * time.Second})
}

func mustDial(t *testing.T, addr, id, token string) *ipc.Client {
	t.Helper()
	c, err := dialClient(t, addr, id, token)
	if err != nil {
		t.Fatalf("dial %s: %v", id, err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestStartCreatesSocketAndSecondInstanceFails(t *testing.T) {
	data := shortDataDir(t)
	d := startDaemon(t, data)

	info, err := os.Stat(d.Addr())
	if err != nil {
		t.Fatalf("socket: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode %o, want 0600", info.Mode().Perm())
	}
	dir, err := os.Stat(filepath.Dir(d.Addr()))
	if err != nil || dir.Mode().Perm() != 0o700 {
		t.Fatalf("run dir: %v %v", dir, err)
	}
	second, err := daemon.New(daemon.Options{DataDir: data, Version: "test", Clients: daemon.NewMemoryClientStore()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Stop(context.Background()) }()
	if err := second.Start(context.Background()); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("second instance must fail with already running: %v", err)
	}
}

func TestRegisterIssuesTokenOnceAndAuthenticates(t *testing.T) {
	data := shortDataDir(t)
	d := startDaemon(t, data)

	id, token := register(t, d.Addr(), "cli", "cli", true)
	if len(token) != 64 || id == "" {
		t.Fatalf("token/id: %q %q", token, id)
	}
	c := mustDial(t, d.Addr(), id, token)
	var status struct {
		PID int `json:"pid"`
	}
	if err := c.Call(context.Background(), "daemon.status", nil, &status); err != nil || status.PID != os.Getpid() {
		t.Fatalf("status: %+v %v", status, err)
	}

	// The token is never stored in clear text.
	var list []map[string]any
	if err := c.Call(context.Background(), "client.list", nil, &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("clients: %+v", list)
	}
	for k, v := range list[0] {
		if v == token {
			t.Fatalf("client list leaks the token in field %q", k)
		}
	}

	if _, err := dialClient(t, d.Addr(), id, "wrong-token"); err == nil {
		t.Fatal("wrong token must be rejected")
	}
	if _, err := dialClient(t, d.Addr(), "ghost", token); err == nil {
		t.Fatal("unknown client must be rejected")
	}
	// A registered client cannot use the control endpoint.
	if err := c.Call(context.Background(), "client.register", map[string]any{"name": "x", "kind": "cli"}, nil); err == nil {
		t.Fatal("client.register must be limited to the control session")
	}
}

func TestRevokeRequiresHumanAndRejectsFurtherConnections(t *testing.T) {
	data := shortDataDir(t)
	d := startDaemon(t, data)
	agentID, agentToken := register(t, d.Addr(), "agent", mcpKind, false)
	opsID, opsToken := register(t, d.Addr(), "ops", "cli", true)

	agent := mustDial(t, d.Addr(), agentID, agentToken)
	if err := agent.Call(context.Background(), "client.revoke", map[string]any{"id": opsID}, nil); err == nil {
		t.Fatal("an automation client must not revoke clients")
	}
	ops := mustDial(t, d.Addr(), opsID, opsToken)
	var res struct {
		ID string `json:"id"`
	}
	if err := ops.Call(context.Background(), "client.revoke", map[string]any{"id": agentID}, &res); err != nil || res.ID != agentID {
		t.Fatalf("revoke: %+v %v", res, err)
	}
	// The revoked session is closed and reconnecting fails.
	select {
	case <-agent.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("revoked session was not closed")
	}
	if _, err := dialClient(t, d.Addr(), agentID, agentToken); err == nil {
		t.Fatal("revoked client must not reconnect")
	}
}

func TestApprovalsRoundTripThroughDaemon(t *testing.T) {
	data := shortDataDir(t)
	d := startDaemon(t, data)
	agentID, agentToken := register(t, d.Addr(), "agent", mcpKind, false)
	opsID, opsToken := register(t, d.Addr(), "ops", "cli", true)
	agent := mustDial(t, d.Addr(), agentID, agentToken)
	ops := mustDial(t, d.Addr(), opsID, opsToken)
	ctx := context.Background()

	var item daemon.ApprovalItem
	if err := agent.Call(ctx, "approval.request", map[string]any{
		"action": "service.restart", "subject": `{"unit":"api"}`, "reason": "deployed", "ttl_seconds": 60,
	}, &item); err != nil {
		t.Fatal(err)
	}
	if item.ID == "" || item.Status != "pending" || item.Requester != agentID {
		t.Fatalf("item: %+v", item)
	}
	// The agent cannot decide its own request and automation never decides.
	if err := agent.Call(ctx, "approval.decide", map[string]any{"id": item.ID, "approve": true}, nil); err == nil {
		t.Fatal("agent must not decide")
	}
	var pending []daemon.ApprovalItem
	if err := ops.Call(ctx, "approval.list", nil, &pending); err != nil || len(pending) != 1 {
		t.Fatalf("pending: %+v %v", pending, err)
	}
	var decided daemon.ApprovalItem
	if err := ops.Call(ctx, "approval.decide", map[string]any{"id": item.ID, "approve": true, "reason": "ok"}, &decided); err != nil {
		t.Fatal(err)
	}
	if decided.Status != "approved" || decided.Approver != opsID {
		t.Fatalf("decided: %+v", decided)
	}
	// Wait returns immediately once decided.
	var got daemon.ApprovalItem
	if err := agent.Call(ctx, "approval.wait", map[string]any{"id": item.ID}, &got); err != nil || got.Status != "approved" {
		t.Fatalf("wait: %+v %v", got, err)
	}
	var consumed daemon.ApprovalItem
	if err := agent.Call(ctx, "approval.consume", map[string]any{"id": item.ID}, &consumed); err != nil || consumed.UsedAt == "" {
		t.Fatalf("consume: %+v %v", consumed, err)
	}
}

func TestStopIsHumanOnlyAndGraceful(t *testing.T) {
	data := shortDataDir(t)
	d := startDaemon(t, data)
	agentID, agentToken := register(t, d.Addr(), "agent", mcpKind, false)
	opsID, opsToken := register(t, d.Addr(), "ops", "cli", true)
	agent := mustDial(t, d.Addr(), agentID, agentToken)
	ops := mustDial(t, d.Addr(), opsID, opsToken)
	ctx := context.Background()

	if err := agent.Call(ctx, "daemon.stop", nil, nil); err == nil {
		t.Fatal("automation must not stop the daemon")
	}
	if err := ops.Call(ctx, "daemon.stop", nil, nil); err != nil && !strings.Contains(err.Error(), "closed") {
		t.Fatalf("stop: %v", err)
	}
	select {
	case <-d.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not stop")
	}
	if _, err := os.Stat(d.Addr()); !os.IsNotExist(err) {
		t.Fatalf("socket must be removed after stop: %v", err)
	}
	_ = agent
	_ = ops
}

func TestEnsureRunningConnectsToRunningDaemon(t *testing.T) {
	data := shortDataDir(t)
	d := startDaemon(t, data)
	spawned := false
	if err := daemon.EnsureRunning(context.Background(), data, func(_ context.Context) error {
		spawned = true
		return nil
	}, 2*time.Second); err != nil {
		t.Fatalf("ensure running: %v", err)
	}
	if spawned {
		t.Fatal("spawn must not run when the daemon is already up")
	}
	_ = d
}

func TestEnsureRunningStartsDaemonAndSurvivesContention(t *testing.T) {
	data := shortDataDir(t)
	var mu sync.Mutex
	spawns := 0
	var started []*daemon.Daemon
	spawn := func(ctx context.Context) error {
		d, err := daemon.New(daemon.Options{DataDir: data, Version: "test", Clients: daemon.NewMemoryClientStore()})
		if err != nil {
			return err
		}
		mu.Lock()
		spawns++
		started = append(started, d)
		mu.Unlock()
		go func() { _ = d.Start(ctx) }()
		return nil
	}
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		for _, d := range started {
			_ = d.Stop(context.Background())
		}
	})
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- daemon.EnsureRunning(context.Background(), data, spawn, 5*time.Second)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("ensure running: %v", err)
		}
	}
	mu.Lock()
	n := spawns
	mu.Unlock()
	if n == 0 {
		t.Fatal("no process started the daemon")
	}
	if n > 1 {
		t.Logf("spawn ran %d times under contention (losers exit with already-running)", n)
	}
	// Exactly one daemon owns the socket: the losers must have exited.
	c, err := ipc.Dial(context.Background(), daemon.SocketPath(data), ipc.Hello{Protocol: ipc.ProtocolVersion, ClientVersion: "test"}, ipc.DialOptions{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("dial after start: %v", err)
	}
	_ = c.Close()
}

func TestClientClaimAloneDoesNotAuthorizeManagement(t *testing.T) {
	d := startDaemon(t, shortDataDir(t), func(o *daemon.Options) { o.VerifyHuman = nil })
	id, tok := register(t, d.Addr(), "unverified", "cli", true)
	c := mustDial(t, d.Addr(), id, tok)
	if err := c.Call(t.Context(), "client.list", nil, nil); err == nil {
		t.Fatal("unverified client.list succeeded")
	}
	if err := c.Call(t.Context(), "daemon.stop", nil, nil); err == nil {
		t.Fatal("unverified management request succeeded")
	}
}

func TestRegisterRejectsDuplicateActiveName(t *testing.T) {
	d := startDaemon(t, shortDataDir(t))
	id1, _ := register(t, d.Addr(), "shared-name", "mcp", false)
	ctrl, err := ipc.Dial(context.Background(), d.Addr(), ipc.Hello{Protocol: ipc.ProtocolVersion, ClientVersion: "test"}, ipc.DialOptions{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ctrl.Close() }()
	var res map[string]any
	if err := ctrl.Call(context.Background(), "client.register", map[string]any{"name": "shared-name", "kind": "mcp"}, &res); err == nil {
		t.Fatalf("duplicate active name registration succeeded: %+v", res)
	}
	_ = id1
}
