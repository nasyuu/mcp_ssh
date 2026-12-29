// Package tui implements the MSSH terminal UI (Q163): a managed view over
// hosts, sessions, tasks/transfers, logs, approvals, takeover and emergency.
//
// The model is deliberately separated from terminal I/O: HandleKey mutates
// state and calls the daemon backend, while Run drives raw-mode key input and
// repaint. Tests exercise the model directly without a TTY.
package tui

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/term"

	"mssh/internal/i18n"
	"mssh/internal/wire"
)

// Caller is the raw daemon call surface used for methods outside
// wire.Backend (approval decisions and emergency stop).
type Caller interface {
	Call(ctx context.Context, method string, params, out any) error
}

// Tab identifies a top-level view.
type Tab int

// TUI tab identifiers.
const (
	TabHosts Tab = iota
	TabSessions
	TabTransfers
	TabLogs
	TabApprovals
	tabCount
)

var tabNames = []string{"Hosts", "Sessions", "Transfers", "Logs", "Approvals"}

// Name returns the tab title.
func (t Tab) Name() string {
	if int(t) < 0 || int(t) >= len(tabNames) {
		return "?"
	}
	return tabNames[t]
}

// Model is the TUI state.
type Model struct {
	Lang    i18n.Lang
	Backend wire.Backend
	Raw     Caller
	Width   int
	Height  int
	Tab     Tab
	Cursor  int
	Message string

	hosts           []wire.HostInfo
	sessions        []wire.SessionInfo
	tasks           []wire.TaskInfo
	approvals       []wire.ApprovalInfo
	events          []wire.EventInfo
	eventCur        string
	emergencyReport string
}

// New builds a model.
func New(backend wire.Backend, raw Caller, width, height int) *Model {
	if width <= 0 {
		width = 100
	}
	if height <= 0 {
		height = 24
	}
	return &Model{Backend: backend, Raw: raw, Width: width, Height: height}
}

// Refresh reloads the data for the current view from the daemon.
func (m *Model) Refresh(ctx context.Context) error {
	if m.Backend == nil {
		return errors.New("tui: no daemon backend")
	}
	var err error
	switch m.Tab {
	case TabHosts:
		m.hosts, err = m.Backend.HostList(ctx)
	case TabSessions:
		m.sessions, err = m.Backend.SessionList(ctx, wire.SessionFilter{})
	case TabTransfers:
		m.tasks, err = m.Backend.TaskList(ctx, wire.TaskFilter{})
	case TabLogs:
		var page *wire.EventPage
		page, err = m.Backend.Events(ctx, m.eventCur, 100)
		if err == nil && page != nil {
			m.events = page.Events
			if page.Cursor != "" {
				m.eventCur = page.Cursor
			}
		}
	case TabApprovals:
		m.approvals, err = m.Backend.ApprovalList(ctx)
	}
	if err != nil {
		m.Message = err.Error()
		return err
	}
	if m.Cursor >= m.count() {
		m.Cursor = m.count() - 1
	}
	if m.Cursor < 0 {
		m.Cursor = 0
	}
	return nil
}

// refreshAll reloads the data for all views lazily: the selected tab is
// reloaded first, others keep their last snapshot.
func (m *Model) refreshCurrent(ctx context.Context) {
	if err := m.Refresh(ctx); err != nil {
		m.Message = err.Error()
	}
}

func (m *Model) count() int {
	switch m.Tab {
	case TabHosts:
		return len(m.hosts)
	case TabSessions:
		return len(m.sessions)
	case TabTransfers:
		return len(m.tasks)
	case TabLogs:
		return len(m.events)
	case TabApprovals:
		return len(m.approvals)
	}
	return 0
}

