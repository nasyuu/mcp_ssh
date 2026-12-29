// Package task implements the unified task engine shared by every entry
// point of mssh (CLI, MCP server, TUI).
//
// The engine owns task identity, the state machine, concurrency limits,
// idempotency, cancellation, bounded output views and crash recovery. It has
// no knowledge of SSH: remote work is performed by an Executor supplied by
// the caller (see docs/architecture/task-engine.md and Q45–Q56, Q177, Q230).
//
// Management state and remote reality are tracked separately. Status is the
// management view (what the engine decided); RemoteState records what is
// actually known about the remote process ("unknown" until a receipt exists).
// Silence is never treated as completion: a task only reaches a terminal
// status from an executor receipt, a confirmed stop or an explicit Resolve
// with a verifiable receipt.
package task

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"mssh/internal/errcode"
)

// ID identifies a task. The wire form is "t-" followed by 12 hex digits.
type ID string

// String implements fmt.Stringer.
func (id ID) String() string { return string(id) }

// IsValid reports whether id has the engine's wire form.
func (id ID) IsValid() bool { return idPattern.MatchString(string(id)) }

// Backend names the transport that executes a task.
type Backend string

// Supported backends.
const (
	// BackendExec runs one command per connection.
	BackendExec Backend = "exec"
	// BackendShell runs commands inside a persistent shell session.
	BackendShell Backend = "shell"
	// BackendTransfer moves files.
	BackendTransfer Backend = "transfer"
	// BackendMulti is the backend of an executor that dispatches to one
	// executor per backend (the application's router). Specs are accepted
	// with any backend the router supports.
	BackendMulti Backend = "multi"
)

// Schedule controls how long Submit blocks for the caller (Q46). It is
// independent of Spec.Timeout, which is the remote execution deadline.
type Schedule string

// Scheduling modes.
const (
	// ScheduleSync blocks Submit until the task is terminal (or needs
	// approval) or the caller's context is done.
	ScheduleSync Schedule = "sync"
	// ScheduleAsync returns as soon as the task is registered and admitted.
	ScheduleAsync Schedule = "async"
	// ScheduleAuto returns after at most Request.Wait, or earlier when the
	// task is terminal or needs approval. A zero Wait returns immediately.
	ScheduleAuto Schedule = "auto"
)

// Status is the management state of a task.
type Status string

// Task statuses. The wire values are the lower-case identifiers below.
const (
	StatusPending         Status = "pending"
	StatusWaitingApproval Status = "waiting_approval"
	StatusQueued          Status = "queued"
	StatusRunning         Status = "running"
	StatusWaitingInput    Status = "waiting_input"
	StatusWaitingHuman    Status = "waiting_human"
	StatusPaused          Status = "paused"
	StatusSucceeded       Status = "succeeded"
	StatusFailed          Status = "failed"
	StatusUnknown         Status = "unknown"
	StatusTimedOut        Status = "timed_out"
	StatusCancelled       Status = "cancelled"
	StatusDenied          Status = "denied"
)

// RemoteState values recorded in Task.RemoteState.
const (
	// RemoteUnknown means no receipt about the remote process exists yet.
	RemoteUnknown string = "unknown"
	// RemoteNotStarted means the engine knows the work was never dispatched.
	RemoteNotStarted string = "not_started"
	// RemoteRunning means a receipt reported the work as running.
	RemoteRunning string = "running"
	// RemoteExited means the process exited normally (an exit code exists).
	RemoteExited string = "exited"
	// RemoteSignaled means the process was terminated by a signal.
	RemoteSignaled string = "signaled"
	// RemoteStopped means a stop was confirmed by the executor.
	RemoteStopped string = "stopped"
	// RemoteUnconfirmed means a stop was requested but not confirmed.
	RemoteUnconfirmed string = "unconfirmed"
	// RemoteObserved means completion was established by an observed
	// completion pattern rather than an exit receipt or marker (Q41).
	RemoteObserved string = "observed"
)

