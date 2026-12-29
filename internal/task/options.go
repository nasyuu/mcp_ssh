package task

import (
	"context"
	"io"
	"log/slog"
	"time"
)

// Executor performs the remote work of a task. The engine never talks to a
// host itself; it hands each admitted task to the Executor and trusts the
// receipts it returns.
//
// Implementations must be safe for concurrent use.
type Executor interface {
	// Exec runs spec and returns a receipt describing what actually
	// happened. It must honour ctx cancellation by interrupting the remote
	// work and returning: the engine cancels ctx when the remote deadline
	// (Spec.Timeout) is exceeded or when the engine shuts down. Failures
	// are reported in Result.Error; Result.Unknown must be set when the
	// outcome cannot be established (for example after a lost connection).
	// Result.ConfirmedStop reports that the remote process was confirmed
	// stopped; together with a confirmed Interrupt it is what lets a task
	// become StatusCancelled or StatusTimedOut.
	Exec(ctx context.Context, spec Spec) (Result, error)
	// Interrupt asks the running work of id to stop. Mode is one of
	// ModeInterrupt (SIGINT-like), ModeTerminate (SIGTERM-like) or ModeKill
	// (SIGKILL-like). It returns whether the stop was confirmed; an
	// unknown id or a lost connection is reported through err with
	// confirmed false.
	Interrupt(id ID, mode string) (confirmed bool, err error)
	// Backend reports the backend this executor serves. The engine
	// rejects specs for other backends with ErrInvalidSpec.
	Backend() Backend
}

// Streamer is an optional Executor extension. When the executor implements
// it, the engine calls ExecStream instead of Exec and everything written to
// out becomes available through Engine.Output while the task is still
// running. Result.Output is ignored in that case.
type Streamer interface {
	ExecStream(ctx context.Context, spec Spec, out io.Writer) (Result, error)
}

// Inputter is an optional Executor extension for commands that accept input
// while they run (Q42). id is the task whose executor call is in flight.
type Inputter interface {
	SendInput(id ID, b []byte, secret bool) error
}

// SecretInputter is an optional Executor extension for sensitive prompts:
// implementations must keep the input out of captured output and logs.
type SecretInputter interface {
	SendSecret(id ID, b []byte) error
}

// Interrupt modes accepted by Engine.Cancel.
const (
	ModeInterrupt = "interrupt"
	ModeTerminate = "terminate"
	ModeKill      = "kill"
	ModeDetach    = "detach"
)

// Publisher receives task lifecycle events. Options.Events may be nil.
// Publish must be safe for concurrent use; it is never called while the
// engine's internal lock is held. See the Event* constants for kinds.
type Publisher interface {
	Publish(kind string, taskID ID, fields map[string]any)
}

// Limits bound concurrency (Q52). Zero fields take the defaults.
type Limits struct {
	// GlobalRunning caps tasks that hold a running slot at once; tasks
	// with a non-empty Parent do not count.
	GlobalRunning int
	// PerHost caps tasks per Spec.Target.
	PerHost int
	// PerClient caps tasks per Request.Client.
	PerClient int
	// PerBackend caps tasks per backend. Entries override the defaults
	// (transfer: 5); a value below 1 removes the limit for that backend.
	PerBackend map[Backend]int
	// QueueMax caps the number of queued tasks; Submit fails with
	// ErrQueueFull beyond it.
	QueueMax int
}

// Default limits.
const (
	DefaultGlobalRunning = 30
	DefaultPerHost       = 5
	DefaultPerClient     = 15
	DefaultPerTransfer   = 5
	DefaultQueueMax      = 1000
	// DefaultMaxOutputBytes is the per-task output ring size.
	DefaultMaxOutputBytes = 8 << 20
)

// withDefaults returns a copy with zero fields replaced by the defaults.
func (l Limits) withDefaults() Limits {
	out := l
	if out.GlobalRunning <= 0 {
		out.GlobalRunning = DefaultGlobalRunning
	}
	if out.PerHost <= 0 {
		out.PerHost = DefaultPerHost
	}
	if out.PerClient <= 0 {
		out.PerClient = DefaultPerClient
	}
	if out.QueueMax <= 0 {
		out.QueueMax = DefaultQueueMax
	}
	perBackend := map[Backend]int{BackendTransfer: DefaultPerTransfer}
	for b, n := range l.PerBackend {
		if n <= 0 {
			delete(perBackend, b)
			continue
		}
		perBackend[b] = n
	}
	out.PerBackend = perBackend
	return out
}

// Options configures New.
type Options struct {
	// Executor performs the remote work. Required.
	Executor Executor
	// Limits bounds concurrency; zero fields take the defaults.
	Limits Limits
	// MaxOutputBytes is the size of each task's output ring (default
	// DefaultMaxOutputBytes).
	MaxOutputBytes int
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
	// Events receives lifecycle events; nil disables publishing.
	Events Publisher
	// Logger receives debug information; nil means slog.Default().
	Logger *slog.Logger
}
