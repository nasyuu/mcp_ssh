package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/event"
	"mssh/internal/output"
	"mssh/internal/session"
	"mssh/internal/task"
)

// historyDir is the sub-directory of the data directory that keeps the
// redacted output history of tasks and the records used for recovery.
const historyDir = "tasks"

// followPoll is how often a follower re-reads the engine's output buffer.
const followPoll = 250 * time.Millisecond

// historyRecord is the persisted description of one task. It never holds
// secrets: the command text is the masked summary produced by the analysis.
type historyRecord struct {
	ID          string          `json:"id"`
	Status      task.Status     `json:"status"`
	Summary     string          `json:"summary"`
	Target      string          `json:"target"`
	Client      string          `json:"client"`
	CreatedAt   time.Time       `json:"created_at"`
	FinishedAt  time.Time       `json:"finished_at,omitempty"`
	ExitCode    *int            `json:"exit_code,omitempty"`
	Unknown     bool            `json:"unknown"`
	Truncated   bool            `json:"truncated"`
	OutputBytes int64           `json:"output_bytes"`
	Error       string          `json:"error,omitempty"`
	Spec        json.RawMessage `json:"spec,omitempty"`
}

// taskHistory copies every task's output from the engine's bounded buffer
// into a redacted, rotated spool on disk (Q35) and keeps a record per task
// so a restart can settle tasks whose outcome was never confirmed (Q177).
type taskHistory struct {
	dir    string
	engine func() *task.Engine
	log    *slog.Logger

	mu     sync.Mutex
	live   map[task.ID]chan struct{}
	closed bool
}

func newTaskHistory(dir string, engine func() *task.Engine, log *slog.Logger) (*taskHistory, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	h := &taskHistory{dir: dir, engine: engine, log: log, live: map[task.ID]chan struct{}{}}
	return h, nil
}

// stop ends every follower. Records of unfinished tasks stay as they are so
// the next start can settle them (Q177).
func (h *taskHistory) stop() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	for id, stop := range h.live {
		close(stop)
		delete(h.live, id)
	}
}

// redactorFunc adapts a text redactor to the output package's Redactor.
type redactorFunc func(string) string

func (f redactorFunc) Redact(b []byte) []byte { return []byte(f(string(b))) }

// Publish forwards task lifecycle events to the event bus and starts the
// output history of every task that begins running. It implements
// task.Publisher; the engine never calls it under its own lock.
func (a *App) Publish(kind string, taskID task.ID, fields map[string]any) {
	if kind == task.EventStarted {
		a.mu.RLock()
		hist := a.history
		a.mu.RUnlock()
		if hist != nil {
			hist.track(taskID, redactorFunc(a.redact.Text))
		}
	}
	origin := event.Origin{RequestID: "task:" + string(taskID), TargetID: fieldString(fields, task.FieldTarget)}
	kindMap := map[string]event.Kind{
		task.EventQueued: event.KindTaskProgress, task.EventWaitingApproval: event.KindTaskProgress,
		task.EventStarted: event.KindTaskStarted, task.EventCompleted: event.KindTaskCompleted,
		task.EventFailed: event.KindTaskFailed, task.EventCancelled: event.KindTaskCancelled,
		task.EventUnknown: event.KindTaskUnknown,
	}
	ek, ok := kindMap[kind]
	if !ok {
		return
	}
	payload := make(map[string]any, len(fields))
	for k, v := range fields {
		payload[k] = v
	}
	_, _ = a.events.Publish(context.Background(), "task:"+string(taskID), ek, origin, payload)
}

