package task

import "context"

// Approve admits a task that waits for approval (or a recovered pending
// task): it becomes queued and is dispatched as soon as the limits allow.
// Approving a task in any other state fails with ErrInvalidState; a full
// queue fails with ErrQueueFull. A ctx that is already done returns its
// error without changing anything. Shutdown closes the engine:
// Approve then fails with ErrClosed.
func (e *Engine) Approve(ctx context.Context, id ID) error {
	ctx = orBackground(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return coded(ErrClosed, "task: engine is shut down")
	}
	if e.halted {
		e.mu.Unlock()
		return coded(ErrHalted, "task: engine is halted by an emergency stop")
	}
	rec, ok := e.tasks[id]
	if !ok {
		e.mu.Unlock()
		return coded(ErrNotFound, "task %s not found", id)
	}
	switch rec.t.Status {
	case StatusWaitingApproval, StatusPending:
	default:
		e.mu.Unlock()
		return coded(ErrInvalidState, "task %s is %s, not waiting for approval", id, rec.t.Status)
	}
	if len(e.queue) >= e.limits.QueueMax {
		e.mu.Unlock()
		return coded(ErrQueueFull, "task: queue is full (%d queued)", len(e.queue))
	}
	e.enqueueLocked(rec)
	e.mu.Unlock()
	e.flushEvents()
	return nil
}

// Deny rejects a task that waits for approval (or a recovered pending
// task): it becomes StatusDenied with reason recorded. Any other state
// fails with ErrInvalidState; a done ctx returns its error first.
func (e *Engine) Deny(ctx context.Context, id ID, reason string) error {
	ctx = orBackground(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return coded(ErrClosed, "task: engine is shut down")
	}
	rec, ok := e.tasks[id]
	if !ok {
		e.mu.Unlock()
		return coded(ErrNotFound, "task %s not found", id)
	}
	switch rec.t.Status {
	case StatusWaitingApproval, StatusPending:
	default:
		e.mu.Unlock()
		return coded(ErrInvalidState, "task %s is %s, not waiting for approval", id, rec.t.Status)
	}
	rec.t.Error = reason
	rec.t.FinishedAt = e.now()
	e.transitionLocked(rec, StatusDenied, reason)
	e.mu.Unlock()
	e.flushEvents()
	return nil
}

// Cancel stops a task (Q48). Mode is ModeInterrupt, ModeTerminate, ModeKill
// or ModeDetach; anything else fails with ErrInvalidSpec. A task that has
// not been dispatched yet becomes StatusCancelled at once. A running task
// is interrupted through the executor and becomes StatusCancelled only
// when the stop was confirmed (Executor.Interrupt confirmed it or the
// receipt's ConfirmedStop is set); without a receipt it becomes
// StatusUnknown with RemoteState "unconfirmed", and with a definite receipt
// it keeps the outcome it had when the stop arrived. ModeDetach only stops
// the engine from observing the task (Task.Detached) and never changes its
// status. Terminal tasks cannot be cancelled (ErrNotCancellable).
//
// Cancel waits for the running task to settle, bounded by ctx; when ctx is
// done first the current snapshot is returned together with ctx.Err().
func (e *Engine) Cancel(ctx context.Context, id ID, mode string) (Task, error) {
	switch mode {
	case ModeInterrupt, ModeTerminate, ModeKill, ModeDetach:
	default:
		return Task{}, coded(ErrInvalidSpec, "task: unknown cancel mode %q", mode)
	}
	ctx = orBackground(ctx)
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return Task{}, coded(ErrClosed, "task: engine is shut down")
	}
	rec, ok := e.tasks[id]
	if !ok {
		e.mu.Unlock()
		return Task{}, coded(ErrNotFound, "task %s not found", id)
	}
	if rec.t.Status.Terminal() {
		e.mu.Unlock()
		return rec.t, coded(ErrNotCancellable, "task %s is already %s", id, rec.t.Status)
	}
	if mode == ModeDetach {
		rec.t.Detached = true
		snap := rec.t
		e.mu.Unlock()
		return snap, nil
	}
	if !inFlightStatus(rec.t.Status) || rec.run == nil {
		e.dropFromQueue(id)
		rec.t.FinishedAt = e.now()
		rec.t.RemoteState = RemoteNotStarted
		e.transitionLocked(rec, StatusCancelled, "cancelled before dispatch")
		snap := rec.t
		e.mu.Unlock()
		e.flushEvents()
		return snap, nil
	}
	r := rec.run
	r.cancelled = true
	r.cancelReason = "cancelled (" + mode + ")"
	done := r.done
	e.mu.Unlock()
	e.flushEvents()

	confirmed, err := e.exec.Interrupt(id, mode)
	if err != nil {
		e.log.Warn("task: interrupt failed", "id", id, "mode", mode, "err", err)
	}
	e.mu.Lock()
	r.interruptConfirm = confirmed && err == nil
	e.mu.Unlock()

	var snap Task
	select {
	case <-done:
	case <-ctx.Done():
		e.mu.Lock()
		snap = rec.t
		e.mu.Unlock()
		return snap, ctx.Err()
	}
	e.mu.Lock()
	snap = rec.t
	e.mu.Unlock()
	e.flushEvents()
	return snap, nil
}

