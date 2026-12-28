// Package termx drives a persistent interactive shell (a PTY-backed SSH
// session) and provides a reliable completion protocol for commands run inside
// it. A persistent shell keeps state (cwd, environment, login layer) across
// commands, which is what makes multi-level login sessions useful, but a PTY
// gives no exit-status channel. termx solves this with a per-run random nonce:
//
//	printf '\036<nonce>:start\036\n'
//	<command>
//	printf '\036<nonce>:%d\036\n' $?
//
// The echoed command text only ever contains the *literal* characters
// "\036<nonce>:..." (backslash-zero-three-six), never the record-separator byte
// 0x1e, so neither the echo nor look-alike output produced by the command can
// be mistaken for a completion marker. Completion is detected only through the
// real marker; a command that stays silent or prints a prompt never counts as
// complete, and a connection that drops before the marker yields an "unknown"
// outcome rather than a guessed exit code.
package termx

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"mssh/internal/sshx"
)

// Errors reported by Shell operations.
var (
	ErrClosed       = errors.New("termx: shell closed")
	ErrBusy         = errors.New("termx: another command is running")
	ErrNoCompletion = errors.New("termx: command completion could not be established")
	ErrStartTimeout = errors.New("termx: shell did not become ready")
	ErrNotConnected = errors.New("termx: connection closed")
)

// Options configures Open.
type Options struct {
	Conn         *sshx.Conn
	Term         string // default "xterm-256color"
	Rows, Cols   uint16 // default 24 x 80
	Env          map[string]string
	RecentBytes  int           // raw output kept for Recent(); default 1 MiB
	ReadyTimeout time.Duration // default 10s
	Logger       *slog.Logger
}

// Shell is a persistent remote shell. All methods are safe for concurrent use;
// only one Run may be active at a time.
type Shell struct {
	sess  *ssh.Session
	stdin io.WriteCloser

	out     *stream
	writeMu sync.Mutex // serialises writes to the PTY
	runMu   sync.Mutex // ensures a single active Run

	closeOnce sync.Once
	logger    *slog.Logger
}

// RunOptions configures Run.
type RunOptions struct {
	Timeout        time.Duration // 0 means no limit
	InterruptGrace time.Duration // time to wait for the marker after ^C; default 3s
	MaxOutputBytes int           // captured output cap; default 8 MiB
	RawOutput      bool          // keep ANSI escapes and \r\n; default false (plain text)
}

// RunResult is the outcome of one command. ExitCode is nil whenever the exit
// status could not be established (connection lost, shell replaced without a
// marker, uninterruptible command).
type RunResult struct {
	Output      string
	ExitCode    *int
	TimedOut    bool
	Cancelled   bool
	Unknown     bool
	Truncated   bool
	ShellExited bool // the login shell ended with this command (exit/exec); ExitCode is its status
	Recovered   bool // the marker did not arrive; ExitCode is the status the shell reported right after the command
	Duration    time.Duration
}

// Open requests a PTY, starts the login shell and waits until it answers a
// readiness probe.
func Open(ctx context.Context, opt Options) (*Shell, error) {
	if opt.Conn == nil {
		return nil, errors.New("termx: Conn is required")
	}
	term := opt.Term
	if term == "" {
		term = "xterm-256color"
	}
	rows, cols := opt.Rows, opt.Cols
	if rows == 0 {
		rows = 24
	}
	if cols == 0 {
		cols = 80
	}
	readyTimeout := opt.ReadyTimeout
	if readyTimeout <= 0 {
		readyTimeout = 10 * time.Second
	}
	logger := opt.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	sess, err := opt.Conn.NewSession()
	if err != nil {
		return nil, err
	}
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty(term, int(rows), int(cols), modes); err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("termx: request pty: %w", err)
	}
	for k, v := range opt.Env {
		_ = sess.Setenv(k, v)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		return nil, err
	}
	s := &Shell{
		sess:   sess,
		stdin:  stdin,
		out:    newStream(opt.RecentBytes),
		logger: logger,
	}
	s.sess.Stdout = writerFunc(s.out.feed)
	if err := sess.Shell(); err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("termx: start shell: %w", err)
	}
	go s.readLoop()
	// The shell is ready only once it executes a probe; start-up output
	// (motd, profile scripts) does not count.
	probe := newRunState(newNonce(), RunOptions{})
	s.out.setRun(probe)
	if err := s.write([]byte("printf '\\036" + probe.nonce + ":start\\036\\n'; printf '\\036" + probe.nonce + ":%d\\036\\n' $?\n")); err != nil {
		_ = s.Close()
		return nil, err
	}
	select {
	case <-probe.done:
	case <-time.After(readyTimeout):
		recent := string(s.out.recent())
		_ = s.Close()
		return nil, fmt.Errorf("%w: recent output %q", ErrStartTimeout, truncate(recent, 200))
	case <-ctx.Done():
		_ = s.Close()
		return nil, ctx.Err()
	case <-s.out.closedCh():
		_ = s.Close()
		return nil, fmt.Errorf("%w: %v", ErrStartTimeout, s.out.err())
	}
	s.out.setRun(nil)
	return s, nil
}

