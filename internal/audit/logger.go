package audit

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// classState is the chain state of one retention class.
type classState struct {
	class    Class
	seq      int64    // number of the last record written
	prev     string   // hash of the last record written
	files    []string // record files in ascending order; the last one is active
	size     int64    // bytes in the active file
	lastFile int64    // number of the newest file, even after older ones were deleted
}

// active returns the path of the active file, or "" before the first one
// exists.
func (c *classState) active() string {
	if len(c.files) == 0 {
		return ""
	}
	return c.files[len(c.files)-1]
}

// Logger writes audit records. It is safe for concurrent use.
type Logger struct {
	mu      sync.Mutex
	opts    Options
	log     *slog.Logger
	now     func() time.Time
	free    func(string) int64
	classes map[Class]*classState
	health  Health
	closed  bool
}

// Open creates the directory, scans the existing files, verifies the chains
// when Options.VerifyOnOpen is set, applies the retention policy and opens
// the active file of every class for appending.
func Open(opts Options) (*Logger, error) {
	if opts.Redact == nil {
		return nil, fmt.Errorf("%w: Options.Redact must redact free text before records are stored", ErrNoRedaction)
	}
	if opts.Dir == "" {
		return nil, errors.New("audit: Options.Dir is required")
	}
	if opts.MaxSizeBytes <= 0 {
		opts.MaxSizeBytes = DefaultMaxSizeBytes
	}
	if opts.MinFreeBytes <= 0 {
		opts.MinFreeBytes = DefaultMinFreeBytes
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if err := os.MkdirAll(opts.Dir, dirPerm); err != nil {
		return nil, fmt.Errorf("audit: create audit directory %s: %w", opts.Dir, err)
	}
	_ = os.Chmod(opts.Dir, dirPerm)
	if info, err := os.Stat(opts.Dir); err != nil {
		return nil, fmt.Errorf("audit: inspect audit directory %s: %w", opts.Dir, err)
	} else if !info.IsDir() {
		return nil, fmt.Errorf("audit: %s is not a directory", opts.Dir)
	}

	l := &Logger{
		opts:    opts,
		log:     opts.Logger,
		now:     opts.Now,
		free:    freeBytes,
		classes: make(map[Class]*classState, 2),
	}
	for _, class := range []Class{ClassOps, ClassSecurity} {
		if err := l.openClass(class); err != nil {
			return nil, err
		}
	}
	l.health = Health{
		Healthy:   true,
		FreeBytes: l.free(opts.Dir),
	}
	return l, nil
}

// openClass scans one class, continues its chain, applies retention and
// makes sure the active file exists.
func (l *Logger) openClass(class Class) error {
	c := &classState{class: class, files: scanFiles(l.opts.Dir, class)}
	for _, path := range c.files {
		if n, ok := fileNumber(filepath.Base(path), class); ok && n > c.lastFile {
			c.lastFile = n
		}
	}
	if l.opts.VerifyOnOpen {
		if _, err := l.verifyFiles(context.Background(), c.files, true); err != nil {
			return fmt.Errorf("audit: %s chain in %s: %w", class, l.opts.Dir, err)
		}
	}
	seq, prev, err := l.tail(c.files)
	if err != nil {
		return fmt.Errorf("audit: %s chain in %s: %w", class, l.opts.Dir, err)
	}
	c.seq, c.prev = seq, prev
	l.classes[class] = c
	l.sweep(c, l.now())

	now := l.now()
	if len(c.files) == 0 {
		if err := l.startFile(c, now); err != nil {
			return fmt.Errorf("audit: create %s: %w", class, err)
		}
	} else if info, err := os.Stat(c.active()); err != nil {
		return fmt.Errorf("audit: inspect %s: %w", c.active(), err)
	} else {
		c.size = info.Size()
	}
	return nil
}

// Log appends one record to the class's active file as a single JSON line
// linked to the previous record by a hash chain (see the package
// documentation). The record is redacted with Options.Redact before it is
// encoded; class, action, decision, result, risk and the identifier fields
// are stored verbatim.
//
// When the store cannot write, or the free space of the audit filesystem
// falls below Options.MinFreeBytes, Log returns an error wrapping
// [ErrDegraded], the chain does not advance and the caller must treat
// high-risk operations as blocked. The logger retries on every call and
// recovers by itself once a write succeeds. Log returns [ErrClosed] after
// Close and the context's error when ctx is done.
func (l *Logger) Log(ctx context.Context, rec Record) error {
	rec, err := rec.normalize()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("audit: log %s cancelled: %w", rec.Action, err)
	}
	at := rec.Time
	if at.IsZero() {
		at = l.now()
	}
	rec = l.redact(rec)
	canonical, err := encodeRecord(rec, at)
	if err != nil {
		return fmt.Errorf("audit: encode record %s: %w", rec.Action, err)
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return fmt.Errorf("%w: cannot log %s", ErrClosed, rec.Action)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("audit: log %s cancelled: %w", rec.Action, err)
	}
	return l.write(ctx, l.classes[rec.Class], canonical)
}

