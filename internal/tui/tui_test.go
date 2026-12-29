package tui

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"mssh/internal/wire"
)

type fakeBackend struct {
	wire.Backend
	hosts     []wire.HostInfo
	sessions  []wire.SessionInfo
	tasks     []wire.TaskInfo
	approvals []wire.ApprovalInfo
	handovers []wire.HandoverRequest
	closed    []string
	cancelled []wire.CancelRequest
	locked    []string
}

func (f *fakeBackend) HostList(context.Context) ([]wire.HostInfo, error) { return f.hosts, nil }
func (f *fakeBackend) SessionList(context.Context, wire.SessionFilter) ([]wire.SessionInfo, error) {
	return f.sessions, nil
}
func (f *fakeBackend) TaskList(context.Context, wire.TaskFilter) ([]wire.TaskInfo, error) {
	return f.tasks, nil
}
func (f *fakeBackend) ApprovalList(context.Context) ([]wire.ApprovalInfo, error) {
	return f.approvals, nil
}
func (f *fakeBackend) Events(context.Context, string, int) (*wire.EventPage, error) {
	return &wire.EventPage{Cursor: "c1", Events: []wire.EventInfo{{ID: "e1", Kind: "task.started"}}}, nil
}
func (f *fakeBackend) HandoverRequest(_ context.Context, req wire.HandoverRequest) (*wire.ControlRequestInfo, error) {
	f.handovers = append(f.handovers, req)
	return &wire.ControlRequestInfo{ID: "r1", Session: req.SessionID, Mode: req.Mode}, nil
}
func (f *fakeBackend) SessionClose(_ context.Context, id string) error {
	f.closed = append(f.closed, id)
	return nil
}
func (f *fakeBackend) TaskCancel(_ context.Context, req wire.CancelRequest) (*wire.TaskInfo, error) {
	f.cancelled = append(f.cancelled, req)
	return &wire.TaskInfo{ID: req.TaskID, Status: "cancelled"}, nil
}
func (f *fakeBackend) Lock(_ context.Context, reason string) error {
	f.locked = append(f.locked, reason)
	return nil
}

type fakeRaw struct{ calls []string }

func (f *fakeRaw) Call(_ context.Context, method string, params, out any) error {
	if method == "daemon.emergency_stop" {
		f.calls = append(f.calls, method)
		return json.Unmarshal([]byte(`{"affected_tasks":[{"id":"t1"},{"id":"t2"}],"unconfirmed_tasks":[{"id":"t2"}]}`), out)
	}
	p, _ := params.(map[string]any)
	f.calls = append(f.calls, method+"|"+p["id"].(string))
	return nil
}

func TestModelViewsAndKeys(t *testing.T) {
	backend := &fakeBackend{
		hosts:     []wire.HostInfo{{Name: "node", Address: "10.0.0.1", Port: 22, User: "ops"}, {Name: "node2", Address: "10.0.0.2", Port: 22, User: "ops"}},
		sessions:  []wire.SessionInfo{{ID: "s1", Host: "node", Status: "ready", User: "ops", Client: "cli", Control: "cli"}},
		tasks:     []wire.TaskInfo{{ID: "t1", Status: "running", Target: "node", Command: "sleep 100"}},
		approvals: []wire.ApprovalInfo{{ID: "a1", Action: "privilege.su", Subject: "node", Requester: "agent", Status: "pending"}},
	}
	raw := &fakeRaw{}
	m := New(backend, raw, 80, 24)
	ctx := context.Background()
	if err := m.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	view := m.Render()
	if !strings.Contains(view, "[1:Hosts]") || !strings.Contains(view, "node") || !strings.Contains(view, "> node") {
		t.Fatalf("hosts view:\n%s", view)
	}
	if _, err := m.HandleKey(ctx, "down"); err != nil {
		t.Fatal(err)
	}
	if m.Cursor != 1 {
		t.Fatalf("cursor = %d", m.Cursor)
	}
	if _, err := m.HandleKey(ctx, "2"); err != nil {
		t.Fatal(err)
	}
	if m.Tab != TabSessions || m.Cursor != 0 {
		t.Fatalf("tab=%v cursor=%d", m.Tab, m.Cursor)
	}
	if _, err := m.HandleKey(ctx, "h"); err != nil {
		t.Fatal(err)
	}
	if len(backend.handovers) != 1 || backend.handovers[0].Mode != "force" || backend.handovers[0].SessionID != "s1" {
		t.Fatalf("handovers = %+v", backend.handovers)
	}
	if _, err := m.HandleKey(ctx, "H"); err != nil {
		t.Fatal(err)
	}
	if len(backend.handovers) != 2 || backend.handovers[1].Mode != "queue" {
		t.Fatalf("handovers = %+v", backend.handovers)
	}
	if _, err := m.HandleKey(ctx, "x"); err != nil {
		t.Fatal(err)
	}
	if len(backend.closed) != 1 || backend.closed[0] != "s1" {
		t.Fatalf("closed = %v", backend.closed)
	}
	if _, err := m.HandleKey(ctx, "3"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.HandleKey(ctx, "enter"); err != nil {
		t.Fatal(err)
	}
	if len(backend.cancelled) != 1 || backend.cancelled[0].TaskID != "t1" {
		t.Fatalf("cancelled = %+v", backend.cancelled)
	}
	if _, err := m.HandleKey(ctx, "4"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(m.Render(), "task.started") {
		t.Fatalf("logs view missing event:\n%s", m.Render())
	}
	if _, err := m.HandleKey(ctx, "5"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.HandleKey(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.HandleKey(ctx, "d"); err != nil {
		t.Fatal(err)
	}
	if len(raw.calls) != 2 || raw.calls[0] != "approval.decide|a1" {
		t.Fatalf("raw calls = %v", raw.calls)
	}
	if _, err := m.HandleKey(ctx, "e"); err != nil {
		t.Fatal(err)
	}
	if len(raw.calls) != 3 || raw.calls[2] != "daemon.emergency_stop" || !strings.Contains(m.Render(), "unconfirmed: t2") || !strings.Contains(m.Render(), "affected: 2") {
		t.Fatalf("emergency calls=%v render=%q", raw.calls, m.Render())
	}
	if len(backend.locked) != 1 || !strings.Contains(backend.locked[0], "emergency") {
		t.Fatalf("locked = %v", backend.locked)
	}
	quit, err := m.HandleKey(ctx, "q")
	if err != nil || !quit {
		t.Fatalf("quit=%v err=%v", quit, err)
	}
}

func TestCursorStaysInRange(t *testing.T) {
	m := New(&fakeBackend{hosts: []wire.HostInfo{{Name: "a"}}}, nil, 80, 24)
	ctx := context.Background()
	if err := m.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		_, _ = m.HandleKey(ctx, "down")
	}
	if m.Cursor != 0 {
		t.Fatalf("cursor = %d", m.Cursor)
	}
	_, _ = m.HandleKey(ctx, "up")
	if m.Cursor != 0 {
		t.Fatalf("cursor = %d", m.Cursor)
	}
}
