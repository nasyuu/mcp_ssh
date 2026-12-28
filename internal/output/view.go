package output

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// Mode selects which part of the stored output a View returns.
type Mode string

// The view modes supported by ViewSpec. Every mode is bounded by
// ViewSpec.MaxBytes (see MaxViewBytes) and never allocates more than a few
// multiples of that cap while producing a View.
const (
	// ModeHead returns the first ViewSpec.Lines lines.
	ModeHead Mode = "head"
	// ModeTail returns the last ViewSpec.Lines lines.
	ModeTail Mode = "tail"
	// ModeHeadTail returns the first ViewSpec.LinesHead lines, a marker with
	// the number of omitted lines, and the last ViewSpec.LinesTail lines.
	ModeHeadTail Mode = "head_tail"
	// ModeRange returns lines ViewSpec.FromLine through ViewSpec.ToLine
	// (1-based, inclusive; ToLine 0 means "through the last line").
	ModeRange Mode = "range"
	// ModeFilter returns the lines matching ViewSpec.Filter.
	ModeFilter Mode = "filter"
	// ModeFull returns every retained line, bounded by MaxBytes.
	ModeFull Mode = "full"
	// ModeReference returns metadata only (Total, Lines, Next, Truncated,
	// Dropped); Bytes is empty.
	ModeReference Mode = "reference"
	// ModeSince returns everything appended after ViewSpec.Cursor, which is
	// the paging primitive for live follow (Q49).
	ModeSince Mode = "since"
)

// DefaultMaxViewBytes is the byte cap applied when ViewSpec.MaxBytes is 0.
const DefaultMaxViewBytes = 64 << 10

// MaxViewBytes is the hard upper bound for a View's Bytes; larger
// ViewSpec.MaxBytes values are clamped to it.
const MaxViewBytes = 1 << 20

// Errors returned by View, OpenSpool, Append and Export.
var (
	// ErrInvalid reports a malformed ViewSpec (unknown mode, non-positive
	// line counts, an inverted line range, a negative MaxBytes, a filter or
	// cursor used in a mode that does not accept it) or a malformed cursor.
	ErrInvalid = errors.New("output: invalid view specification")
	// ErrInvalidFilter reports a ViewSpec.Filter that is not a valid RE2
	// expression.
	ErrInvalidFilter = errors.New("output: invalid filter pattern")
	// ErrClosed reports an operation on a closed Spool.
	ErrClosed = errors.New("output: spool is closed")
	// ErrCursorDropped is a sentinel for callers that prefer errors over
	// the View.Dropped flag. View itself never returns it: a since view
	// whose cursor refers to dropped data reports Dropped=true and starts
	// at the oldest retained block.
	ErrCursorDropped = errors.New("output: cursor refers to dropped data")
)

// Cursor identifies a byte position in a store: the byte at Offset within
// block Seq. Append returns the cursor just after the appended bytes and
// View.Next the cursor just after the returned bytes, so feeding Next back
// into a since view yields the following bytes exactly once.
//
// A zero Cursor refers to the oldest retained byte. A cursor stays valid
// until its block is dropped by the retention policy (or rewritten by
// redaction of a partial line, which may shrink the block); a since view
// then reports Dropped=true.
type Cursor struct {
	Seq    uint64
	Offset int
}

// ViewSpec describes what View should return.
//
//   - Head/tail modes: Lines is the line count. head_tail uses LinesHead and
//     LinesTail instead.
//   - Range: FromLine and ToLine are 1-based and inclusive; ToLine 0 means
//     "through the last line".
//   - Filter: a case-sensitive RE2 expression matched against each whole
//     line (without its trailing newline). Filter is also honoured in since
//     mode, which gives filtered paging. In any other mode a non-empty
//     Filter is rejected with ErrInvalid.
//   - Since: Cursor selects the bytes appended after it. In any other mode
//     a non-zero Cursor is rejected with ErrInvalid.
//   - MaxBytes caps the returned bytes: 0 selects DefaultMaxViewBytes and
//     values above MaxViewBytes are clamped. When the cap cuts a view, whole
//     lines are kept wherever possible and View.Truncated is set.
//   - Redact applies the configured redactor to the returned bytes once
//     more. Storage is already redacted at rest, so this is only needed when
//     the redactor gained rules since the data was stored.
type ViewSpec struct {
	Mode      Mode
	Lines     int
	LinesHead int
	LinesTail int
	FromLine  int
	ToLine    int
	Filter    string
	Cursor    Cursor
	MaxBytes  int
	Redact    bool
}

