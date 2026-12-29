package logsource

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strconv"
	"time"
)

const (
	// DefaultQueryEvents bounds a non-paginated query that does not ask for a
	// tail. A caller that needs more pages through the cursor explicitly.
	DefaultQueryEvents = 1000
	// DefaultQueryBytes bounds the serialized text retained for one result.
	DefaultQueryBytes = 8 << 20
	// MaxQueryBytes is the largest output budget a caller may request.
	MaxQueryBytes = 64 << 20
	// MaxQueryEvents bounds page and tail requests.
	MaxQueryEvents = 100000
	// MaxQueryContext bounds the number of context events around one match.
	MaxQueryContext = 1000

	queryWindowBytes = MaxRangeBytes
	queryWindowLines = 16384
	fallbackReadMax  = MaxQueryBytes
)

// QueryOptions controls one bounded, paged historical log query (Q63, Q75).
// Mode is "event" (default) or "line". Before/After win over Context when
// larger. Cursor counts matching items already delivered, not raw events:
// context items never consume a cursor position.
type QueryOptions struct {
	Mode      string
	Context   int
	Before    int
	After     int
	PageSize  int
	Cursor    uint64
	MaxEvents int
	MaxBytes  int
}

// QueryResult is one page of a historical query. Truncated is true whenever
// the result is incomplete for any reason: more matching items exist,
// the byte budget stopped a page, a tail retained only its last N matches,
// a fallback source exceeded its read limit, or a physical line was cut by
// the parser. HasMore is true only when a later page can continue from
// NextCursor.
type QueryResult struct {
	Events     []Event
	NextCursor uint64
	HasMore    bool
	Truncated  bool
}

// QueryReader combines opening, statting and bounded range reads. FileOpener
// and CommandOpener-backed readers used by the daemon satisfy it.
type QueryReader interface {
	Opener
	Stater
	ReadRange(context.Context, Source, int64, int) ([]byte, error)
}

type archiveQueryReader interface {
	ReadArchiveRange(context.Context, Source, int64, int) ([]byte, error)
}

// QueryLogs runs a bounded historical query over sources in order. File and
// rotated sources are read in fixed windows (compressed archives through
// ReadArchiveRange) so neither decompressed input nor output grows without
// bound. Other source kinds use Open with an explicit read cap. Cancellation
// and deadlines stop before the next window and propagate the context error.
func QueryLogs(ctx context.Context, reader QueryReader, sources []Source, filter Filter, opts QueryOptions) (QueryResult, error) {
	e, err := newQueryEngine(filter, opts)
	if err != nil {
		return QueryResult{}, err
	}
	for _, src := range sources {
		if err := ctx.Err(); err != nil {
			return QueryResult{}, err
		}
		if e.stopped {
			break
		}
		if err := e.scanSource(ctx, reader, src); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return QueryResult{}, ctxErr
			}
			return QueryResult{}, fmt.Errorf("logsource: query %s: %w", src.Name, err)
		}
		e.flushSource()
	}
	return e.result(), nil
}

type queryEngine struct {
	ctx      context.Context
	compiled *CompiledFilter
	opts     QueryOptions
	before   int
	after    int
	maxBytes int

	recent    []Event
	active    []*queryGroup
	out       []Event
	outBytes  int
	seen      map[string]bool
	delivered uint64
	hasMore   bool
	truncated bool
	stopped   bool

	nextSeq      uint64
	totalMatches uint64
	tailN        int
	pageMode     bool
	limit        int
	tailRing     []queryGroup
	tailNext     int

	legacyMax     int
	filterLast    int
	legacyCutHead bool
}

type queryGroup struct {
	events    []Event
	remaining int
	seq       uint64
}

