// Package executor connects the task engine to real remote work: one
// executor runs commands on SSH exec channels, the other runs them in a
// persistent shell session. Both report receipts (exit code, signal,
// unknown) exactly as observed and implement the engine's Interrupt
// contract (Q48): a stop is confirmed only when the remote side ended.
package executor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/session"
	"mssh/internal/sshx"
	"mssh/internal/task"
	"mssh/internal/termx"
)

// ExecConn is the part of an SSH connection the exec executor uses.
type ExecConn interface {
	StartExec(ctx context.Context, cmd string, env map[string]string, opts ...sshx.ExecOption) (*sshx.ExecProcess, error)
}

// ExecDial acquires a connection for target (host name or address) as user
// and returns it together with a function that gives it back. An empty user
// uses the host's configured login user.
type ExecDial func(ctx context.Context, target, user string) (conn ExecConn, release func(), err error)

// Exec runs each task on its own exec channel.
type Exec struct {
	Dial       ExecDial
	MaxOutput  int
	Logger     *slog.Logger
	DefaultEnv map[string]string

	mu   sync.Mutex
	runs map[task.ID]*execRun
}

type execRun struct {
	proc     *sshx.ExecProcess
	signaled string
	encoding string
}

// NewExec creates an exec executor.
func NewExec(dial ExecDial) *Exec {
	return &Exec{Dial: dial, runs: map[task.ID]*execRun{}}
}

// Backend implements task.Executor.
func (e *Exec) Backend() task.Backend { return task.BackendExec }

// ExecCommand renders the shell text of spec for `sh -c`.
func ExecCommand(spec task.Spec) (string, error) {
	cmd, err := commandOf(spec)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	// Environment variables are exported in the command itself: servers
	// commonly reject env requests, and sh semantics then match what the
	// user would see in an interactive shell.
	keys := make([]string, 0, len(spec.Env))
	for _, kv := range spec.Env {
		eq := strings.IndexByte(kv, '=')
		if eq <= 0 {
			return "", fmt.Errorf("%w: env entry %q is not KEY=VALUE", task.ErrInvalidSpec, kv)
		}
		k, v := kv[:eq], kv[eq+1:]
		if !isSafeEnvName(k) {
			return "", fmt.Errorf("%w: invalid env name %q", task.ErrInvalidSpec, k)
		}
		keys = append(keys, fmt.Sprintf("export %s=%s\n", k, shQuote(v)))
	}
	for _, k := range keys {
		b.WriteString(k)
	}
	if spec.Cwd != "" {
		b.WriteString("cd -- " + shQuote(spec.Cwd) + " && ")
	}
	b.WriteString(cmd)
	return b.String(), nil
}

// commandOf renders the command text: shell text as-is, program
// arguments as a single-quoted command line.
func commandOf(spec task.Spec) (string, error) {
	if len(spec.Argv) > 0 {
		parts := make([]string, len(spec.Argv))
		for i, a := range spec.Argv {
			parts[i] = shQuote(a)
		}
		return strings.Join(parts, " "), nil
	}
	if strings.TrimSpace(spec.Command) == "" {
		return "", fmt.Errorf("%w: empty command", task.ErrInvalidSpec)
	}
	return spec.Command, nil
}