type writerFunc func([]byte)

func (f writerFunc) Write(p []byte) (int, error) { f(p); return len(p), nil }

func (s *Shell) readLoop() {
	// Wait returns when the channel closes (EOF or the shell exiting with a
	// status); stdout is fed by the session's copy goroutine meanwhile.
	err := s.sess.Wait()
	s.out.close(err)
}

// Done is closed when the shell's channel has ended.
func (s *Shell) Done() <-chan struct{} { return s.out.closedCh() }

// Resize changes the PTY size.
func (s *Shell) Resize(rows, cols uint16) error {
	if rows == 0 || cols == 0 {
		return errors.New("termx: rows and cols must be positive")
	}
	return s.sess.WindowChange(int(rows), int(cols))
}

// Send writes raw bytes to the shell's stdin (for passwords, control
// characters and interactive input).
func (s *Shell) Send(b []byte) error {
	if s.out.isClosed() {
		return ErrClosed
	}
	return s.write(b)
}

func (s *Shell) write(b []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err := s.stdin.Write(b)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrClosed, err)
	}
	return nil
}

// WaitFor blocks until pattern appears in the output stream (scanning from
// now), the timeout elapses or the shell closes.
func (s *Shell) WaitFor(ctx context.Context, pattern []byte, timeout time.Duration) error {
	w := newWaiter(pattern)
	s.out.addWatcher(w)
	defer s.out.removeWatcher(w)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-w.found:
		return nil
	case <-timer.C:
		return fmt.Errorf("termx: timed out waiting for %q", pattern)
	case <-ctx.Done():
		return ctx.Err()
	case <-s.out.closedCh():
		return fmt.Errorf("%w: %v", ErrClosed, s.out.err())
	}
}

// Recent returns up to Options.RecentBytes of the most recent raw output.
func (s *Shell) Recent() []byte { return s.out.recent() }

// Subscribe receives raw output chunks live. Chunks are dropped for slow
// consumers; use Recent to catch up. Call cancel to stop.
func (s *Shell) Subscribe() (<-chan []byte, func()) { return s.out.subscribe() }

// Run executes cmd in the persistent shell and returns its outcome.
func (s *Shell) Run(ctx context.Context, cmd string, opt RunOptions) (RunResult, error) {
	s.runMu.Lock()
	defer s.runMu.Unlock()
	if s.out.isClosed() {
		return RunResult{Unknown: true}, ErrClosed
	}
	if opt.MaxOutputBytes <= 0 {
		opt.MaxOutputBytes = 8 << 20
	}
	grace := opt.InterruptGrace
	if grace <= 0 {
		grace = 3 * time.Second
	}
	r := newRunState(newNonce(), opt)
	s.out.setRun(r)
	defer s.out.setRun(nil)
	start := time.Now()
	if err := s.write([]byte(s.wrap(r.nonce, cmd))); err != nil {
		return RunResult{Unknown: true}, err
	}
	res, how := s.await(ctx, r, opt.Timeout)
	switch how {
	case awaitCompleted:
		res.Duration = time.Since(start)
		return res, nil
	case awaitTimedOut:
		return s.interrupt(ctx, r, res, start, grace, true)
	case awaitCancelled:
		return s.interrupt(ctx, r, res, start, grace, false)

	default: // awaitClosed
		res.Duration = time.Since(start)
		if res.Output == "" {
			res.Output = r.partialOutput()
			res.Truncated = r.isTruncated()
		}
		err := s.out.closeError()
		var ee *ssh.ExitError
		if errors.As(err, &ee) {
			// The shell itself exited (exit / exec); its status is the command's.
			code := ee.ExitStatus()
			res.ExitCode = &code
			res.ShellExited = true
			return res, nil
		}
		res.Unknown = true
		return res, fmt.Errorf("%w: %v", ErrClosed, err)
	}
}