func newQueryEngine(filter Filter, opts QueryOptions) (*queryEngine, error) {
	mode := opts.Mode
	if mode == "" {
		mode = "event"
	}
	if mode != "event" && mode != "line" {
		return nil, fmt.Errorf("logsource: invalid log query mode %q", opts.Mode)
	}
	if opts.Context < 0 || opts.Before < 0 || opts.After < 0 || opts.PageSize < 0 || opts.MaxEvents < 0 || opts.MaxBytes < 0 || filter.Last < 0 {
		return nil, fmt.Errorf("logsource: invalid log query limits")
	}
	if opts.PageSize > 0 && opts.MaxEvents > 0 {
		return nil, fmt.Errorf("logsource: max_events cannot be combined with page_size; use filter.last for a tail")
	}
	if opts.PageSize > MaxQueryEvents || opts.MaxEvents > MaxQueryEvents || filter.Last > MaxQueryEvents {
		return nil, fmt.Errorf("logsource: log query count limit exceeds %d", MaxQueryEvents)
	}
	maxBytes := opts.MaxBytes
	if maxBytes == 0 {
		maxBytes = DefaultQueryBytes
	}
	if maxBytes > MaxQueryBytes {
		return nil, fmt.Errorf("logsource: log query byte limit exceeds %d", MaxQueryBytes)
	}
	before := opts.Context
	if opts.Before > before {
		before = opts.Before
	}
	after := opts.Context
	if opts.After > after {
		after = opts.After
	}
	if before > MaxQueryContext || after > MaxQueryContext {
		return nil, fmt.Errorf("logsource: log query context exceeds %d", MaxQueryContext)
	}
	if filter.Now.IsZero() {
		filter.Now = time.Now()
	}
	compiled, err := CompileFilter(filter)
	if err != nil {
		return nil, fmt.Errorf("logsource: invalid log filter: %w", err)
	}
	opts.Mode = mode
	e := &queryEngine{compiled: compiled, opts: opts, before: before, after: after, maxBytes: maxBytes,
		seen: map[string]bool{}, filterLast: filter.Last, legacyMax: opts.MaxEvents}
	if opts.PageSize > 0 {
		e.pageMode = true
		e.limit = opts.PageSize
		if filter.Last > 0 {
			e.tailN = filter.Last
		}
	} else {
		e.tailN = filter.Last
		if opts.MaxEvents > 0 && (e.tailN == 0 || opts.MaxEvents < e.tailN) {
			e.tailN = opts.MaxEvents
		}
		if e.tailN == 0 {
			e.limit = DefaultQueryEvents
		}
	}
	e.legacyCutHead = opts.MaxEvents > 0 && (filter.Last == 0 || opts.MaxEvents < filter.Last)
	return e, nil
}

func (e *queryEngine) scanSource(ctx context.Context, reader QueryReader, src Source) error {
	e.ctx = ctx
	opts := src.ParseOptions()
	if opts.Source == "" {
		opts.Source = src.Name
	}
	if opts.Reference.IsZero() {
		opts.Reference = time.Now()
	}
	compressed := IsCompressedSource(src)
	fileLike := src.Kind == "" || src.Kind == "file" || src.Kind == "rotated"
	if fileLike && compressed {
		if ar, ok := reader.(archiveQueryReader); ok {
			return e.scanArchive(ctx, ar, src, opts)
		}
	}
	if fileLike && !compressed {
		return e.scanFile(ctx, reader, src, opts)
	}
	return e.scanOpened(ctx, reader, src, opts)
}

func (e *queryEngine) scanFile(ctx context.Context, reader QueryReader, src Source, opts ParseOptions) error {
	st, err := reader.Stat(ctx, src)
	if err != nil {
		return err
	}
	if st.Size < 0 {
		return fmt.Errorf("invalid source size")
	}
	return e.scanWindows(ctx, func(off int64) ([]byte, bool, error) {
		if off >= st.Size {
			return nil, true, nil
		}
		size := int(min(int64(queryWindowBytes), st.Size-off))
		data, err := reader.ReadRange(ctx, src, off, size)
		if err != nil {
			return nil, false, err
		}
		if len(data) != size {
			return nil, false, io.ErrUnexpectedEOF
		}
		return data, off+int64(size) >= st.Size, nil
	}, opts)
}

func (e *queryEngine) scanArchive(ctx context.Context, reader archiveQueryReader, src Source, opts ParseOptions) error {
	src.Compressed = true
	return e.scanWindows(ctx, func(off int64) ([]byte, bool, error) {
		data, err := reader.ReadArchiveRange(ctx, src, off, queryWindowBytes)
		if err != nil {
			return nil, false, err
		}
		if len(data) == 0 {
			return nil, true, nil
		}
		if len(data) < queryWindowBytes {
			return data, true, nil
		}
		// A full window may still be the exact end of the archive. Probe one
		// byte so a final event is never dropped by the rewind logic.
		probe, err := reader.ReadArchiveRange(ctx, src, off+int64(len(data)), 1)
		if err != nil {
			return nil, false, err
		}
		return data, len(probe) == 0, nil
	}, opts)
}

