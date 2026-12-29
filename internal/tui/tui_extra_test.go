package tui

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"mssh/internal/wire"
)

type errBackend struct {
	fakeBackend
	err error
}

func (e *errBackend) HostList(context.Context) ([]wire.HostInfo, error) { return nil, e.err }
func (e *errBackend) SessionList(context.Context, wire.SessionFilter) ([]wire.SessionInfo, error) {
	return nil, e.err
}
func (e *errBackend) TaskList(context.Context, wire.TaskFilter) ([]wire.TaskInfo, error) {
	return nil, e.err
}
func (e *errBackend) ApprovalList(context.Context) ([]wire.ApprovalInfo, error) { return nil, e.err }
func (e *errBackend) Events(context.Context, string, int) (*wire.EventPage, error) {
	return nil, e.err
}
func (e *errBackend) HandoverRequest(context.Context, wire.HandoverRequest) (*wire.ControlRequestInfo, error) {
	return nil, e.err
}
func (e *errBackend) SessionClose(context.Context, string) error { return e.err }
func (e *errBackend) TaskCancel(context.Context, wire.CancelRequest) (*wire.TaskInfo, error) {
	return nil, e.err
}
func (e *errBackend) Lock(context.Context, string) error { return e.err }

type actionErrBackend struct {
	fakeBackend
	err error
}

func (e *actionErrBackend) HandoverRequest(context.Context, wire.HandoverRequest) (*wire.ControlRequestInfo, error) {
	return nil, e.err
}
func (e *actionErrBackend) SessionClose(context.Context, string) error { return e.err }
func (e *actionErrBackend) TaskCancel(context.Context, wire.CancelRequest) (*wire.TaskInfo, error) {
	return nil, e.err
}
func (e *actionErrBackend) Lock(context.Context, string) error { return e.err }
func (e *actionErrBackend) Events(context.Context, string, int) (*wire.EventPage, error) {
	return nil, e.err
}

type errRaw struct{ err error }

func (e errRaw) Call(context.Context, string, any, any) error { return e.err }

func TestTabNameAndScreen(t *testing.T) {
	for i, want := range []string{"Hosts", "Sessions", "Transfers", "Logs", "Approvals"} {
		if got := Tab(i).Name(); got != want {
			t.Errorf("Tab(%d).Name() = %q, want %q", i, got, want)
		}
	}
	if Tab(-1).Name() != "?" || Tab(99).Name() != "?" {
		t.Fatal("out-of-range tab names must be ?")
	}
	m := New(&fakeBackend{}, nil, 0, 0)
	if m.Width != 100 || m.Height != 24 {
		t.Fatalf("default size = %dx%d", m.Width, m.Height)
	}
	if !strings.HasPrefix(m.Screen(), "\x1b[H\x1b[2J") {
		t.Fatal("Screen must start with a full repaint sequence")
	}
	if got := New(&fakeBackend{}, nil, 30, 10).Screen(); !strings.Contains(got, "MSSH TUI") {
		t.Fatalf("screen missing title: %q", got)
	}
}

func TestRenderEveryTabAndScroll(t *testing.T) {
	backend := &fakeBackend{
		hosts:     []wire.HostInfo{{Name: "h1", Address: "10.0.0.1", Port: 22, User: "ops", Profile: "p1"}, {Name: "h2", Address: "10.0.0.2", Port: 22, User: "ops"}},
		sessions:  []wire.SessionInfo{{ID: "s1", Host: "h1", Status: "ready", User: "ops", Client: "cli", Control: "cli"}},
		tasks:     []wire.TaskInfo{{ID: "t1", Status: "running", Target: "h1", Command: "sleep 100"}, {ID: "t2", Status: "done", Target: "h2", Command: "true"}},
		approvals: []wire.ApprovalInfo{{ID: "a1", Action: "privilege.su", Subject: "h1", Requester: "agent", Status: "pending"}},
	}
	m := New(backend, &fakeRaw{}, 40, 6) // rows = max(1, 6-4)
	ctx := context.Background()
	checks := []struct {
		tab  Tab
		want string
	}{
		{TabHosts, "h2"},
		{TabSessions, "s1"},
		{TabTransfers, "t2"},
		{TabLogs, "task.started"},
		{TabApprovals, "a1"},
	}
	for _, c := range checks {
		m.Tab = c.tab
		if err := m.Refresh(ctx); err != nil {
			t.Fatalf("refresh tab %d: %v", c.tab, err)
		}
		if c.tab == TabTransfers {
			m.Cursor = 1 // force scroll window with rows=2
		}
		out := m.Render()
		if !strings.Contains(out, c.want) {
			t.Errorf("tab %d render missing %q:\n%s", c.tab, c.want, out)
		}
	}
	// Empty views still render their empty-state markers.
	empty := New(&fakeBackend{}, nil, 30, 6)
	for _, tab := range []Tab{TabHosts, TabSessions, TabTransfers, TabLogs, TabApprovals} {
		empty.Tab = tab
		out := empty.Render()
		if !strings.Contains(out, "(no ") {
			t.Errorf("empty tab %d missing placeholder:\n%s", tab, out)
		}
	}
}