// wrap builds the line(s) sent to the shell for one run. The command is
// delivered through a quoted here-document and eval so that the shell parses
// the whole input (multi-line commands included) before executing anything;
// the PTY therefore echoes every input line before the start marker is
// printed, and the captured output window contains only the command's own
// output. eval runs in the current shell, so cd/export/state changes persist.
func (s *Shell) wrap(nonce, cmd string) string {
	cmd = strings.ReplaceAll(cmd, "\r\n", "\n")
	cmd = strings.TrimSuffix(cmd, "\n")
	eof := "MSSH_EOF_" + nonce
	return "printf '\\036" + nonce + ":start\\036\\n'; eval \"$(cat <<'" + eof + "'\n" + cmd + "\n" + eof + "\n)\"; printf '\\036" + nonce + ":%d\\036\\n' $?\n"
}

type awaitOutcome int

const (
	awaitCompleted awaitOutcome = iota
	awaitTimedOut
	awaitCancelled
	awaitClosed
)

func (s *Shell) await(ctx context.Context, r *runState, timeout time.Duration) (RunResult, awaitOutcome) {
	var timer <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		timer = t.C
	}
	select {
	case <-r.done:
		res, completed := r.result()
		if !completed {
			return res, awaitClosed
		}
		return res, awaitCompleted
	case <-timer:
		res, _ := r.result()
		return res, awaitTimedOut
	case <-ctx.Done():
		res, _ := r.result()
		return res, awaitCancelled
	case <-s.out.closedCh():
		res, _ := r.result()
		return res, awaitClosed
	}
}

// interrupt recovers a run whose completion marker did not arrive in time.
//
//  1. An idle probe — a fresh marker line printing $? without any signal —
//     distinguishes "the shell is idle at a prompt but never ran the marker"
//     (a nested login layer exited, or the command consumed the marker line
//     as input and finished) from "the command is still running". When the
//     probe answers, $? is the status the shell observed right after the
//     command, which is the best available exit code (Recovered=true).
//  2. Otherwise ^C is sent; the marker that follows carries the interrupted
//     status (130), so the outcome is a timed-out/cancelled command with a
//     real exit code rather than a guess.
//  3. If the shell still does not answer, the outcome is unknown.
func (s *Shell) interrupt(ctx context.Context, r *runState, res RunResult, start time.Time, grace time.Duration, timedOut bool) (RunResult, error) {
	probeGrace := grace
	if probeGrace > time.Second {
		probeGrace = time.Second
	}
	// Everything the shell echoes from here on (the probe line, ^C) is not
	// command output: remember the buffer position and cut there.
	r.markCut()
	_ = s.write([]byte("printf '\\036" + r.nonce + ":%d\\036\\n' $?\n"))
	if waitRun(ctx, s, r, probeGrace) {
		res, _ = r.result()
		// A command that reads stdin may have consumed the wrapper's final
		// line; drop that literal text from its output.
		res.Output = strings.ReplaceAll(res.Output, ")\"; printf '\\036"+r.nonce+":%d\\036\\n' $?", "")
		res.Recovered = true
		res.Duration = time.Since(start)
		return res, nil
	}
	_ = s.write([]byte{0x03})
	if waitRun(ctx, s, r, grace) {
		res, _ = r.result()
	} else {
		// The shell may be stuck in a continuation prompt; ^C again and offer
		// it a marker that reports "interrupted" so the shell's state is
		// re-established.
		_ = s.write([]byte{0x03})
		_ = s.write([]byte("printf '\\036" + r.nonce + ":intr\\036\\n'\n"))
		waitRun(ctx, s, r, grace)
		res, _ = r.result()
	}
	res.Duration = time.Since(start)
	if timedOut {
		res.TimedOut = true
	} else {
		res.Cancelled = true
	}
	if res.ExitCode == nil {
		res.Unknown = true
		return res, ErrNoCompletion
	}
	return res, nil
}

