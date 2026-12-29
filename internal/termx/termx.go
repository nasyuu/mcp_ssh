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
//
// The command travels to the shell through the PTY as terminal input, which
// has two hard limits: the line discipline silently truncates long input
// lines (1024 bytes on macOS, 4096 on Linux), and line-editing shells such as
// bash's readline drop typeahead when more than a few hundred bytes are
// queued at once. wrap therefore splits the command into short single-quoted
// chunks joined by backslash-newline continuations (no physical line exceeds
// the limit), and writePaced sends one line at a time, waiting for the shell
// to consume it before sending the next.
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

	"mssh/internal/encoding"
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
	Encoding     string // character encoding of the target; default "utf-8" (see internal/encoding)
}

// Shell is a persistent remote shell. All methods are safe for concurrent use;
// only one Run may be active at a time.
type Shell struct {
	markerMu sync.Mutex
	markers  MarkerMode
	sess     *ssh.Session
	stdin    io.WriteCloser

	out     *stream
	writeMu sync.Mutex     // serialises writes to the PTY
	runMu   sync.Mutex     // ensures a single active Run
	enc     string         // normalised target encoding; "utf-8" means no conversion
	outDec  io.WriteCloser // non-nil when the target's stdout is decoded to UTF-8

	closeOnce sync.Once
	logger    *slog.Logger
}

// RunOptions configures Run.
type RunOptions struct {
	fileProbe      bool
	Timeout        time.Duration // 0 means no limit
	InterruptGrace time.Duration // time to wait for the marker after ^C; default 3s
	MaxOutputBytes int           // captured output cap; default 8 MiB
	RawOutput      bool          // keep ANSI escapes and \r\n; default false (plain text)
	// StripProbeNoise is retained for callers that mark strict probes. Exact
	// bash setpgid diagnostic lines are now removed from every Run result,
	// because the artifact also pollutes ordinary command output.
	StripProbeNoise bool
	// Live, when set, receives the command's clean output as it arrives
	// (line by line) in addition to the final RunResult.Output. Writes
	// must not block for long; the terminal reader waits for them.
	Live io.Writer
	// PartialLive also forwards unterminated lines as they arrive, so an
	// input prompt such as "Password: " is visible before its newline.
	PartialLive bool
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
	// NeverStarted is set when only the recovery probe answered: the wrapper
	// line was lost, so the command did not run and its status is unknown.
	NeverStarted bool
	Duration     time.Duration
}