// Terminal reports whether s is a final management state. Unknown is
// terminal for scheduling purposes but may still move to succeeded or
// failed through Engine.Resolve when a verifiable receipt arrives.
func (s Status) Terminal() bool {
	switch s {
	case StatusSucceeded, StatusFailed, StatusUnknown, StatusTimedOut, StatusCancelled, StatusDenied:
		return true
	}
	return false
}

// Spec describes the remote work. It is carried opaquely to the Executor;
// the engine only validates and canonicalises it.
type Spec struct {
	Backend Backend
	// Kind is "shell" (raw shell text) or "program" (argv). It is inferred
	// from Command/Argv when empty.
	Kind    string
	Command string
	Argv    []string
	Cwd     string
	// Env holds "KEY=VALUE" entries. Order is not significant for
	// idempotency comparisons.
	Env      []string
	User     string
	Shell    string
	PTY      bool
	Stdin    string
	Encoding string
	// Timeout is the remote execution deadline; zero means no deadline.
	Timeout time.Duration
	// Target is the host name or address used for per-host limits.
	Target string
	// Session is the persistent shell session id when Backend is
	// BackendShell.
	Session string
	// InputPattern is an optional regular expression that, when seen in
	// streamed output, means the command is waiting for input (Q42).
	InputPattern string
	// CompletePattern is an optional regular expression that establishes
	// completion when the shell marker was lost (Q41).
	CompletePattern string
	// Interactive keeps the command's stdin open so Engine.Input can
	// supply answers after it started (Q42).
	Interactive bool
}

// Validate checks the fields the engine depends on and returns an error
// wrapping ErrInvalidSpec (coded INVALID_ARGUMENT) on the first problem.
// The receiver is not modified; use Normalized to obtain the defaults.
func (s Spec) Validate() error {
	norm := s.Normalized()
	switch norm.Backend {
	case BackendExec, BackendShell:
		switch norm.Kind {
		case "shell":
			if norm.Command == "" {
				return invalidSpec("Kind shell requires Command")
			}
		case "program":
			if len(norm.Argv) == 0 || norm.Argv[0] == "" {
				return invalidSpec("Kind program requires a non-empty Argv")
			}
		default:
			return invalidSpec("Kind must be shell or program, got %q", norm.Kind)
		}
	case BackendTransfer:
		if norm.Target == "" {
			return invalidSpec("transfers require Target")
		}
	default:
		return invalidSpec("unknown backend %q", norm.Backend)
	}
	if norm.Timeout < 0 {
		return invalidSpec("Timeout must not be negative")
	}
	for _, pattern := range []struct{ name, value string }{{"InputPattern", norm.InputPattern}, {"CompletePattern", norm.CompletePattern}} {
		if pattern.value == "" {
			continue
		}
		if _, err := regexp.Compile(pattern.value); err != nil {
			return invalidSpec("%s is not a valid regular expression: %v", pattern.name, err)
		}
	}
	if strings.ContainsRune(norm.Command, 0) {
		return invalidSpec("Command contains NUL")
	}
	for _, a := range norm.Argv {
		if strings.ContainsRune(a, 0) {
			return invalidSpec("Argv contains NUL")
		}
	}
	for _, kv := range norm.Env {
		key, _, ok := strings.Cut(kv, "=")
		if !ok || key == "" {
			return invalidSpec("Env entry %q is not KEY=VALUE", kv)
		}
		if strings.ContainsRune(kv, 0) {
			return invalidSpec("Env contains NUL")
		}
	}
	return nil
}

// Normalized returns a copy with inferred Kind and default Backend filled in
// and nil slices replaced by empty ones. Slices are copied so the result
// shares no memory with s.
func (s Spec) Normalized() Spec {
	norm := s
	if norm.Backend == "" {
		norm.Backend = BackendExec
	}
	if norm.Kind == "" {
		if norm.Command != "" || len(norm.Argv) == 0 {
			norm.Kind = "shell"
		} else {
			norm.Kind = "program"
		}
	}
	norm.Argv = cloneStrings(s.Argv)
	norm.Env = cloneStrings(s.Env)
	return norm
}