// waitRun waits for the run's marker or for the shell to close.
func waitRun(ctx context.Context, s *Shell, r *runState, d time.Duration) bool {
	select {
	case <-r.done:
		_, completed := r.result()
		return completed
	case <-time.After(d):
		return false
	case <-ctx.Done():
		return false
	case <-s.out.closedCh():
		return false
	}
}

// Close ends the shell session. It is idempotent.
func (s *Shell) Close() error {
	var err error
	s.closeOnce.Do(func() {
		err = s.sess.Close()
	})
	if s.out.isClosed() {
		return err
	}
	select {
	case <-s.out.closedCh():
	case <-time.After(2 * time.Second):
	}
	return err
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func newNonce() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("termx: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// ---------------------------------------------------------------- stream

type stream struct {
	mu       sync.Mutex
	ring     []byte
	max      int
	subs     map[chan<- []byte]struct{}
	watchers map[*waiter]struct{}
	run      *runState
	closed   bool
	closeErr error
	closedC  chan struct{}
	once     sync.Once
}

func newStream(max int) *stream {
	if max <= 0 {
		max = 1 << 20
	}
	return &stream{max: max, subs: map[chan<- []byte]struct{}{}, watchers: map[*waiter]struct{}{}, closedC: make(chan struct{})}
}

func (s *stream) feed(p []byte) {
	s.mu.Lock()
	s.ring = append(s.ring, p...)
	if len(s.ring) > s.max {
		s.ring = append([]byte(nil), s.ring[len(s.ring)-s.max:]...)
	}
	run := s.run
	subs := make([]chan<- []byte, 0, len(s.subs))
	for ch := range s.subs {
		subs = append(subs, ch)
	}
	watchers := make([]*waiter, 0, len(s.watchers))
	for w := range s.watchers {
		watchers = append(watchers, w)
	}
	s.mu.Unlock()
	if run != nil {
		run.feed(p)
	}
	for _, w := range watchers {
		w.feed(p)
	}
	for _, ch := range subs {
		select {
		case ch <- append([]byte(nil), p...):
		default:
		}
	}
}

func (s *stream) close(err error) {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.closeErr = err
		if s.closeErr == nil {
			s.closeErr = ErrNotConnected
		}
		run := s.run
		watchers := make([]*waiter, 0, len(s.watchers))
		for w := range s.watchers {
			watchers = append(watchers, w)
		}
		subs := s.subs
		s.subs = map[chan<- []byte]struct{}{}
		s.mu.Unlock()
		if run != nil {
			run.close()
		}
		for _, w := range watchers {
			w.close()
		}
		for ch := range subs {
			close(ch)
		}
		close(s.closedC)
	})
}

func (s *stream) closedCh() <-chan struct{} { return s.closedC }

func (s *stream) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// closeError returns the error that ended the stream (nil-safe).
func (s *stream) closeError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeErr
}

func (s *stream) err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeErr
}

func (s *stream) setRun(r *runState) {
	s.mu.Lock()
	s.run = r
	s.mu.Unlock()
}

func (s *stream) recent() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.ring...)
}

func (s *stream) subscribe() (<-chan []byte, func()) {
	ch := make(chan []byte, 256)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		delete(s.subs, ch)
		s.mu.Unlock()
	}
}

func (s *stream) addWatcher(w *waiter) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		w.close()
		return
	}
	s.watchers[w] = struct{}{}
	s.mu.Unlock()
}

func (s *stream) removeWatcher(w *waiter) {
	s.mu.Lock()
	delete(s.watchers, w)
	s.mu.Unlock()
}

// ---------------------------------------------------------------- waiter

// waiter scans the live stream for a literal pattern (used by WaitFor).
type waiter struct {
	pat   []byte
	mu    sync.Mutex
	buf   []byte
	found chan struct{}
	once  sync.Once
}

func newWaiter(pat []byte) *waiter {
	return &waiter{pat: append([]byte(nil), pat...), found: make(chan struct{})}
}

func (w *waiter) feed(p []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	select {
	case <-w.found:
		return
	default:
	}
	w.buf = append(w.buf, p...)
	if bytes.Contains(w.buf, w.pat) {
		w.once.Do(func() { close(w.found) })
	}
	if len(w.buf) > 1<<20 {
		w.buf = append([]byte(nil), w.buf[len(w.buf)-1<<20:]...)
	}
}