// HandleKey processes one key and reports whether the UI should exit.
func (m *Model) HandleKey(ctx context.Context, key string) (bool, error) {
	m.emergencyReport = ""
	switch key {
	case "q", "ctrl+c":
		return true, nil
	case "1", "2", "3", "4", "5":
		m.Tab = Tab(int(key[0] - '1'))
		m.Cursor = 0
		m.Message = ""
		m.refreshCurrent(ctx)
		return false, nil
	case "tab":
		m.Tab = (m.Tab + 1) % tabCount
		m.Cursor = 0
		m.Message = ""
		m.refreshCurrent(ctx)
		return false, nil
	case "shift+tab":
		m.Tab = (m.Tab + tabCount - 1) % tabCount
		m.Cursor = 0
		m.Message = ""
		m.refreshCurrent(ctx)
		return false, nil
	case "up", "k":
		if m.Cursor > 0 {
			m.Cursor--
		}
		return false, nil
	case "down", "j":
		if m.Cursor < m.count()-1 {
			m.Cursor++
		}
		return false, nil
	case "r", "R":
		m.Message = i18n.T(m.Lang, "tui.refreshed")
		m.refreshCurrent(ctx)
		return false, nil
	case "enter":
		return false, m.primaryAction(ctx)
	case "h":
		return false, m.handover(ctx, "force")
	case "H":
		return false, m.handover(ctx, "queue")
	case "x":
		return false, m.closeSession(ctx)
	case "a":
		return false, m.decide(ctx, true)
	case "d":
		return false, m.decide(ctx, false)
	case "e", "E":
		return false, m.emergency(ctx)
	}
	return false, nil
}

func (m *Model) primaryAction(ctx context.Context) error {
	if m.count() == 0 {
		return nil
	}
	switch m.Tab {
	case TabHosts:
		h := m.hosts[m.Cursor]
		m.Message = fmt.Sprintf("%s: %s@%s:%d", h.Name, h.User, h.Address, h.Port)
	case TabSessions:
		return m.handover(ctx, "queue")
	case TabTransfers:
		t := m.tasks[m.Cursor]
		if t.Status == "running" || t.Status == "queued" || t.Status == "pending" {
			_, err := m.Backend.TaskCancel(ctx, wire.CancelRequest{TaskID: t.ID, Mode: "interrupt"})
			if err != nil {
				m.Message = err.Error()
				return err
			}
			m.Message = i18n.T(m.Lang, "tui.cancelled") + t.ID
			m.refreshCurrent(ctx)
		}
	case TabLogs:
		if m.Cursor < len(m.events) {
			e := m.events[m.Cursor]
			m.Message = fmt.Sprintf("%s %s %s", e.Time.Format("15:04:05"), e.Kind, compact(e.Data))
		}
	case TabApprovals:
		return m.decide(ctx, true)
	}
	return nil
}

func (m *Model) handover(ctx context.Context, mode string) error {
	if m.Tab != TabSessions || len(m.sessions) == 0 {
		return nil
	}
	s := m.sessions[m.Cursor]
	if _, err := m.Backend.HandoverRequest(ctx, wire.HandoverRequest{SessionID: s.ID, Mode: mode, Reason: "tui " + mode + " handover"}); err != nil {
		m.Message = err.Error()
		return err
	}
	m.Message = fmt.Sprintf(i18n.T(m.Lang, "tui.requested"), mode, s.ID)
	m.refreshCurrent(ctx)
	return nil
}

func (m *Model) closeSession(ctx context.Context) error {
	if m.Tab != TabSessions || len(m.sessions) == 0 {
		return nil
	}
	s := m.sessions[m.Cursor]
	if err := m.Backend.SessionClose(ctx, s.ID); err != nil {
		m.Message = err.Error()
		return err
	}
	m.Message = i18n.T(m.Lang, "tui.closed") + s.ID
	m.refreshCurrent(ctx)
	return nil
}

