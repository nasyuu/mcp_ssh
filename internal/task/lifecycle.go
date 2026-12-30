package task

import (
	"context"
	"fmt"
	"time"
)

// runner executes one admitted task and settles it from the executor's
// receipt. It is the only goroutine that calls the executor for a task.
func (e *Engine) runner(ctx context.Context, rec *record, r *run) {
	defer e.wg.Done()
	defer r.cancel()
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
		if pv := recover(); pv != nil {
			e.log.Error("task: executor panic recovered", "id", rec.t.ID, "panic", fmt.Sprint(pv))
			e.settle(rec.t.ID, Result{
				Unknown: true,
				Error:   fmt.Errorf("executor panic: %v", pv),
			}, fmt.Errorf("executor panic: %v", pv))
		}
	}()

	if d := rec.t.Spec.Timeout; d > 0 {
		timer = time.AfterFunc(d, func() {
			// The remote deadline elapsed: ask the executor to stop the
			// work, remember whether that was confirmed, and stop waiting
			// for a receipt either way.
			confirmed, err := e.exec.Interrupt(rec.t.ID, ModeTerminate)
			e.mu.Lock()
			r.timeoutFired = true
			r.timeoutConfirm = confirmed && err == nil
			e.mu.Unlock()
			r.cancel()
		})
	}

	e.mu.Lock()
	cancelled := r.cancelled
	spec := rec.t.Spec
	e.mu.Unlock()
	if cancelled {
		// Cancelled between dispatch and the first executor call: nothing
		// is running remotely, so the stop needs no confirmation.
		e.settleNotStarted(rec, r)
		return
	}

	ctx = withTaskID(ctx, rec.t.ID)
	var (
		res Result
		err error
	)
	if s, ok := e.exec.(Streamer); ok {
		res, err = s.ExecStream(ctx, spec, &ringWriter{e: e, id: rec.t.ID})
	} else {
		res, err = e.exec.Exec(ctx, spec)
	}
	if timer != nil {
		timer.Stop()
	}
	e.settle(rec.t.ID, res, err)
}

// settleNotStarted finishes a task that was cancelled before its executor
// call began.
func (e *Engine) settleNotStarted(rec *record, r *run) {
	e.mu.Lock()
	rec.t.FinishedAt = e.now()
	rec.t.RemoteState = RemoteNotStarted
	e.counts.release(rec)
	rec.run = nil
	e.transitionLocked(rec, StatusCancelled, r.cancelReason)
	close(r.done)
	e.dispatchLocked()
	e.mu.Unlock()
	e.flushEvents()
}

// settle applies an executor receipt to a task. A task whose status was
// already decided (Shutdown) keeps its output but not the receipt; the
// caller resolves it with Resolve.
func (e *Engine) settle(id ID, res Result, execErr error) {
	e.mu.Lock()
	rec := e.tasks[id]
	if _, streamed := e.exec.(Streamer); !streamed && len(res.Output) > 0 {
		rec.ring.Append(res.Output)
	}
	rec.t.OutputBytes = rec.ring.Total()
	rec.t.OutputTruncated = rec.ring.Truncated()
	if rec.run == nil || !inFlightStatus(rec.t.Status) {
		e.mu.Unlock()
		e.flushEvents()
		return
	}
	r := rec.run
	rec.t.FinishedAt = e.now()
	rec.t.ExitCode = res.ExitCode
	rec.t.Signaled = res.Signaled
	rec.t.Signal = res.Signal
	rec.t.Merged = res.Merged
	rec.t.CompletedBy = res.CompletedBy
	if rec.t.CompletedBy == "" {
		switch {
		case res.Signaled:
			rec.t.CompletedBy = "signal"
		case res.ExitCode != nil:
			rec.t.CompletedBy = "exit"
		case res.ConfirmedStop:
			rec.t.CompletedBy = "stop"
		}
	}
	status, remote, msg, reason := classify(rec.t.Spec.Timeout, r, res, execErr)
	rec.t.Error = msg
	rec.t.RemoteState = remote
	e.counts.release(rec)
	rec.run = nil
	e.transitionLocked(rec, status, reason)
	close(r.done)
	e.dispatchLocked()
	e.mu.Unlock()
	e.flushEvents()
}