// write appends the next record of the class. The caller holds l.mu.
func (l *Logger) write(ctx context.Context, c *classState, canonical []byte) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("audit: write %s record cancelled: %w", c.class, err)
	}
	free := l.free(l.opts.Dir)
	if free >= 0 && free < l.opts.MinFreeBytes {
		return l.degrade(c, free, fmt.Errorf("audit: %d free bytes on %s are below the %d byte minimum", free, l.opts.Dir, l.opts.MinFreeBytes))
	}
	seq := c.seq + 1
	hash := recordHash(c.prev, seq, canonical)
	line := append(assembleLine(seq, c.prev, hash, canonical), '\n')
	path := c.active()
	if err := appendFile(path, line); err != nil {
		return l.degrade(c, free, fmt.Errorf("audit: write %s record %d to %s: %w", c.class, seq, path, err))
	}
	c.seq, c.prev = seq, hash
	c.size += int64(len(line))
	l.health = Health{
		Healthy:     true,
		LastError:   l.health.LastError,
		LastWriteAt: time.Now(),
		FreeBytes:   free,
	}
	if c.size > l.opts.MaxSizeBytes {
		// The record is durable, so a failed rotation does not degrade the
		// store; the next write retries it from the same oversized file.
		if err := l.rotate(c, l.now()); err != nil {
			l.log.Warn("audit rotation failed", "class", string(c.class), "err", err.Error())
			l.health.LastError = err.Error()
		}
	}
	return nil
}

// degrade records a failed write and returns the error the caller receives.
func (l *Logger) degrade(c *classState, free int64, cause error) error {
	if free < 0 {
		free = l.free(l.opts.Dir)
	}
	h := l.health
	h.Healthy = false
	h.ConsecutiveFailures++
	h.LastError = cause.Error()
	h.FreeBytes = free
	if h.DegradedSince.IsZero() {
		h.DegradedSince = time.Now()
	}
	l.health = h
	if h.ConsecutiveFailures == 1 {
		l.log.Warn("audit store degraded", "class", string(c.class), "free_bytes", free, "err", cause.Error())
	}
	return fmt.Errorf("%w: %w", ErrDegraded, cause)
}

// Health returns a snapshot of the store state.
func (l *Logger) Health() Health {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.health
}