func fieldString(fields map[string]any, key string) string {
	if v, ok := fields[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// spoolDir is the directory of one task's output history.
func (h *taskHistory) spoolDir(id task.ID) string {
	return filepath.Join(h.dir, string(id))
}

// track starts a follower for a running task. It is idempotent.
func (h *taskHistory) track(id task.ID, redactor output.Redactor) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	if _, running := h.live[id]; running {
		return
	}
	stop := make(chan struct{})
	h.live[id] = stop
	go h.follow(id, redactor, stop)
}

// follow copies new output to the spool until the task has finished and
// everything has been drained, then writes the record and closes the spool.
func (h *taskHistory) follow(id task.ID, redactor output.Redactor, stop <-chan struct{}) {
	eng := h.engine()
	if eng == nil {
		return
	}
	if _, ok := eng.Get(id); !ok {
		h.mu.Lock()
		delete(h.live, id)
		h.mu.Unlock()
		return
	}
	spool, err := output.OpenSpool(output.SpoolOptions{
		Dir:          h.spoolDir(id),
		MaxFileBytes: output.DefaultMaxFileBytes,
		MaxFiles:     output.DefaultMaxFiles,
		Redactor:     redactor,
	})
	if err != nil {
		h.log.Warn("task history unavailable", "task", id, "error", err)
		spool = nil
	}
	cursor := uint64(0)
	total := int64(0)
	ticker := time.NewTicker(followPoll)
	defer ticker.Stop()
	for {
		prevCursor := cursor
		view, err := eng.Output(id, task.ViewSpec{Mode: task.ViewSince, Cursor: cursor, MaxBytes: 1 << 20})
		if err == nil && len(view.Bytes) > 0 {
			if spool != nil {
				if _, err := spool.Append(view.Bytes); err != nil {
					h.log.Warn("task history write failed", "task", id, "error", err)
				}
			}
			cursor = view.NextCursor
			total += int64(len(view.Bytes))
		}
		cur, ok := eng.Get(id)
		if ok && cur.Status.Terminal() && (err != nil || view.NextCursor == prevCursor || !view.Truncated) {
			h.writeRecord(cur, total)
			if spool != nil {
				_ = spool.Close()
			}
			break
		}
		select {
		case <-stop:
			// Daemon stopping: persist non-terminal task as unknown so Recover
			// surfaces it on restart (Q177-1).
			if cur, ok := eng.Get(id); ok {
				if !cur.Status.Terminal() {
					cur.Status = task.StatusUnknown
					cur.RemoteState = task.RemoteUnknown
				}
				h.writeRecord(cur, total)
			}
			if spool != nil {
				_ = spool.Close()
			}
			return
		case <-ticker.C:
		}
	}
	h.mu.Lock()
	delete(h.live, id)
	h.mu.Unlock()
}

// writeRecord persists the task description next to its output.
func (h *taskHistory) writeRecord(t task.Task, total int64) {
	rec := historyRecord{
		ID:          string(t.ID),
		Status:      t.Status,
		Target:      t.Spec.Target,
		Client:      t.Client,
		CreatedAt:   t.CreatedAt,
		FinishedAt:  t.FinishedAt,
		ExitCode:    t.ExitCode,
		Unknown:     t.Status == task.StatusUnknown,
		Truncated:   t.OutputTruncated,
		OutputBytes: total,
		Error:       t.Error,
	}
	an := analyzeSpec(t.Spec)
	rec.Summary = an.Summary
	if b, err := json.Marshal(t.Spec); err == nil {
		rec.Spec = b
	}
	if err := os.MkdirAll(h.spoolDir(t.ID), 0o700); err != nil {
		return
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return
	}
	tmp := filepath.Join(h.spoolDir(t.ID), "task.json.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, filepath.Join(h.spoolDir(t.ID), "task.json"))
}

// records loads every persisted task record.
func (h *taskHistory) records() ([]historyRecord, error) {
	entries, err := os.ReadDir(h.dir)
	if err != nil {
		return nil, err
	}
	var out []historyRecord
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(h.dir, e.Name(), "task.json"))
		if err != nil {
			continue
		}
		var rec historyRecord
		if json.Unmarshal(b, &rec) == nil && rec.ID != "" {
			out = append(out, rec)
		}
	}
	return out, nil
}

// RecoveredTask describes a task settled during recovery.
type RecoveredTask struct {
	ID         string
	Status     task.Status
	Summary    string
	Target     string
	Client     string
	CreatedAt  time.Time
	OutputView string
}

// Recover settles tasks left unfinished by a previous run: every record
// whose status is not terminal is reported (and, through the engine's
// Recover, marked unknown) so nobody assumes a command completed.
func (a *App) Recover() ([]RecoveredTask, error) {
	a.mu.RLock()
	hist := a.history
	eng := a.tasks
	a.mu.RUnlock()
	if hist == nil || eng == nil {
		return nil, nil
	}
	recs, err := hist.records()
	if err != nil {
		return nil, err
	}
	var unknown []task.Task
	var out []RecoveredTask
	for _, r := range recs {
		if r.Status.Terminal() {
			continue
		}
		t := task.Task{ID: task.ID(r.ID), Status: r.Status, Client: r.Client,
			Spec: task.Spec{Target: r.Target}, CreatedAt: r.CreatedAt}
		unknown = append(unknown, t)
		out = append(out, RecoveredTask{ID: r.ID, Status: r.Status, Summary: r.Summary, Target: r.Target, Client: r.Client, CreatedAt: r.CreatedAt})
	}
	if len(unknown) > 0 {
		if err := eng.Recover(unknown); err != nil {
			return out, err
		}
		for i := range out {
			out[i].Status = task.StatusUnknown
			hist.settle(task.Task{ID: task.ID(out[i].ID), Status: task.StatusUnknown,
				Client: out[i].Client, Spec: task.Spec{Target: out[i].Target}, CreatedAt: out[i].CreatedAt,
				FinishedAt: a.now()})
		}
	}
	return out, nil
}

// settle rewrites a task's record with its settled status so the same
// record is not reported again after the next start.
func (h *taskHistory) settle(t task.Task) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t.FinishedAt = t.FinishedAt.Truncate(time.Second)
	h.writeRecord(t, 0)
}

