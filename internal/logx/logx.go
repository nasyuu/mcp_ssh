// Package logx tails a log file and turns its bytes into a bounded stream of
// timestamped events. See doc.go for the state machine.
package logx

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// FileInfo describes a log file at one instant. Identity is stable across
// appends and changes when the path refers to a different file (rotation or
// recreation); see identity_unix.go and identity_windows.go for its format.
type FileInfo struct {
	Size     int64
	ModTime  time.Time
	Identity string
}

// Source opens and describes the file being followed. Its methods are called
// only from the follower goroutine; Open must return a reader positioned at
// byte 0.
type Source interface {
	Open() (io.ReadCloser, error)
	Stat() (FileInfo, error)
}

// LocalSource follows a file on the local filesystem.
func LocalSource(path string) Source { return localSource{path} }

type localSource struct{ path string }

func (s localSource) Open() (io.ReadCloser, error) {
	file, err := os.Open(s.path)
	if err != nil {
		return nil, err
	}
	return localHandle{File: file, path: s.path}, nil
}

func (s localSource) Stat() (FileInfo, error) {
	fi, err := os.Stat(s.path)
	if err != nil {
		return FileInfo{}, err
	}
	return FileInfo{Size: fi.Size(), ModTime: fi.ModTime(), Identity: fileIdentity(s.path, fi)}, nil
}

// localHandle is an open local file that can describe itself.
type localHandle struct {
	*os.File
	path string
}

func (h localHandle) Stat() (FileInfo, error) {
	fi, err := h.File.Stat()
	if err != nil {
		return FileInfo{}, err
	}
	return FileInfo{Size: fi.Size(), ModTime: fi.ModTime(), Identity: fileIdentity(h.path, fi)}, nil
}

// handleStat is implemented by readers that can describe the file they are
// attached to, which lets the follower record the identity of the file it
// actually opened rather than of whatever the path points at a moment later.
type handleStat interface {
	Stat() (FileInfo, error)
}

// EventKind classifies an Event.
type EventKind string

// EventKind classifies a log event.
const (
	KindOpened    EventKind = "opened"    // the file was opened; Detail is "start=head" or "start=tail"
	KindLine      EventKind = "line"      // one complete line in Text
	KindRotated   EventKind = "rotated"   // the path now refers to a different file; Detail is "<old>→<new>"
	KindTruncated EventKind = "truncated" // the file shrank below the read offset; reading restarted at 0
	KindReopened  EventKind = "reopened"  // reading re-established after an error or onto a replaced file
	KindResumed   EventKind = "resumed"   // reading continued from a checkpoint on the same file
	KindGap       EventKind = "gap"       // events were dropped from the bounded buffer; Detail is "dropped=N"
	KindLost      EventKind = "lost"      // the file could not be followed any more; the stream ends
)

// Event is one observation about the followed file. Seq is strictly
// increasing per follower and never reused; Offset is the byte position in
// the file the event refers to (the start of a line for KindLine).
type Event struct {
	Kind   EventKind
	Text   string
	Offset int64
	Seq    uint64
	At     time.Time
	Detail string
}

// StartPos selects where a new follower begins reading an existing file.
type StartPos int

// StartPos selects where a new follow starts reading.
const (
	StartTail StartPos = iota // skip existing content (default)
	StartHead                 // read existing content from byte 0
)

// Options tunes a Follower. Zero values select the defaults.
type Options struct {
	StartAt      StartPos         // StartTail by default
	MaxLineBytes int              // 1 MiB by default; longer lines are cut and carry Detail "line_truncated"
	PollInterval time.Duration    // 200ms by default
	Buffer       int              // 256 by default; bounded number of events held for a slow consumer
	RetryOpen    time.Duration    // 5s by default; how long to keep retrying a failing open or read before KindLost
	Now          func() time.Time // timestamps events; time.Now by default
}

// Defaults for a follower.
const (
	DefaultMaxLineBytes = 1 << 20
	DefaultPollInterval = 200 * time.Millisecond
	DefaultBuffer       = 256
	DefaultRetryOpen    = 5 * time.Second
	maxRetryBackoff     = 5 * time.Second
	readChunk           = 64 << 10
)