// Verify re-reads all files of the class in order and recomputes every
// hash. It returns the number of records and, when a record's hash or chain
// link does not match or a line is not a valid record, a [*TamperError]
// wrapping [ErrTampered].
func (l *Logger) Verify(ctx context.Context, class Class) (int, error) {
	if class != ClassOps && class != ClassSecurity {
		return 0, fmt.Errorf("%w: unknown class %q", ErrInvalidRecord, string(class))
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.verifyFiles(ctx, scanFiles(l.opts.Dir, class), false)
}

// verifyFiles checks the records of the files in order. The caller holds
// l.mu so that no record is being appended while the files are read. When
// tolerateTail is set, a partial last line of the last file is skipped: it
// is the debris of an interrupted write, which tail then isolates.
func (l *Logger) verifyFiles(ctx context.Context, files []string, tolerateTail bool) (int, error) {
	var count int
	var wantSeq int64
	var wantPrev string
	for i, path := range files {
		if err := ctx.Err(); err != nil {
			return count, fmt.Errorf("audit: verify cancelled: %w", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return count, fmt.Errorf("audit: read %s: %w", path, err)
		}
		lines := splitLines(data)
		if tolerateTail && i == len(files)-1 && len(data) > 0 && data[len(data)-1] != '\n' {
			lines = lines[:len(lines)-1]
		}
		for i, raw := range lines {
			seq, hash, err := checkLine(raw, wantSeq, wantPrev)
			if err != nil {
				return count, &TamperError{Seq: seq, File: filepath.Base(path), Line: i + 1, Reason: err.Error()}
			}
			wantSeq, wantPrev = seq, hash
			count++
		}
	}
	return count, nil
}

// Rotate closes the active file of every class and starts a new one that
// continues the chain. A class whose active file is empty is left alone.
// Expired rotated files are removed afterwards.
func (l *Logger) Rotate() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return fmt.Errorf("%w: cannot rotate", ErrClosed)
	}
	var first error
	for _, class := range []Class{ClassOps, ClassSecurity} {
		if err := l.rotate(l.classes[class], l.now()); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// rotate starts the next file of a non-empty active file and sweeps expired
// rotated files. The caller holds l.mu.
func (l *Logger) rotate(c *classState, now time.Time) error {
	if c.size == 0 {
		return nil
	}
	if err := l.startFile(c, now); err != nil {
		return fmt.Errorf("audit: rotate %s: %w", c.class, err)
	}
	l.sweep(c, now)
	return nil
}

// startFile creates the next file of the class and makes it active.
func (l *Logger) startFile(c *classState, now time.Time) error {
	number := c.lastFile + 1
	next := filepath.Join(l.opts.Dir, fmt.Sprintf("%s-%s-%d.jsonl", c.class, now.Format("20060102"), number))
	f, err := os.OpenFile(next, os.O_WRONLY|os.O_CREATE|os.O_EXCL, filePerm)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	c.lastFile = number
	c.files = append(c.files, next)
	c.size = 0
	return nil
}

// sweep deletes rotated files older than the retention of the class. The
// active file is never deleted. The caller holds l.mu.
func (l *Logger) sweep(c *classState, now time.Time) {
	maxAge := l.opts.maxAge(c.class)
	for len(c.files) > 1 {
		path := c.files[0]
		info, err := os.Stat(path)
		if errors.Is(err, fs.ErrNotExist) {
			c.files = c.files[1:]
			continue
		}
		if err != nil || now.Sub(info.ModTime()) <= maxAge {
			return
		}
		if err := os.Remove(path); err != nil {
			l.log.Warn("audit retention could not delete a file", "file", path, "err", err.Error())
			return
		}
		c.files = c.files[1:]
	}
}

// Close stops the logger. Log and Rotate return [ErrClosed] afterwards;
// Verify and Export keep working. Close is idempotent.
func (l *Logger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	return nil
}

// redact applies the hook to every free-text field of the record. Codes
// and identifiers are returned unchanged.
func (l *Logger) redact(r Record) Record {
	text := func(s string) string {
		if s == "" {
			return s
		}
		return l.opts.Redact(s)
	}
	r.Target = text(r.Target)
	r.RemoteUser = text(r.RemoteUser)
	r.Reason = text(r.Reason)
	r.Actor.OSUser = text(r.Actor.OSUser)
	if r.Detail != nil {
		detail := make(map[string]string, len(r.Detail))
		for k, v := range r.Detail {
			detail[text(k)] = text(v)
		}
		r.Detail = detail
	}
	return r
}

// tail returns the number and hash of the last complete record of the
// files. A crash can leave a partial last line; it is completed with a
// newline so that the next record cannot be merged into it. The caller
// holds l.mu.
func (l *Logger) tail(files []string) (int64, string, error) {
	for i := len(files) - 1; i >= 0; i-- {
		data, err := os.ReadFile(files[i])
		if err != nil {
			return 0, "", fmt.Errorf("audit: read %s: %w", files[i], err)
		}
		if len(data) > 0 && data[len(data)-1] != '\n' {
			l.log.Warn("audit file ends with a partial record; isolating it", "file", files[i])
			if err := appendFile(files[i], []byte{'\n'}); err != nil {
				return 0, "", fmt.Errorf("audit: isolate partial record in %s: %w", files[i], err)
			}
		}
		lines := splitLines(data)
		for j := len(lines) - 1; j >= 0; j-- {
			var head struct {
				Seq  int64  `json:"seq"`
				Hash string `json:"hash"`
			}
			if json.Unmarshal(lines[j], &head) == nil && head.Seq > 0 && len(head.Hash) == sha256.Size*2 {
				return head.Seq, head.Hash, nil
			}
		}
	}
	return 0, "", nil
}

// encodeRecord returns the canonical JSON of the record fields: keys sorted
// at every level, detail keys sorted, every field present.
func encodeRecord(r Record, at time.Time) ([]byte, error) {
	detail := r.Detail
	if detail == nil {
		detail = map[string]string{}
	}
	return json.Marshal(map[string]any{
		"time":   at,
		"class":  string(r.Class),
		"actor":  map[string]any{"client_id": r.Actor.ClientID, "client_kind": r.Actor.ClientKind, "os_user": r.Actor.OSUser, "uid": r.Actor.UID},
		"action": r.Action, "target": r.Target, "remote_user": r.RemoteUser,
		"decision": r.Decision, "reason": r.Reason, "result": r.Result, "risk": r.Risk,
		"approval_id": r.ApprovalID, "correlation_id": r.CorrelationID, "request_id": r.RequestID,
		"session_id": r.SessionID, "task_id": r.TaskID, "duration_ms": r.DurationMS,
		"detail": detail,
	})
}

// recordHash returns the hex hash that links a record to its predecessor.
func recordHash(prev string, seq int64, canonical []byte) string {
	sum := sha256.Sum256([]byte(prev + strconv.FormatInt(seq, 10) + string(canonical)))
	return hex.EncodeToString(sum[:])
}

// assembleLine builds the stored line of a record from its canonical fields.
func assembleLine(seq int64, prev, hash string, canonical []byte) []byte {
	line := make([]byte, 0, len(canonical)+len(prev)+len(hash)+48)
	line = append(line, `{"seq":`...)
	line = strconv.AppendInt(line, seq, 10)
	line = append(line, `,"prev":"`...)
	line = append(line, prev...)
	line = append(line, `","hash":"`...)
	line = append(line, hash...)
	line = append(line, `",`...)
	line = append(line, canonical[1:]...) // canonical starts with '{' and ends with '}'
	return line
}

// checkLine validates one stored line against the chain. wantSeq is the
// number of the previous surviving record (0 for the first one) and
// wantPrev its hash. The record's number and hash are returned even when
// the check fails, so that the failure can be reported.
func checkLine(line []byte, wantSeq int64, wantPrev string) (int64, string, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(line, &raw); err != nil || raw == nil {
		return 0, "", errors.New("line is not a JSON record")
	}
	var seq int64
	var prev, hash string
	if err := json.Unmarshal(raw["seq"], &seq); err != nil {
		return 0, "", errors.New("seq is missing or not a number")
	}
	if err := json.Unmarshal(raw["prev"], &prev); err != nil {
		return seq, "", errors.New("prev is missing or not a string")
	}
	if err := json.Unmarshal(raw["hash"], &hash); err != nil {
		return seq, "", errors.New("hash is missing or not a string")
	}
	canonical, err := canonicalFields(raw)
	if err != nil {
		return seq, hash, err
	}
	if want := recordHash(prev, seq, canonical); want != hash {
		return seq, hash, errors.New("hash does not match the record content")
	}
	switch {
	case wantSeq != 0 && seq != wantSeq+1:
		return seq, hash, fmt.Errorf("record %d follows record %d", seq, wantSeq)
	case wantSeq != 0 && prev != wantPrev:
		return seq, hash, errors.New("prev does not link to the previous record")
	case wantSeq == 0 && seq == 1 && prev != "":
		return seq, hash, errors.New("first record has a prev link")
	}
	return seq, hash, nil
}

// canonicalFields strips the chain fields and re-encodes the record fields
// with keys sorted at every level.
func canonicalFields(raw map[string]json.RawMessage) ([]byte, error) {
	for _, k := range []string{"seq", "prev", "hash"} {
		delete(raw, k)
	}
	compact, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("record fields cannot be encoded: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(compact))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("record fields cannot be decoded: %w", err)
	}
	return json.Marshal(v)
}

// stored is a record as read back from a file.
type stored struct {
	Seq           int64             `json:"seq"`
	Prev          string            `json:"prev"`
	Hash          string            `json:"hash"`
	Time          time.Time         `json:"time"`
	Class         Class             `json:"class"`
	Actor         Actor             `json:"actor"`
	Action        string            `json:"action"`
	Target        string            `json:"target"`
	RemoteUser    string            `json:"remote_user"`
	Decision      string            `json:"decision"`
	Reason        string            `json:"reason"`
	Result        string            `json:"result"`
	Risk          string            `json:"risk"`
	ApprovalID    string            `json:"approval_id"`
	CorrelationID string            `json:"correlation_id"`
	RequestID     string            `json:"request_id"`
	SessionID     string            `json:"session_id"`
	TaskID        string            `json:"task_id"`
	DurationMS    int64             `json:"duration_ms"`
	Detail        map[string]string `json:"detail"`
}

func (s stored) record() Record {
	return Record{
		Time: s.Time, Class: s.Class, Actor: s.Actor, Action: s.Action, Target: s.Target,
		RemoteUser: s.RemoteUser, Decision: s.Decision, Reason: s.Reason, Result: s.Result,
		Risk: s.Risk, ApprovalID: s.ApprovalID, CorrelationID: s.CorrelationID, RequestID: s.RequestID,
		SessionID: s.SessionID, TaskID: s.TaskID, DurationMS: s.DurationMS, Detail: s.Detail,
	}
}

// collect reads the records matching the filter in chronological order.
// The caller holds l.mu.
func (l *Logger) collect(ctx context.Context, f Filter) ([]stored, error) {
	classes := []Class{ClassOps, ClassSecurity}
	if f.Class != "" {
		classes = []Class{f.Class}
	}
	var out []stored
	for _, class := range classes {
		for _, path := range scanFiles(l.opts.Dir, class) {
			if err := ctx.Err(); err != nil {
				return nil, fmt.Errorf("audit: export cancelled: %w", err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("audit: read %s: %w", path, err)
			}
			for _, line := range splitLines(data) {
				var s stored
				if err := json.Unmarshal(line, &s); err != nil {
					return nil, &TamperError{File: filepath.Base(path), Reason: "line is not a JSON record: " + err.Error()}
				}
				if f.matches(s) {
					out = append(out, s)
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Time.Equal(out[j].Time) {
			return out[i].Time.Before(out[j].Time)
		}
		if out[i].Class != out[j].Class {
			return out[i].Class < out[j].Class
		}
		return out[i].Seq < out[j].Seq
	})
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

func (f Filter) matches(s stored) bool {
	if f.Action != "" && s.Action != f.Action {
		return false
	}
	if f.ClientID != "" && s.Actor.ClientID != f.ClientID {
		return false
	}
	if !f.Since.IsZero() && s.Time.Before(f.Since) {
		return false
	}
	if !f.Until.IsZero() && !s.Time.Before(f.Until) {
		return false
	}
	return true
}

// Export writes the records matching the filter in chronological order.
// JSON is one object per line including the chain fields; CSV and Markdown
// never include the chain fields. Records pass through Options.Redact again
// before they are written to w.
func (l *Logger) Export(ctx context.Context, w io.Writer, format Format, f Filter) error {
	switch format {
	case FormatJSON, FormatCSV, FormatMarkdown:
	default:
		return fmt.Errorf("%w: %q", ErrInvalidFormat, string(format))
	}

	// Collect under the lock so no record is being appended, then write
	// without holding it: a slow writer must not stall Log.
	l.mu.Lock()
	rows, err := l.collect(ctx, f)
	l.mu.Unlock()
	if err != nil {
		return err
	}
	for i := range rows {
		rows[i] = l.redactStored(rows[i])
	}
	switch format {
	case FormatJSON:
		return exportJSON(w, rows)
	case FormatCSV:
		return exportCSV(w, rows)
	default:
		return exportMarkdown(w, rows)
	}
}

// redactStored applies the hook again to the free text of a stored record.
func (l *Logger) redactStored(s stored) stored {
	r := l.redact(s.record())
	s.Target, s.RemoteUser, s.Reason, s.Actor, s.Detail = r.Target, r.RemoteUser, r.Reason, r.Actor, r.Detail
	return s
}

func exportJSON(w io.Writer, rows []stored) error {
	for _, s := range rows {
		canonical, err := encodeRecord(s.record(), s.Time)
		if err != nil {
			return fmt.Errorf("audit: encode record %d: %w", s.Seq, err)
		}
		if _, err := w.Write(append(assembleLine(s.Seq, s.Prev, s.Hash, canonical), '\n')); err != nil {
			return fmt.Errorf("audit: export: %w", err)
		}
	}
	return nil
}

// exportColumns is the fixed column order of the CSV and Markdown exports.
var exportColumns = []string{
	"seq", "time", "class", "client_id", "client_kind", "os_user", "uid", "action",
	"target", "remote_user", "decision", "reason", "result", "risk", "approval_id",
	"correlation_id", "request_id", "session_id", "task_id", "duration_ms", "detail",
}

// cells returns the export cells of a record in exportColumns order.
func cells(s stored) ([]string, error) {
	detail := s.Detail
	if detail == nil {
		detail = map[string]string{}
	}
	encoded, err := json.Marshal(detail)
	if err != nil {
		return nil, fmt.Errorf("audit: encode detail of record %d: %w", s.Seq, err)
	}
	return []string{
		strconv.FormatInt(s.Seq, 10), s.Time.Format(time.RFC3339Nano), string(s.Class),
		s.Actor.ClientID, s.Actor.ClientKind, s.Actor.OSUser, strconv.Itoa(s.Actor.UID),
		s.Action, s.Target, s.RemoteUser, s.Decision, s.Reason, s.Result, s.Risk,
		s.ApprovalID, s.CorrelationID, s.RequestID, s.SessionID, s.TaskID,
		strconv.FormatInt(s.DurationMS, 10), string(encoded),
	}, nil
}

func exportCSV(w io.Writer, rows []stored) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(exportColumns); err != nil {
		return fmt.Errorf("audit: export: %w", err)
	}
	for _, s := range rows {
		row, err := cells(s)
		if err != nil {
			return err
		}
		if err := cw.Write(row); err != nil {
			return fmt.Errorf("audit: export: %w", err)
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return fmt.Errorf("audit: export: %w", err)
	}
	return nil
}

func exportMarkdown(w io.Writer, rows []stored) error {
	var buf strings.Builder
	writeRow := func(cells []string) error {
		buf.WriteString("|")
		for _, c := range cells {
			buf.WriteString(" ")
			buf.WriteString(markdownCell(c))
			buf.WriteString(" |")
		}
		buf.WriteString("\n")
		if _, err := io.WriteString(w, buf.String()); err != nil {
			return fmt.Errorf("audit: export: %w", err)
		}
		buf.Reset()
		return nil
	}
	header := make([]string, len(exportColumns))
	copy(header, exportColumns)
	if err := writeRow(header); err != nil {
		return err
	}
	sep := make([]string, len(exportColumns))
	for i := range sep {
		sep[i] = "---"
	}
	if err := writeRow(sep); err != nil {
		return err
	}
	for _, s := range rows {
		row, err := cells(s)
		if err != nil {
			return err
		}
		if err := writeRow(row); err != nil {
			return err
		}
	}
	return nil
}

// markdownCell keeps a value inside one table cell.
func markdownCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.ReplaceAll(s, "\n", " ")
}