func (e *queryEngine) scanOpened(ctx context.Context, reader QueryReader, src Source, opts ParseOptions) error {
	rc, err := reader.Open(ctx, src)
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, fallbackReadMax+1))
	if err != nil {
		return err
	}
	cut := false
	if len(data) > fallbackReadMax {
		cut = true
		data = data[:fallbackReadMax]
		if i := bytes.LastIndexByte(data, '\n'); i >= 0 {
			data = data[:i+1]
		}
		e.truncated = true
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	opts.FirstLine = 1
	events, err := Parse(bytes.NewReader(data), opts)
	if err != nil {
		return err
	}
	if cut && len(events) > 0 {
		events[len(events)-1].Truncated = true
	}
	e.consume(ctx, src, events)
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

func (e *queryEngine) scanWindows(ctx context.Context, read func(int64) ([]byte, bool, error), opts ParseOptions) error {
	var off int64
	lineNo := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if e.stopped {
			return nil
		}
		data, eof, err := read(off)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(data) == 0 {
			return nil
		}
		end, count := queryLineEnd(data, queryWindowLines, eof)
		more := end < len(data) || !eof
		if count == 0 {
			if more {
				return fmt.Errorf("line exceeds read window of %d bytes", queryWindowBytes)
			}
			return nil
		}
		opts.FirstLine = lineNo + 1
		events, err := Parse(bytes.NewReader(data[:end]), opts)
		if err != nil {
			return err
		}
		advanceBytes, advanceLines := int64(end), count
		if more && len(events) > 0 {
			last := events[len(events)-1]
			if last.StartLine <= lineNo+1 {
				return fmt.Errorf("cannot advance across incomplete record at line %d", last.StartLine)
			}
			consumed := last.StartLine - (lineNo + 1)
			rewind := offsetAfterLines(data, consumed)
			if rewind <= 0 {
				return fmt.Errorf("cannot advance across incomplete record at line %d", last.StartLine)
			}
			events = events[:len(events)-1]
			advanceBytes, advanceLines = int64(rewind), consumed
		}
		e.consume(ctx, sourceFromParse(opts), events)
		off += advanceBytes
		lineNo += advanceLines
	}
}

func sourceFromParse(opts ParseOptions) Source {
	return Source{Name: opts.Source, Path: opts.File}
}

func (e *queryEngine) consume(ctx context.Context, src Source, events []Event) {
	for _, ev := range events {
		if e.stopped {
			return
		}
		if err := ctx.Err(); err != nil {
			return
		}
		if ev.Source == "" {
			ev.Source = src.Name
		}
		if e.opts.Mode == "line" {
			for _, line := range flattenLines(ev) {
				if e.stopped {
					return
				}
				e.addItem(line, e.compiled.Match(line))
			}
			continue
		}
		e.addItem(ev, e.compiled.Match(ev))
	}
}

func (e *queryEngine) addItem(item Event, match bool) {
	// Extend groups that are still collecting after-context.
	for i := 0; i < len(e.active); {
		g := e.active[i]
		g.events = append(g.events, item)
		g.remaining--
		if g.remaining <= 0 {
			copy(e.active[i:], e.active[i+1:])
			e.active[len(e.active)-1] = nil
			e.active = e.active[:len(e.active)-1]
			e.finalize(*g)
			continue
		}
		i++
	}
	if match {
		g := queryGroup{seq: e.nextSeq}
		e.nextSeq++
		e.totalMatches++
		if e.before > 0 && len(e.recent) > 0 {
			g.events = append(g.events, e.recent...)
		}
		g.events = append(g.events, item)
		g.remaining = e.after
		if g.remaining == 0 {
			e.finalize(g)
		} else {
			e.active = append(e.active, &g)
		}
	}
	if e.before > 0 {
		e.recent = append(e.recent, item)
		if len(e.recent) > e.before {
			n := copy(e.recent, e.recent[len(e.recent)-e.before:])
			for i := n; i < len(e.recent); i++ {
				e.recent[i] = Event{}
			}
			e.recent = e.recent[:n]
		}
	}
}

func (e *queryEngine) flushSource() {
	for _, g := range e.active {
		e.finalize(*g)
	}
	e.active = nil
	e.recent = nil
}

func (e *queryEngine) finalize(g queryGroup) {
	if e.stopped {
		return
	}
	if e.tailN > 0 {
		if len(e.tailRing) < e.tailN {
			e.tailRing = append(e.tailRing, g)
		} else {
			e.tailRing[e.tailNext] = g
			e.tailNext = (e.tailNext + 1) % e.tailN
		}
		return
	}
	if g.seq < e.opts.Cursor {
		return
	}
	if e.delivered >= uint64(e.limit) {
		e.hasMore = true
		e.stopped = true
		return
	}
	if e.outBytes+eventsBytes(g.events) > e.maxBytes && len(e.out) > 0 {
		e.hasMore = true
		e.truncated = true
		e.stopped = true
		return
	}
	e.appendEvents(g.events)
	e.delivered++
}