func (s ViewSpec) validate() error {
	switch s.Mode {
	case ModeHead, ModeTail:
		if s.Lines <= 0 {
			return fmt.Errorf("%w: %s requires Lines > 0", ErrInvalid, s.Mode)
		}
	case ModeHeadTail:
		if s.LinesHead <= 0 || s.LinesTail <= 0 {
			return fmt.Errorf("%w: %s requires LinesHead and LinesTail > 0", ErrInvalid, s.Mode)
		}
	case ModeRange:
		if s.FromLine < 1 {
			return fmt.Errorf("%w: %s requires FromLine >= 1", ErrInvalid, s.Mode)
		}
		if s.ToLine != 0 && s.ToLine < s.FromLine {
			return fmt.Errorf("%w: %s requires ToLine >= FromLine or 0", ErrInvalid, s.Mode)
		}
	case ModeFilter:
		if s.Filter == "" {
			return fmt.Errorf("%w: %s requires a Filter", ErrInvalid, s.Mode)
		}
	case ModeFull, ModeReference:
	case ModeSince:
	default:
		return fmt.Errorf("%w: unknown mode %q", ErrInvalid, string(s.Mode))
	}
	if s.MaxBytes < 0 {
		return fmt.Errorf("%w: MaxBytes must not be negative", ErrInvalid)
	}
	if s.Filter != "" && s.Mode != ModeFilter && s.Mode != ModeSince {
		return fmt.Errorf("%w: Filter is only valid in filter and since modes", ErrInvalid)
	}
	if s.Cursor != (Cursor{}) && s.Mode != ModeSince {
		return fmt.Errorf("%w: Cursor is only valid in since mode", ErrInvalid)
	}
	return nil
}

// View is the result of a view request. It never carries more than
// ViewSpec.MaxBytes (clamped to MaxViewBytes) of payload.
type View struct {
	// Bytes holds the selected output; storage keeps the bytes faithful, so
	// CRLF line endings and ANSI escapes are preserved. It is nil for
	// ModeReference.
	Bytes []byte
	// Next is the cursor just after the last returned byte. For tail,
	// head_tail, full and reference views it is the end of the stream.
	Next Cursor
	// Truncated reports that retained data was omitted from Bytes because of
	// MaxBytes, the requested line counts or ToLine.
	Truncated bool
	// Dropped reports that older data the request would have covered is no
	// longer retained, so Bytes starts at the oldest retained data (or, for
	// a since view, after the dropped cursor) rather than where the request
	// wanted it. Line numbers in range views are relative to the retained
	// data when Dropped is set.
	Dropped bool
	// Total is the number of bytes appended to the store so far, including
	// data that has since been dropped and before redaction.
	Total int64
	// Lines is the number of lines in Bytes (best effort: a hard cut by
	// MaxBytes can split a line, and the head_tail marker is not counted).
	Lines int
	// StartedAt is the time of the oldest retained block and LastAt the time
	// of the most recent append; both are zero for an empty store.
	StartedAt time.Time
	LastAt    time.Time
}

// Redactor removes secrets from b. It is applied when data is appended, so
// history is redacted at rest (Q35); internal/redact implements it through
// an adapter. Redact must not modify b, must be safe for concurrent use,
// and may return a slice that the store retains.
type Redactor interface {
	Redact(b []byte) []byte
}

// Viewer is implemented by both Buffer and Spool so callers can hold either.
type Viewer interface {
	View(spec ViewSpec) (View, error)
}

// blockMeta describes one retained block (a Buffer block or a Spool file).
type blockMeta struct {
	seq  uint64
	size int
}

// store is the read side shared by Buffer and Spool. The implementation must
// hold its own lock for the duration of a view; the methods here are called
// only while that lock is held.
type store interface {
	// blocks lists the retained blocks in ascending sequence order.
	blocks() []blockMeta
	// newest is the highest sequence assigned or about to be assigned; a
	// cursor with a larger Seq is malformed.
	newest() uint64
	// total is the number of bytes appended so far.
	total() int64
	// evicted reports that older blocks have been dropped.
	evicted() bool
	// read returns up to n bytes of block seq starting at off. The result is
	// only valid until the next call to read.
	read(seq uint64, off, n int) ([]byte, error)
	// readDone releases per-view read resources.
	readDone() error
	// times returns the time of the oldest and the newest append.
	times() (started, last time.Time)
}

