package task

import (
	"errors"
	"fmt"
	"regexp"

	"mssh/internal/errcode"
)

// idPattern is the wire form of ID: "t-" followed by 12 hex digits.
var idPattern = regexp.MustCompile(`^t-[0-9a-f]{12}$`)

// Sentinel errors. Every error returned by the engine wraps exactly one of
// them, so callers use errors.Is; errcode.Code recovers the stable code.
var (
	// ErrNotFound reports that no task with the given id is registered.
	ErrNotFound = errors.New("task: not found")
	// ErrQueueFull reports that the run queue already holds Limits.QueueMax
	// tasks.
	ErrQueueFull = errors.New("task: queue is full")
	// ErrIdempotencyConflict reports that the same idempotency key and
	// domain were submitted with a different spec (Q55).
	ErrIdempotencyConflict = errors.New("task: idempotency key reused with a different request")
	// ErrNotReplayable reports that the previous task for the key ended in
	// an uncertain state (unknown or timed out); it is neither returned as
	// a result nor run again (Q55).
	ErrNotReplayable = errors.New("task: previous attempt has an uncertain outcome and is not replayable")
	// ErrNotCancellable reports that the task is already terminal.
	ErrNotCancellable = errors.New("task: task is already terminal")
	// ErrNotResolvable reports that the task cannot be resolved to the
	// requested status: it is not unknown, or the status is not succeeded
	// or failed.
	ErrNotResolvable = errors.New("task: task cannot be resolved")
	// ErrInvalidSpec reports an invalid spec, request, view or mode.
	ErrInvalidSpec = errors.New("task: invalid request")
	// ErrInvalidState reports that the task is not in a state that allows
	// the operation (for example approving a running task).
	ErrInvalidState = errors.New("task: task is not in a state that allows this operation")
	// ErrInvalidRecord reports a malformed or duplicate record passed to
	// Engine.Recover.
	ErrInvalidRecord = errors.New("task: invalid persisted record")
	// ErrInvalidOptions reports a problem with Options passed to New.
	ErrInvalidOptions = errors.New("task: invalid options")
	// ErrClosed reports that the engine is shut down and accepts no new
	// work.
	ErrClosed = errors.New("task: engine is closed")
	// ErrHalted reports that an emergency stop froze new submissions and
	// dispatch until Resume is called (Q133).
	ErrHalted = errors.New("task: engine is halted")
	// ErrClientPaused reports that the client is paused and may not submit
	// work or send input until it is resumed (Q133).
	ErrClientPaused = errors.New("task: client is paused")
)

// errcodeOf maps each sentinel onto its stable protocol code.
var errcodeOf = map[error]string{
	ErrNotFound:            errcode.CodeNotFound,
	ErrQueueFull:           errcode.CodeUnavailable,
	ErrIdempotencyConflict: errcode.CodeInvalidArgument,
	ErrNotReplayable:       errcode.CodeResultUnknown,
	ErrNotCancellable:      errcode.CodeInvalidArgument,
	ErrNotResolvable:       errcode.CodeInvalidArgument,
	ErrInvalidSpec:         errcode.CodeInvalidArgument,
	ErrInvalidState:        errcode.CodeInvalidArgument,
	ErrInvalidRecord:       errcode.CodeInternal,
	ErrInvalidOptions:      errcode.CodeInternal,
	ErrClosed:              errcode.CodeUnavailable,
	ErrHalted:              errcode.CodeUnavailable,
	ErrClientPaused:        errcode.CodeUnavailable,
}

// coded wraps a sentinel with its stable code and a message.
func coded(sentinel error, format string, args ...any) error {
	return errcode.Wrap(errcodeOf[sentinel], fmt.Sprintf(format, args...), sentinel)
}
