package task

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"regexp"
	"sync"
	"time"
)

// Engine is the unified task engine: every entry point (CLI, MCP, TUI) runs
// remote work through it. The engine owns task identity, the state machine,
// concurrency limits, idempotency, cancellation, bounded output views and
// crash recovery. It never talks to a host itself; remote execution goes
// through the Executor supplied in Options.
//
// All methods are safe for concurrent use.
type Engine struct {
	exec   Executor
	limits Limits
	maxOut int
	now    func() time.Time
	events Publisher
	log    *slog.Logger

	mu      sync.Mutex
	closed  bool
	halted  bool                  // emergency stop froze submission and dispatch (Q133)
	paused  map[string]pauseState // client name → pause state (Q133)
	tasks   map[ID]*record
	order   []ID // creation order, for List
	queue   []ID // admitted tasks waiting for capacity, FIFO
	index   map[string]ID
	counts  counters
	wg      sync.WaitGroup
	pending []event // events emitted under the lock, flushed after it
}

// event is one queued lifecycle notification.
type event struct {
	kind   string
	taskID ID
	fields map[string]any
}

// record is the engine's bookkeeping for one task.
type record struct {
	t           Task
	watch       chan struct{} // closed and replaced on every status change
	ring        *Ring
	run         *run // non-nil while the runner goroutine may still report
	inputRe     *regexp.Regexp
	inputWindow []byte // recent output used to detect input patterns across chunks
	secrets     []string
}

// run tracks one in-flight executor call.
type run struct {
	cancel           context.CancelFunc
	done             chan struct{} // closed once the task left StatusRunning
	cancelled        bool          // Cancel was requested
	cancelReason     string        // why Cancel was called
	timeoutFired     bool          // the remote deadline elapsed
	interruptConfirm bool          // Executor.Interrupt confirmed the stop
	timeoutConfirm   bool          // the deadline interrupt was confirmed
}

// counters implement the Q52 limits. Tasks in running, waiting_input,
// waiting_human and paused hold all their slots.
type counters struct {
	global  int
	host    map[string]int
	client  map[string]int
	backend map[Backend]int
}

// New creates an engine. Options.Executor is required; a negative
// MaxOutputBytes is rejected (zero means DefaultMaxOutputBytes).
func New(opts Options) (*Engine, error) {
	if opts.Executor == nil {
		return nil, coded(ErrInvalidOptions, "task: Options.Executor is required")
	}
	if opts.MaxOutputBytes < 0 {
		return nil, coded(ErrInvalidOptions, "task: Options.MaxOutputBytes must not be negative")
	}
	if opts.MaxOutputBytes == 0 {
		opts.MaxOutputBytes = DefaultMaxOutputBytes
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Engine{
		exec:   opts.Executor,
		limits: opts.Limits.withDefaults(),
		maxOut: opts.MaxOutputBytes,
		now:    opts.Now,
		events: opts.Events,
		log:    opts.Logger,
		paused: make(map[string]pauseState),
		tasks:  make(map[ID]*record),
		index:  make(map[string]ID),
		counts: counters{
			host:    make(map[string]int),
			client:  make(map[string]int),
			backend: make(map[Backend]int),
		},
	}, nil
}

// idGen is replaced in tests to make identifiers deterministic.
var idGen = newID

// newID returns a random task id of the form "t-" + 12 hex digits.
func newID() ID {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand does not fail on the supported platforms; a
		// time-derived id is still better than no task.
		return ID(fmt.Sprintf("t-%012x", time.Now().UnixNano()&0xffffffffffff))
	}
	return ID("t-" + hex.EncodeToString(b[:]))
}

