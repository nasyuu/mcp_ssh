package daemon_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"mssh/internal/approval"
	"mssh/internal/daemon"
	"mssh/internal/ipc"
)

func coverageHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func coverageCode(err error) string {
	var e *ipc.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func coverageWait(t *testing.T, ch <-chan string, what string) string {
	t.Helper()
	select {
	case id := <-ch:
		return id
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		return ""
	}
}

func coverageExpectNoEvent(t *testing.T, ch <-chan string, what string) {
	t.Helper()
	select {
	case id := <-ch:
		t.Fatalf("unexpected %s for %s", what, id)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestCoverageDaemonHooksAndCustomRoutes(t *testing.T) {
	data := shortDataDir(t)
	connected := make(chan string, 16)
	disconnected := make(chan string, 16)
	revoked := make(chan string, 8)
	var d *daemon.Daemon
	d = startDaemon(t, data, func(o *daemon.Options) {
		o.Handler = func(r daemon.Router) {
			r.Handle("coverage.whoami", false, func(_ context.Context, req *ipc.Request, _ json.RawMessage) (any, error) {
				rec, ok := d.Client(req)
				if !ok {
					return nil, errors.New("no client")
				}
				return map[string]any{"id": rec.ID, "name": rec.Name}, nil
			})
			r.Handle("coverage.boom", false, func(context.Context, *ipc.Request, json.RawMessage) (any, error) {
				return nil, errors.New("handler exploded")
			})
			r.Handle("coverage.human", true, func(context.Context, *ipc.Request, json.RawMessage) (any, error) {
				return "human-ok", nil
			})
			r.OnClientConnected(func(_ context.Context, rec daemon.ClientRecord) { connected <- rec.ID })
			r.OnClientDisconnected(func(_ context.Context, rec daemon.ClientRecord) { disconnected <- rec.ID })
			r.OnClientRevoked(func(_ context.Context, rec daemon.ClientRecord) map[string]any {
				revoked <- rec.ID
				return map[string]any{"cleanup": "done"}
			})
		}
	})
	ctx := context.Background()

	// Control session: ping works, everything else is refused.
	ctrl := control(t, d.Addr())
	defer func() { _ = ctrl.Close() }()
	var pong map[string]any
	if err := ctrl.Call(ctx, "ping", nil, &pong); err != nil {
		t.Fatalf("control ping: %v", err)
	}
	if pong["pong"] != true || pong["instance_id"] != d.Info().InstanceID {
		t.Fatalf("control ping = %#v", pong)
	}
	for _, m := range []string{"daemon.status", "daemon.stop", "client.list", "client.revoke", "approval.list"} {
		if err := ctrl.Call(ctx, m, nil, nil); err == nil || coverageCode(err) != ipc.CodeUnauthorized {
			t.Errorf("control %s err = %v, want UNAUTHORIZED", m, err)
		}
	}

	// Registration validation through the real control channel.
	for name, params := range map[string]map[string]any{
		"empty name":   {"name": "", "kind": "cli"},
		"blank name":   {"name": "   ", "kind": "cli"},
		"long name":    {"name": strings.Repeat("a", 65), "kind": "cli"},
		"bad kind":     {"name": "x", "kind": "web"},
		"wrong type":   {"name": 7, "kind": "cli"},
		"unknown key":  {"name": "x", "kind": "cli", "extra": true},
		"missing kind": {"name": "x"},
	} {
		if err := ctrl.Call(ctx, "client.register", params, nil); err == nil || coverageCode(err) != ipc.CodeInvalidParams {
			t.Errorf("register %s err = %v, want INVALID_PARAMS", name, err)
		}
	}

	agentID, agentToken := register(t, d.Addr(), "agent", mcpKind, true)
	agent := mustDial(t, d.Addr(), agentID, agentToken)
	if err := agent.Call(ctx, "client.register", map[string]any{"name": "x", "kind": "cli"}, nil); err == nil || coverageCode(err) != ipc.CodeUnauthorized {
		t.Fatalf("agent client.register err = %v", err)
	}
	if got := coverageWait(t, connected, "agent connect hook"); got != agentID {
		t.Fatalf("connected = %q, want %q", got, agentID)
	}
	var who struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := agent.Call(ctx, "coverage.whoami", nil, &who); err != nil || who.ID != agentID || who.Name != "agent" {
		t.Fatalf("whoami = %+v, %v", who, err)
	}
	// A second request on the same session must not re-run the connect hook.
	if err := agent.Call(ctx, "coverage.whoami", nil, &who); err != nil {
		t.Fatalf("second whoami: %v", err)
	}
	coverageExpectNoEvent(t, connected, "connected event on existing session")
	// Handler errors are logged and redacted to a generic internal error.
	if err := agent.Call(ctx, "coverage.boom", nil, nil); err == nil || coverageCode(err) != ipc.CodeInternal {
		t.Fatalf("boom err = %v, want INTERNAL_ERROR", err)
	}
	if err := agent.Call(ctx, "no.such.method", nil, nil); err == nil || coverageCode(err) != ipc.CodeMethodNotFound {
		t.Fatalf("unknown method err = %v, want METHOD_NOT_FOUND", err)
	}
	// Registered as mcp with human=true: mcp is always automation.
	if err := agent.Call(ctx, "coverage.human", nil, nil); err == nil || coverageCode(err) != ipc.CodeUnauthorized {
		t.Fatalf("automation human-only err = %v", err)
	}

	// A human CLI client may call human-only routes.
	opsID, opsToken := register(t, d.Addr(), "ops", "cli", true)
	ops := mustDial(t, d.Addr(), opsID, opsToken)
	var allowed string
	if err := ops.Call(ctx, "coverage.human", nil, &allowed); err != nil || allowed != "human-ok" {
		t.Fatalf("human route = %q, %v", allowed, err)
	}
	if got := coverageWait(t, connected, "ops connect hook"); got != opsID {
		t.Fatalf("connected = %q, want %q", got, opsID)
	}
	// human=true with kind=mcp must not be treated as human.
	if rec, ok := coverageFindClient(t, ops, agentID); ok && rec.Human {
		t.Fatalf("mcp client recorded as human: %+v", rec)
	}

	// Revoke validation and failure branches.
	if err := ops.Call(ctx, "client.revoke", map[string]any{}, nil); err == nil || coverageCode(err) != ipc.CodeInvalidParams {
		t.Fatalf("revoke empty id err = %v", err)
	}
	if err := ops.Call(ctx, "client.revoke", map[string]any{"id": "ghost"}, nil); err == nil || coverageCode(err) != ipc.CodeInvalidParams {
		t.Fatalf("revoke ghost err = %v", err)
	}
	if err := ops.Call(ctx, "client.revoke", map[string]any{"id": agentID, "extra": 1}, nil); err == nil || coverageCode(err) != ipc.CodeInvalidParams {
		t.Fatalf("revoke unknown field err = %v", err)
	}
	var rev map[string]any
	if err := ops.Call(ctx, "client.revoke", map[string]any{"id": agentID}, &rev); err != nil {
		t.Fatalf("revoke agent: %v", err)
	}
	if rev["id"] != agentID || rev["cleanup"] != "done" || rev["revoked_at"] == nil {
		t.Fatalf("revoke response = %#v", rev)
	}
	if got := coverageWait(t, revoked, "revoke hook"); got != agentID {
		t.Fatalf("revoked hook = %q, want %q", got, agentID)
	}
	select {
	case <-agent.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("revoked session was not closed")
	}
	// Revocation closes the session; it is not a disconnect.
	coverageExpectNoEvent(t, disconnected, "disconnected event for revoked client")

	// Closing a normal session fires the disconnect hook.
	_ = ops.Close()
	if got := coverageWait(t, disconnected, "ops disconnect hook"); got != opsID {
		t.Fatalf("disconnected = %q, want %q", got, opsID)
	}
}

func coverageFindClient(t *testing.T, c *ipc.Client, id string) (daemon.ClientRecord, bool) {
	t.Helper()
	var list []daemon.ClientRecord
	if err := c.Call(context.Background(), "client.list", nil, &list); err != nil {
		t.Fatalf("client.list: %v", err)
	}
	for _, rec := range list {
		if rec.ID == id {
			return rec, true
		}
	}
	return daemon.ClientRecord{}, false
}

func TestCoverageDaemonMultipleSessions(t *testing.T) {
	data := shortDataDir(t)
	connected := make(chan string, 16)
	disconnected := make(chan string, 16)
	d := startDaemon(t, data, func(o *daemon.Options) {
		o.Handler = func(r daemon.Router) {
			r.OnClientConnected(func(_ context.Context, rec daemon.ClientRecord) { connected <- rec.ID })
			r.OnClientDisconnected(func(_ context.Context, rec daemon.ClientRecord) { disconnected <- rec.ID })
		}
	})
	id, token := register(t, d.Addr(), "multi", "cli", false)
	// Each dial of the same client is its own session; hooks run on the
	// session's first request.
	c1 := mustDial(t, d.Addr(), id, token)
	var pong map[string]any
	if err := c1.Call(context.Background(), "ping", nil, &pong); err != nil {
		t.Fatalf("c1 ping: %v", err)
	}
	if got := coverageWait(t, connected, "first connect"); got != id {
		t.Fatalf("connected = %q", got)
	}
	c2 := mustDial(t, d.Addr(), id, token)
	if err := c2.Call(context.Background(), "ping", nil, &pong); err != nil {
		t.Fatalf("c2 ping: %v", err)
	}
	if got := coverageWait(t, connected, "second connect"); got != id {
		t.Fatalf("connected = %q", got)
	}
	// Closing one of two sessions fires disconnect and immediately re-fires
	// connect because a live session remains.
	_ = c1.Close()
	if got := coverageWait(t, disconnected, "disconnect with one session left"); got != id {
		t.Fatalf("disconnected = %q", got)
	}
	if got := coverageWait(t, connected, "reconnect while session remains"); got != id {
		t.Fatalf("reconnected = %q", got)
	}
	// Closing the last session fires disconnect with no follow-up connect.
	_ = c2.Close()
	if got := coverageWait(t, disconnected, "last disconnect"); got != id {
		t.Fatalf("disconnected = %q", got)
	}
	coverageExpectNoEvent(t, connected, "connect event after last session closed")
}

func TestCoverageDaemonRevokeUnnamedRecord(t *testing.T) {
	data := shortDataDir(t)
	store := daemon.NewMemoryClientStore()
	const unnamedToken = "coverage-unnamed-token"
	ctx := context.Background()
	if _, err := store.Create(ctx, daemon.ClientRecord{
		ID: "noname", Name: "", Kind: "cli", TokenHash: coverageHash(unnamedToken), CreatedAt: time.Now(),
	}); err != nil {
		t.Fatalf("Create unnamed: %v", err)
	}
	revoked := make(chan string, 4)
	d := startDaemon(t, data, func(o *daemon.Options) {
		o.Clients = store
		o.Handler = func(r daemon.Router) {
			r.OnClientRevoked(func(_ context.Context, rec daemon.ClientRecord) map[string]any {
				revoked <- rec.ID
				return map[string]any{"saw_name": rec.Name == ""}
			})
		}
	})
	opsID, opsToken := register(t, d.Addr(), "ops", "cli", true)
	ops := mustDial(t, d.Addr(), opsID, opsToken)
	client := mustDial(t, d.Addr(), "noname", unnamedToken)
	// The session is only tracked once it sends its first request.
	if err := client.Call(ctx, "ping", nil, nil); err != nil {
		t.Fatalf("noname ping: %v", err)
	}
	var rev map[string]any
	if err := ops.Call(ctx, "client.revoke", map[string]any{"id": "noname"}, &rev); err != nil {
		t.Fatalf("revoke unnamed: %v", err)
	}
	if rev["saw_name"] != true {
		t.Fatalf("revoke hook did not receive the empty name: %#v", rev)
	}
	select {
	case id := <-revoked:
		if id != "noname" {
			t.Fatalf("revoked hook id = %q", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("revoke hook not called")
	}
	select {
	case <-client.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("revoked unnamed session not closed")
	}
}

func TestCoverageDaemonApprovalErrors(t *testing.T) {
	data := shortDataDir(t)
	d := startDaemon(t, data)
	ctx := context.Background()
	agentID, agentToken := register(t, d.Addr(), "agent", mcpKind, false)
	opsID, opsToken := register(t, d.Addr(), "ops", "cli", true)
	agent := mustDial(t, d.Addr(), agentID, agentToken)
	ops := mustDial(t, d.Addr(), opsID, opsToken)

	// invalid approval.request payloads map to INVALID_PARAMS.
	for name, params := range map[string]map[string]any{
		"missing action": {"subject": "s"},
		"missing subj":   {"action": "a"},
		"negative ttl":   {"action": "a", "subject": "s", "ttl_seconds": -1},
		"unknown scope":  {"action": "a", "subject": "s", "scope": "forever"},
		"unknown field":  {"action": "a", "subject": "s", "extra": 1},
		"wrong type":     {"action": 5, "subject": "s"},
	} {
		if err := agent.Call(ctx, "approval.request", params, nil); err == nil || coverageCode(err) != ipc.CodeInvalidParams {
			t.Errorf("approval.request %s err = %v, want INVALID_PARAMS", name, err)
		}
	}
	// Invalid params on the read/wait/consume handlers.
	for _, tc := range []struct {
		method string
		client *ipc.Client
		params any
	}{
		{"approval.get", agent, map[string]any{"id": 5}},
		{"approval.get", agent, map[string]any{"id": "x", "extra": 1}},
		{"approval.cancel", agent, map[string]any{"id": 5}},
		{"approval.wait", agent, map[string]any{"id": 5}},
		{"approval.consume", agent, map[string]any{"id": 5}},
		{"approval.decide", ops, map[string]any{"id": 5}},
		{"approval.decide", ops, map[string]any{"id": "x", "extra": 1}},
		{"approval.revoke", ops, map[string]any{"id": 5}},
		{"approval.revoke", ops, map[string]any{"id": "x", "extra": 1}},
	} {
		if err := tc.client.Call(ctx, tc.method, tc.params, nil); err == nil || coverageCode(err) != ipc.CodeInvalidParams {
			t.Errorf("%s %v err = %v, want INVALID_PARAMS", tc.method, tc.params, err)
		}
	}
	// Unknown ids map through notFoundOrInternal.
	for _, tc := range []struct {
		method string
		client *ipc.Client
		params map[string]any
	}{
		{"approval.get", agent, map[string]any{"id": "ghost"}},
		{"approval.cancel", agent, map[string]any{"id": "ghost"}},
		{"approval.wait", agent, map[string]any{"id": "ghost"}},
		{"approval.consume", agent, map[string]any{"id": "ghost"}},
		{"approval.consume", agent, map[string]any{"id": "ghost", "plan_hash": "h"}},
		{"approval.decide", ops, map[string]any{"id": "ghost", "approve": true}},
		{"approval.revoke", ops, map[string]any{"id": "ghost", "reason": "r"}},
	} {
		err := tc.client.Call(ctx, tc.method, tc.params, nil)
		if err == nil || coverageCode(err) != ipc.CodeInvalidParams || !strings.Contains(err.Error(), "no such approval") {
			t.Errorf("%s %v err = %v, want INVALID_PARAMS no such approval", tc.method, tc.params, err)
		}
	}

	// Full lifecycle: request -> get -> list -> decide -> revoke -> wait.
	var item daemon.ApprovalItem
	if err := agent.Call(ctx, "approval.request", map[string]any{
		"action": "service.restart", "subject": `{"unit":"api"}`, "reason": "deployed",
		"scope": "plan", "plan_hash": "abc", "ttl_seconds": 60,
	}, &item); err != nil {
		t.Fatalf("approval.request: %v", err)
	}
	if item.Status != "pending" || item.Scope != "plan" || item.PlanHash != "abc" || item.ExpiresAt == "" {
		t.Fatalf("requested item = %+v", item)
	}
	var got daemon.ApprovalItem
	if err := agent.Call(ctx, "approval.get", map[string]any{"id": item.ID}, &got); err != nil || got.ID != item.ID || got.Status != "pending" {
		t.Fatalf("approval.get = %+v, %v", got, err)
	}
	var pending []daemon.ApprovalItem
	if err := agent.Call(ctx, "approval.list", nil, &pending); err != nil || len(pending) != 1 {
		t.Fatalf("approval.list = %+v, %v", pending, err)
	}
	// Automation cannot decide or revoke (human-only route).
	if err := agent.Call(ctx, "approval.decide", map[string]any{"id": item.ID, "approve": true}, nil); err == nil || coverageCode(err) != ipc.CodeUnauthorized {
		t.Fatalf("agent approval.decide err = %v", err)
	}
	if err := agent.Call(ctx, "approval.revoke", map[string]any{"id": item.ID}, nil); err == nil || coverageCode(err) != ipc.CodeUnauthorized {
		t.Fatalf("agent approval.revoke err = %v", err)
	}
	var decided daemon.ApprovalItem
	if err := ops.Call(ctx, "approval.decide", map[string]any{"id": item.ID, "approve": true, "reason": "ok"}, &decided); err != nil {
		t.Fatalf("approval.decide: %v", err)
	}
	if decided.Status != string(approval.StatusApproved) || decided.Approver != opsID || decided.DecidedAt == "" {
		t.Fatalf("decided item = %+v", decided)
	}
	// Deciding twice is an invalid state, mapped through notFoundOrInternal.
	if err := ops.Call(ctx, "approval.decide", map[string]any{"id": item.ID, "approve": false}, nil); err == nil || coverageCode(err) != ipc.CodeInvalidParams {
		t.Fatalf("second decide err = %v", err)
	}
	// Revoke works on a pending request.
	var revokable daemon.ApprovalItem
	if err := agent.Call(ctx, "approval.request", map[string]any{"action": "a", "subject": "s"}, &revokable); err != nil {
		t.Fatalf("approval.request for revoke: %v", err)
	}
	var revokedItem daemon.ApprovalItem
	if err := ops.Call(ctx, "approval.revoke", map[string]any{"id": revokable.ID, "reason": "changed"}, &revokedItem); err != nil {
		t.Fatalf("approval.revoke: %v", err)
	}
	if revokedItem.Status != string(approval.StatusRevoked) {
		t.Fatalf("revoked item = %+v", revokedItem)
	}
	if err := agent.Call(ctx, "approval.wait", map[string]any{"id": revokable.ID}, &got); err != nil || got.Status != string(approval.StatusRevoked) {
		t.Fatalf("approval.wait on revoked = %+v, %v", got, err)
	}
	// An approved item may be revoked; revoking it again is an invalid state.
	var revokedApproved daemon.ApprovalItem
	if err := ops.Call(ctx, "approval.revoke", map[string]any{"id": item.ID, "reason": "withdrawn"}, &revokedApproved); err != nil {
		t.Fatalf("approval.revoke approved: %v", err)
	}
	if revokedApproved.Status != string(approval.StatusRevoked) || revokedApproved.DecisionReason != "withdrawn" {
		t.Fatalf("revoked approved item = %+v", revokedApproved)
	}
	if err := ops.Call(ctx, "approval.revoke", map[string]any{"id": item.ID}, nil); err == nil || coverageCode(err) != ipc.CodeInvalidParams {
		t.Fatalf("second revoke err = %v, want INVALID_PARAMS", err)
	}

	// Cancel own pending request.
	var second daemon.ApprovalItem
	if err := agent.Call(ctx, "approval.request", map[string]any{"action": "a", "subject": "s"}, &second); err != nil {
		t.Fatalf("second approval.request: %v", err)
	}
	var cancelled daemon.ApprovalItem
	if err := agent.Call(ctx, "approval.cancel", map[string]any{"id": second.ID}, &cancelled); err != nil || cancelled.Status != string(approval.StatusCancelled) {
		t.Fatalf("approval.cancel = %+v, %v", cancelled, err)
	}
	// Another client cannot cancel a request it does not own.
	var third daemon.ApprovalItem
	if err := agent.Call(ctx, "approval.request", map[string]any{"action": "a", "subject": "s"}, &third); err != nil {
		t.Fatalf("third approval.request: %v", err)
	}
	if err := ops.Call(ctx, "approval.cancel", map[string]any{"id": third.ID}, nil); err == nil || coverageCode(err) != ipc.CodeInvalidParams {
		t.Fatalf("cancel by non-requester err = %v", err)
	}
}

func TestCoverageDaemonApprovalsNotConfigured(t *testing.T) {
	data := shortDataDir(t)
	d := startDaemon(t, data, func(o *daemon.Options) { o.Approvals = nil })
	opsID, opsToken := register(t, d.Addr(), "ops", "cli", true)
	ops := mustDial(t, d.Addr(), opsID, opsToken)
	err := ops.Call(context.Background(), "approval.list", nil, nil)
	if err == nil || coverageCode(err) != ipc.CodeInternal || !strings.Contains(err.Error(), "approval queue not configured") {
		t.Fatalf("approval.list without queue err = %v, want INTERNAL_ERROR", err)
	}
	err = ops.Call(context.Background(), "approval.request", map[string]any{"action": "a", "subject": "s"}, nil)
	if err == nil || coverageCode(err) != ipc.CodeInternal {
		t.Fatalf("approval.request without queue err = %v, want INTERNAL_ERROR", err)
	}
}

func TestCoverageEnsureRunningFailures(t *testing.T) {
	ctx := context.Background()

	// Cancelled context with a free lock: returns ctx.Err().
	data := shortDataDir(t)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := daemon.EnsureRunning(cancelled, data, func(context.Context) error {
		t.Fatal("spawn must not be called with a cancelled context")
		return nil
	}, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ctx err = %v, want context.Canceled", err)
	}

	// Spawn failure is returned as-is.
	boom := errors.New("spawn failed")
	data2 := shortDataDir(t)
	if err := daemon.EnsureRunning(ctx, data2, func(context.Context) error { return boom }, time.Second); !errors.Is(err, boom) {
		t.Fatalf("spawn failure err = %v, want spawn error", err)
	}

	// Non-ErrAlreadyRunning lock failure is returned directly.
	data3 := shortDataDir(t)
	if err := os.WriteFile(daemon.LockDir(data3), []byte("not a dir"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	spawned := false
	err := daemon.EnsureRunning(ctx, data3, func(context.Context) error {
		spawned = true
		return nil
	}, time.Second)
	if err == nil || !strings.Contains(err.Error(), "creating instance directory") {
		t.Fatalf("lock failure err = %v, want instance directory error", err)
	}
	if spawned {
		t.Fatal("spawn must not run when the lock directory cannot be created")
	}

	// A lock held by another process: spawn is skipped and the wait times out.
	data4 := shortDataDir(t)
	release, err := ipc.AcquireSingleInstance(daemon.LockDir(data4))
	if err != nil {
		t.Fatalf("AcquireSingleInstance: %v", err)
	}
	defer release()
	spawned = false
	start := time.Now()
	err = daemon.EnsureRunning(ctx, data4, func(context.Context) error {
		spawned = true
		return nil
	}, 150*time.Millisecond)
	if !errors.Is(err, daemon.ErrNotRunning) {
		t.Fatalf("timeout err = %v, want ErrNotRunning", err)
	}
	if spawned {
		t.Fatal("spawn must not run while another holder owns the lock")
	}
	if elapsed := time.Since(start); elapsed < 100*time.Millisecond {
		t.Fatalf("EnsureRunning returned after %s, expected to wait for the timeout", elapsed)
	}
}