func (w *waiter) close() { w.once.Do(func() { close(w.found) }) }

// ---------------------------------------------------------------- runState

var endMarkerRe = regexp.MustCompile(`\x1e([0-9a-f]{32}):(-?\d+|intr)\x1e`)

type runState struct {
	nonce string
	opts  RunOptions

	mu        sync.Mutex
	buf       []byte
	truncated bool
	cut       int  // bytes of buf that precede the recovery probe (0 = none)
	hasCut    bool // true once markCut was called
	started   bool
	completed bool // the real end marker was seen
	res       RunResult
	done      chan struct{}
	once      sync.Once
}

func newRunState(nonce string, opts RunOptions) *runState {
	return &runState{nonce: nonce, opts: opts, done: make(chan struct{}), res: RunResult{}}
}

func (r *runState) feed(p []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-r.done:
		return
	default:
	}
	r.buf = append(r.buf, p...)
	limit := r.opts.MaxOutputBytes
	if limit <= 0 {
		limit = 8 << 20
	}
	if len(r.buf) > limit {
		r.buf = append([]byte(nil), r.buf[len(r.buf)-limit:]...)
		r.truncated = true
	}
	if !r.started {
		startMarker := []byte("\x1e" + r.nonce + ":start\x1e")
		idx := bytes.Index(r.buf, startMarker)
		if idx < 0 {
			return
		}
		r.started = true
		after := idx + len(startMarker)
		// The marker is followed by \r\n (PTY ONLCR) or \n; both belong to
		// the marker, not the command output.
		if bytes.HasPrefix(r.buf[after:], []byte("\r\n")) {
			after += 2
		} else if bytes.HasPrefix(r.buf[after:], []byte("\n")) {
			after++
		}
		r.buf = append([]byte(nil), r.buf[after:]...)
		// The end marker may already be in this same chunk: fall through.
	}
	from := 0
	loc := endMarkerRe.FindSubmatchIndex(r.buf[from:])
	for loc != nil {
		for i := range loc {
			loc[i] += from
		}
		if string(r.buf[loc[2]:loc[3]]) == r.nonce {
			output := r.buf[:loc[0]]
			if r.hasCut && r.cut >= 0 && r.cut < loc[0] {
				output = r.buf[:r.cut]
			}
			res := RunResult{Truncated: r.truncated}
			status := string(r.buf[loc[4]:loc[5]])
			if status == "intr" {
				res.Unknown = true
			} else {
				var code int
				if _, err := fmt.Sscan(status, &code); err == nil {
					res.ExitCode = &code
				} else {
					res.Unknown = true
				}
			}
			if r.opts.RawOutput {
				res.Output = string(output)
			} else {
				res.Output = cleanOutput(output)
			}
			r.completed = true
			r.res = res
			r.once.Do(func() { close(r.done) })
			return
		}
		// Another run's marker (e.g. a stale one): keep scanning past it.
		from = loc[1]
		loc = endMarkerRe.FindSubmatchIndex(r.buf[from:])
	}
}

// result reports the outcome and whether the completion marker was seen.
func (r *runState) result() (RunResult, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.res, r.completed
}

// markCut records the current buffer position so that output echoed by the
// recovery sequence is excluded from the result.
func (r *runState) markCut() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hasCut = true
	r.cut = len(r.buf)
}

// partialOutput returns the output collected so far (only after the start
// marker), for runs whose end marker never arrived.
func (r *runState) partialOutput() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.started {
		return ""
	}
	b := r.buf
	if r.hasCut && r.cut < len(b) {
		b = b[:r.cut]
	}
	if r.opts.RawOutput {
		return string(b)
	}
	return cleanOutput(b)
}

func (r *runState) isTruncated() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.truncated
}

func (r *runState) close() { r.once.Do(func() { close(r.done) }) }

// cleanOutput normalises PTY line endings and removes ANSI escape sequences so
// the result is plain text suitable for agents and logs.
func cleanOutput(b []byte) string {
	s := bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	return string(ansiRe.ReplaceAll(s, nil))
}

var ansiRe = regexp.MustCompile("\x1b(?:\\[[0-9;?]*[ -/]*[@-~]|\\][^\x07\x1b]*(?:\x07|\x1b\\\\)|[@-Z\\\\-_])")
