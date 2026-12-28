package output

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Defaults for SpoolOptions.
const (
	// DefaultMaxFileBytes is the file size at which a Spool rotates.
	DefaultMaxFileBytes int64 = 8 << 20
	// DefaultMaxFiles is the number of files a Spool retains.
	DefaultMaxFiles = 10
)

// SpoolOptions configures OpenSpool.
type SpoolOptions struct {
	// Dir is the directory holding the history files. It is created with
	// mode 0700 when missing.
	Dir string
	// MaxFileBytes is the size at which the current file is rotated; a
	// non-positive value selects DefaultMaxFileBytes.
	MaxFileBytes int64
	// MaxFiles is the number of files retained; 0 means unlimited. A
	// SpoolOptions zero value therefore keeps every file, so callers that
	// want the default retention pass DefaultMaxFiles.
	MaxFiles int
	// Redactor redacts every Append before it reaches disk (Q35).
	Redactor Redactor
	// Now overrides the clock used for export timestamps.
	Now func() time.Time
}

// ReplayPolicy records whether full-history replay is allowed for a Spool.
// It is off by default (Q35). The Spool itself never refuses a read because
// of it: history search and export need ModeFull and since views. The flag
// exists so the caller can gate the user-facing "replay" feature without
// keeping a second piece of state.
type ReplayPolicy struct {
	Enabled bool
}

// Spool is a disk-backed, append-only output history with rotation and
// retention (Q35). Every Append is redacted before it is written, so the
// history on disk never holds a matched secret. Files are named
// "<seq:06d>.log" and created with mode 0600; a new file is opened once the
// current one reaches MaxFileBytes (a line may then span two files; the
// concatenated stream is unchanged), and the oldest files are deleted beyond
// MaxFiles.
//
// As in Buffer, a Redactor redacts complete lines as a whole. A partial
// line is written redacted on its own and kept, unredacted, in memory (up to
// reopenLimit bytes); the next Append truncates that copy and writes the
// redacted complete line instead. A partial line that is still pending when
// the spool is closed or reopened stays as stored.
//
// The file sequence doubles as the block sequence of Cursor, so a cursor
// stays valid as long as its file is retained. A Spool is safe for
// concurrent use.
type Spool struct {
	mu           sync.Mutex
	dir          string
	maxFileBytes int64
	maxFiles     int
	redactor     Redactor
	now          func() time.Time
	replay       ReplayPolicy

	cur      *os.File
	curSeq   uint64
	curSize  int64
	pending  []byte // unredacted tail of an incomplete line, when redacting
	pendingN int    // bytes of the redacted copy of pending at the end of the file
	blocks   []blockMeta
	total    int64
	nextSeq  uint64
	evicted  bool
	closed   bool
	started  time.Time
	last     time.Time
}