// shQuote quotes s as a single-quoted shell word.
func isSafeEnvName(k string) bool {
	if k == "" {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
		isDigit := c >= '0' && c <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func shQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Exec implements task.Executor.
// Exec runs the command to completion and returns its output.
func (e *Exec) Exec(ctx context.Context, spec task.Spec) (task.Result, error) {
	return e.run(ctx, spec, nil)
}

// ExecStream runs the command while its standard output is also written to
// out as it arrives. Standard error follows after completion. The engine
// uses the stream to make output readable while the task is still running.
func (e *Exec) ExecStream(ctx context.Context, spec task.Spec, out io.Writer) (task.Result, error) {
	return e.run(ctx, spec, out)
}

func (e *Exec) run(ctx context.Context, spec task.Spec, stream io.Writer) (task.Result, error) {
	if spec.Backend != "" && spec.Backend != task.BackendExec {
		return task.Result{}, fmt.Errorf("%w: exec backend got %q", task.ErrInvalidSpec, spec.Backend)
	}
	input, err := encodeInput(spec.Encoding, []byte(spec.Stdin))
	if err != nil {
		return task.Result{}, fmt.Errorf("%w: %v", task.ErrInvalidSpec, err)
	}
	cmd, err := ExecCommand(spec)
	if err != nil {
		return task.Result{}, err
	}
	if spec.Shell != "" {
		cmd = shQuote(spec.Shell) + " -c " + shQuote(cmd)
	}
	if spec.Target == "" {
		return task.Result{}, fmt.Errorf("%w: target is required", task.ErrInvalidSpec)
	}
	if e.Dial == nil {
		return task.Result{}, errcode.Wrap(errcode.CodeInternal, "executor: no dial function", nil)
	}
	runCtx := ctx
	if spec.Timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, spec.Timeout)
		defer cancel()
	}
	// The connection is acquired with the caller's context: the deadline
	// must only end the command, not tear down a pooled transport.
	conn, release, err := e.Dial(ctx, spec.Target, spec.User)
	if err != nil {
		return task.Result{}, err
	}
	defer release()

	env := map[string]string{}
	for k, v := range e.DefaultEnv {
		env[k] = v
	}
	opts := []sshx.ExecOption{}
	if stream != nil {
		opts = append(opts, sshx.WithStream(stream))
	}
	if len(input) > 0 {
		opts = append(opts, sshx.WithInput(input))
	}
	if spec.PTY {
		opts = append(opts, sshx.WithPTY())
	}
	if spec.Interactive || spec.InputPattern != "" || spec.CompletePattern != "" {
		opts = append(opts, sshx.WithKeepStdin())
	}
	proc, err := conn.StartExec(runCtx, cmd, env, opts...)
	if err != nil {
		return task.Result{}, err
	}
	// When the deadline or the engine ends the run, ask the remote side to
	// terminate and, if needed, close the channel.
	stop := context.AfterFunc(runCtx, func() { proc.Stop(e.grace()) })
	defer stop()
	id, _ := task.IDFromContext(ctx)
	run := &execRun{proc: proc, encoding: spec.Encoding}
	e.mu.Lock()
	e.runs[id] = run
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.runs, id)
		e.mu.Unlock()
	}()

	res, err := proc.Wait()
	stdout, derr := decodeOutput(spec.Encoding, []byte(res.Stdout))
	stderr, derr2 := decodeOutput(spec.Encoding, []byte(res.Stderr))
	if derr == nil {
		derr = derr2
	}
	if derr != nil {
		return task.Result{}, fmt.Errorf("%w: %v", task.ErrInvalidSpec, derr)
	}
	out := task.Result{Duration: time.Duration(res.DurationMS) * time.Millisecond}
	out.Output = append(out.Output, stdout...)
	if len(stderr) > 0 {
		if len(out.Output) > 0 && out.Output[len(out.Output)-1] != '\n' {
			out.Output = append(out.Output, '\n')
		}
		out.Output = append(out.Output, stderr...)
		out.Merged = true
		if stream != nil {
			// The streamed view saw stdout only; append stderr once the
			// command has ended so the live copy matches the receipt.
			if n := len(stdout); n > 0 && stdout[n-1] != '\n' {
				_, _ = stream.Write([]byte{'\n'})
			}
			_, _ = stream.Write(stderr)
		}
	}
	out.Truncated = res.StdoutTruncated || res.StderrTruncated
	if res.ExitCode != nil {
		code := *res.ExitCode
		out.ExitCode = &code
	}
	out.Signaled, out.Signal = res.Signaled, res.Signal
	e.mu.Lock()
	wasSignaled := run.signaled != ""
	e.mu.Unlock()
	if (wasSignaled || runCtx.Err() != nil) && (res.ExitCode != nil || res.Signaled) {
		// The task was interrupted or its deadline passed and the receipt
		// proves the process ended.
		out.ConfirmedStop = true
	}
	switch {
	case errors.Is(err, sshx.ErrExitUnknown):
		if matchesCompletePattern(spec, out.Output) {
			out.CompletedBy = "pattern"
			out.Error = nil
			out.Unknown = false
		} else {
			out.Unknown = true
			out.Error = err
		}
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled):
		if !out.ConfirmedStop {
			out.Unknown = true
		}
		out.Error = err
	case err != nil:
		out.Error = err
	}
	if runCtx.Err() != nil && out.Error == nil {
		// The deadline ended the command: the receipt still describes how
		// the remote side ended, but the command did not finish on its own.
		out.Error = runCtx.Err()
	}
	return out, nil
}

func (e *Exec) grace() time.Duration { return 2 * time.Second }

// matchesCompletePattern reports whether b satisfies spec.CompletePattern.
func matchesCompletePattern(spec task.Spec, b []byte) bool {
	if spec.CompletePattern == "" {
		return false
	}
	re, err := regexp.Compile(spec.CompletePattern)
	return err == nil && re.Match(b)
}

// InFlight reports whether the executor is currently running task id.
func (e *Exec) InFlight(id task.ID) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.runs[id] != nil
}