// Canonical returns a stable textual form of the spec. Two specs with the
// same Canonical value are the same request for idempotency purposes (Q55).
func (s Spec) Canonical() string {
	norm := s.Normalized()
	env := cloneStrings(norm.Env)
	sort.Strings(env)
	norm.Env = env
	b, err := json.Marshal(norm)
	if err != nil {
		// Spec contains only marshalable field types; a failure here is a
		// programming error. Fall back to a deterministic textual form.
		return fmt.Sprintf("%#v", norm)
	}
	return string(b)
}

// Equal reports whether s and other describe the same request.
func (s Spec) Equal(other Spec) bool { return s.Canonical() == other.Canonical() }

func invalidSpec(format string, args ...any) error {
	return errcode.Wrap(errcode.CodeInvalidArgument, fmt.Sprintf(format, args...), ErrInvalidSpec)
}

func cloneStrings(src []string) []string {
	out := make([]string, len(src))
	copy(out, src)
	return out
}

// Result is the executor's receipt for one execution.
type Result struct {
	// Output is the raw output produced by the command. The engine bounds
	// it to Options.MaxOutputBytes (oldest bytes dropped) and ignores it
	// when the executor streamed its output through Streamer.ExecStream.
	Output []byte
	// ExitCode is nil when the exit status is unavailable (for example
	// for PTY sessions).
	ExitCode *int
	// Signaled reports that the process was terminated by a signal; Signal
	// names it ("KILL", "TERM", ...).
	Signaled bool
	Signal   string
	// Duration is the executor's measurement of the remote execution.
	Duration time.Duration
	// Truncated reports that the executor itself dropped output.
	Truncated bool
	// Merged reports that stderr was merged into stdout (PTY output).
	Merged bool
	// Unknown reports that the outcome could not be established (for
	// example because the connection was lost). Such a task becomes
	// StatusUnknown and is never replayed automatically.
	Unknown bool
	// ConfirmedStop reports that the remote process was confirmed stopped.
	// Together with a confirmed Interrupt it is what allows a task to
	// become StatusCancelled or StatusTimedOut (Q48).
	ConfirmedStop bool
	// Error describes a failure. It must never contain secrets.
	Error error
	// CompletedBy records how completion was established: "exit",
	// "signal", "stop", "pattern", "recovered" or "manual" (Q41).
	CompletedBy string
}

// Task is the public record of one unit of work. Every accessor returns a
// copy; callers cannot mutate engine state through it.
type Task struct {
	ID     ID
	Parent ID
	// Client is the identifier of the submitting client (Q45).
	Client string
	// Domain scopes IdempotencyKey (for example "exec:<target>").
	Domain         string
	IdempotencyKey string
	Spec           Spec
	Status         Status
	// RemoteState is "unknown" until a receipt exists; see the Remote*
	// constants.
	RemoteState string
	CreatedAt   time.Time
	StartedAt   time.Time
	FinishedAt  time.Time
	ExitCode    *int
	// Error describes a failure or the reason for cancellation. It must
	// never contain secrets.
	Error           string
	OutputTruncated bool
	// OutputBytes is the total number of output bytes ever produced,
	// including bytes already dropped from the bounded buffer.
	OutputBytes int64
	Signaled    bool
	Signal      string
	// Merged reports PTY output with stderr merged into stdout.
	Merged bool
	// Detached reports that the submitting side stopped observing the
	// task (Engine.Cancel with mode "detach"); the status is unaffected.
	Detached bool
	// Receipt records how an unknown task was resolved (Engine.Resolve).
	Receipt string
	// CompletedBy records how completion was established (Q41).
	CompletedBy string
}

// Request submits a task.
type Request struct {
	Spec           Spec
	Client         string
	Domain         string
	IdempotencyKey string
	// Parent links the task to a parent; children do not count against
	// the global running limit.
	Parent   ID
	Schedule Schedule
	// Wait bounds ScheduleAuto. Zero returns immediately after dispatch.
	Wait time.Duration
	// Approved reports that the caller already obtained policy approval.
	// When false the task is recorded as StatusWaitingApproval and is not
	// dispatched until Engine.Approve.
	Approved bool
}

// Filter selects tasks for Engine.List. Empty fields match everything.
type Filter struct {
	Client string
	Target string
	Status Status
	Parent ID
}