// OpenSpool opens or creates the spool in opts.Dir. Existing "<seq>.log"
// files are indexed and appends continue in the newest one; files beyond
// opts.MaxFiles are deleted. An empty Dir is rejected with ErrInvalid.
func OpenSpool(opts SpoolOptions) (*Spool, error) {
	if opts.Dir == "" {
		return nil, fmt.Errorf("%w: spool directory must not be empty", ErrInvalid)
	}
	if opts.MaxFileBytes <= 0 {
		opts.MaxFileBytes = DefaultMaxFileBytes
	}
	if opts.MaxFiles < 0 {
		return nil, fmt.Errorf("%w: MaxFiles must not be negative", ErrInvalid)
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	if err := os.MkdirAll(opts.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("output: create spool directory: %w", err)
	}
	s := &Spool{
		dir:          opts.Dir,
		maxFileBytes: opts.MaxFileBytes,
		maxFiles:     opts.MaxFiles,
		redactor:     opts.Redactor,
		now:          now,
		nextSeq:      1,
	}
	entries, err := os.ReadDir(opts.Dir)
	if err != nil {
		return nil, fmt.Errorf("output: read spool directory: %w", err)
	}
	var seqs []uint64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if seq, ok := parseSpoolName(e.Name()); ok {
			seqs = append(seqs, seq)
		}
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	for _, seq := range seqs {
		info, err := os.Stat(s.path(seq))
		if err != nil {
			return nil, fmt.Errorf("output: stat spool file: %w", err)
		}
		s.blocks = append(s.blocks, blockMeta{seq: seq, size: int(info.Size())})
		s.total += info.Size()
		s.nextSeq = seq + 1
		s.last = info.ModTime()
	}
	if len(s.blocks) > 0 {
		s.curSeq = s.blocks[len(s.blocks)-1].seq
		s.curSize = int64(s.blocks[len(s.blocks)-1].size)
		s.started, err = s.mtimeOf(s.blocks[0].seq)
		if err != nil {
			return nil, err
		}
		s.evicted = s.blocks[0].seq > 1
	}
	if err := s.enforceRetention(); err != nil {
		return nil, err
	}
	return s, nil
}

// parseSpoolName returns the sequence of a "<seq>.log" file name.
func parseSpoolName(name string) (uint64, bool) {
	if !strings.HasSuffix(name, ".log") {
		return 0, false
	}
	digits := strings.TrimSuffix(name, ".log")
	if digits == "" || len(digits) > 19 {
		return 0, false
	}
	seq, err := strconv.ParseUint(digits, 10, 64)
	if err != nil {
		return 0, false
	}
	return seq, seq > 0
}

func (s *Spool) path(seq uint64) string {
	return filepath.Join(s.dir, fmt.Sprintf("%06d.log", seq))
}

func (s *Spool) mtimeOf(seq uint64) (time.Time, error) {
	info, err := os.Stat(s.path(seq))
	if err != nil {
		return time.Time{}, fmt.Errorf("output: stat spool file: %w", err)
	}
	return info.ModTime(), nil
}

// Append writes p to the current file, redacting it first when a Redactor
// is configured, and returns the cursor just after the written bytes. When
// the current file has reached MaxFileBytes and no partial line is pending
// re-redaction, a new file is opened first; files beyond MaxFiles are
// deleted. p is not retained.
func (s *Spool) Append(p []byte) (Cursor, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Cursor{}, ErrClosed
	}
	s.total += int64(len(p))
	if len(p) == 0 {
		return s.end(), nil
	}

	out := p
	if s.redactor != nil {
		var err error
		if out, err = s.redactForWrite(p); err != nil {
			return Cursor{}, err
		}
	}
	if s.curSize >= s.maxFileBytes && len(s.pending) == 0 {
		if err := s.rotate(); err != nil {
			return Cursor{}, err
		}
	}
	if err := s.openCurrent(); err != nil {
		return Cursor{}, err
	}
	n, err := s.cur.Write(out)
	if err != nil {
		return Cursor{}, fmt.Errorf("output: write spool file: %w", err)
	}
	s.curSize += int64(n)
	s.blocks[len(s.blocks)-1].size = int(s.curSize)
	s.last = s.now()
	return s.end(), nil
}

// redactForWrite returns the bytes to write for p. When a partial line is
// pending, its redacted copy is truncated from the current file first and
// the completed line is redacted as a whole. The new partial line, if any,
// is redacted on its own and remembered unredacted for the next call.
func (s *Spool) redactForWrite(p []byte) ([]byte, error) {
	data := p
	if len(s.pending) > 0 {
		if err := s.openCurrent(); err != nil {
			return nil, err
		}
		if s.pendingN > 0 {
			if err := s.cur.Truncate(s.curSize - int64(s.pendingN)); err != nil {
				return nil, fmt.Errorf("output: rewrite partial line: %w", err)
			}
			s.curSize -= int64(s.pendingN)
			s.blocks[len(s.blocks)-1].size = int(s.curSize)
		}
		data = make([]byte, 0, len(s.pending)+len(p))
		data = append(data, s.pending...)
		data = append(data, p...)
		s.pending, s.pendingN = nil, 0
	}
	out := make([]byte, 0, len(data))
	if i := bytes.LastIndexByte(data, '\n'); i >= 0 {
		out = append(out, s.redactor.Redact(data[:i+1])...)
		data = data[i+1:]
	}
	switch {
	case len(data) == 0:
	case len(data) > reopenLimit:
		// Too long to be re-scanned later: it is final as written.
		out = append(out, s.redactor.Redact(data)...)
	default:
		r := s.redactor.Redact(data)
		s.pending = append([]byte(nil), data...)
		s.pendingN = len(r)
		out = append(out, r...)
	}
	return out, nil
}