func TestReadKeySequences(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want string
		err  bool
	}{
		{"ctrl+c", []byte{3}, "ctrl+c", false},
		{"tab", []byte{9}, "tab", false},
		{"cr", []byte{'\r'}, "enter", false},
		{"lf", []byte{'\n'}, "enter", false},
		{"esc", []byte{27}, "esc", false},
		{"esc other", []byte{27, 'x'}, "esc", false},
		{"up", []byte{27, '[', 'A'}, "up", false},
		{"down", []byte{27, '[', 'B'}, "down", false},
		{"shift tab", []byte{27, '[', 'Z'}, "shift+tab", false},
		{"unknown csi", []byte{27, '[', 'C'}, "", false},
		{"truncated csi", []byte{27, '['}, "esc", false},
		{"plain", []byte("j"), "j", false},
	}
	for _, tc := range cases {
		got, err := readKey(bufio.NewReader(bytes.NewReader(tc.in)))
		if (err != nil) != tc.err || got != tc.want {
			t.Errorf("%s: got (%q, %v), want (%q, err=%v)", tc.name, got, err, tc.want, tc.err)
		}
	}
	if _, err := readKey(bufio.NewReader(bytes.NewReader(nil))); err == nil {
		t.Fatal("EOF must return an error")
	}
}

func TestTruncateAndCompact(t *testing.T) {
	if got := truncate("abcdef", 0); got != "abcdef" {
		t.Errorf("n=0: %q", got)
	}
	if got := truncate("abcdef", 6); got != "abcdef" {
		t.Errorf("n==len: %q", got)
	}
	if got := truncate("abcdef", 1); got != "a" {
		t.Errorf("n=1: %q", got)
	}
	if got := truncate("abcdef", 4); got != "abc…" {
		t.Errorf("n=4: %q", got)
	}
	if got := truncate("héllo", 3); got != "hé…" {
		t.Errorf("unicode: %q", got)
	}
	if got := compact(nil); got != "" {
		t.Errorf("empty compact: %q", got)
	}
	if got := compact(map[string]any{"k": 1}); got != "k=1" {
		t.Errorf("compact: %q", got)
	}
}

func TestRefreshAndHandleKeyErrors(t *testing.T) {
	ctx := context.Background()
	if err := New(nil, nil, 0, 0).Refresh(ctx); err == nil {
		t.Fatal("Refresh without backend must fail")
	}
	failing := &errBackend{err: errors.New("boom")}
	m := New(failing, nil, 80, 24)
	if err := m.Refresh(ctx); err == nil || !strings.Contains(m.Message, "boom") {
		t.Fatalf("Refresh error = %v message=%q", err, m.Message)
	}
	for _, key := range []string{"1", "2", "3", "4", "5"} {
		if _, err := m.HandleKey(ctx, key); err != nil {
			t.Fatalf("key %s should refresh via refreshCurrent without returning error: %v", key, err)
		}
	}
	for _, key := range []string{"tab", "shift+tab", "r", "R"} {
		if _, err := m.HandleKey(ctx, key); err != nil {
			t.Fatalf("key %s: %v", key, err)
		}
	}
	// Empty lists: actions are no-ops and enter on every tab is harmless.
	empty := New(&fakeBackend{}, nil, 80, 24)
	for _, key := range []string{"enter", "h", "H", "x", "a", "d", "up", "k", "j"} {
		if _, err := empty.HandleKey(ctx, key); err != nil {
			t.Fatalf("empty key %s: %v", key, err)
		}
	}
	// The global stop must not report success when only the vault locked.
	if _, err := empty.HandleKey(ctx, "e"); err == nil || !strings.Contains(empty.Render(), "emergency stop failed") || !strings.Contains(empty.Render(), "vault locked") {
		t.Fatalf("missing daemon err=%v render=%q", err, empty.Render())
	}
	// Non-approval tabs ignore a/d.
	nonApproval := New(&fakeBackend{hosts: []wire.HostInfo{{Name: "h"}}}, nil, 80, 24)
	for _, key := range []string{"a", "d"} {
		if _, err := nonApproval.HandleKey(ctx, key); err != nil {
			t.Fatalf("key %s: %v", key, err)
		}
	}
	// Cursor movement over populated lists.
	for _, key := range []string{"j", "down", "k", "up"} {
		if _, err := nonApproval.HandleKey(ctx, key); err != nil {
			t.Fatalf("cursor key %s: %v", key, err)
		}
	}
}