func (o Options) withDefaults() Options {
	if o.StartAt != StartHead {
		o.StartAt = StartTail
	}
	if o.MaxLineBytes <= 0 {
		o.MaxLineBytes = DefaultMaxLineBytes
	}
	if o.PollInterval <= 0 {
		o.PollInterval = DefaultPollInterval
	}
	if o.Buffer <= 0 {
		o.Buffer = DefaultBuffer
	}
	if o.RetryOpen <= 0 {
		o.RetryOpen = DefaultRetryOpen
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

// Checkpoint records a follower's position so that Resume can continue from
// it. Offset is the position just after the last complete line emitted (a
// held-back partial line is read again after Resume) and Seq is the sequence
// number of the last event emitted.
type Checkpoint struct {
	Path     string
	Identity string
	Offset   int64
	Seq      uint64
}

// Follower follows one file and publishes events on a channel.
type Follower struct {
	ctx    context.Context
	cancel context.CancelFunc
	opt    Options
	now    func() time.Time

	out  chan Event
	done chan struct{}
	once sync.Once
	mu   sync.Mutex // guards cp and file
	cp   Checkpoint
	file io.ReadCloser
	buf  []byte
	seq  atomic.Uint64

	dropped atomic.Uint64 // events discarded from a full Events channel
	paused  atomic.Bool
	wakeCh  chan struct{} // signalled by Resume to interrupt a wait

	// Reader state, touched only by the follower goroutine.
	lineStart   int64 // offset of the first byte of the line being assembled
	pos         int64 // read offset in the file
	partial     []byte
	truncated   bool   // the current line exceeded MaxLineBytes and is being skipped
	opened      bool   // the file has been opened at least once
	resume      bool   // started from a checkpoint (Resume) rather than fresh (Follow)
	reopenCause string // failure code that closed the handle; reported by the next KindReopened
	pendingGap  uint64 // dropped events not yet reported by a KindGap event
}

// Follow starts following path without blocking on the file's existence.
func Follow(ctx context.Context, path string, opt Options) (*Follower, error) {
	return start(ctx, Checkpoint{Path: path}, opt, LocalSource(path), false)
}

// Resume continues following the file named by cp. If the file has the
// checkpoint's identity, reading continues at cp.Offset and KindResumed is
// emitted; otherwise the file is read from the start and KindReopened is
// emitted.
func Resume(ctx context.Context, cp Checkpoint, opt Options) (*Follower, error) {
	return start(ctx, cp, opt, LocalSource(cp.Path), true)
}

func start(ctx context.Context, cp Checkpoint, opt Options, src Source, resume bool) (*Follower, error) {
	if ctx == nil {
		return nil, errors.New("logx: nil context")
	}
	if cp.Path == "" {
		return nil, errors.New("logx: empty path")
	}
	opt = opt.withDefaults()
	ctx, cancel := context.WithCancel(ctx)
	f := &Follower{
		ctx:    ctx,
		cancel: cancel,
		opt:    opt,
		now:    opt.Now,
		out:    make(chan Event, opt.Buffer),
		done:   make(chan struct{}),
		wakeCh: make(chan struct{}, 1),
		cp:     cp,
		buf:    make([]byte, readChunk),
		resume: resume,
	}
	f.seq.Store(cp.Seq)
	go f.run(src)
	return f, nil
}

// Events returns the stream of events. The channel is closed after the
// follower stops and all pending events have been delivered, or when the
// context passed to Follow or Resume is done.
func (f *Follower) Events() <-chan Event { return f.out }

// Checkpoint reports the current position. It is safe for concurrent use.
func (f *Follower) Checkpoint() Checkpoint {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := f.cp
	cp.Seq = f.seq.Load()
	return cp
}

// Dropped reports how many events were discarded because the consumer fell
// behind the Events channel's buffer. It is safe for concurrent use.
func (f *Follower) Dropped() uint64 { return f.dropped.Load() }

// Pause stops reading the file until Resume is called. Events already
// produced stay queued and Checkpoint keeps reporting the position read so
// far. It is safe for concurrent use.
func (f *Follower) Pause() { f.paused.Store(true) }

// Resume continues reading after Pause. It is safe for concurrent use.
func (f *Follower) Resume() {
	f.paused.Store(false)
	select {
	case f.wakeCh <- struct{}{}:
	default:
	}
}

// Close stops the follower, releases the file handle and is idempotent.
func (f *Follower) Close() error {
	f.once.Do(func() {
		f.cancel()
		<-f.done
	})
	return nil
}

func (f *Follower) run(src Source) {
	defer close(f.done)
	defer close(f.out)
	defer f.release()

	var retry *retryState
	for {
		if !f.waitWhilePaused() {
			return
		}
		err := f.poll(src)
		if err == nil {
			retry = nil
			f.flushGap()
			if !f.wait(f.opt.PollInterval) {
				return
			}
			continue
		}
		notExist := errors.Is(err, fs.ErrNotExist)
		if retry == nil {
			retry = &retryState{deadline: time.Now().Add(f.opt.RetryOpen), code: failureCode(err)}
		}
		if notExist {
			// The path is gone (rotation in progress or deletion). Keep the
			// handle so the old file can still be drained while we wait.
			if drainErr := f.drain(); drainErr != nil {
				f.release()
			}
		} else {
			// Any other failure: drop the handle and retry with backoff.
			f.release()
			f.reopenCause = retry.code
		}
		delay, keepGoing := retry.nextDelay(time.Now(), f.opt.PollInterval, notExist)
		if !keepGoing {
			f.flushPartial()
			f.emit(Event{Kind: KindLost, Detail: retry.code})
			return
		}
		if !f.wait(delay) {
			return
		}
	}
}

func (f *Follower) release() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file != nil {
		_ = f.file.Close()
		f.file = nil
	}
}

// emit stamps e with the next Seq and the current time and hands it to the
// consumer without ever blocking the follower goroutine. When the channel is
// full the oldest pending event is discarded to make room; drops are counted
// in Dropped and reported by a KindGap event ahead of the next event.
func (f *Follower) emit(e Event) {
	if f.ctx.Err() != nil {
		return
	}
	if f.pendingGap > 0 {
		n := f.pendingGap
		f.pendingGap = 0
		f.emitOne(Event{Kind: KindGap, Detail: "dropped=" + strconv.FormatUint(n, 10)})
	}
	f.emitOne(e)
}

// emitOne delivers e, displacing the oldest pending event when the channel
// is full. A displaced KindGap folds its count into the next gap report.
func (f *Follower) emitOne(e Event) {
	e.Seq = f.seq.Add(1)
	e.At = f.now()
	for {
		select {
		case f.out <- e:
			return
		default:
		}
		select {
		case oldest := <-f.out:
			if oldest.Kind == KindGap {
				// A report carries no data: fold its count into the next
				// report instead of counting it as a loss.
				f.pendingGap += gapDropped(oldest.Detail)
			} else {
				f.dropped.Add(1)
				f.pendingGap++
			}
		default:
			// The consumer emptied the channel first; the send will now fit.
		}
	}
}

// flushGap delivers the KindGap report for drops that found no room yet. It
// is tried once per poll so the report follows the consumer catching up.
func (f *Follower) flushGap() {
	if f.pendingGap == 0 || len(f.out) == cap(f.out) {
		return
	}
	e := Event{Kind: KindGap, Detail: "dropped=" + strconv.FormatUint(f.pendingGap, 10)}
	e.Seq = f.seq.Add(1)
	e.At = f.now()
	f.out <- e
	f.pendingGap = 0
}

// gapDropped extracts N from a KindGap Detail of the form "dropped=N".
func gapDropped(detail string) uint64 {
	n, err := strconv.ParseUint(strings.TrimPrefix(detail, "dropped="), 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// poll performs one poll cycle: re-establish the file if needed, react to a
// replaced or truncated file, then read whatever has been appended.
func (f *Follower) poll(src Source) error {
	st, err := src.Stat()
	if err != nil {
		return &opError{code: "stat_failed", err: err}
	}
	f.mu.Lock()
	file := f.file
	current := f.cp.Identity
	f.mu.Unlock()
	if file == nil {
		return f.establish(src)
	}
	if identityChanged(current, st.Identity) {
		return f.rotate(src, current)
	}
	if st.Size < f.pos {
		return f.truncate()
	}
	return f.drain()
}

// establish opens the path when no handle is held and decides how reading
// continues: a fresh follow emits KindOpened, a resume emits KindResumed or
// KindReopened, and a reconnect after a failure emits KindReopened or, when
// the path now names a different file, KindRotated.
func (f *Follower) establish(src Source) error {
	r, err := src.Open()
	if err != nil {
		return &opError{code: "open_failed", err: err}
	}
	opened, err := statHandle(src, r)
	if err != nil {
		_ = r.Close()
		return &opError{code: "stat_failed", err: err}
	}
	// What we were attached to (or, for Resume, the checkpoint) decides how
	// reading continues; install replaces it, so snapshot it first.
	previous := f.cp
	f.install(r, opened.Identity, 0)
	if !f.opened {
		f.opened = true
		if !f.resume {
			if f.opt.StartAt == StartTail {
				if err := f.seekTo(opened.Size); err != nil {
					return err
				}
			}
			f.emit(Event{Kind: KindOpened, Detail: "start=" + f.detailStart(), Offset: f.pos})
		} else if sameIdentity(previous.Identity, opened.Identity) {
			if err := f.seekTo(previous.Offset); err != nil {
				return err
			}
			f.emit(Event{Kind: KindResumed, Offset: f.pos})
		} else {
			f.emit(Event{Kind: KindReopened, Detail: "identity_changed"})
		}
	} else if identityChanged(previous.Identity, opened.Identity) {
		f.reopenCause = ""
		f.emit(Event{Kind: KindRotated, Detail: previous.Identity + "→" + opened.Identity})
	} else {
		cause := f.reopenCause
		f.reopenCause = ""
		if err := f.seekTo(previous.Offset); err != nil {
			return err
		}
		f.emit(Event{Kind: KindReopened, Detail: cause, Offset: f.pos})
	}
	return f.drain()
}

// rotate finishes the current file, switches to the file now at the path and
// reads it from the start.
func (f *Follower) rotate(src Source, previous string) error {
	_ = f.drain() // the old file may have grown since the last poll
	f.flushPartial()
	f.release()
	r, err := src.Open()
	if err != nil {
		return &opError{code: "open_failed", err: err}
	}
	opened, err := statHandle(src, r)
	if err != nil {
		_ = r.Close()
		return &opError{code: "stat_failed", err: err}
	}
	f.install(r, opened.Identity, 0)
	f.emit(Event{Kind: KindRotated, Detail: previous + "→" + opened.Identity})
	return f.drain()
}

// truncate restarts reading at byte 0 after the file shrank below the read
// offset.
func (f *Follower) truncate() error {
	f.flushPartial()
	f.mu.Lock()
	file := f.file
	f.mu.Unlock()
	seeker, ok := file.(io.Seeker)
	if !ok {
		return &opError{code: "read_failed", err: errors.New("logx: reader cannot seek")}
	}
	if _, err := seeker.Seek(0, io.SeekStart); err != nil {
		return &opError{code: "read_failed", err: err}
	}
	previous := f.pos
	f.pos = 0
	f.lineStart = 0
	f.setOffset(0)
	f.emit(Event{Kind: KindTruncated, Offset: previous})
	return f.drain()
}

// install attaches r as the current file with the read offset reset to off.
func (f *Follower) install(r io.ReadCloser, identity string, off int64) {
	f.mu.Lock()
	f.file = r
	f.cp.Identity = identity
	f.cp.Offset = off
	f.mu.Unlock()
	f.pos = off
	f.lineStart = off
	f.partial = f.partial[:0]
	f.truncated = false
}

func (f *Follower) seekTo(off int64) error {
	f.mu.Lock()
	r := f.file
	f.mu.Unlock()
	if seeker, ok := r.(io.Seeker); ok {
		if _, err := seeker.Seek(off, io.SeekStart); err != nil {
			return &opError{code: "read_failed", err: err}
		}
	} else if _, err := io.CopyN(io.Discard, r, off); err != nil {
		return &opError{code: "read_failed", err: err}
	}
	f.pos = off
	f.lineStart = off
	f.setOffset(off)
	return nil
}

func (f *Follower) detailStart() string {
	if f.opt.StartAt == StartHead {
		return "head"
	}
	return "tail"
}

// wait blocks for d, the context ending (returns false) or a wake-up.
func (f *Follower) wait(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-f.wakeCh:
		return true
	case <-f.ctx.Done():
		return false
	}
}

// waitWhilePaused blocks until the follower is resumed, returning false if
// the context ends first.
func (f *Follower) waitWhilePaused() bool {
	for f.paused.Load() {
		select {
		case <-f.wakeCh:
		case <-f.ctx.Done():
			return false
		}
	}
	return true
}

// opError carries the failure code reported in KindLost and KindReopened.
type opError struct {
	code string
	err  error
}

func (e *opError) Error() string { return "logx: " + e.code + ": " + e.err.Error() }

func (e *opError) Unwrap() error { return e.err }

func failureCode(err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return "open_failed"
	}
	var oe *opError
	if errors.As(err, &oe) {
		return oe.code
	}
	return "read_failed"
}

// retryState tracks the budget for re-establishing the file after a failure.
type retryState struct {
	deadline time.Time
	code     string
	backoff  time.Duration
}

// nextDelay reports whether another attempt fits in the budget and how long
// to wait before it. A missing path is polled at the regular interval; other
// failures back off, doubling from the poll interval up to maxRetryBackoff.
func (r *retryState) nextDelay(now time.Time, interval time.Duration, notExist bool) (time.Duration, bool) {
	remaining := r.deadline.Sub(now)
	if remaining <= 0 {
		return 0, false
	}
	d := interval
	if !notExist {
		if r.backoff == 0 {
			r.backoff = interval
		} else {
			r.backoff = min(r.backoff*2, maxRetryBackoff)
		}
		d = r.backoff
	}
	return min(d, remaining), true
}

func identityChanged(current, next string) bool {
	return current != "" && next != "" && current != next
}

func sameIdentity(a, b string) bool { return a != "" && a == b }

func statHandle(src Source, r io.ReadCloser) (FileInfo, error) {
	if hs, ok := r.(handleStat); ok {
		return hs.Stat()
	}
	return src.Stat()
}

// readAvailable reads the file to EOF and emits every complete line.
func (f *Follower) readAvailable() error {
	f.mu.Lock()
	file := f.file
	f.mu.Unlock()
	if file == nil {
		return errors.New("logx: file not open")
	}
	for {
		n, err := file.Read(f.buf)
		if n > 0 {
			f.consume(f.buf[:n])
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if f.paused.Load() {
			return nil
		}
	}
}

// drain reads the current file to EOF; read errors carry the read_failed code.
func (f *Follower) drain() error {
	if err := f.readAvailable(); err != nil {
		return &opError{code: "read_failed", err: err}
	}
	return nil
}

// flushPartial emits a held-back line that never received its newline. The
// bytes are consumed so a checkpoint taken afterwards does not replay them.
func (f *Follower) flushPartial() {
	if len(f.partial) == 0 {
		return
	}
	detail := "partial_no_newline"
	if f.truncated {
		detail = "line_truncated"
	}
	f.emit(Event{Kind: KindLine, Text: string(f.partial), Offset: f.lineStart, Detail: detail})
	f.partial = f.partial[:0]
	f.truncated = false
	f.lineStart = f.pos
	f.setOffset(f.pos)
}

// consume splits data into lines, holding a trailing fragment without a
// newline until the rest arrives.
func (f *Follower) consume(data []byte) {
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			f.hold(data)
			f.pos += int64(len(data))
			return
		}
		f.hold(data[:i])
		f.pos += int64(i + 1)
		f.emitLine()
		data = data[i+1:]
	}
}

func (f *Follower) hold(b []byte) {
	if f.truncated {
		return // the rest of an over-long line is skipped
	}
	room := f.opt.MaxLineBytes - len(f.partial)
	if len(b) > room {
		f.partial = append(f.partial, b[:room]...)
		f.truncated = true
		return
	}
	f.partial = append(f.partial, b...)
}

func (f *Follower) emitLine() {
	text := f.partial
	detail := ""
	if f.truncated {
		detail = "line_truncated"
	} else if n := len(text); n > 0 && text[n-1] == '\r' {
		text = text[:n-1]
	}
	f.emit(Event{Kind: KindLine, Text: string(text), Offset: f.lineStart, Detail: detail})
	f.partial = f.partial[:0]
	f.truncated = false
	f.lineStart = f.pos
	f.setOffset(f.lineStart)
}

func (f *Follower) setOffset(off int64) {
	f.mu.Lock()
	f.cp.Offset = off
	f.mu.Unlock()
}