// classify derives the management status and the remote state from a
// receipt. Cancel and timeout requests take precedence: the task becomes
// cancelled or timed out only when the stop was confirmed, and unknown
// otherwise (Q47, Q48).
func classify(timeout time.Duration, r *run, res Result, execErr error) (status Status, remote, msg, reason string) {
	if r.timeoutFired {
		reason = fmt.Sprintf("remote deadline %s exceeded", timeout)
		if res.Unknown {
			return StatusUnknown, RemoteUnconfirmed, "timed out; remote stop unconfirmed", reason
		}
		if r.timeoutConfirm || res.ConfirmedStop {
			remote = RemoteStopped
		} else {
			remote = RemoteUnconfirmed
		}
		return StatusTimedOut, remote, "timed out", reason
	}
	if r.cancelled {
		reason = r.cancelReason
		switch {
		case res.Unknown:
			return StatusUnknown, RemoteUnconfirmed, "cancelled; remote stop unconfirmed", reason
		case r.interruptConfirm || res.ConfirmedStop:
			return StatusCancelled, RemoteStopped, "", reason
		case res.ExitCode == nil && !res.Signaled:
			// No receipt at all: the stop could not be established.
			return StatusUnknown, RemoteUnconfirmed, "cancel requested; completion unconfirmed", reason
		}
		// A definite receipt arrived: the work finished before the stop
		// took effect and is classified normally.
	}
	// A definite receipt after a cancel request: the work finished before
	// the stop could be confirmed; keep that fact as the receipt.
	if r.cancelled {
		reason = r.cancelReason + "; finished before the stop was confirmed"
	}
	switch {
	case res.CompletedBy == "pattern":
		return StatusSucceeded, RemoteObserved, "", reason
	case res.Unknown:
		return StatusUnknown, RemoteUnknown, "completion unknown: " + describe(res.Error, execErr), reason
	case res.Signaled:
		return StatusFailed, RemoteSignaled, "killed by signal " + res.Signal, reason
	case res.ExitCode != nil:
		if *res.ExitCode == 0 {
			return StatusSucceeded, RemoteExited, "", reason
		}
		return StatusFailed, RemoteExited, fmt.Sprintf("exit code %d", *res.ExitCode), reason
	case res.ConfirmedStop:
		return StatusFailed, RemoteStopped, "stopped: " + describe(res.Error, execErr), reason
	case res.Error != nil || execErr != nil:
		return StatusFailed, RemoteUnknown, describe(res.Error, execErr), reason
	}
	return StatusUnknown, RemoteUnknown, "no exit code or completion marker", reason
}

// describe renders the first non-nil error, or "" when there is none.
func describe(errs ...error) string {
	for _, err := range errs {
		if err != nil {
			return err.Error()
		}
	}
	return ""
}

type taskIDKey struct{}

// withTaskID returns ctx carrying id, so an executor can correlate the
// Exec call with a later Interrupt(id, mode).
func withTaskID(ctx context.Context, id ID) context.Context {
	return context.WithValue(ctx, taskIDKey{}, id)
}

// IDFromContext returns the task id the engine attached to the ctx passed
// to Executor.Exec. ok is false when ctx did not come from the engine.
func IDFromContext(ctx context.Context) (id ID, ok bool) {
	id, ok = ctx.Value(taskIDKey{}).(ID)
	return id, ok
}

// ringWriter feeds a Streamer's output into the task's ring while it runs.
type ringWriter struct {
	e  *Engine
	id ID
}

// Write implements io.Writer.
func (w ringWriter) Write(p []byte) (int, error) {
	w.e.mu.Lock()
	if rec := w.e.tasks[w.id]; rec != nil {
		rec.ring.Append(p)
		rec.t.OutputBytes = rec.ring.Total()
		rec.t.OutputTruncated = rec.ring.Truncated()
		w.e.inputRequiredLocked(rec, p)
	}
	w.e.mu.Unlock()
	w.e.flushEvents()
	return len(p), nil
}

// inFlightStatus reports whether a task still owns an executor call, so a
// receipt or interrupt applies to it. waiting_input, waiting_human and paused
// keep their concurrency slots and their remote process (Q42).
func inFlightStatus(s Status) bool {
	switch s {
	case StatusRunning, StatusWaitingInput, StatusWaitingHuman, StatusPaused:
		return true
	}
	return false
}
