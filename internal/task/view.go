package task

import (
	"bytes"
	"regexp"
)

// Defaults and hard caps for output views (Q49, Q56).
const (
	// DefaultViewBytes is the MaxBytes used when a view does not set one.
	DefaultViewBytes = 64 << 10
	// MaxViewBytes is the largest MaxBytes a view may request; larger values
	// are clamped.
	MaxViewBytes = 1 << 20
	// DefaultViewLines is the number of lines used by head, tail and filter
	// views when Lines is not set.
	DefaultViewLines = 100
)

// View modes.
const (
	ViewHead      = "head"
	ViewTail      = "tail"
	ViewHeadTail  = "head_tail"
	ViewRange     = "range"
	ViewFilter    = "filter"
	ViewFull      = "full"
	ViewReference = "reference"
	ViewSince     = "since"
)

// ViewSpec selects a bounded view of a task's output. Every mode is bounded
// by MaxBytes; line modes additionally honour their line bounds. Results are
// cut at a line boundary when possible.
type ViewSpec struct {
	Mode string
	// Lines is the number of lines for head, tail and filter (filter: the
	// maximum number of matching lines; 0 = all matches).
	Lines int
	// LinesHead and LinesTail size a head_tail view. Zero falls back to
	// Lines, then to DefaultViewLines/2.
	LinesHead, LinesTail int
	// FromLine and ToLine bound a range view (1-based, inclusive). A zero
	// ToLine means "to the end".
	FromLine, ToLine int
	// Filter is a regular expression matched against each line (without
	// its newline).
	Filter string
	// Cursor returns the bytes appended after this stream position.
	Cursor uint64
	// MaxBytes is the hard cap of the returned bytes (default
	// DefaultViewBytes, at most MaxViewBytes).
	MaxBytes int
}

// View is one bounded slice of a task's output. It never carries completion
// information: a view of a running task only says what has been produced.
type View struct {
	Bytes      []byte
	NextCursor uint64
	// Truncated reports that retained output matching the request was not
	// returned because of the Lines, ToLine or MaxBytes bounds. For Mode
	// reference it reports that the task's buffer has dropped bytes.
	Truncated bool
	// Dropped reports that older output the request asked for had already
	// been evicted from the bounded buffer.
	Dropped bool
	// Total is the number of bytes ever produced by the task.
	Total int64
}

// viewSource is a snapshot of a task's ring taken under the engine lock.
type viewSource struct {
	data        []byte
	total       int64
	dropped     int64
	droppedN    int64
	headPartial bool
	running     bool
}

// validate checks the mode and values and returns the spec with defaults
// applied. Errors wrap ErrInvalidSpec.
func (s ViewSpec) validate() (ViewSpec, error) {
	switch s.Mode {
	case ViewHead, ViewTail, ViewHeadTail, ViewRange, ViewFilter, ViewFull, ViewReference, ViewSince:
	default:
		return s, coded(ErrInvalidSpec, "unknown view mode %q", s.Mode)
	}
	if s.MaxBytes <= 0 {
		s.MaxBytes = DefaultViewBytes
	}
	if s.MaxBytes > MaxViewBytes {
		s.MaxBytes = MaxViewBytes
	}
	if s.Lines < 0 {
		s.Lines = 0
	}
	if s.LinesHead < 0 {
		s.LinesHead = 0
	}
	if s.LinesTail < 0 {
		s.LinesTail = 0
	}
	if s.FromLine < 0 {
		s.FromLine = 0
	}
	if s.ToLine < 0 {
		s.ToLine = 0
	}
	if s.Mode == ViewFilter {
		if _, err := regexp.Compile(s.Filter); err != nil {
			return s, coded(ErrInvalidSpec, "invalid filter %q: %v", s.Filter, err)
		}
	}
	return s, nil
}

// line is a byte range [start, end) of viewSource.data. A line includes its
// trailing newline; the last line of a running task may lack one.
type line struct{ start, end int }

func splitLines(data []byte) []line {
	if len(data) == 0 {
		return nil
	}
	lines := make([]line, 0, 16)
	start := 0
	for i, b := range data {
		if b == '\n' {
			lines = append(lines, line{start, i + 1})
			start = i + 1
		}
	}
	if start < len(data) {
		lines = append(lines, line{start, len(data)})
	}
	return lines
}