func TestPrimaryActionsAndErrors(t *testing.T) {
	ctx := context.Background()
	// Host enter shows the connection details.
	hosts := New(&fakeBackend{hosts: []wire.HostInfo{{Name: "h1", Address: "10.0.0.1", Port: 22, User: "ops"}}}, nil, 80, 24)
	if err := hosts.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := hosts.HandleKey(ctx, "enter"); err != nil || !strings.Contains(hosts.Message, "ops@10.0.0.1:22") {
		t.Fatalf("host enter message=%q err=%v", hosts.Message, err)
	}
	// Logs enter summarises the event.
	logs := New(&fakeBackend{}, nil, 80, 24)
	logs.Tab = TabLogs
	if err := logs.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := logs.HandleKey(ctx, "enter"); err != nil || !strings.Contains(logs.Message, "task.started") {
		t.Fatalf("logs enter message=%q err=%v", logs.Message, err)
	}
	// Approvals enter approves.
	raw := &fakeRaw{}
	appr := New(&fakeBackend{approvals: []wire.ApprovalInfo{{ID: "a1"}}}, raw, 80, 24)
	appr.Tab = TabApprovals
	if err := appr.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := appr.HandleKey(ctx, "enter"); err != nil || len(raw.calls) != 1 {
		t.Fatalf("approval enter calls=%v err=%v", raw.calls, err)
	}
	// Approval without Raw reports a clear error.
	noRaw := New(&fakeBackend{approvals: []wire.ApprovalInfo{{ID: "a1"}}}, nil, 80, 24)
	noRaw.Tab = TabApprovals
	if err := noRaw.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := noRaw.HandleKey(ctx, "a"); err == nil || !strings.Contains(noRaw.Message, "cannot decide") {
		t.Fatalf("no-raw approval err=%v message=%q", err, noRaw.Message)
	}
	// Task cancellation failure is surfaced and messaged.
	failingTasks := &actionErrBackend{fakeBackend: fakeBackend{tasks: []wire.TaskInfo{{ID: "t1", Status: "running"}}}, err: errors.New("cancel failed")}
	tm := New(failingTasks, nil, 80, 24)
	tm.Tab = TabTransfers
	if err := tm.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := tm.HandleKey(ctx, "enter"); err == nil || !strings.Contains(tm.Message, "cancel failed") {
		t.Fatalf("cancel err=%v message=%q", err, tm.Message)
	}
	// Handover/close/emergency failures are surfaced.
	failing := &actionErrBackend{fakeBackend: fakeBackend{sessions: []wire.SessionInfo{{ID: "s1"}}}, err: errors.New("denied")}
	sm := New(failing, nil, 80, 24)
	sm.Tab = TabSessions
	if err := sm.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := sm.HandleKey(ctx, "h"); err == nil || !strings.Contains(sm.Message, "denied") {
		t.Fatalf("handover err=%v message=%q", err, sm.Message)
	}
	if _, err := sm.HandleKey(ctx, "x"); err == nil || !strings.Contains(sm.Message, "denied") {
		t.Fatalf("close err=%v message=%q", err, sm.Message)
	}
	em := New(failing, nil, 80, 24)
	if _, err := em.HandleKey(ctx, "e"); err == nil || !strings.Contains(em.Message, "denied") {
		t.Fatalf("emergency err=%v message=%q", err, em.Message)
	}
	// Approval decision RPC failure is surfaced.
	bad := New(&fakeBackend{approvals: []wire.ApprovalInfo{{ID: "a1"}}}, errRaw{err: errors.New("approval failed")}, 80, 24)
	bad.Tab = TabApprovals
	if err := bad.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := bad.HandleKey(ctx, "a"); err == nil || !strings.Contains(bad.Message, "approval failed") {
		t.Fatalf("approval RPC err=%v message=%q", err, bad.Message)
	}
	// Events RPC error keeps the message.
	ev := New(&actionErrBackend{err: errors.New("events failed")}, nil, 80, 24)
	ev.Tab = TabLogs
	if err := ev.Refresh(ctx); err == nil {
		t.Fatal("expected events error")
	}
}

func TestRunRejectsNonTerminalInput(t *testing.T) {
	ctx := context.Background()
	if err := New(&fakeBackend{}, nil, 80, 24).Run(ctx, strings.NewReader(""), io.Discard); err == nil || !strings.Contains(err.Error(), "not a terminal") {
		t.Fatalf("non-Fd input error = %v", err)
	}
	f, err := os.CreateTemp(t.TempDir(), "not-a-tty")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := New(&fakeBackend{}, nil, 80, 24).Run(ctx, f, io.Discard); err == nil || !strings.Contains(err.Error(), "not a terminal") {
		t.Fatalf("non-terminal file error = %v", err)
	}
}