// Interrupt implements task.Executor. interrupt sends SIGINT, terminate
// SIGTERM and kill SIGKILL; detach is not available on an exec channel.
func (e *Exec) Interrupt(id task.ID, mode string) (bool, error) {
	e.mu.Lock()
	run := e.runs[id]
	e.mu.Unlock()
	if run == nil {
		return false, nil
	}
	var sig string
	switch mode {
	case task.ModeInterrupt:
		sig = "INT"
	case task.ModeTerminate:
		sig = "TERM"
	case task.ModeKill:
		sig = "KILL"
	default:
		return false, fmt.Errorf("%w: exec backend cannot %s", task.ErrNotCancellable, mode)
	}
	e.mu.Lock()
	run.signaled = sig
	e.mu.Unlock()
	if err := run.proc.Signal(sig); err != nil {
		return false, err
	}
	// Sending a signal requests interruption but does not confirm the remote
	// process stopped; Exec.run sets ConfirmedStop once a receipt arrives (Q48).
	return false, nil
}

// SendInput implements task.Inputter. It writes to the running exec
// channel's stdin; secrets are written raw and the PTY has local echo
// disabled by sshx.
func (e *Exec) SendInput(id task.ID, b []byte, _ bool) error {
	e.mu.Lock()
	run := e.runs[id]
	e.mu.Unlock()
	if run == nil {
		return fmt.Errorf("%w: exec task %s is not in flight", task.ErrInvalidState, id)
	}
	enc := run.encoding
	if enc != "" {
		var err error
		b, err = encodeInput(enc, b)
		if err != nil {
			return fmt.Errorf("%w: %v", task.ErrInvalidSpec, err)
		}
	}
	if err := run.proc.WriteInput(b); err != nil {
		return fmt.Errorf("exec input: %w", err)
	}
	return nil
}

// ShellHandle is the part of a persistent shell the shell executor uses.
type ShellHandle interface {
	Run(ctx context.Context, cmd string, opts termx.RunOptions) (termx.RunResult, error)
	Send(b []byte) error
	Done() <-chan struct{}
	Close() error
}

// ShellProvider returns the persistent shell of a session.
type ShellProvider func(ctx context.Context, sessionID string) (ShellHandle, error)

// Shell runs tasks inside a persistent shell session, so directory,
// environment and login layers persist between tasks.
type Shell struct {
	Shells     ShellProvider
	Grace      time.Duration
	Logger     *slog.Logger
	MaxOutput  int
	DefaultEnv map[string]string

	mu   sync.Mutex
	runs map[task.ID]*shellRun
}

type shellRun struct {
	sh       ShellHandle
	cancel   context.CancelFunc
	done     chan struct{}
	signaled bool
}

// NewShell creates a shell executor.
func NewShell(shells ShellProvider) *Shell {
	return &Shell{Shells: shells, runs: map[task.ID]*shellRun{}}
}

// Backend implements task.Executor.
func (s *Shell) Backend() task.Backend { return task.BackendShell }

// Exec implements task.Executor.
func (s *Shell) Exec(ctx context.Context, spec task.Spec) (task.Result, error) {
	return s.run(ctx, spec, nil)
}

// ExecStream runs the command while its clean output is also written to out
// as it arrives (see task.Streamer).
func (s *Shell) ExecStream(ctx context.Context, spec task.Spec, out io.Writer) (task.Result, error) {
	return s.run(ctx, spec, out)
}