func (m *Model) decide(ctx context.Context, approve bool) error {
	if m.Tab != TabApprovals || len(m.approvals) == 0 {
		return nil
	}
	if m.Raw == nil {
		err := errors.New("tui: this connection cannot decide approvals")
		m.Message = err.Error()
		return err
	}
	a := m.approvals[m.Cursor]
	action := "deny"
	if approve {
		action = "approve"
	}
	params := map[string]any{"id": a.ID, "approve": approve, "reason": "tui " + action}
	if err := m.Raw.Call(ctx, "approval.decide", params, nil); err != nil {
		m.Message = err.Error()
		return err
	}
	m.Message = i18n.T(m.Lang, "tui."+action, a.ID)
	m.refreshCurrent(ctx)
	return nil
}

func (m *Model) emergency(ctx context.Context) error {
	const reason = "emergency stop from tui"
	var result struct {
		Affected    []wire.TaskInfo `json:"affected_tasks"`
		Unconfirmed []wire.TaskInfo `json:"unconfirmed_tasks"`
	}
	var stopErr error
	if m.Raw == nil {
		stopErr = errors.New("daemon unavailable")
	} else {
		stopErr = m.Raw.Call(ctx, "daemon.emergency_stop", map[string]any{"reason": reason}, &result)
	}
	// Sealing the vault is independent of stopping tasks. Attempt both
	// even when the daemon only completes one of the operations.
	lockErr := m.Backend.Lock(ctx, reason)
	if stopErr != nil {
		m.emergencyReport = i18n.T(m.Lang, "tui.stop-failed") + stopErr.Error()
	} else {
		m.emergencyReport = fmt.Sprintf(i18n.T(m.Lang, "tui.affected"), len(result.Affected))
		for _, task := range result.Unconfirmed {
			m.emergencyReport += i18n.T(m.Lang, "tui.unconfirmed") + task.ID
		}
	}
	m.Message = i18n.T(m.Lang, "tui.locked")
	if lockErr != nil {
		m.Message = i18n.T(m.Lang, "tui.lock-failed") + lockErr.Error()
	}
	return errors.Join(stopErr, lockErr)
}

// Render draws the current view.
func (m *Model) Render() string {
	var b strings.Builder
	b.WriteString(i18n.T(m.Lang, "tui.heading"))
	for i, label := range tabNames {
		name := i18n.T(m.Lang, "tui."+strings.ToLower(label))
		if Tab(i) == m.Tab {
			_, _ = fmt.Fprintf(&b, "[%d:%s] ", i+1, name)
		} else {
			_, _ = fmt.Fprintf(&b, " %d:%s  ", i+1, name)
		}
	}
	b.WriteString("\n")
	b.WriteString(strings.Repeat("─", m.Width))
	b.WriteString("\n")
	rows := m.Height - 4
	if rows < 1 {
		rows = 1
	}
	start := 0
	if m.Cursor >= rows {
		start = m.Cursor - rows + 1
	}
	switch m.Tab {
	case TabHosts:
		b.WriteString(i18n.T(m.Lang, "tui.hosts-header"))
		for i := start; i < len(m.hosts) && i < start+rows; i++ {
			h := m.hosts[i]
			b.WriteString(m.prefix(i))
			_, _ = fmt.Fprintf(&b, "%s\t%s:%d\t%s\t%s\n", h.Name, h.Address, h.Port, h.User, h.Profile)
		}
		if len(m.hosts) == 0 {
			b.WriteString(i18n.T(m.Lang, "tui.empty-hosts"))
		}
	case TabSessions:
		b.WriteString(i18n.T(m.Lang, "tui.sessions-header"))
		for i := start; i < len(m.sessions) && i < start+rows; i++ {
			s := m.sessions[i]
			b.WriteString(m.prefix(i))
			_, _ = fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\t%s\n", s.ID, s.Host, s.Status, s.User, s.Client, s.Control)
		}
		if len(m.sessions) == 0 {
			b.WriteString(i18n.T(m.Lang, "tui.empty-sessions"))
		}
	case TabTransfers:
		b.WriteString(i18n.T(m.Lang, "tui.tasks-header"))
		for i := start; i < len(m.tasks) && i < start+rows; i++ {
			t := m.tasks[i]
			b.WriteString(m.prefix(i))
			_, _ = fmt.Fprintf(&b, "%s\t%s\t%s\t%s\n", t.ID, t.Status, t.Target, truncate(t.Command, m.Width-40))
		}
		if len(m.tasks) == 0 {
			b.WriteString(i18n.T(m.Lang, "tui.empty-tasks"))
		}
	case TabLogs:
		b.WriteString(i18n.T(m.Lang, "tui.logs-header"))
		for i := start; i < len(m.events) && i < start+rows; i++ {
			e := m.events[i]
			b.WriteString(m.prefix(i))
			_, _ = fmt.Fprintf(&b, "%s\t%s\t%s\n", e.Time.Format("15:04:05"), e.Kind, truncate(compact(e.Data), m.Width-30))
		}
		if len(m.events) == 0 {
			b.WriteString(i18n.T(m.Lang, "tui.empty-logs"))
		}
	case TabApprovals:
		b.WriteString(i18n.T(m.Lang, "tui.approvals-header"))
		for i := start; i < len(m.approvals) && i < start+rows; i++ {
			a := m.approvals[i]
			b.WriteString(m.prefix(i))
			_, _ = fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%s\n", a.ID, a.Action, truncate(a.Subject, 40), a.Requester, a.Status)
		}
		if len(m.approvals) == 0 {
			b.WriteString(i18n.T(m.Lang, "tui.empty-approvals"))
		}
	}
	b.WriteString(strings.Repeat("─", m.Width))
	b.WriteString("\n")
	b.WriteString(i18n.T(m.Lang, "tui.help"))
	if m.emergencyReport != "" {
		b.WriteString(m.emergencyReport + "\n")
	}
	if m.Message != "" {
		b.WriteString(truncate(m.Message, m.Width))
		b.WriteString("\n")
	}
	return b.String()
}

