package task

import (
	"context"
	"sort"
	"strings"
)

// Input supplies data to a running or waiting task (Q42). secret routes the
// value through the executor's sensitive path and keeps every later output
// view from exposing it. A task in waiting_input moves back to running when
// the input was accepted.
func (e *Engine) Input(ctx context.Context, id ID, data string, secret bool) error {
	if data == "" {
		return coded(ErrInvalidSpec, "task: input must not be empty")
	}
	ctx = orBackground(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	in, ok := e.exec.(Inputter)
	if !ok {
		return coded(ErrInvalidState, "task: executor does not support interactive input")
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
	if _, paused := e.paused[rec.t.Client]; paused {
		e.mu.Unlock()
		return coded(ErrClientPaused, "client %q is paused", rec.t.Client)
	}
	if rec.t.Status != StatusRunning && rec.t.Status != StatusWaitingInput {
		e.mu.Unlock()
		return coded(ErrInvalidState, "task %s is %s, not accepting input", id, rec.t.Status)
	}
	wasWaiting := rec.t.Status == StatusWaitingInput
	var added []string
	if secret {
		added = secretVariants(data)
		rec.secrets = append(rec.secrets, added...)
	}
	e.mu.Unlock()

	err := in.SendInput(id, []byte(data), secret)
	e.mu.Lock()
	if err != nil {
		// Retain registered redaction variants rather than truncating from the
		// tail, because concurrent Input calls may have appended secrets after
		// ours (CON-8). Retaining extra variants never leaks and keeps the
		// concurrent secret protected until the task completes.
		e.mu.Unlock()
		return err
	}
	if wasWaiting && rec.t.Status == StatusWaitingInput && rec.run != nil {
		rec.inputWindow = nil
		rec.t.Status = StatusRunning
		rec.t.Receipt = ""
		close(rec.watch)
		rec.watch = make(chan struct{})
		e.emitLocked(EventInputReceived, rec, nil)
	}
	e.mu.Unlock()
	e.flushEvents()
	return nil
}

// secretVariants returns the values that must be hidden in output: the raw
// input and its line-ending-trimmed form (the terminal echoes the latter plus
// a newline).
func secretVariants(data string) []string {
	if data == "" {
		return nil
	}
	out := []string{data}
	trimmed := strings.TrimRight(data, "\r\n")
	if trimmed != "" && trimmed != data {
		out = append(out, trimmed)
	}
	return out
}

// scrubSecrets replaces every occurrence of the configured secret values in
// data. Longer values are replaced first so a shorter prefix cannot leave a
// fragment of the longer secret behind.
func scrubSecrets(data []byte, secrets []string) []byte {
	if len(data) == 0 || len(secrets) == 0 {
		return data
	}
	ordered := make([]string, 0, len(secrets))
	seen := map[string]bool{}
	for _, s := range secrets {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		ordered = append(ordered, s)
	}
	sort.SliceStable(ordered, func(i, j int) bool { return len(ordered[i]) > len(ordered[j]) })
	out := string(data)
	for _, s := range ordered {
		out = strings.ReplaceAll(out, s, "[input hidden]")
	}
	return []byte(out)
}

// inputRequiredLocked moves a running task to waiting_input when its input
// pattern appears in the output ring. The engine lock must be held.
func (e *Engine) inputRequiredLocked(rec *record, p []byte) {
	if rec.t.Status != StatusRunning || rec.inputRe == nil || rec.run == nil {
		return
	}
	// Match on new output plus a short tail of what came before, so a prompt
	// split across reads is detected but an old prompt cannot re-trigger
	// waiting_input after the caller already answered it.
	const windowLimit = 4096
	rec.inputWindow = append(rec.inputWindow, p...)
	if len(rec.inputWindow) > windowLimit {
		rec.inputWindow = append([]byte(nil), rec.inputWindow[len(rec.inputWindow)-windowLimit:]...)
	}
	if !rec.inputRe.Match(rec.inputWindow) {
		return
	}
	rec.inputWindow = nil
	e.transitionLocked(rec, StatusWaitingInput, "input required")
}