func (s *Shell) run(ctx context.Context, spec task.Spec, live io.Writer) (task.Result, error) {
	if spec.Backend != "" && spec.Backend != task.BackendShell {
		return task.Result{}, fmt.Errorf("%w: shell backend got %q", task.ErrInvalidSpec, spec.Backend)
	}
	if spec.Session == "" {
		return task.Result{}, fmt.Errorf("%w: session is required for the shell backend", task.ErrInvalidSpec)
	}
	if spec.User != "" {
		return task.Result{}, fmt.Errorf("%w: shell backend runs in the session's current user", task.ErrInvalidSpec)
	}
	cmd, err := ExecCommand(spec)
	if err != nil {
		return task.Result{}, err
	}
	sh, err := s.Shells(ctx, spec.Session)
	if err != nil {
		return task.Result{}, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	id, _ := task.IDFromContext(ctx)
	run := &shellRun{sh: sh, cancel: cancel, done: make(chan struct{})}
	s.mu.Lock()
	s.runs[id] = run
	s.mu.Unlock()
	defer func() {
		close(run.done)
		s.mu.Lock()
		delete(s.runs, id)
		s.mu.Unlock()
	}()

	timeout := spec.Timeout
	if timeout <= 0 {
		timeout = time.Hour
	}
	opts := termx.RunOptions{Timeout: timeout, MaxOutputBytes: s.maxOutput(), PartialLive: spec.InputPattern != ""}
	if live != nil {
		opts.Live = live
	}
	res, err := sh.Run(runCtx, cmd, opts)
	out := task.Result{Duration: res.Duration}
	out.Output = append(out.Output, res.Output...)
	out.ExitCode = res.ExitCode
	out.Truncated = res.Truncated
	out.Merged = true
	if res.Recovered && res.ExitCode != nil {
		out.CompletedBy = "recovered"
	}
	if res.Unknown && !res.TimedOut && matchesCompletePattern(spec, []byte(res.Output)) {
		out.CompletedBy = "pattern"
		out.Unknown = false
		out.Error = nil
	} else {
		switch {
		case res.Unknown:
			out.Unknown = true
			if err != nil {
				out.Error = err
			}
		case res.ShellExited:
			out.ConfirmedStop = true
			if err != nil {
				out.Error = err
			}
		case res.TimedOut:
			out.Error = err
			if res.ExitCode != nil {
				out.ConfirmedStop = true
			}
		case err != nil:
			out.Error = err
		}
	}
	s.mu.Lock()
	wasSignaled := run.signaled
	s.mu.Unlock()
	if wasSignaled && res.ExitCode != nil {
		out.ConfirmedStop = true
	}
	return out, nil
}

func (s *Shell) maxOutput() int {
	if s.MaxOutput > 0 {
		return s.MaxOutput
	}
	return 8 << 20
}

// Interrupt implements task.Executor. interrupt and terminate send ^C to
// the foreground job of the shell; kill closes the shell when ^C does not
// end it within the grace period, which hangs up every process on the PTY.
func (s *Shell) Interrupt(id task.ID, mode string) (bool, error) {
	s.mu.Lock()
	run := s.runs[id]
	s.mu.Unlock()
	if run == nil {
		return false, nil
	}
	switch mode {
	case task.ModeInterrupt, task.ModeTerminate, task.ModeKill:
	default:
		return false, fmt.Errorf("%w: shell backend cannot %s", task.ErrNotCancellable, mode)
	}
	s.mu.Lock()
	run.signaled = true
	s.mu.Unlock()
	if err := run.sh.Send([]byte{0x03}); err != nil {
		return false, err
	}
	if mode == task.ModeKill {
		go func() {
			timer := time.NewTimer(s.grace())
			defer timer.Stop()
			select {
			case <-run.done:
				// Only close the shell if no subsequent task took over it (CON-9).
				s.mu.Lock()
				otherRunning := false
				for otherID, otherRun := range s.runs {
					if otherID != id && otherRun != run && otherRun.sh == run.sh {
						otherRunning = true
						break
					}
				}
				s.mu.Unlock()
				if !otherRunning {
					_ = run.sh.Close()
				}
			case <-run.sh.Done():
			case <-timer.C:
				_ = run.sh.Close()
			}
		}()
	}
	// Writing ^C requests interruption but does not confirm the remote job
	// stopped; Shell.run sets ConfirmedStop once a stop receipt arrives (Q48).
	return false, nil
}

// secretShell is implemented by shells that support sensitive input.
type secretShell interface {
	SendSecret(b []byte) error
}

// SendInput implements task.Inputter for the persistent shell.
func (s *Shell) SendInput(id task.ID, b []byte, secret bool) error {
	s.mu.Lock()
	run := s.runs[id]
	s.mu.Unlock()
	if run == nil {
		return fmt.Errorf("%w: shell task %s is not in flight", task.ErrInvalidState, id)
	}
	if secret {
		if ss, ok := run.sh.(secretShell); ok {
			return ss.SendSecret(b)
		}
		return fmt.Errorf("%w: shell does not support secret input", task.ErrInvalidState)
	}
	if err := run.sh.Send(b); err != nil {
		return fmt.Errorf("shell input: %w", err)
	}
	return nil
}

// InFlight reports whether the executor is currently running task id.
func (s *Shell) InFlight(id task.ID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs[id] != nil
}

func (s *Shell) grace() time.Duration {
	if s.Grace > 0 {
		return s.Grace
	}
	return 3 * time.Second
}

// SessionShell adapts a *session.Session to ShellHandle for the shell
// executor.
type SessionShell struct{ S *session.Session }

// Run implements ShellHandle.
func (s SessionShell) Run(ctx context.Context, cmd string, opts termx.RunOptions) (termx.RunResult, error) {
	return s.S.Run(ctx, cmd, opts)
}

// Send implements ShellHandle.
func (s SessionShell) Send(b []byte) error { return s.S.Send(b) }

// SendSecret implements secretShell.
func (s SessionShell) SendSecret(b []byte) error { return s.S.SendSecret(b) }

// Done implements ShellHandle.
func (s SessionShell) Done() <-chan struct{} { return s.S.Done() }

// Close implements ShellHandle.
func (s SessionShell) Close() error { return s.S.Close() }
