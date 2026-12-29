package task

import "context"

// EmergencyStop implements Q133: it freezes new submission and dispatch,
// cancels every task that was not dispatched yet, asks the executor to stop
// every running task (mode terminate) and waits for the engine to settle
// them, bounded by ctx. Tasks whose stop or completion cannot be confirmed
// are reported as StatusUnknown with RemoteUnconfirmed. The returned slice
// holds the affected tasks in creation order. Submission stays frozen until
// Resume is called.
func (e *Engine) EmergencyStop(ctx context.Context, reason string) ([]Task, error) {
	if reason == "" {
		reason = "emergency stop"
	}
	return e.stopTasks(ctx, reason, "", true)
}

// StopClient stops every non-terminal task owned by client (Q133) without
// halting the whole engine. Queued and waiting tasks are cancelled at once;
// running tasks are interrupted with mode terminate. The returned tasks are
// the affected ones, in creation order, after waiting bounded by ctx.
func (e *Engine) StopClient(ctx context.Context, client, reason string) ([]Task, error) {
	if client == "" {
		return nil, coded(ErrInvalidSpec, "task: client is required")
	}
	if reason == "" {
		reason = "client stopped"
	}
	return e.stopTasks(ctx, reason, client, false)
}

// stopTasks implements EmergencyStop and StopClient. client=="" selects
// every task; freeze freezes submission and dispatch before anything stops.
func (e *Engine) stopTasks(ctx context.Context, reason, client string, freeze bool) ([]Task, error) {
	ctx = orBackground(ctx)
	type runningRef struct {
		id   ID
		done chan struct{}
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, coded(ErrClosed, "task: engine is shut down")
	}
	if freeze {
		e.halted = true
	} else if client != "" {
		// Revoking a client also clears its pause marker; a future client
		// with the same name must not inherit it.
		delete(e.paused, client)
	}
	var affected []ID
	var running []runningRef
	for _, id := range e.order {
		rec := e.tasks[id]
		if client != "" && rec.t.Client != client {
			continue
		}
		if rec.t.Status.Terminal() {
			continue
		}
		affected = append(affected, id)
		if inFlightStatus(rec.t.Status) && rec.run != nil {
			r := rec.run
			r.cancelled = true
			r.cancelReason = reason
			running = append(running, runningRef{id: id, done: r.done})
			continue
		}
		e.dropFromQueue(id)
		rec.t.FinishedAt = e.now()
		rec.t.RemoteState = RemoteNotStarted
		e.transitionLocked(rec, StatusCancelled, reason)
	}
	e.mu.Unlock()
	e.flushEvents()

	confirmed := make(map[ID]bool, len(running))
	for _, ref := range running {
		ok, err := e.exec.Interrupt(ref.id, ModeTerminate)
		if err != nil {
			e.log.Warn("task: emergency interrupt failed", "id", ref.id, "err", err)
		}
		ok = ok && err == nil
		confirmed[ref.id] = ok
		e.mu.Lock()
		if rec := e.tasks[ref.id]; rec != nil && rec.run != nil {
			rec.run.interruptConfirm = ok
		}
		e.mu.Unlock()
		if !ok {
			// Best effort failed (or the executor could not confirm the
			// stop): mark the remote process unknown now instead of
			// waiting for a receipt that may never arrive.
			e.mu.Lock()
			if rec := e.tasks[ref.id]; rec != nil {
				e.markUnconfirmedLocked(rec, reason)
			}
			e.mu.Unlock()
		}
	}
	for _, ref := range running {
		if !confirmed[ref.id] {
			continue
		}
		select {
		case <-ref.done:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
	}
	e.mu.Lock()
	// A confirmed interrupt that did not settle within ctx, or whose
	// receipt never arrived, stays unknown rather than pretending success.
	for _, ref := range running {
		if rec := e.tasks[ref.id]; rec != nil {
			e.markUnconfirmedLocked(rec, reason)
		}
	}
	out := make([]Task, 0, len(affected))
	for _, id := range affected {
		if rec := e.tasks[id]; rec != nil {
			out = append(out, rec.t)
		}
	}
	e.mu.Unlock()
	e.flushEvents()
	return out, nil
}

// Halted reports whether an emergency stop currently freezes submission and
// dispatch.
func (e *Engine) Halted() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.halted
}

// Resume clears the freeze installed by EmergencyStop and dispatches any
// queued task that fits the limits. It reports whether the engine was
// halted; a closed engine cannot be resumed.
func (e *Engine) Resume() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || !e.halted {
		return false
	}
	e.halted = false
	e.dispatchLocked()
	return true
}

// markUnconfirmedLocked settles a running task as unknown when an emergency
// stop could not confirm the remote stop. The engine lock must be held.
func (e *Engine) markUnconfirmedLocked(rec *record, reason string) {
	r := rec.run
	if r == nil || !inFlightStatus(rec.t.Status) {
		return
	}
	rec.t.FinishedAt = e.now()
	rec.t.Error = reason + "; remote stop unconfirmed"
	rec.t.RemoteState = RemoteUnconfirmed
	e.counts.release(rec)
	e.transitionLocked(rec, StatusUnknown, reason)
	r.cancel()
	close(r.done)
	rec.run = nil
}

// Freeze stops new submissions and dispatch without stopping running tasks
// yet. It is the first step of an emergency stop (Q133); call
// EmergencyStop afterwards to interrupt issued tasks.
func (e *Engine) Freeze() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.halted {
		return false
	}
	e.halted = true
	return true
}