// rotate closes the current file and starts the next sequence.
func (s *Spool) rotate() error {
	if s.cur != nil {
		if err := s.cur.Close(); err != nil {
			s.cur = nil
			return fmt.Errorf("output: close spool file: %w", err)
		}
		s.cur = nil
	}
	s.curSeq = s.nextSeq
	s.nextSeq++
	s.curSize = 0
	s.blocks = append(s.blocks, blockMeta{seq: s.curSeq})
	return s.enforceRetention()
}

// openCurrent opens the current file for appending, creating it when needed.
func (s *Spool) openCurrent() error {
	if s.cur != nil {
		return nil
	}
	if s.curSeq == 0 {
		s.curSeq = s.nextSeq
		s.nextSeq++
		s.blocks = append(s.blocks, blockMeta{seq: s.curSeq})
	}
	f, err := os.OpenFile(s.path(s.curSeq), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("output: open spool file: %w", err)
	}
	s.cur = f
	if s.started.IsZero() {
		s.started = time.Now()
	}
	return nil
}

// enforceRetention deletes the oldest files beyond MaxFiles.
func (s *Spool) enforceRetention() error {
	if s.maxFiles <= 0 || len(s.blocks) <= s.maxFiles {
		return nil
	}
	drop := len(s.blocks) - s.maxFiles
	for _, blk := range s.blocks[:drop] {
		if err := os.Remove(s.path(blk.seq)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("output: delete spool file: %w", err)
		}
	}
	s.blocks = s.blocks[drop:]
	s.evicted = true
	started, err := s.mtimeOf(s.blocks[0].seq)
	if err != nil {
		return err
	}
	s.started = started
	return nil
}

func (s *Spool) end() Cursor {
	if s.curSeq == 0 {
		return Cursor{Seq: s.nextSeq, Offset: 0}
	}
	return Cursor{Seq: s.curSeq, Offset: int(s.curSize)}
}

// View returns the part of the history selected by spec, reading the
// retained files. The semantics match Buffer.View; the cursor sequence is
// the file sequence.
func (s *Spool) View(spec ViewSpec) (View, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return View{}, ErrClosed
	}
	return viewStore(&spoolStore{s: s, files: make(map[uint64]*os.File)}, spec, s.redactor)
}

// Export formats the whole retained history. Format "text" writes the raw
// stored bytes; "markdown" writes a header with the session name (the base
// name of the spool directory), the export time, the time range of the
// retained files, line and byte counts, followed by the history in a fenced
// code block whose fence is longer than any run of backticks in the content.
// Any other format fails with ErrInvalid.
func (s *Spool) Export(w io.Writer, format string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	switch format {
	case "text":
		for _, blk := range s.blocks {
			if err := s.copyFile(w, blk); err != nil {
				return err
			}
		}
		return nil
	case "markdown":
		return s.exportMarkdown(w)
	default:
		return fmt.Errorf("%w: unknown export format %q", ErrInvalid, format)
	}
}