// Submit registers a task. With an IdempotencyKey the request is replayed
// (Q55): the same canonical spec returns the existing task (even when
// terminal, together with a nil error); a different spec returns the
// existing task and ErrIdempotencyConflict; a previous task in
// StatusUnknown or StatusTimedOut returns the existing task and
// ErrNotReplayable.
//
// A request that is not Approved is parked in StatusWaitingApproval until
// Approve is called. Approved tasks are queued when the queue has room
// (ErrQueueFull otherwise) and dispatched as soon as the limits allow.
//
// ScheduleSync blocks until the task is terminal or waiting for approval or
// ctx is done (then ctx.Err() is returned with the current task).
// ScheduleAsync returns immediately. ScheduleAuto waits up to Request.Wait
// and returns the current task. An empty schedule means ScheduleAuto.
func (e *Engine) Submit(ctx context.Context, req Request) (*Task, error) {
	e.mu.Lock()
	snap, err := e.submitLocked(req)
	e.mu.Unlock()
	e.flushEvents()
	if err != nil {
		// Idempotency rejections carry the existing task so the caller can
		// inspect it.
		if snap.ID != "" {
			return &snap, err
		}
		return nil, err
	}
	if req.Schedule == "" {
		req.Schedule = ScheduleAuto
	}
	switch req.Schedule {
	case ScheduleSync:
		snap, err = e.await(ctx, snap.ID, true, 0)
	case ScheduleAuto:
		if req.Wait > 0 {
			snap, err = e.await(ctx, snap.ID, false, req.Wait)
		}
	}
	if err != nil {
		return &snap, err
	}
	out := snap
	return &out, nil
}

// submitLocked validates and registers a request. The engine lock must be
// held.
func (e *Engine) submitLocked(req Request) (Task, error) {
	if e.closed {
		return Task{}, coded(ErrClosed, "task: engine is shut down")
	}
	if e.halted {
		return Task{}, coded(ErrHalted, "task: engine is halted by an emergency stop")
	}
	if req.Client != "" {
		if _, paused := e.paused[req.Client]; paused {
			return Task{}, coded(ErrClientPaused, "task: client %q is paused", req.Client)
		}
	}
	spec := req.Spec.Normalized()
	if err := spec.Validate(); err != nil {
		return Task{}, err
	}
	if req.Schedule == "" {
		req.Schedule = ScheduleAuto
	}
	switch req.Schedule {
	case ScheduleSync, ScheduleAsync, ScheduleAuto:
	default:
		return Task{}, coded(ErrInvalidSpec, "task: unknown schedule %q", req.Schedule)
	}
	if e.exec.Backend() != spec.Backend && e.exec.Backend() != BackendMulti {
		return Task{}, coded(ErrInvalidSpec, "task: executor serves backend %q, spec asks for %q", e.exec.Backend(), spec.Backend)
	}
	if key := idempotencyIndexKey(req.Domain, req.IdempotencyKey); key != "" {
		if prev, ok := e.index[key]; ok {
			return e.replayLocked(prev, spec)
		}
	}
	if req.Approved && len(e.queue) >= e.limits.QueueMax {
		return Task{}, coded(ErrQueueFull, "task: queue is full (%d queued)", len(e.queue))
	}
	t := Task{
		ID:             idGen(),
		Parent:         req.Parent,
		Client:         req.Client,
		Domain:         req.Domain,
		IdempotencyKey: req.IdempotencyKey,
		Spec:           spec,
		Status:         StatusPending,
		RemoteState:    RemoteUnknown,
		CreatedAt:      e.now(),
	}
	if key := idempotencyIndexKey(req.Domain, req.IdempotencyKey); key != "" {
		e.index[key] = t.ID
	}
	rec := &record{t: t, watch: make(chan struct{}), ring: NewRing(e.maxOut)}
	if spec.InputPattern != "" {
		rec.inputRe = regexp.MustCompile(spec.InputPattern)
	}
	e.tasks[t.ID] = rec
	e.order = append(e.order, t.ID)
	e.emitLocked(EventSubmitted, rec, nil)
	if !req.Approved {
		e.transitionLocked(rec, StatusWaitingApproval, "")
	} else {
		e.enqueueLocked(rec)
	}
	return rec.t, nil
}

// idempotencyIndexKey returns the index key for a domain/key pair, or ""
// when the request is not idempotent.
func idempotencyIndexKey(domain, key string) string {
	if key == "" {
		return ""
	}
	return domain + "\x00" + key
}

// replayLocked answers a repeated IdempotencyKey. The engine lock must be
// held.
func (e *Engine) replayLocked(prev ID, spec Spec) (Task, error) {
	rec := e.tasks[prev]
	if !rec.t.Spec.Equal(spec) {
		return rec.t, coded(ErrIdempotencyConflict, "task: idempotency key %q reused with a different spec", rec.t.IdempotencyKey)
	}
	switch rec.t.Status {
	case StatusUnknown, StatusTimedOut:
		return rec.t, coded(ErrNotReplayable, "task: previous task %s ended %s and cannot be replayed", rec.t.ID, rec.t.Status)
	}
	return rec.t, nil
}