func (m *Model) prefix(i int) string {
	if i == m.Cursor {
		return "> "
	}
	return "  "
}

// Screen returns the full repaint sequence for the current state.
func (m *Model) Screen() string { return "\x1b[H\x1b[2J" + m.Render() }

// Run drives the interactive terminal loop until quit or EOF.
func (m *Model) Run(ctx context.Context, in io.Reader, out io.Writer) error {
	f, ok := in.(interface{ Fd() uintptr })
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return errors.New("tui: standard input is not a terminal")
	}
	fd := int(f.Fd())
	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer func() { _ = term.Restore(fd, old) }()
	r := bufio.NewReader(in)
	m.refreshCurrent(ctx)
	_, _ = io.WriteString(out, m.Screen())
	for {
		key, err := readKey(r)
		if err != nil {
			return nil
		}
		quit, _ := m.HandleKey(ctx, key)
		if quit {
			return nil
		}
		_, _ = io.WriteString(out, m.Screen())
	}
}

func readKey(r *bufio.Reader) (string, error) {
	b, err := r.ReadByte()
	if err != nil {
		return "", err
	}
	switch b {
	case 3:
		return "ctrl+c", nil
	case 9:
		return "tab", nil
	case '\r', '\n':
		return "enter", nil
	case 27:
		if r.Buffered() == 0 {
			return "esc", nil
		}
		b2, err := r.ReadByte()
		if err != nil || b2 != '[' {
			return "esc", nil
		}
		b3, err := r.ReadByte()
		if err != nil {
			return "esc", nil
		}
		switch b3 {
		case 'A':
			return "up", nil
		case 'B':
			return "down", nil
		case 'Z':
			return "shift+tab", nil
		}
		return "", nil
	default:
		return string(b), nil
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if n <= 0 || len(r) <= n {
		return s
	}
	if n <= 1 {
		return string(r[:n])
	}
	return string(r[:n-1]) + "…"
}

func compact(data map[string]any) string {
	if len(data) == 0 {
		return ""
	}
	var parts []string
	for k, v := range data {
		parts = append(parts, fmt.Sprintf("%s=%v", k, v))
	}
	return strings.Join(parts, " ")
}