// Open requests a PTY, starts the login shell and waits until it answers a
// readiness probe.
func Open(ctx context.Context, opt Options) (*Shell, error) {
	if opt.Conn == nil {
		return nil, errors.New("termx: Conn is required")
	}
	enc := encoding.UTF8
	if opt.Encoding != "" {
		var err error
		if enc, err = encoding.Normalize(opt.Encoding); err != nil {
			return nil, fmt.Errorf("termx: %w", err)
		}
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
		enc:    enc,
		logger: logger,
	}
	s.sess.Stdout = writerFunc(s.out.feed)
	if enc != encoding.UTF8 {
		// Everything downstream of the session's stdout (ring, subscribers,
		// run buffers, WaitFor) sees UTF-8.
		dec, err := encoding.NewDecodeWriter(s.sess.Stdout, enc)
		if err != nil {
			_ = sess.Close()
			return nil, fmt.Errorf("termx: %w", err)
		}
		s.outDec = dec
		s.sess.Stdout = dec
	}
	if err := sess.Shell(); err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("termx: start shell: %w", err)
	}
	go s.readLoop()
	// The shell is ready only once it executes a probe; start-up output
	// (motd, profile scripts) does not count.
	probe := newRunState(newNonce(), RunOptions{})
	probe.markers = s.markerMode()
	s.out.setRun(probe)
	if err := s.write([]byte("printf '" + s.markers.startText(probe.nonce) + "\\n'; " + s.markers.printf(probe.nonce, "%d") + " $?\n")); err != nil {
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
		return nil, fmt.Errorf("%w: %v", ErrNotConnected, s.out.err())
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
	if s.outDec != nil {
		// Flushes a trailing partial sequence as U+FFFD; a no-op afterwards.
		_ = s.outDec.Close()
	}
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

// Encoding returns the normalised character encoding of the target
// ("utf-8" unless Options.Encoding was set).
func (s *Shell) Encoding() string { return s.enc }

// SendText writes UTF-8 text to the shell's stdin, converted to the target's
// character encoding. Use Send for bytes that must reach the target as
// they are.
func (s *Shell) SendText(text string) error {
	if s.out.isClosed() {
		return ErrClosed
	}
	b, err := encoding.Encode(text, s.enc)
	if err != nil {
		return fmt.Errorf("termx: %w", err)
	}
	return s.write(b)
}

// encodeCommand converts a UTF-8 command to the target's character encoding
// and returns it as raw bytes in a string. Run converts the command and not
// the wrapped shell text built around it: the wrapper is ASCII (the markers
// in particular must stay byte-identical), and a chunk boundary may fall
// inside a multi-byte character, which an encoder would turn into '?'.
// QuoteChunks and wrap treat the string as bytes; none of the supported
// encodings uses a control byte inside a multi-byte sequence, so the
// wrapper's newline handling stays valid on the converted text.
func (s *Shell) encodeCommand(cmd string) (string, error) {
	if s.enc == encoding.UTF8 {
		return cmd, nil
	}
	b, err := encoding.Encode(cmd, s.enc)
	if err != nil {
		return "", fmt.Errorf("termx: %w", err)
	}
	return string(b), nil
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

// Line pacing parameters (see writePaced).
const (
	lineEchoWait      = 1 * time.Second      // how long to wait for the shell to echo a sent line
	lineQuietPeriod   = 4 * time.Millisecond // output silence that means the line has been digested
	lineActivityPoll  = 2 * time.Millisecond
	lineNoEchoSpacing = 10 * time.Millisecond // fallback when the terminal does not echo
)

// writePaced sends input one physical line at a time. After each line it
// waits until the terminal echoes it and then falls silent again, which
// means the shell has consumed the line, before sending the next one. A
// shell that has echo disabled never answers; the caller then falls back to
// a fixed spacing. Lines are split at '\n' exactly as the terminal would.
func (s *Shell) writePaced(b []byte) error {
	for len(b) > 0 {
		n := bytes.IndexByte(b, '\n')
		if n < 0 {
			n = len(b) - 1
		}
		line := b[:n+1]
		b = b[n+1:]
		before := s.out.bytesIn()
		if err := s.write(line); err != nil {
			return err
		}
		if !s.out.waitQuiesce(before, lineEchoWait, lineQuietPeriod, lineActivityPoll) {
			time.Sleep(lineNoEchoSpacing)
		}
	}
	return nil
}

// WaitFor blocks until pattern appears in the output stream (scanning from
// now), the timeout elapses (0 = no limit) or the shell closes.
func (s *Shell) WaitFor(ctx context.Context, pattern []byte, timeout time.Duration) error {
	w := newWaiter(pattern)
	s.out.addWatcher(w)
	defer s.out.removeWatcher(w)
	var timer <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		timer = t.C
	}
	select {
	case <-w.found:
		return nil
	case <-timer:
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

// RunFileProbe returns a bounded response to an authorised file operation.
// Its output must not enter terminal history, observers or prompt waiters.
// Only internal, foreground probes with no background writers are supported.
func (s *Shell) RunFileProbe(ctx context.Context, command string, limit int) (RunResult, error) {
	if limit <= 0 || limit > 8<<20 {
		return RunResult{}, errors.New("termx: invalid file probe limit")
	}
	if err := ctx.Err(); err != nil {
		return RunResult{}, err
	}
	return s.Run(ctx, command, RunOptions{fileProbe: true, StripProbeNoise: true, Timeout: 15 * time.Second, MaxOutputBytes: limit})
}

// Run executes cmd in the persistent shell and returns its outcome. Only one
// Run may be active at a time: a second call while one is running fails with
// ErrBusy instead of waiting.
func (s *Shell) Run(ctx context.Context, cmd string, opt RunOptions) (RunResult, error) {
	if !s.runMu.TryLock() {
		return RunResult{Unknown: true}, ErrBusy
	}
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
	defer r.flushLive()
	r.markers = s.markerMode()
	s.out.setRun(r)
	defer s.out.setRun(nil)
	start := time.Now()
	cmdText, err := s.encodeCommand(cmd)
	if err != nil {
		return RunResult{Unknown: true}, fmt.Errorf("termx: %w", err)
	}
	if err := s.writePaced([]byte(s.wrap(r.nonce, cmdText))); err != nil {
		if opt.fileProbe {
			_ = s.Close()
		}
		return RunResult{Unknown: true}, err
	}
	res, how := s.await(ctx, r, opt.Timeout)
	// Do not release a partially framed file response to the next observer.
	if opt.fileProbe && (how == awaitTimedOut || how == awaitCancelled) {
		res, err := s.interrupt(ctx, r, res, start, grace, how == awaitTimedOut)
		if err != nil || res.Unknown {
			_ = s.Close()
		}
		return res, err
	}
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

// SetMarkerMode switches the marker framing for subsequent runs. It is used
// when the shell starts running inside a terminal multiplexer that drops
// control characters (tmux); it must not be called while a run is in flight.
func (s *Shell) SetMarkerMode(m MarkerMode) {
	s.markerMu.Lock()
	defer s.markerMu.Unlock()
	s.markers = m
}

// markerMode returns the marker framing currently in use.
func (s *Shell) markerMode() MarkerMode {
	s.markerMu.Lock()
	defer s.markerMu.Unlock()
	return s.markers
}

// maxChunk is the longest run of command bytes carried on one physical input
// line. It must stay well below the canonical-mode line limit of every
// supported platform (macOS 1024, Linux 4096) once the quoting (two bytes),
// the continuation (one byte) and the wrapper prefix are added, and small
// enough that one line fits the typeahead budget of readline-style editors.
const maxChunk = 400

// MarkerMode selects how the completion markers are framed on the wire.
type MarkerMode int

const (
	// MarkersControl frames markers with the record-separator byte
	// (\x1e). The byte is never part of ordinary command output or of the
	// echo of the input, so a marker cannot be forged by accident.
	MarkersControl MarkerMode = iota
	// MarkersPrintable frames markers with printable text, one marker per
	// line. Terminal multiplexers (tmux) drop control characters such as
	// the record separator when they render a pane, so this mode is used
	// once the shell runs inside one.
	MarkersPrintable
)

// start returns the start marker as it appears on the wire.
func (m MarkerMode) start(nonce string) string {
	if m == MarkersPrintable {
		return "<<MSSH:" + nonce + ":start>>"
	}
	return "\x1e" + nonce + ":start\x1e"
}

// startText returns the printf format text that prints the start marker.
func (m MarkerMode) startText(nonce string) string {
	if m == MarkersPrintable {
		return "<<MSSH:" + nonce + ":start>>"
	}
	return "\\036" + nonce + ":start\\036"
}

// printf returns the shell text that prints an end marker whose status is
// produced by the given printf format argument (for example "%d" or a
// literal word such as "intr").
func (m MarkerMode) printf(nonce, status string) string {
	if m == MarkersPrintable {
		return "printf '<<MSSH:" + nonce + ":" + status + ">>\\n'"
	}
	return "printf '\\036" + nonce + ":" + status + "\\036\\n'"
}

// endPattern returns the regular expression matching an end marker. The
// printable form must occupy a whole line: the echo of the input line
// contains the same text followed by a backslash, never a newline.
func (m MarkerMode) endPattern() string {
	if m == MarkersPrintable {
		return `<<MSSH:([0-9a-f]{32}):(-?\d+|intr)>>\r?\n`
	}
	return `\x1e([0-9a-f]{32}):(-?\d+|intr)\x1e`
}

// wrap builds the input sent to the shell for one run. The command is carried
// in single-quoted chunks joined by backslash-newline continuations and
// reassembled with printf, then evaluated so that the shell parses the whole
// input (multi-line commands included) before executing anything; the PTY
// therefore echoes every input line before the start marker is printed, and
// the captured output window contains only the command's own output. eval
// runs in the current shell, so cd/export/state changes persist.
func (s *Shell) wrap(nonce, cmd string) string {
	cmd = strings.ReplaceAll(cmd, "\r\n", "\n")
	cmd = strings.TrimSuffix(cmd, "\n")
	var b strings.Builder
	b.WriteString("printf '" + s.markers.startText(nonce) + "\\n'; eval \"$(printf '%s' ")
	chunks := QuoteChunks(cmd, maxChunk)
	for i, c := range chunks {
		b.WriteByte('\'')
		b.WriteString(c)
		b.WriteByte('\'')
		if i < len(chunks)-1 {
			b.WriteString("\\\n")
		}
	}
	b.WriteString(")\"; " + s.markers.printf(nonce, "%d") + " $?\n")
	return b.String()
}

// QuoteChunks splits cmd into pieces that, once single-quoted, each fit on one
// physical input line of at most max bytes. A single quote inside the command
// becomes the four-byte sequence: close quote, backslash, quote, reopen quote.
// Newlines are kept verbatim: inside single quotes they end the physical line
// but not the string, so the tty limit applies only to the text between them.
// The command is handled as bytes: a multi-byte character is never rewritten,
// although a chunk boundary may fall inside one (the chunks are joined again
// before the shell parses the command). With a non-UTF-8 target encoding the
// bytes are not UTF-8 at all, which is why no transformation may look at the
// chunked text as characters.
func QuoteChunks(cmd string, max int) []string {
	if max <= 4 {
		max = 4
	}
	var chunks []string
	var cur strings.Builder
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		// Bytes the quoted form of c adds to the chunk.
		n := 1
		if c == '\'' {
			n = len(`'\''`)
		}
		if cur.Len() > 0 && cur.Len()+n > max {
			chunks = append(chunks, cur.String())
			cur.Reset()
		}
		if c == '\'' {
			cur.WriteString(`'\''`)
		} else {
			cur.WriteByte(c)
		}
		if c == '\n' {
			// The physical line ends here; start a fresh budget for the next
			// one so a long multi-line command is not split unnecessarily.
			chunks = append(chunks, cur.String())
			cur.Reset()
		}
	}
	chunks = append(chunks, cur.String())
	return chunks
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
	// The recovery sequence is bounded by its own timers and must run to
	// completion even when the caller's context is already cancelled,
	// otherwise the command would be left running with no reported status.
	if ctx.Err() != nil {
		ctx = context.Background()
	}
	probeGrace := grace
	if probeGrace > time.Second {
		probeGrace = time.Second
	}
	// Everything the shell echoes from here on (the probe line, ^C) is not
	// command output: remember the buffer position and cut there.
	r.markCut()
	_ = s.write([]byte(r.markers.printf(r.nonce, "%d") + " $?\n"))
	if waitRun(ctx, s, r, probeGrace) {
		res, _ = r.result()
		// A command that reads stdin may have consumed the wrapper's final
		// line; drop that literal text from its output.
		res.Output = strings.ReplaceAll(res.Output, ")\"; "+r.markers.printf(r.nonce, "%d")+" $?", "")
		// The command itself was not interrupted, so TimedOut and Cancelled
		// stay false; Recovered says how the status was obtained.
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
		_ = s.write([]byte(r.markers.printf(r.nonce, "intr") + "\n"))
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
	mu        sync.Mutex
	ring      []byte
	max       int
	inTotal   int // total bytes received (monotonic, used for pacing)
	lastCount int // bytes seen by the last waitQuiesce poll
	subs      map[chan<- []byte]struct{}
	watchers  map[*waiter]struct{}
	run       *runState
	closed    bool
	closeErr  error
	closedC   chan struct{}
	once      sync.Once
}

func newStream(max int) *stream {
	if max <= 0 {
		max = 1 << 20
	}
	return &stream{max: max, subs: map[chan<- []byte]struct{}{}, watchers: map[*waiter]struct{}{}, closedC: make(chan struct{})}
}

func (s *stream) feed(p []byte) {
	s.mu.Lock()
	s.inTotal += len(p)
	if run := s.run; run != nil && run.opts.fileProbe {
		s.mu.Unlock()
		run.feed(p)
		return
	}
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

// bytesIn reports how many output bytes the stream has received so far.
func (s *stream) bytesIn() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.inTotal
}

// waitQuiesce blocks until the stream has received more than the given number
// of bytes and then no further output arrived for quiet, or the timeout
// elapses, or the stream closes. It returns true when new output arrived.
func (s *stream) waitQuiesce(above int, timeout, quiet, poll time.Duration) bool {
	deadline := time.Now().Add(timeout)
	var last time.Time
	for {
		n := s.bytesIn()
		if n > above {
			if last.IsZero() || n > s.lastCount {
				s.lastCount = n
				last = time.Now()
			}
			if time.Since(last) >= quiet {
				return true
			}
		}
		if s.isClosed() || !time.Now().Before(deadline) {
			return n > above
		}
		sleep := poll
		if d := time.Until(deadline); d < sleep {
			sleep = d
		}
		time.Sleep(sleep)
	}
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

var (
	endMarkerRe          = regexp.MustCompile(MarkersControl.endPattern())
	endMarkerPrintableRe = regexp.MustCompile(MarkersPrintable.endPattern())
)

type runState struct {
	nonce   string
	opts    RunOptions
	markers MarkerMode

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

	// Live output tap (RunOptions.Live): clean output is written to live
	// as complete lines arrive; liveSent is the raw buffer offset already
	// written.
	live     io.Writer
	liveSent int
}

func newRunState(nonce string, opts RunOptions) *runState {
	return &runState{nonce: nonce, opts: opts, done: make(chan struct{}), res: RunResult{}, live: opts.Live}
}

// emitLiveLocked writes the clean form of r.buf[from:to] to the live tap.
func (r *runState) emitLiveLocked(from, to int) {
	if r.live == nil || to <= from || to <= r.liveSent {
		return
	}
	if from < r.liveSent {
		from = r.liveSent
	}
	chunk := r.buf[from:to]
	r.liveSent = to
	if r.opts.RawOutput {
		_, _ = r.live.Write(chunk)
		return
	}
	_, _ = r.live.Write([]byte(cleanOutput(chunk)))
}

// emitLiveLinesLocked forwards every complete line that has not been sent
// yet, bounded by the recovery cut so probe echo is never streamed.
func (r *runState) emitLiveLinesLocked() {
	if r.live == nil || !r.started || r.completed {
		return
	}
	end := len(r.buf)
	if r.hasCut && r.cut < end {
		end = r.cut
	}
	limit := bytes.LastIndexByte(r.buf[:end], '\n')
	if limit < 0 {
		if r.opts.PartialLive {
			r.emitLiveLocked(r.liveSent, end)
		}
		return
	}
	if r.opts.PartialLive {
		r.emitLiveLocked(r.liveSent, end)
		return
	}
	r.emitLiveLocked(r.liveSent, limit+1)
}

// hasEndMarkerForNonce reports whether buf already holds this run's end marker,
// even when the start marker never arrived (recovery probe after a lost wrapper
// line: the shell is idle but the original input was flushed at startup).
func (r *runState) hasEndMarkerForNonce() bool {
	for _, loc := range r.endRe().FindAllSubmatchIndex(r.buf, -1) {
		if string(r.buf[loc[2]:loc[3]]) == r.nonce {
			return true
		}
	}
	return false
}

func (r *runState) endRe() *regexp.Regexp {
	if r.markers == MarkersPrintable {
		return endMarkerPrintableRe
	}
	return endMarkerRe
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
		d := len(r.buf) - limit
		if r.hasCut {
			if r.cut > d {
				r.cut -= d
			} else {
				r.cut = 0
			}
		}
		r.buf = append([]byte(nil), r.buf[len(r.buf)-limit:]...)
		r.truncated = true
	}
	if !r.started {
		startMarker := []byte(r.markers.start(r.nonce))
		idx := bytes.Index(r.buf, startMarker)
		for idx >= 0 {
			after := idx + len(startMarker)
			if r.markers != MarkersPrintable {
				break
			}
			// A real start marker is a whole line; the echoed input
			// contains the same text followed by a backslash, so skip
			// occurrences that are not followed by a newline.
			if bytes.HasPrefix(r.buf[after:], []byte("\r\n")) || bytes.HasPrefix(r.buf[after:], []byte("\n")) {
				break
			}
			next := bytes.Index(r.buf[after:], startMarker)
			if next < 0 {
				idx = -1
				break
			}
			idx = after + next
		}
		if idx < 0 {
			if !r.hasEndMarkerForNonce() {
				return
			}
		} else {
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
	}
	from := 0
	loc := r.endRe().FindSubmatchIndex(r.buf[from:])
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
			if !r.started {
				// The command never began (its wrapper line was lost, e.g.
				// flushed by a nested shell at startup); only the recovery
				// probe answered. There is no trustworthy status for it.
				res.Unknown = true
				res.NeverStarted = true
				res.ExitCode = nil
			}
			if r.opts.RawOutput {
				res.Output = string(output)
			} else {
				res.Output = cleanOutput(output)
			}
			// bash (notably 3.2 on macOS) prints a cosmetic setpgid
			// diagnostic whenever it forks a job child under job control.
			// It is a shell artifact, not command output, and can land in
			// front of or between ordinary command output lines; every Run
			// result drops exact complete diagnostic lines.
			res.Output = stripChildSetpgidNoiseLines(res.Output)
			// Stream whatever the live tap has not seen yet (the last,
			// possibly unterminated, line) before reporting completion.
			r.emitLiveLocked(r.liveSent, len(output))
			r.completed = true
			r.res = res
			r.once.Do(func() { close(r.done) })
			return
		}
		// Another run's marker (e.g. a stale one): keep scanning past it.
		from = loc[1]
		loc = r.endRe().FindSubmatchIndex(r.buf[from:])
	}
	r.emitLiveLinesLocked()
}

// flushLive forwards the remaining clean output when a run ends without its
// end marker (timeout, interruption, lost connection).
func (r *runState) flushLive() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.started || r.completed {
		return
	}
	end := len(r.buf)
	if r.hasCut && r.cut < end {
		end = r.cut
	}
	r.emitLiveLocked(r.liveSent, end)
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