// scanChunk is the granularity in which a view reads blocks.
const scanChunk = 32 << 10

// scanner iterates over the lines of a store starting at a cursor. It reads
// blocks in scanChunk-sized pieces so a view never materialises more than
// the cap plus one chunk.
type scanner struct {
	st         store
	blocks     []blockMeta
	bi         int // index of the current block in blocks
	off        int // offset of the next byte within blocks[bi]
	chunkStart int // offset of buf[0] within blocks[bi]
	buf        []byte
	pos        int    // position within buf
	acc        []byte // line accumulator, reused across calls
}

// scanMark records a scanner position so a line can be un-read.
type scanMark struct {
	bi  int
	off int
}

func newScanner(st store, pos Cursor) (*scanner, error) {
	sc := &scanner{st: st, blocks: st.blocks()}
	for i, blk := range sc.blocks {
		if blk.seq != pos.Seq {
			continue
		}
		sc.bi = i
		sc.off = min(max(pos.Offset, 0), blk.size)
		sc.chunkStart = sc.off
		return sc, nil
	}
	return nil, fmt.Errorf("output: cursor %+v is not within the retained blocks", pos)
}

// atEnd reports whether every byte has been consumed. Call refill first when
// the scanner may be sitting at the end of a block: refill is what advances
// past exhausted blocks.
func (s *scanner) atEnd() bool {
	return s.bi >= len(s.blocks)
}

// eof refills and reports whether every byte has been consumed.
func (s *scanner) eof() (bool, error) {
	if err := s.refill(); err != nil {
		return false, err
	}
	return s.atEnd(), nil
}

// pos is the cursor of the next unread byte. At the end of the stream it is
// the end of the last block (or a zero cursor when the store is empty).
func (s *scanner) cursor() Cursor {
	if s.atEnd() {
		if n := len(s.blocks); n > 0 {
			last := s.blocks[n-1]
			return Cursor{Seq: last.seq, Offset: last.size}
		}
		return Cursor{}
	}
	return Cursor{Seq: s.blocks[s.bi].seq, Offset: s.off}
}

func (s *scanner) mark() scanMark { return scanMark{bi: s.bi, off: s.off} }

// reset rewinds the scanner to a mark. The chunk is re-read on demand.
func (s *scanner) reset(m scanMark) {
	s.bi = m.bi
	s.off = m.off
	s.chunkStart = m.off
	s.buf = s.buf[:0]
	s.pos = 0
}

// refill makes buf[pos] readable unless the current block is exhausted.
func (s *scanner) refill() error {
	for {
		if s.atEnd() {
			return nil
		}
		if s.pos < len(s.buf) {
			return nil
		}
		s.chunkStart += len(s.buf)
		s.buf = s.buf[:0]
		s.pos = 0
		size := s.blocks[s.bi].size
		if s.chunkStart >= size {
			s.bi++
			s.off = 0
			s.chunkStart = 0
			continue
		}
		n := min(scanChunk, size-s.chunkStart)
		data, err := s.st.read(s.blocks[s.bi].seq, s.chunkStart, n)
		if err != nil {
			return err
		}
		if len(data) == 0 {
			// The block is shorter than the snapshot claimed (it was
			// rewritten): stop here rather than spinning.
			s.bi++
			s.off = 0
			s.chunkStart = 0
			continue
		}
		s.buf = append(s.buf, data...)
	}
}

// line reads the next line including its trailing newline, if any, stopping
// after max bytes. truncated reports that the line was cut by max. The
// returned slice is valid until the next call on the scanner.
func (s *scanner) line(max int) (line []byte, truncated bool, err error) {
	s.acc = s.acc[:0]
	for {
		if err := s.refill(); err != nil {
			return nil, false, err
		}
		if s.atEnd() {
			return s.acc, false, nil
		}
		rest := s.buf[s.pos:]
		if i := bytes.IndexByte(rest, '\n'); i >= 0 {
			rest = rest[:i+1]
		}
		if len(s.acc)+len(rest) > max {
			take := max - len(s.acc)
			s.acc = append(s.acc, rest[:take]...)
			s.pos += take
			s.off += take
			return s.acc, true, nil
		}
		s.acc = append(s.acc, rest...)
		s.pos += len(rest)
		s.off += len(rest)
		if rest[len(rest)-1] == '\n' {
			return s.acc, false, nil
		}
	}
}