// FollowOptions bound a live output follow.
type FollowOptions struct {
	// Poll is the interval between reads; zero means followPoll.
	Poll time.Duration
	// MaxBytes caps the bytes returned in one call to Follow.
	MaxBytes int64
}

// FollowResult is the outcome of one Follow call.
type FollowResult struct {
	Bytes   []byte
	Cursor  uint64
	Tracked int64
	Done    bool
	Status  task.Status
}

// Follow writes the output appended after cursor to w and keeps following
// until the task is finished or ctx ends (Q49). It returns the cursor for
// the next call; progress is reported only as far as it is known.
func (a *App) Follow(ctx context.Context, id task.ID, cursor uint64, w io.Writer, opts FollowOptions) (FollowResult, error) {
	eng := a.Tasks()
	if eng == nil {
		return FollowResult{}, errcode.New(errcode.CodeUnavailable, "task engine is not running")
	}
	t, ok := eng.Get(id)
	if !ok {
		return FollowResult{}, errcode.New(errcode.CodeNotFound, "no such task")
	}
	poll := opts.Poll
	if poll <= 0 {
		poll = followPoll
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}
	res := FollowResult{Cursor: cursor, Status: t.Status}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		view, err := eng.Output(id, task.ViewSpec{Mode: task.ViewSince, Cursor: res.Cursor, MaxBytes: int(maxBytes)})
		if err != nil {
			return res, err
		}
		if len(view.Bytes) > 0 {
			n, werr := w.Write(view.Bytes)
			res.Tracked += int64(n)
			res.Bytes = append(res.Bytes, view.Bytes[:n]...)
			res.Cursor = view.NextCursor
			if werr != nil {
				return res, werr
			}
			if int64(len(view.Bytes)) >= maxBytes {
				// The caller asked for a bounded chunk: report what was
				// written and let it call again.
				cur, _ := eng.Get(id)
				res.Status, res.Done = cur.Status, cur.Status.Terminal() && !view.Truncated
				return res, nil
			}
		}
		cur, ok := eng.Get(id)
		if !ok {
			res.Done = true
			return res, nil
		}
		res.Status = cur.Status
		if cur.Status.Terminal() && (err != nil || view.NextCursor == res.Cursor) {
			res.Done = true
			return res, nil
		}
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-ticker.C:
		}
	}
}

// ExportTask writes the redacted history of a finished (or running) task
// in the requested format ("text" or "markdown"). Full replay of the raw
// terminal session is a separate feature that is off by default; the
// history holds the command output only.
func (a *App) ExportTask(_ context.Context, id task.ID, w io.Writer, format string) error {
	a.mu.RLock()
	hist := a.history
	a.mu.RUnlock()
	if hist == nil {
		return errcode.New(errcode.CodeUnavailable, "task history is not configured")
	}
	spool, err := output.OpenSpool(output.SpoolOptions{Dir: hist.spoolDir(id), MaxFileBytes: output.DefaultMaxFileBytes, MaxFiles: output.DefaultMaxFiles, Redactor: redactorFunc(a.redact.Text)})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errcode.New(errcode.CodeNotFound, "no history for this task")
		}
		return err
	}
	defer func() { _ = spool.Close() }()
	return spool.Export(w, format)
}

// ContextSummary renders a model-free summary of what the calling client
// can see: its sessions with their layers, recent tasks and pending
// approvals (Q36). It is meant to restore context after a reconnect without
// any language model.
func (a *App) ContextSummary(ctx context.Context, clientName string) (string, error) {
	var b []byte
	line := func(format string, args ...any) {
		b = append(b, fmt.Sprintf(format, args...)...)
		b = append(b, '\n')
	}
	line("# MSSH context summary")
	line("")
	line("## Sessions")
	for _, r := range a.Sessions().List(session.Filter{Client: clientName}) {
		path := make([]string, 0, len(r.Layers))
		for _, l := range r.Layers {
			path = append(path, l.User+"@"+l.Host)
		}
		line("- %s %s status=%s path=%s", r.ID, r.Name, r.Status, joinOr(path, " -> "))
		for _, q := range a.Sessions().PendingControl(r.ID) {
			line("  - control request %s by %s (%s)", q.ID, q.Requester, q.Status)
		}
	}
	line("")
	line("## Tasks")
	for _, t := range a.Tasks().List(task.Filter{Client: clientName}) {
		line("- %s %s `%s` target=%s", t.ID, t.Status, analyzeSpec(t.Spec).Summary, t.Spec.Target)
	}
	line("")
	line("## Pending approvals")
	pending, _ := a.Approvals().Pending(ctx)
	for _, it := range pending {
		if it.Requester != clientName {
			continue
		}
		line("- %s %s %s expires=%s", it.ID, it.Action, it.Subject, it.ExpiresAt.Format(time.RFC3339))
	}
	return string(b), ctx.Err()
}

func joinOr(parts []string, sep string) string {
	if len(parts) == 0 {
		return "-"
	}
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += sep
		}
		out += p
	}
	return out
}
