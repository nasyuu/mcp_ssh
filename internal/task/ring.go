package task

import "bytes"

var newline = []byte{'\n'}

// Ring is a bounded byte buffer that keeps the newest Capacity bytes of a
// stream. It is not safe for concurrent use; the engine guards each task's
// ring with the engine mutex.
//
// Every appended byte advances a stream position (Total) that callers use as
// a cursor; bytes evicted from the front are counted so that views can tell
// "nothing more" from "dropped".
type Ring struct {
	capacity int
	buf      []byte
	head     int // index of the oldest retained byte
	size     int
	total    int64
	dropped  int64
	droppedN int64 // '\n' bytes among the dropped bytes
	newlines int   // '\n' bytes currently retained
	// headPartial reports that the oldest retained byte is in the middle
	// of a line (the line's beginning was dropped).
	headPartial bool
}

// NewRing returns a ring retaining at most capacity bytes. A capacity below
// 1 retains nothing but still counts Total and Dropped.
func NewRing(capacity int) *Ring {
	if capacity < 0 {
		capacity = 0
	}
	return &Ring{capacity: capacity}
}

// Capacity returns the maximum number of retained bytes.
func (r *Ring) Capacity() int { return r.capacity }

// Len returns the number of currently retained bytes.
func (r *Ring) Len() int { return r.size }

// Total returns the number of bytes ever appended.
func (r *Ring) Total() int64 { return r.total }

// Dropped returns the number of bytes that were evicted from the front.
func (r *Ring) Dropped() int64 { return r.dropped }

// DroppedLines returns the number of complete lines that were evicted.
func (r *Ring) DroppedLines() int64 { return r.droppedN }

// HeadPartial reports whether the oldest retained byte starts inside a line.
func (r *Ring) HeadPartial() bool { return r.headPartial }

// Truncated reports whether any byte has been evicted.
func (r *Ring) Truncated() bool { return r.dropped > 0 }

// Append adds p to the end of the stream, evicting the oldest bytes when
// the capacity is exceeded.
func (r *Ring) Append(p []byte) {
	r.total += int64(len(p))
	if r.capacity == 0 {
		r.dropped += int64(len(p))
		r.droppedN += int64(countNewlines(p))
		if len(p) > 0 {
			r.headPartial = p[len(p)-1] != '\n'
		}
		return
	}
	if len(p) >= r.capacity {
		prefix := p[:len(p)-r.capacity]
		keep := p[len(p)-r.capacity:]
		r.droppedN += int64(r.newlines + countNewlines(prefix))
		r.dropped += int64(r.size + len(prefix))
		switch {
		case len(prefix) > 0:
			r.headPartial = prefix[len(prefix)-1] != '\n'
		case r.size > 0:
			r.headPartial = r.lastByte() != '\n'
		default:
			r.headPartial = false
		}
		if len(r.buf) == 0 {
			r.buf = make([]byte, r.capacity)
		}
		copy(r.buf, keep)
		r.head, r.size = 0, r.capacity
		r.newlines = countNewlines(keep)
		return
	}
	if len(r.buf) == 0 {
		r.buf = make([]byte, r.capacity)
	}
	if need := len(p) - (r.capacity - r.size); need > 0 {
		r.evict(need)
	}
	n := copy(r.buf[(r.head+r.size)%r.capacity:], p)
	copy(r.buf, p[n:])
	r.size += len(p)
	r.newlines += countNewlines(p)
}

// evict removes the oldest cut bytes (0 < cut < size).
func (r *Ring) evict(cut int) {
	start := r.head
	first := min(cut, r.capacity-start)
	seg1 := r.buf[start : start+first]
	evicted := countNewlines(seg1)
	last := seg1[len(seg1)-1]
	if rest := cut - first; rest > 0 {
		seg2 := r.buf[:rest]
		evicted += countNewlines(seg2)
		last = seg2[rest-1]
	}
	r.newlines -= evicted
	r.droppedN += int64(evicted)
	r.dropped += int64(cut)
	r.head = (start + cut) % r.capacity
	r.size -= cut
	r.headPartial = last != '\n'
}

// lastByte returns the newest retained byte; the caller ensures size > 0.
func (r *Ring) lastByte() byte {
	return r.buf[(r.head+r.size-1)%r.capacity]
}

// Bytes returns a copy of the retained bytes in stream order, or nil when
// nothing is retained.
func (r *Ring) Bytes() []byte {
	if r.size == 0 {
		return nil
	}
	out := make([]byte, r.size)
	n := copy(out, r.buf[r.head:])
	copy(out[n:], r.buf[:r.size-n])
	return out
}

// Since returns the bytes appended after stream position cursor. dropped
// reports that older bytes the caller asked for had already been evicted;
// next is the stream position just after the returned bytes, to be used as
// the next cursor.
func (r *Ring) Since(cursor uint64) (data []byte, next uint64, dropped bool) {
	total := uint64(r.total)
	oldest := uint64(r.dropped)
	if cursor < oldest {
		cursor = oldest
		dropped = true
	}
	if cursor > total {
		cursor = total
	}
	start := int(cursor - oldest)
	end := int(total - oldest)
	if end <= start {
		return nil, total, dropped
	}
	out := make([]byte, end-start)
	n := copy(out, r.buf[r.head+start:])
	copy(out[n:], r.buf[:end-start-n])
	return out, total, dropped
}

func countNewlines(b []byte) int { return bytes.Count(b, newline) }