// skipLine consumes the rest of the current line without copying it.
func (s *scanner) skipLine() error {
	for {
		if err := s.refill(); err != nil {
			return err
		}
		if s.atEnd() {
			return nil
		}
		rest := s.buf[s.pos:]
		if i := bytes.IndexByte(rest, '\n'); i >= 0 {
			s.pos += i + 1
			s.off += i + 1
			return nil
		}
		s.pos += len(rest)
		s.off += len(rest)
	}
}

// findNewline searches the next limit bytes for a newline and returns the
// cursor just after it. found is false when there is none within the limit.
func (s *scanner) findNewline(limit int) (after Cursor, found bool, err error) {
	m := s.mark()
	defer s.reset(m)
	for remaining := limit; remaining > 0; {
		if err := s.refill(); err != nil {
			return Cursor{}, false, err
		}
		if s.atEnd() {
			return Cursor{}, false, nil
		}
		rest := s.buf[s.pos:]
		if len(rest) > remaining {
			rest = rest[:remaining]
		}
		if i := bytes.IndexByte(rest, '\n'); i >= 0 {
			s.pos += i + 1
			s.off += i + 1
			return s.cursor(), true, nil
		}
		s.pos += len(rest)
		s.off += len(rest)
		remaining -= len(rest)
	}
	return Cursor{}, false, nil
}

// countLines counts the lines from the current position to the end.
func (s *scanner) countLines() (int, error) {
	n := 0
	for {
		end, err := s.eof()
		if err != nil {
			return 0, err
		}
		if end {
			return n, nil
		}
		if err := s.skipLine(); err != nil {
			return 0, err
		}
		n++
	}
}

// cursorAt returns the cursor of the byte at offset within blocks[bi].
func cursorAt(blocks []blockMeta, bi, off int) Cursor {
	if bi >= len(blocks) {
		if n := len(blocks); n > 0 {
			return Cursor{Seq: blocks[n-1].seq, Offset: blocks[n-1].size}
		}
		return Cursor{}
	}
	return Cursor{Seq: blocks[bi].seq, Offset: off}
}

// resolveCursor maps a since cursor to a start position. dropped reports that
// the cursor's block is gone or that its offset lies past the (rewritten)
// end of the block.
func resolveCursor(st store, c Cursor) (start Cursor, dropped bool, err error) {
	if c.Offset < 0 || c.Seq > st.newest() || (c.Seq == 0 && c.Offset != 0) {
		return Cursor{}, false, fmt.Errorf("%w: malformed cursor %+v", ErrInvalid, c)
	}
	blocks := st.blocks()
	if len(blocks) == 0 {
		return Cursor{Seq: c.Seq, Offset: 0}, false, nil
	}
	if c.Seq == 0 {
		return Cursor{Seq: blocks[0].seq, Offset: 0}, st.evicted(), nil
	}
	for _, blk := range blocks {
		if blk.seq < c.Seq {
			continue
		}
		if blk.seq == c.Seq {
			if c.Offset <= blk.size {
				return Cursor{Seq: blk.seq, Offset: c.Offset}, false, nil
			}
			return Cursor{Seq: blk.seq, Offset: blk.size}, true, nil
		}
		return Cursor{Seq: blk.seq, Offset: 0}, true, nil
	}
	// The sequence lies beyond the retained blocks: it refers to a block
	// that has not been created yet (the end-of-stream cursor of an empty
	// or fully rotated store).
	return Cursor{Seq: blocks[len(blocks)-1].seq, Offset: blocks[len(blocks)-1].size}, st.evicted(), nil
}

// compileFilter compiles spec.Filter when the mode uses one.
func compileFilter(spec ViewSpec) (*regexp.Regexp, error) {
	if spec.Filter == "" {
		return nil, nil
	}
	re, err := regexp.Compile(spec.Filter)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidFilter, err)
	}
	return re, nil
}

func matchLine(re *regexp.Regexp, line []byte) bool {
	if re == nil {
		return true
	}
	// The line terminator (LF or CRLF) is not part of the line content.
	return re.Match(bytes.TrimSuffix(bytes.TrimSuffix(line, []byte{'\n'}), []byte{'\r'}))
}