// buildView renders spec over a ring snapshot.
func buildView(src viewSource, spec ViewSpec) View {
	v := View{Total: src.total}
	if spec.Mode == ViewReference {
		v.NextCursor = uint64(src.total)
		v.Truncated = src.dropped > 0
		v.Dropped = src.dropped > 0
		return v
	}
	if spec.Mode == ViewSince {
		return buildSince(src, spec, v)
	}
	lines := splitLines(src.data)
	// Absolute 1-based number of the oldest retained line.
	first := int(src.droppedN) + 1
	switch spec.Mode {
	case ViewHead:
		n := spec.Lines
		if n == 0 {
			n = DefaultViewLines
		}
		v.Bytes, v.Truncated = cutTail(src.data, lines[:min(n, len(lines))], spec.MaxBytes)
		v.Truncated = v.Truncated || len(lines) > n
		v.Dropped = src.dropped > 0
	case ViewTail:
		n := spec.Lines
		if n == 0 {
			n = DefaultViewLines
		}
		sel := lines[max(0, len(lines)-n):]
		v.Bytes, v.Truncated = cutHead(src.data, sel, spec.MaxBytes)
		v.Truncated = v.Truncated || len(lines) > n
		v.Dropped = src.dropped > 0 && len(lines) < n
	case ViewHeadTail:
		v.Bytes, v.Truncated, v.Dropped = buildHeadTail(src, lines, spec)
	case ViewRange:
		from := max(spec.FromLine, 1)
		to := spec.ToLine
		last := first + len(lines) - 1
		if to == 0 || to > last {
			to = last
		}
		sel := make([]line, 0, len(lines))
		for i, ln := range lines {
			n := first + i
			if n < from || n > to {
				continue
			}
			sel = append(sel, ln)
		}
		v.Bytes, v.Truncated = cutTail(src.data, sel, spec.MaxBytes)
		v.Truncated = v.Truncated || to < last
		v.Dropped = src.dropped > 0 && from <= first
	case ViewFilter:
		re := regexp.MustCompile(spec.Filter)
		sel := make([]line, 0, len(lines))
		for _, ln := range lines {
			if re.Match(src.data[ln.start : ln.end-newlineLen(src.data, ln)]) {
				sel = append(sel, ln)
			}
		}
		if spec.Lines > 0 && len(sel) > spec.Lines {
			sel = sel[:spec.Lines]
			v.Truncated = true
		}
		var cut bool
		v.Bytes, cut = cutTail(src.data, sel, spec.MaxBytes)
		v.Truncated = v.Truncated || cut
		v.Dropped = src.dropped > 0
	case ViewFull:
		v.Bytes, v.Truncated = cutTail(src.data, lines, spec.MaxBytes)
		v.Dropped = src.dropped > 0
	}
	v.NextCursor = uint64(src.total)
	return v
}

// newlineLen returns 1 when the line ends with its newline, else 0.
func newlineLen(data []byte, ln line) int {
	if ln.end > ln.start && data[ln.end-1] == '\n' {
		return 1
	}
	return 0
}

// buildSince returns the bytes after spec.Cursor, bounded by MaxBytes.
func buildSince(src viewSource, spec ViewSpec, v View) View {
	oldest := uint64(src.dropped)
	cursor := spec.Cursor
	if cursor < oldest {
		cursor = oldest
		v.Dropped = true
	}
	if cursor > uint64(src.total) {
		cursor = uint64(src.total)
	}
	start := int(cursor - oldest)
	end := len(src.data)
	if end-start > spec.MaxBytes {
		end = start + spec.MaxBytes
		v.Truncated = true
		// Back off to the previous line boundary when the cap lands
		// inside a line; a window without any newline is cut hard.
		if i := bytes.LastIndexByte(src.data[start:end], '\n'); i >= 0 {
			end = start + i + 1
		}
	}
	if end > start {
		v.Bytes = make([]byte, end-start)
		copy(v.Bytes, src.data[start:end])
		v.NextCursor = cursor + uint64(end-start)
	} else {
		v.NextCursor = uint64(src.total)
	}
	return v
}

// buildHeadTail renders the first LinesHead and the last LinesTail lines as
// one byte slice, merging them when they overlap or touch.
func buildHeadTail(src viewSource, lines []line, spec ViewSpec) (out []byte, truncated, dropped bool) {
	h, t := spec.LinesHead, spec.LinesTail
	if h == 0 && t == 0 {
		h, t = spec.Lines, spec.Lines
		if h == 0 {
			h, t = DefaultViewLines/2, DefaultViewLines/2
		}
	} else {
		if h == 0 {
			h = spec.Lines
		}
		if t == 0 {
			t = spec.Lines
		}
		if h == 0 {
			h = DefaultViewLines / 2
		}
		if t == 0 {
			t = DefaultViewLines / 2
		}
	}
	headEnd := min(h, len(lines))
	tailStart := max(0, len(lines)-t)
	if headEnd >= tailStart {
		// The parts overlap or touch: return the union, which is every
		// retained line.
		out, truncated = cutTail(src.data, lines, spec.MaxBytes)
		return out, truncated, src.dropped > 0
	}
	budget := spec.MaxBytes / 2
	if budget == 0 {
		budget = 1
	}
	out, _ = cutTail(src.data, lines[:headEnd], budget)
	rest := spec.MaxBytes - len(out)
	tailBytes, _ := cutHead(src.data, lines[tailStart:], rest)
	// The parts do not touch, so retained lines between them are omitted.
	out = append(out, tailBytes...)
	return out, true, src.dropped > 0
}

// cutTail returns the selected lines from the start until adding another
// line would exceed max. A first line longer than max is cut to max bytes.
// cut reports that selected lines were left out.
func cutTail(data []byte, sel []line, max int) (out []byte, cut bool) {
	for _, ln := range sel {
		n := ln.end - ln.start
		if len(out)+n > max {
			if len(out) == 0 && max > 0 {
				out = append(out, data[ln.start:ln.start+min(n, max)]...)
			}
			return out, true
		}
		out = append(out, data[ln.start:ln.end]...)
	}
	return out, false
}

// cutHead returns the selected lines from the end until adding another line
// would exceed max. A single line longer than max is cut to its last max
// bytes. cut reports that selected lines were left out.
func cutHead(data []byte, sel []line, max int) (out []byte, cut bool) {
	total := 0
	first := len(sel)
	for i := len(sel) - 1; i >= 0; i-- {
		n := sel[i].end - sel[i].start
		if total+n > max {
			if i == len(sel)-1 && max > 0 {
				// The newest line alone exceeds the budget: keep its tail.
				ln := sel[i]
				start := ln.end - min(n, max)
				out = append(out, data[start:ln.end]...)
				cut = true
				first = i + 1
			}
			break
		}
		total += n
		first = i
	}
	if first == len(sel) {
		return out, len(sel) > 0 || cut
	}
	if first > 0 {
		cut = true
	}
	out = append(out, data[sel[first].start:sel[len(sel)-1].end]...)
	return out, cut
}