// await blocks until the task is terminal (or also waiting for approval
// when approvalWait is set), ctx is done, or limit elapses (limit 0 = no
// time limit). It returns the latest snapshot.
func (e *Engine) await(ctx context.Context, id ID, approvalWait bool, limit time.Duration) (Task, error) {
	var timer <-chan time.Time
	if limit > 0 {
		tt := time.NewTimer(limit)
		defer tt.Stop()
		timer = tt.C
	}
	for {
		e.mu.Lock()
		rec, ok := e.tasks[id]
		if !ok {
			e.mu.Unlock()
			return Task{}, coded(ErrNotFound, "task %s not found", id)
		}
		snap := rec.t
		watch := rec.watch
		e.mu.Unlock()
		if snap.Status.Terminal() || (approvalWait && snap.Status == StatusWaitingApproval) {
			return snap, nil
		}
		select {
		case <-watch:
		case <-ctx.Done():
			return snap, ctx.Err()
		case <-timer:
			e.mu.Lock()
			snap = e.tasks[id].t
			e.mu.Unlock()
			return snap, nil
		}
	}
}

// Get returns a copy of the task.
func (e *Engine) Get(id ID) (Task, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	rec, ok := e.tasks[id]
	if !ok {
		return Task{}, false
	}
	return rec.t, true
}

// List returns copies of the tasks matching every non-empty filter field,
// in creation order.
func (e *Engine) List(filter Filter) []Task {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]Task, 0, len(e.order))
	for _, id := range e.order {
		t := e.tasks[id].t
		if filter.Status != "" && t.Status != filter.Status {
			continue
		}
		if filter.Client != "" && t.Client != filter.Client {
			continue
		}
		if filter.Target != "" && t.Spec.Target != filter.Target {
			continue
		}
		if filter.Parent != "" && t.Parent != filter.Parent {
			continue
		}
		out = append(out, t)
	}
	return out
}

// Wait blocks until the task is terminal or ctx is done, and returns the
// latest snapshot together with ctx.Err() when the context ended first.
// Waiting for approval is not a wait condition: use Submit with
// ScheduleSync for that. An unknown id fails with ErrNotFound.
func (e *Engine) Wait(ctx context.Context, id ID) (Task, error) {
	snap, err := e.await(ctx, id, false, 0)
	if snap.ID == "" {
		return Task{}, err
	}
	return snap, err
}