// maxBytesOf returns the effective byte cap for a spec.
func maxBytesOf(spec ViewSpec) int {
	switch {
	case spec.MaxBytes <= 0:
		return DefaultMaxViewBytes
	case spec.MaxBytes > MaxViewBytes:
		return MaxViewBytes
	default:
		return spec.MaxBytes
	}
}

func countLines(b []byte) int {
	if len(b) == 0 {
		return 0
	}
	n := bytes.Count(b, []byte{'\n'})
	if b[len(b)-1] != '\n' {
		n++
	}
	return n
}

// viewStore runs the shared view algorithm over a locked store.
func viewStore(st store, spec ViewSpec, redactor Redactor) (v View, err error) {
	defer func() { err = errors.Join(err, st.readDone()) }()
	if err := spec.validate(); err != nil {
		return View{}, err
	}
	re, err := compileFilter(spec)
	if err != nil {
		return View{}, err
	}
	blocks := st.blocks()
	started, last := st.times()
	v = View{Total: st.total(), StartedAt: started, LastAt: last}
	maxBytes := maxBytesOf(spec)
	if len(blocks) == 0 {
		if spec.Mode == ModeSince {
			// Validate the cursor even though there is nothing to read.
			if _, _, err := resolveCursor(st, spec.Cursor); err != nil {
				return View{}, err
			}
		}
		v.Next = Cursor{Seq: st.newest(), Offset: 0}
		return v, nil
	}
	begin := Cursor{Seq: blocks[0].seq}
	end := cursorAt(blocks, len(blocks), 0)

	switch spec.Mode {
	case ModeReference:
		n, err := countStoreLines(st, begin)
		if err != nil {
			return View{}, err
		}
		v.Lines = n
		v.Truncated = retainedBytes(blocks) > maxBytes
		v.Dropped = st.evicted()
		v.Next = end

	case ModeSince:
		start, dropped, err := resolveCursor(st, spec.Cursor)
		if err != nil {
			return View{}, err
		}
		sc, err := newScanner(st, start)
		if err != nil {
			return View{}, err
		}
		v.Dropped = dropped
		if err := collectLines(&v, sc, maxBytes, re, 0); err != nil {
			return View{}, err
		}

	case ModeHead:
		sc, err := newScanner(st, begin)
		if err != nil {
			return View{}, err
		}
		if err := collectLines(&v, sc, maxBytes, re, spec.Lines); err != nil {
			return View{}, err
		}
		if v.Truncated, err = scRemaining(sc, v.Truncated); err != nil {
			return View{}, err
		}
		v.Dropped = st.evicted()

	case ModeRange:
		sc, err := newScanner(st, begin)
		if err != nil {
			return View{}, err
		}
		for i := 1; i < spec.FromLine; i++ {
			end, err := sc.eof()
			if err != nil {
				return View{}, err
			}
			if end {
				break
			}
			if err := sc.skipLine(); err != nil {
				return View{}, err
			}
		}
		limit := 0
		if spec.ToLine != 0 {
			limit = spec.ToLine - spec.FromLine + 1
		}
		if err := collectLines(&v, sc, maxBytes, re, limit); err != nil {
			return View{}, err
		}
		if v.Truncated, err = scRemaining(sc, v.Truncated); err != nil {
			return View{}, err
		}
		v.Dropped = st.evicted()

	case ModeFull, ModeFilter:
		sc, err := newScanner(st, begin)
		if err != nil {
			return View{}, err
		}
		if err := collectLines(&v, sc, maxBytes, re, 0); err != nil {
			return View{}, err
		}
		v.Dropped = st.evicted()

	case ModeTail:
		if err := tailView(st, &v, blocks, begin, end, maxBytes, spec.Lines); err != nil {
			return View{}, err
		}

	case ModeHeadTail:
		if err := headTailView(st, &v, blocks, begin, end, maxBytes, spec.LinesHead, spec.LinesTail); err != nil {
			return View{}, err
		}

	default:
		return View{}, fmt.Errorf("%w: unknown mode %q", ErrInvalid, string(spec.Mode))
	}

	if spec.Redact && redactor != nil && len(v.Bytes) > 0 {
		v.Bytes = redactor.Redact(v.Bytes)
		v.Lines = countLines(v.Bytes)
	}
	return v, nil
}

func retainedBytes(blocks []blockMeta) int {
	n := 0
	for _, blk := range blocks {
		n += blk.size
	}
	return n
}

