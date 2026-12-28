package output

import (
	"bytes"
	"sync"
	"time"
)

// DefaultBufferBytes is the retention bound used by NewBuffer for a
// non-positive maxBytes.
const DefaultBufferBytes = 8 << 20

// blockCap caps the size of a Buffer block. Blocks are closed at a newline
// once they reach this size so that a view over a large buffer only touches
// the blocks it needs and so that cursors stay meaningful after eviction.
const blockCap = 64 << 10

// reopenLimit is the largest partial line that a Buffer or Spool with a
// Redactor keeps unredacted in memory so that the next Append can redact the
// completed line as a whole; a secret split across two Append calls is then
// still matched. Longer partial lines are stored redacted on their own.
const reopenLimit = 4 << 10

// block is one retention unit of a Buffer.
type block struct {
	seq  uint64
	data []byte
	term bool
	at   time.Time
}

// Buffer is an in-memory, bounded, line-oriented store for output. Data is
// split into blocks at newline boundaries; the blocks form a ring from which
// the oldest are dropped once Len would exceed maxBytes. Append returns a
// Cursor and View reads by cursor, line number or pattern, which is what the
// tail, head_tail, range, filter and since modes (Q49, Q56) need.
//
// When a Redactor is configured the stored data is always redacted (Q35).
// Complete lines are redacted as a whole. A partial line is redacted on its
// own for storage but also kept, unredacted, in memory (up to reopenLimit
// bytes) so that the next Append redacts the completed line as a whole and
// replaces the stored copy; a since view may therefore show a partial line
// again once it completes. A since cursor returned by an earlier Append may
// become invalid once its block is dropped, which a View reports as Dropped
// rather than as an error.
//
// A Buffer is safe for concurrent use.
type Buffer struct {
	mu       sync.Mutex
	maxBytes int
	redactor Redactor
	blocks   []block
	total    int64
	nextSeq  uint64
	evicted  bool
	started  time.Time
	last     time.Time
	pending  []byte // unredacted tail of an incomplete line, when redacting
	pendingN int    // bytes of the redacted copy of pending stored in the open block
}

// NewBuffer returns a Buffer retaining at most maxBytes bytes of output.
// A non-positive maxBytes selects DefaultBufferBytes. The redactor may be
// nil.
func NewBuffer(maxBytes int, redactor Redactor) *Buffer {
	if maxBytes <= 0 {
		maxBytes = DefaultBufferBytes
	}
	return &Buffer{maxBytes: maxBytes, redactor: redactor, nextSeq: 1}
}

// Append stores p and returns the cursor just after it. The bytes are split
// at newline boundaries; a trailing partial line stays in an open block that
// later Append calls complete. Appending nothing returns the current end
// cursor. The returned cursor is valid until the block it points into is
// dropped or rewritten. p is not retained.
func (b *Buffer) Append(p []byte) Cursor {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.total += int64(len(p))
	if len(p) == 0 {
		return b.end()
	}
	now := time.Now()
	if b.started.IsZero() {
		b.started = now
	}
	b.last = now

	if b.redactor == nil {
		b.store(p)
		b.evict()
		return b.end()
	}
	b.redactAndStore(p)
	b.evict()
	return b.end()
}

// redactAndStore redacts p together with the pending partial line and stores
// the result. Complete lines are redacted as a whole. The new partial line,
// if any, is redacted on its own for storage and kept unredacted for the
// next call.
func (b *Buffer) redactAndStore(p []byte) {
	data := p
	if len(b.pending) > 0 {
		data = make([]byte, 0, len(b.pending)+len(p))
		data = append(data, b.pending...)
		data = append(data, p...)
		// Drop the redacted copy of the partial line stored last time.
		if ob := b.openBlock(); ob != nil && b.pendingN > 0 {
			ob.data = ob.data[:len(ob.data)-b.pendingN]
		}
		b.pending, b.pendingN = nil, 0
	}
	if i := bytes.LastIndexByte(data, '\n'); i >= 0 {
		b.store(b.redactor.Redact(data[:i+1]))
		data = data[i+1:]
	}
	switch {
	case len(data) == 0:
	case len(data) > reopenLimit:
		// Too long to be re-scanned later: it is final as stored.
		b.store(b.redactor.Redact(data))
	default:
		r := b.redactor.Redact(data)
		b.pending = append([]byte(nil), data...)
		b.pendingN = len(r)
		b.store(r)
	}
}