func (e *queryEngine) appendEvents(events []Event) {
	for _, ev := range events {
		if ev.Truncated {
			e.truncated = true
		}
		key := eventKey(ev)
		if e.seen[key] {
			continue
		}
		e.seen[key] = true
		e.out = append(e.out, ev)
		e.outBytes += eventBytes(ev)
	}
}

func (e *queryEngine) result() QueryResult {
	res := QueryResult{Events: e.out, Truncated: e.truncated || e.hasMore}
	if e.tailN == 0 {
		res.NextCursor = e.opts.Cursor + e.delivered
		res.HasMore = e.hasMore
		return res
	}
	ordered := e.orderedTail()
	start := e.opts.Cursor
	if start > uint64(len(ordered)) {
		start = uint64(len(ordered))
	}
	remaining := ordered[start:]
	limit := e.limit
	if !e.pageMode {
		limit = len(remaining)
	}
	e.out = nil
	e.seen = map[string]bool{}
	cutBytes := false
	delivered := 0
	for _, g := range remaining {
		if delivered >= limit {
			break
		}
		if e.outBytes+eventsBytes(g.events) > e.maxBytes && len(e.out) > 0 {
			cutBytes = true
			break
		}
		e.appendEvents(g.events)
		delivered++
	}
	res.Events = e.out
	res.NextCursor = start + uint64(delivered)
	res.HasMore = int(start)+delivered < len(ordered) || cutBytes
	res.Truncated = e.truncated || res.HasMore || cutBytes
	if e.legacyCutHead && e.totalMatches > uint64(e.legacyMax) {
		res.Truncated = true
	}
	return res
}

func (e *queryEngine) orderedTail() []queryGroup {
	if len(e.tailRing) < e.tailN {
		return e.tailRing
	}
	out := make([]queryGroup, 0, len(e.tailRing))
	out = append(out, e.tailRing[e.tailNext:]...)
	out = append(out, e.tailRing[:e.tailNext]...)
	return out
}

func flattenLines(ev Event) []Event {
	if len(ev.Lines) == 0 {
		return []Event{ev}
	}
	out := make([]Event, 0, len(ev.Lines))
	for _, entry := range ev.Lines {
		line := Event{
			ID:             eventID(entry.Source, entry.File, entry.Line, entry.Line, entry.Raw),
			Source:         entry.Source,
			File:           entry.File,
			Format:         ev.Format,
			StartLine:      entry.Line,
			EndLine:        entry.Line,
			Time:           entry.Time,
			TimeConfidence: entry.TimeConfidence,
			Level:          entry.Level,
			Message:        entry.Message,
			Raw:            entry.Raw,
			Fields:         entry.Fields,
			Lines:          []Entry{entry},
			Parsed:         entry.Parsed,
			Truncated:      ev.Truncated,
		}
		if line.Source == "" {
			line.Source = ev.Source
		}
		if line.Message == "" {
			line.Message = entry.Raw
		}
		if line.Level == "" {
			line.Level = levelFromText(entry.Raw)
		}
		out = append(out, line)
	}
	return out
}

// queryLineEnd returns the byte range holding at most maxLines complete lines.
// At EOF a final line without a trailing newline is included.
func queryLineEnd(data []byte, maxLines int, eof bool) (end, lines int) {
	for lines < maxLines {
		i := bytes.IndexByte(data[end:], '\n')
		if i < 0 {
			break
		}
		end += i + 1
		lines++
	}
	if eof && lines < maxLines && end < len(data) {
		end = len(data)
		lines++
	}
	return end, lines
}

func offsetAfterLines(data []byte, n int) int {
	off := 0
	for i := 0; i < n; i++ {
		j := bytes.IndexByte(data[off:], '\n')
		if j < 0 {
			return 0
		}
		off += j + 1
	}
	return off
}

func eventKey(ev Event) string {
	return ev.Source + "\x00" + ev.File + "\x00" + strconv.Itoa(ev.StartLine) + "-" + strconv.Itoa(ev.EndLine) + "\x00" + ev.Raw
}

func eventBytes(ev Event) int {
	n := len(ev.Raw) + len(ev.Message) + len(ev.Source) + len(ev.File)
	for _, entry := range ev.Lines {
		n += len(entry.Raw) + len(entry.Message)
	}
	return n
}

func eventsBytes(events []Event) int {
	n := 0
	for _, ev := range events {
		n += eventBytes(ev)
	}
	return n
}