func (s *Spool) exportMarkdown(w io.Writer) error {
	var lines, size int
	longest := 0
	for _, blk := range s.blocks {
		n, l, run, err := s.scanFile(blk)
		if err != nil {
			return err
		}
		lines += l
		size += n
		if run > longest {
			longest = run
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	var b strings.Builder
	fmt.Fprintf(&b, "# Session export: %s\n\n", filepath.Base(s.dir))
	fmt.Fprintf(&b, "- Exported: %s\n", s.now().Format(time.RFC3339))
	if !s.started.IsZero() {
		fmt.Fprintf(&b, "- Time range: %s to %s\n", s.started.Format(time.RFC3339), s.last.Format(time.RFC3339))
	}
	fmt.Fprintf(&b, "- Lines: %d\n", lines)
	fmt.Fprintf(&b, "- Bytes: %d\n", size)
	fmt.Fprintf(&b, "- Redacted: %t\n", s.redactor != nil)
	fmt.Fprintf(&b, "\n%s text\n", fence)
	if _, err := io.WriteString(w, b.String()); err != nil {
		return err
	}
	for _, blk := range s.blocks {
		if err := s.copyFile(w, blk); err != nil {
			return err
		}
	}
	if size > 0 {
		if last, err := s.lastByte(s.blocks[len(s.blocks)-1]); err != nil {
			return err
		} else if last != '\n' {
			if _, err := io.WriteString(w, "\n"); err != nil {
				return err
			}
		}
	}
	_, err := fmt.Fprintf(w, "%s\n", fence)
	return err
}

// scanFile returns the size, the line count and the longest backtick run of
// a spool file.
func (s *Spool) scanFile(blk blockMeta) (size, lines, run int, err error) {
	f, err := os.Open(s.path(blk.seq))
	if err != nil {
		return 0, 0, 0, fmt.Errorf("output: open spool file: %w", err)
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, scanChunk)
	prevBacktick := false
	cur := 0
	for {
		n, err := f.Read(buf)
		if n > 0 {
			size += n
			lines += bytes.Count(buf[:n], []byte{'\n'})
			for _, c := range buf[:n] {
				if c == '`' {
					if prevBacktick {
						cur++
					} else {
						cur = 1
					}
					prevBacktick = true
					if cur > run {
						run = cur
					}
					continue
				}
				prevBacktick = false
			}
		}
		if errors.Is(err, io.EOF) {
			return size, lines, run, nil
		}
		if err != nil {
			return 0, 0, 0, fmt.Errorf("output: read spool file: %w", err)
		}
	}
}

func (s *Spool) copyFile(w io.Writer, blk blockMeta) error {
	f, err := os.Open(s.path(blk.seq))
	if err != nil {
		return fmt.Errorf("output: open spool file: %w", err)
	}
	defer func() { _ = f.Close() }()
	if _, err := io.Copy(w, f); err != nil {
		return fmt.Errorf("output: copy spool file: %w", err)
	}
	return nil
}

// lastByte returns the final byte of blk, or 0 when the file is empty.
func (s *Spool) lastByte(blk blockMeta) (byte, error) {
	if blk.size == 0 {
		return 0, nil
	}
	f, err := os.Open(s.path(blk.seq))
	if err != nil {
		return 0, fmt.Errorf("output: open spool file: %w", err)
	}
	defer func() { _ = f.Close() }()
	var one [1]byte
	if _, err := f.ReadAt(one[:], int64(blk.size-1)); err != nil {
		return 0, fmt.Errorf("output: read spool file: %w", err)
	}
	return one[0], nil
}

// Files returns the number of retained files.
func (s *Spool) Files() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.blocks)
}

// Close flushes and closes the current file. It is idempotent; later
// Append, View and Export calls fail with ErrClosed.
func (s *Spool) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.cur == nil {
		return nil
	}
	err := s.cur.Close()
	s.cur = nil
	return err
}

// SetReplay records the replay policy; see ReplayPolicy.
func (s *Spool) SetReplay(p ReplayPolicy) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replay = p
}

// Replay returns the replay policy; see ReplayPolicy.
func (s *Spool) Replay() ReplayPolicy {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replay
}

// spoolStore adapts a locked Spool to the store interface, caching one read
// descriptor per file for the duration of a view.
type spoolStore struct {
	s     *Spool
	files map[uint64]*os.File
}

func (st *spoolStore) blocks() []blockMeta {
	return append([]blockMeta(nil), st.s.blocks...)
}

func (st *spoolStore) newest() uint64 { return st.s.nextSeq }

func (st *spoolStore) total() int64 { return st.s.total }

func (st *spoolStore) evicted() bool { return st.s.evicted }

func (st *spoolStore) read(seq uint64, off, n int) ([]byte, error) {
	f, err := st.open(seq)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, n)
	m, err := f.ReadAt(buf, int64(off))
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("output: read spool file: %w", err)
	}
	return buf[:m], nil
}

func (st *spoolStore) open(seq uint64) (*os.File, error) {
	if f, ok := st.files[seq]; ok {
		return f, nil
	}
	f, err := os.Open(st.s.path(seq))
	if err != nil {
		return nil, fmt.Errorf("output: open spool file: %w", err)
	}
	st.files[seq] = f
	return f, nil
}

func (st *spoolStore) readDone() error {
	var firstErr error
	for seq, f := range st.files {
		if err := f.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		delete(st.files, seq)
	}
	return firstErr
}

func (st *spoolStore) times() (time.Time, time.Time) { return st.s.started, st.s.last }