// store appends q to the blocks, split at newline boundaries. A block that
// reaches blockCap at a newline is closed so that the next line starts a
// new block.
func (b *Buffer) store(q []byte) {
	for len(q) > 0 {
		ob := b.openBlockCreate()
		seg := q
		if i := bytes.IndexByte(q, '\n'); i >= 0 {
			seg = q[:i+1]
			q = q[i+1:]
		} else {
			q = nil
		}
		ob.data = append(ob.data, seg...)
		if len(ob.data) >= blockCap && seg[len(seg)-1] == '\n' {
			ob.term = true
		}
	}
}

// openBlock returns the open (unterminated) block, or nil.
func (b *Buffer) openBlock() *block {
	if n := len(b.blocks); n > 0 && !b.blocks[n-1].term {
		return &b.blocks[n-1]
	}
	return nil
}

// openBlockCreate returns the open block, creating one when needed.
func (b *Buffer) openBlockCreate() *block {
	if ob := b.openBlock(); ob != nil {
		return ob
	}
	b.blocks = append(b.blocks, block{seq: b.nextSeq, at: b.last})
	b.nextSeq++
	return &b.blocks[len(b.blocks)-1]
}

// evict drops the oldest blocks until the retained size fits, trimming the
// last remaining block when a single line is larger than the whole bound.
func (b *Buffer) evict() {
	size := 0
	for _, blk := range b.blocks {
		size += len(blk.data)
	}
	for len(b.blocks) > 1 && size > b.maxBytes {
		size -= len(b.blocks[0].data)
		b.blocks[0].data = nil
		b.blocks = b.blocks[1:]
		b.evicted = true
	}
	if size <= b.maxBytes {
		return
	}
	// A single block (one huge line) still exceeds the bound: keep only its
	// tail under a fresh sequence so cursors into the dropped part are
	// reported as dropped instead of silently pointing elsewhere.
	blk := b.blocks[0]
	keep := len(blk.data) - b.maxBytes
	trimmed := make([]byte, b.maxBytes)
	copy(trimmed, blk.data[keep:])
	b.blocks[0] = block{seq: b.nextSeq, data: trimmed, term: blk.term, at: blk.at}
	b.nextSeq++
	b.evicted = true
}

// end returns the cursor at the end of the stream.
func (b *Buffer) end() Cursor {
	if n := len(b.blocks); n > 0 {
		last := b.blocks[n-1]
		return Cursor{Seq: last.seq, Offset: len(last.data)}
	}
	return Cursor{Seq: b.nextSeq, Offset: 0}
}

// Len returns the number of bytes retained.
func (b *Buffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, blk := range b.blocks {
		n += len(blk.data)
	}
	return n
}

// Total returns the number of bytes appended so far, including dropped
// data and measured before redaction.
func (b *Buffer) Total() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total
}

// Lines returns the number of lines retained; a trailing partial line
// counts as one.
func (b *Buffer) Lines() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, blk := range b.blocks {
		n += bytes.Count(blk.data, []byte{'\n'})
	}
	if last := len(b.blocks) - 1; last >= 0 {
		if data := b.blocks[last].data; len(data) > 0 && data[len(data)-1] != '\n' {
			n++
		}
	}
	return n
}

// Bytes returns a copy of everything retained, as stored (that is, already
// redacted when a Redactor is configured).
func (b *Buffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	size := 0
	for _, blk := range b.blocks {
		size += len(blk.data)
	}
	out := make([]byte, 0, size)
	for _, blk := range b.blocks {
		out = append(out, blk.data...)
	}
	return out
}

// View returns the part of the output selected by spec. See ViewSpec for the
// modes and the bounds. The buffer is locked while the view is built, so a
// view never observes a half-appended line.
func (b *Buffer) View(spec ViewSpec) (View, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return viewStore(&bufferStore{b}, spec, b.redactor)
}

// bufferStore adapts a locked Buffer to the store interface.
type bufferStore struct {
	b *Buffer
}

func (s *bufferStore) blocks() []blockMeta {
	out := make([]blockMeta, len(s.b.blocks))
	for i, blk := range s.b.blocks {
		out[i] = blockMeta{seq: blk.seq, size: len(blk.data)}
	}
	return out
}

func (s *bufferStore) newest() uint64 { return s.b.nextSeq }

func (s *bufferStore) total() int64 { return s.b.total }

func (s *bufferStore) evicted() bool { return s.b.evicted }

func (s *bufferStore) read(seq uint64, off, n int) ([]byte, error) {
	for i := range s.b.blocks {
		if s.b.blocks[i].seq != seq {
			continue
		}
		data := s.b.blocks[i].data
		if off > len(data) {
			return nil, nil
		}
		end := min(off+n, len(data))
		return data[off:end], nil
	}
	return nil, nil
}

func (s *bufferStore) readDone() error { return nil }

func (s *bufferStore) times() (time.Time, time.Time) { return s.b.started, s.b.last }