// scRemaining reports whether unread bytes remain after the scanner.
func scRemaining(sc *scanner, truncated bool) (bool, error) {
	end, err := sc.eof()
	if err != nil {
		return truncated, err
	}
	return truncated || !end, nil
}

// collectLines appends lines from the scanner to v.Bytes. limit is the
// maximum number of lines to emit (0 = unlimited); re selects which lines
// are emitted (nil = all) while every line is consumed. A line that does not
// fit the cap is left unread so v.Next points at its start, except when it
// is the first emitted line and longer than the cap, which is then
// hard-cut. v.Truncated is set when the cap or the limit stopped the
// collection.
func collectLines(v *View, sc *scanner, maxBytes int, re *regexp.Regexp, limit int) error {
	for limit == 0 || v.Lines < limit {
		end, err := sc.eof()
		if err != nil {
			return err
		}
		if end {
			break
		}
		m := sc.mark()
		line, cut, err := sc.line(maxBytes)
		if err != nil {
			return err
		}
		if !matchLine(re, line) {
			if cut {
				// line stopped at the cap: drop the rest of this line.
				if err := sc.skipLine(); err != nil {
					return err
				}
			}
			continue
		}
		if cut || len(v.Bytes)+len(line) > maxBytes {
			v.Truncated = true
			if len(v.Bytes) == 0 {
				// The first emitted line is longer than the cap: emit what
				// fits rather than nothing at all.
				v.Bytes = append(v.Bytes, line...)
				v.Lines++
			} else {
				sc.reset(m)
			}
			break
		}
		v.Bytes = append(v.Bytes, line...)
		v.Lines++
	}
	v.Next = sc.cursor()
	return nil
}

// tailView implements ModeTail: the last lines lines, cut at a line boundary
// when the byte cap applies. The tail is collected in two passes over the
// (bounded) window: one recording line starts in a ring, one copying bytes.
func tailView(st store, v *View, blocks []blockMeta, begin, end Cursor, maxBytes, lines int) error {
	first := begin
	capped := retainedBytes(blocks) > maxBytes
	if capped {
		first = advanceBytes(blocks, begin, retainedBytes(blocks)-maxBytes)
		sc, err := newScanner(st, first)
		if err != nil {
			return err
		}
		prev, ok, err := byteBefore(st, blocks, first)
		if err != nil {
			return err
		}
		// Start at a whole line unless the window holds no newline at all.
		if ok && prev != '\n' {
			if after, found, err := sc.findNewline(maxBytes - 1); err != nil {
				return err
			} else if found {
				first = after
			}
		}
	}
	sc, err := newScanner(st, first)
	if err != nil {
		return err
	}
	ring := make([]scanMark, 0, min(lines, 1024))
	for {
		end, err := sc.eof()
		if err != nil {
			return err
		}
		if end {
			break
		}
		ring = append(ring, sc.mark())
		if err := sc.skipLine(); err != nil {
			return err
		}
		if len(ring) > lines {
			ring = ring[1:]
		}
	}
	if len(ring) == 0 {
		v.Next = end
		return nil
	}
	firstIdx := indexOfSeq(blocks, first.Seq)
	afterFirst := ring[0].bi > firstIdx || (ring[0].bi == firstIdx && ring[0].off > first.Offset)
	if capped || afterFirst {
		v.Truncated = true
	} else if st.evicted() {
		v.Dropped = true
	}
	sc.reset(ring[0])
	if v.Bytes, err = readRemaining(sc, maxBytes); err != nil {
		return err
	}
	v.Lines = countLines(v.Bytes)
	v.Next = end
	return nil
}

// readRemaining reads at most max bytes from the scanner.
func readRemaining(sc *scanner, max int) ([]byte, error) {
	out := make([]byte, 0, min(max, scanChunk))
	for !sc.atEnd() && len(out) < max {
		if err := sc.refill(); err != nil {
			return nil, err
		}
		if sc.atEnd() {
			break
		}
		rest := sc.buf[sc.pos:]
		if len(out)+len(rest) > max {
			rest = rest[:max-len(out)]
		}
		out = append(out, rest...)
		sc.pos += len(rest)
		sc.off += len(rest)
	}
	return out, nil
}