// dropFromQueue removes id from the FIFO queue if present.
func (e *Engine) dropFromQueue(id ID) {
	for i, q := range e.queue {
		if q == id {
			e.queue = append(e.queue[:i], e.queue[i+1:]...)
			return
		}
	}
}

// Resolve settles a task in StatusUnknown with a receipt verified by the
// caller (Q47): status must be StatusSucceeded or StatusFailed and reason
// records the evidence (stored in Task.Error and Task.Receipt; a non-nil
// exitCode also sets RemoteState to "exited"). Any other source status
// fails with ErrNotResolvable, any other target status with
// ErrInvalidSpec. The completion event carries resolved=true.
func (e *Engine) Resolve(ctx context.Context, id ID, status Status, exitCode *int, reason string) error {
	if status != StatusSucceeded && status != StatusFailed {
		return coded(ErrInvalidSpec, "task: %s cannot be resolved to %q", id, status)
	}
	ctx = orBackground(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	rec, ok := e.tasks[id]
	if !ok {
		e.mu.Unlock()
		return coded(ErrNotFound, "task %s not found", id)
	}
	if rec.t.Status != StatusUnknown {
		e.mu.Unlock()
		return coded(ErrNotResolvable, "task %s is %s, only %s can be resolved", id, rec.t.Status, StatusUnknown)
	}
	if rec.t.FinishedAt.IsZero() {
		rec.t.FinishedAt = e.now()
	}
	rec.t.ExitCode = exitCode
	rec.t.Error = reason
	rec.t.CompletedBy = "manual"
	if exitCode != nil {
		rec.t.RemoteState = RemoteExited
	}
	e.transitionLockedExtra(rec, status, reason, map[string]any{FieldResolved: true})
	e.mu.Unlock()
	e.flushEvents()
	return nil
}

// Shutdown stops the engine (Q177). Tasks that have not been dispatched
// (pending, queued, waiting for approval) become StatusCancelled and running
// tasks become StatusUnknown with reason "daemon stopping"; their remote
// state is unverified until Resolve is called with a receipt. Shutdown then
// waits for the runner goroutines, bounded by ctx. Later calls are no-ops
// that only wait. Submit, Approve and Deny fail with ErrClosed afterwards;
// Get, List, Output, Wait and Resolve keep working.
func (e *Engine) Shutdown(ctx context.Context) {
	ctx = orBackground(ctx)
	e.mu.Lock()
	if !e.closed {
		e.closed = true
		for _, id := range e.order {
			rec := e.tasks[id]
			switch rec.t.Status {
			case StatusPending, StatusQueued, StatusWaitingApproval:
				rec.t.FinishedAt = e.now()
				rec.t.RemoteState = RemoteNotStarted
				e.transitionLocked(rec, StatusCancelled, "daemon stopping")
			case StatusRunning, StatusWaitingInput, StatusWaitingHuman, StatusPaused:
				rec.t.FinishedAt = e.now()
				rec.t.Error = "daemon stopping; remote state unverified"
				rec.t.RemoteState = RemoteUnconfirmed
				e.transitionLocked(rec, StatusUnknown, "daemon stopping")
				e.counts.release(rec)
				if rec.run != nil {
					rec.run.cancel()
					close(rec.run.done)
					rec.run = nil
				}
			}
		}
		e.queue = nil
	}
	e.mu.Unlock()
	e.flushEvents()

	done := make(chan struct{})
	go func() {
		e.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// Recover re-registers persisted records after a restart (Q177). Every
// record is validated first; an invalid or duplicate id fails with
// ErrInvalidRecord and nothing is registered. Running, waiting and paused
// tasks become StatusUnknown (their remote state is unverified until
// Resolve); pending and queued tasks become StatusPending and need Approve;
// other statuses are kept as recorded. Output bytes are not recovered, so
// views report them as dropped. An idempotency key is restored with its task.
func (e *Engine) Recover(tasks []Task) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return coded(ErrClosed, "task: engine is shut down")
	}
	seen := make(map[ID]bool, len(tasks))
	seenKeys := make(map[string]ID, len(tasks))
	for i := range tasks {
		t := &tasks[i]
		if !t.ID.IsValid() {
			return coded(ErrInvalidRecord, "task: record %d has invalid id %q", i, t.ID)
		}
		if seen[t.ID] || e.tasks[t.ID] != nil {
			return coded(ErrInvalidRecord, "task: duplicate task id %s", t.ID)
		}
		seen[t.ID] = true
		if !statusKnown(t.Status) {
			return coded(ErrInvalidRecord, "task %s has unknown status %q", t.ID, t.Status)
		}
		if key := idempotencyIndexKey(t.Domain, t.IdempotencyKey); key != "" {
			if prev, ok := e.index[key]; ok && prev != t.ID {
				return coded(ErrInvalidRecord, "task %s reuses idempotency key of task %s", t.ID, prev)
			}
			if prev, ok := seenKeys[key]; ok {
				return coded(ErrInvalidRecord, "task %s reuses idempotency key of task %s", t.ID, prev)
			}
			seenKeys[key] = t.ID
		}
	}
	for i := range tasks {
		t := tasks[i]
		switch t.Status {
		case StatusRunning, StatusWaitingInput, StatusWaitingHuman, StatusPaused:
			t.Error = "recovered after restart; remote state unverified"
			t.Receipt = "recovered after restart"
			t.RemoteState = RemoteUnconfirmed
			t.Status = StatusUnknown
		case StatusPending, StatusQueued:
			t.Status = StatusPending
			t.Receipt = "recovered after restart"
		}
		if t.RemoteState == "" {
			t.RemoteState = RemoteUnknown
		}
		ring := NewRing(e.maxOut)
		ring.total = t.OutputBytes
		ring.dropped = t.OutputBytes
		rec := &record{t: t, watch: make(chan struct{}), ring: ring}
		e.tasks[t.ID] = rec
		e.order = append(e.order, t.ID)
		if key := idempotencyIndexKey(t.Domain, t.IdempotencyKey); key != "" {
			e.index[key] = t.ID
		}
	}
	return nil
}

// statusKnown reports whether s is one of the Status constants.
func statusKnown(s Status) bool {
	switch s {
	case StatusPending, StatusWaitingApproval, StatusQueued, StatusRunning, StatusWaitingInput,
		StatusWaitingHuman, StatusPaused, StatusSucceeded, StatusFailed, StatusUnknown,
		StatusTimedOut, StatusCancelled, StatusDenied:
		return true
	}
	return false
}

// orBackground treats a nil context as context.Background.
func orBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}
