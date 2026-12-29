package task

// pauseState distinguishes an explicit operator pause from the automatic
// pause applied when a client's last IPC session disconnects. Reconnecting
// clears only the automatic pause (Q133).
type pauseState struct {
	reason string
	auto   bool
}

// PauseClient pauses a client (Q133). New submissions and input from that
// client are rejected; its queued tasks move to StatusPaused and stay in
// queue order until ResumeClient is called. Tasks already running (including
// waiting_input) keep running because the executor offers no remote suspend;
// waiting-approval tasks remain waiting for a human decision. Pausing an
// already paused client is a no-op.
//
// PauseClient returns the tasks that changed to StatusPaused.
func (e *Engine) PauseClient(client, reason string) ([]Task, error) {
	return e.pauseClient(client, reason, false)
}

// PauseClientOnDisconnect is PauseClient for a client whose last IPC session
// ended. An explicitly paused client stays explicitly paused; a reconnect
// clears only the automatic pause.
func (e *Engine) PauseClientOnDisconnect(client, reason string) ([]Task, error) {
	return e.pauseClient(client, reason, true)
}

func (e *Engine) pauseClient(client, reason string, auto bool) ([]Task, error) {
	if client == "" {
		return nil, coded(ErrInvalidSpec, "task: client is required")
	}
	if reason == "" {
		reason = "client paused"
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, coded(ErrClosed, "task: engine is shut down")
	}
	if st, ok := e.paused[client]; ok {
		if st.auto && !auto {
			// An explicit operator pause takes precedence over an automatic
			// one so a reconnect cannot clear it.
			e.paused[client] = pauseState{reason: reason}
		}
		e.mu.Unlock()
		return nil, nil
	}
	e.paused[client] = pauseState{reason: reason, auto: auto}
	var paused []Task
	for _, id := range e.order {
		rec := e.tasks[id]
		if rec.t.Client != client || rec.t.Status != StatusQueued {
			continue
		}
		e.transitionLocked(rec, StatusPaused, reason)
		paused = append(paused, rec.t)
	}
	e.mu.Unlock()
	e.flushEvents()
	return paused, nil
}

// ResumeClient clears a client's paused state and returns its paused tasks
// to the queue in creation order, dispatching whatever the limits allow.
// Resuming a client that is not paused is a no-op.
func (e *Engine) ResumeClient(client string) ([]Task, error) {
	return e.resumeClient(client, false)
}

// ResumeClientAuto clears only an automatic disconnect pause. It is called
// when the client reconnects; an explicit PauseClient stays in force.
func (e *Engine) ResumeClientAuto(client string) ([]Task, error) {
	return e.resumeClient(client, true)
}

func (e *Engine) resumeClient(client string, autoOnly bool) ([]Task, error) {
	if client == "" {
		return nil, coded(ErrInvalidSpec, "task: client is required")
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, coded(ErrClosed, "task: engine is shut down")
	}
	st, ok := e.paused[client]
	if !ok || (autoOnly && !st.auto) {
		e.mu.Unlock()
		return nil, nil
	}
	delete(e.paused, client)
	var resumed []Task
	for _, id := range e.order {
		rec := e.tasks[id]
		if rec.t.Client != client || rec.t.Status != StatusPaused {
			continue
		}
		e.transitionLocked(rec, StatusQueued, "")
		resumed = append(resumed, rec.t)
	}
	e.dispatchLocked()
	e.mu.Unlock()
	e.flushEvents()
	return resumed, nil
}

// ClientPaused reports whether the client is paused.
func (e *Engine) ClientPaused(client string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.paused[client]
	return ok
}

// PausedReason returns the pause reason for client, or "".
func (e *Engine) PausedReason(client string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.paused[client].reason
}

// PausedClients returns a copy of the paused client names and reasons.
func (e *Engine) PausedClients() map[string]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[string]string, len(e.paused))
	for client, st := range e.paused {
		out[client] = st.reason
	}
	return out
}