// advanceBytes returns the cursor limit bytes after start.
func advanceBytes(blocks []blockMeta, start Cursor, limit int) Cursor {
	for i, blk := range blocks {
		if blk.seq != start.Seq {
			continue
		}
		off := start.Offset + limit
		for off >= blk.size && i+1 < len(blocks) {
			off -= blk.size
			i++
			blk = blocks[i]
		}
		if off > blk.size {
			off = blk.size
		}
		return Cursor{Seq: blk.seq, Offset: off}
	}
	return start
}

// byteBefore returns the byte just before pos, which may lie in the previous
// block. ok is false when pos is the first retained byte.
func byteBefore(st store, blocks []blockMeta, pos Cursor) (b byte, ok bool, err error) {
	for i, blk := range blocks {
		if blk.seq != pos.Seq {
			continue
		}
		if pos.Offset > 0 {
			data, err := st.read(blk.seq, pos.Offset-1, 1)
			if err != nil {
				return 0, false, err
			}
			return data[0], true, nil
		}
		if i == 0 {
			return 0, false, nil
		}
		prev := blocks[i-1]
		data, err := st.read(prev.seq, prev.size-1, 1)
		if err != nil {
			return 0, false, err
		}
		return data[0], true, nil
	}
	return 0, false, nil
}

// markerReserve is the byte budget kept for the head_tail omission marker.
const markerReserve = 48

// headTailView implements ModeHeadTail: the first head lines, a marker with
// the number of omitted lines and the last tail lines. The tail wins when
// the byte cap is tight; the head gives up lines from its end first. When
// head and tail together cover every line the whole output is returned.
func headTailView(st store, v *View, blocks []blockMeta, begin, end Cursor, maxBytes, head, tail int) error {
	total, err := countStoreLines(st, begin)
	if err != nil {
		return err
	}
	if head+tail >= total {
		sc, err := newScanner(st, begin)
		if err != nil {
			return err
		}
		if err := collectLines(v, sc, maxBytes, nil, 0); err != nil {
			return err
		}
		v.Dropped = st.evicted()
		v.Next = end
		return nil
	}

	var tailBytes []byte
	tailLines := 0
	{
		tv := View{}
		if err := tailView(st, &tv, blocks, begin, end, maxBytes, tail); err != nil {
			return err
		}
		tailBytes = tv.Bytes
		tailLines = tv.Lines
	}

	budget := maxBytes - len(tailBytes) - markerReserve
	var headBytes []byte
	headLines := 0
	headCut := false
	if budget > 0 {
		sc, err := newScanner(st, begin)
		if err != nil {
			return err
		}
		hv := View{}
		if err := collectLines(&hv, sc, budget, nil, head); err != nil {
			return err
		}
		headBytes = hv.Bytes
		headLines = hv.Lines
		headCut = hv.Truncated
	}
	if headLines == 0 && tailLines == 0 {
		v.Next = end
		return nil
	}

	// The head gives up lines from its end until head, marker and tail fit.
	for len(headBytes)+len(tailBytes)+markerReserve > maxBytes && headLines > 0 {
		if headLines > 1 && headBytes[len(headBytes)-1] == '\n' {
			if i := bytes.LastIndexByte(headBytes[:len(headBytes)-1], '\n'); i >= 0 {
				headBytes = headBytes[:i+1]
				headLines--
				continue
			}
		}
		headBytes = nil
		headLines = 0
	}
	omitted := total - headLines - tailLines
	marker := ""
	if omitted > 0 {
		marker = fmt.Sprintf("… (%d lines omitted)\n", omitted)
		if len(headBytes) > 0 && headBytes[len(headBytes)-1] != '\n' {
			marker = "\n" + marker
		}
		if len(headBytes)+len(marker)+len(tailBytes) > maxBytes {
			marker = ""
		}
	}
	v.Bytes = append(append(append(make([]byte, 0, len(headBytes)+len(marker)+len(tailBytes)), headBytes...), marker...), tailBytes...)
	v.Lines = headLines + tailLines
	v.Truncated = omitted > 0 || headCut
	v.Dropped = st.evicted()
	v.Next = end
	return nil
}

// indexOfSeq returns the index of the block with the given sequence, or
// len(blocks) when there is none.
func indexOfSeq(blocks []blockMeta, seq uint64) int {
	for i, blk := range blocks {
		if blk.seq == seq {
			return i
		}
	}
	return len(blocks)
}

func countStoreLines(st store, begin Cursor) (int, error) {
	sc, err := newScanner(st, begin)
	if err != nil {
		return 0, err
	}
	return sc.countLines()
}