// Output returns a bounded view of the task's output (Q49, Q56). A view of
// a running task carries no completion information.
func (e *Engine) Output(id ID, spec ViewSpec) (View, error) {
	norm, err := spec.validate()
	if err != nil {
		return View{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	rec, ok := e.tasks[id]
	if !ok {
		return View{}, coded(ErrNotFound, "task %s not found", id)
	}
	src := rec.sourceLocked()
	return buildView(src, norm), nil
}

// sourceLocked snapshots the record's ring for a view. The engine lock must
// be held.
func (r *record) sourceLocked() viewSource {
	data := r.ring.Bytes()
	if len(r.secrets) > 0 {
		data = scrubSecrets(data, r.secrets)
	}
	return viewSource{
		data:        data,
		total:       r.ring.Total(),
		dropped:     r.ring.Dropped(),
		droppedN:    r.ring.DroppedLines(),
		headPartial: r.ring.HeadPartial(),
		running:     inFlightStatus(r.t.Status),
	}
}

// enqueueLocked admits an approved task to the FIFO queue and dispatches
// whatever fits. The engine lock must be held.
func (e *Engine) enqueueLocked(rec *record) {
	e.transitionLocked(rec, StatusQueued, "")
	e.queue = append(e.queue, rec.t.ID)
	e.dispatchLocked()
}

// dispatchLocked starts queued tasks in FIFO order while their limits
// allow. A task blocked by its own host, client or backend limit is
// skipped rather than blocking the queue.
func (e *Engine) dispatchLocked() {
	if e.halted {
		return
	}
	for i := 0; i < len(e.queue); {
		rec := e.tasks[e.queue[i]]
		if rec == nil || rec.t.Status != StatusQueued {
			i++
			continue
		}
		if _, paused := e.paused[rec.t.Client]; paused {
			i++
			continue
		}
		if !e.counts.fits(rec, e.limits) {
			i++
			continue
		}
		e.queue = append(e.queue[:i], e.queue[i+1:]...)
		e.startLocked(rec)
	}
}

// startLocked marks a task running and launches its runner goroutine. The
// engine lock must be held.
func (e *Engine) startLocked(rec *record) {
	ctx, cancel := context.WithCancel(context.Background())
	rec.run = &run{cancel: cancel, done: make(chan struct{})}
	e.counts.hold(rec)
	rec.t.StartedAt = e.now()
	e.transitionLocked(rec, StatusRunning, "")
	e.wg.Add(1)
	go e.runner(ctx, rec, rec.run)
}

// transitionLocked moves a task to status, wakes watchers and queues the
// matching event. The engine lock must be held.
func (e *Engine) transitionLocked(rec *record, status Status, reason string) {
	e.transitionLockedExtra(rec, status, reason, nil)
}

// transitionLockedExtra is transitionLocked with additional event fields.
func (e *Engine) transitionLockedExtra(rec *record, status Status, reason string, extra map[string]any) {
	rec.t.Status = status
	rec.t.Receipt = reason
	close(rec.watch)
	rec.watch = make(chan struct{})
	e.emitLocked(eventKind(status), rec, extra)
}

// eventKind maps a status to its lifecycle event; empty means no event.
func eventKind(status Status) string {
	switch status {
	case StatusQueued:
		return EventQueued
	case StatusWaitingApproval:
		return EventWaitingApproval
	case StatusRunning:
		return EventStarted
	case StatusWaitingInput:
		return EventWaitingInput
	case StatusPaused:
		return EventPaused
	case StatusSucceeded:
		return EventCompleted
	case StatusFailed, StatusTimedOut, StatusDenied:
		return EventFailed
	case StatusCancelled:
		return EventCancelled
	case StatusUnknown:
		return EventUnknown
	}
	return ""
}

// emitLocked records that an event must be published once the lock is
// released. The engine lock must be held.
func (e *Engine) emitLocked(kind string, rec *record, extra map[string]any) {
	if e.events == nil || kind == "" {
		return
	}
	fields := map[string]any{
		FieldID:       string(rec.t.ID),
		FieldStatus:   string(rec.t.Status),
		FieldClient:   rec.t.Client,
		FieldTarget:   rec.t.Spec.Target,
		FieldParent:   string(rec.t.Parent),
		FieldBackend:  string(rec.t.Spec.Backend),
		FieldReason:   rec.t.Receipt,
		FieldRemote:   rec.t.RemoteState,
		FieldQueueLen: len(e.queue),
	}
	if rec.t.ExitCode != nil {
		c := *rec.t.ExitCode
		fields[FieldExitCode] = &c
	}
	if !rec.t.StartedAt.IsZero() && !rec.t.FinishedAt.IsZero() {
		fields[FieldDuration] = rec.t.FinishedAt.Sub(rec.t.StartedAt).Milliseconds()
	}
	for k, v := range extra {
		fields[k] = v
	}
	e.pending = append(e.pending, event{kind: kind, taskID: rec.t.ID, fields: fields})
}

// flushEvents publishes the events queued so far. Callers invoke it after
// releasing the engine lock so that Publish never runs under it.
func (e *Engine) flushEvents() {
	e.mu.Lock()
	pending := e.pending
	e.pending = nil
	e.mu.Unlock()
	for _, ev := range pending {
		e.events.Publish(ev.kind, ev.taskID, ev.fields)
	}
}

// fits reports whether starting rec would keep every applicable limit.
func (c *counters) fits(rec *record, l Limits) bool {
	t := &rec.t
	if t.Parent == "" && c.global >= l.GlobalRunning {
		return false
	}
	if t.Spec.Target != "" && c.host[t.Spec.Target] >= l.PerHost {
		return false
	}
	if c.client[t.Client] >= l.PerClient {
		return false
	}
	if n, ok := l.PerBackend[t.Spec.Backend]; ok && c.backend[t.Spec.Backend] >= n {
		return false
	}
	return true
}

// hold acquires the task's slots.
func (c *counters) hold(rec *record) {
	t := &rec.t
	if t.Parent == "" {
		c.global++
	}
	if t.Spec.Target != "" {
		c.host[t.Spec.Target]++
	}
	c.client[t.Client]++
	c.backend[t.Spec.Backend]++
}

// release returns the task's slots.
func (c *counters) release(rec *record) {
	t := &rec.t
	if t.Parent == "" {
		c.global--
	}
	if t.Spec.Target != "" {
		c.host[t.Spec.Target]--
	}
	c.client[t.Client]--
	c.backend[t.Spec.Backend]--
}
