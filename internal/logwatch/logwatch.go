// Package logwatch implements independent log watchers with incremental
// reading, checkpoints, rotation/truncation/reconnect handling and triggers
// (Phase 07b: Q65-Q68, Q75-Q76).
package logwatch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"mssh/internal/logsource"
)

// Gap kinds.
const (
	GapRotation      = "rotation"
	GapTruncation    = "truncation"
	GapRestarted     = "restarted"
	GapDisconnected  = "disconnected"
	GapReconnected   = "reconnected"
	GapPodReplaced   = "pod_replaced"
	GapSourceChanged = "source_changed"
	GapDropped       = "dropped"
)

// Gap explicitly records missing or discontinuous data (Q67).
type Gap struct {
	Seq     uint64    `json:"seq"`
	Source  string    `json:"source"`
	Kind    string    `json:"kind"`
	Detail  string    `json:"detail,omitempty"`
	At      time.Time `json:"at"`
	FromSeq uint64    `json:"from_seq,omitempty"`
	ToSeq   uint64    `json:"to_seq,omitempty"`
}

// Position is the persisted read position of one source (Q66).
type Position struct {
	// The previous event can receive continuation lines after a live append.
	// Store only its extent, never the raw log content.
	OverlapBytes int              `json:"overlap_bytes,omitempty"`
	OverlapLines int              `json:"overlap_lines,omitempty"`
	Format       logsource.Format `json:"format,omitempty"`
	Source       string           `json:"source"`
	Dev          uint64           `json:"dev,omitempty"`
	Ino          uint64           `json:"ino,omitempty"`
	Offset       int64            `json:"offset"`
	Lines        int              `json:"lines"`
	Events       uint64           `json:"events"`
	LastEventID  string           `json:"last_event_id,omitempty"`
	LastTime     time.Time        `json:"last_time,omitempty"`
	Fingerprint  string           `json:"fingerprint,omitempty"`
	HeadHash     string           `json:"head_hash,omitempty"`
	Tail         string           `json:"tail,omitempty"`
	UpdatedAt    time.Time        `json:"updated_at"`
}

// Checkpoint is a named or temporary saved set of positions (Q66).
type Checkpoint struct {
	Watch     string              `json:"watch"`
	SavedAt   time.Time           `json:"saved_at"`
	Positions map[string]Position `json:"positions"`
	Notes     map[string]string   `json:"notes,omitempty"`
}

// TriggerSpec configures a trigger: keyword/regex/level match (immediate),
// threshold count in a window, or silence for a duration (Q68).
type TriggerSpec struct {
	ID       string        `json:"id"`
	Source   string        `json:"source,omitempty"`
	Keywords []string      `json:"keywords,omitempty"`
	Regex    []string      `json:"regex,omitempty"`
	Levels   []string      `json:"levels,omitempty"`
	Count    int           `json:"count,omitempty"`
	Window   time.Duration `json:"window,omitempty"`
	Silence  time.Duration `json:"silence,omitempty"`
}

// TriggerState reports a trigger's state. Firing a trigger only notifies;
// it never authorizes an operation (Q68).
type TriggerState struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Source    string    `json:"source,omitempty"`
	Fired     bool      `json:"fired"`
	FiredAt   time.Time `json:"fired_at,omitempty"`
	FireCount int       `json:"fire_count"`
	Count     int       `json:"count"`
	Message   string    `json:"message,omitempty"`
}

// Config configures a Watcher.
type Config struct {
	Name         string
	Sources      []logsource.Source
	Opener       logsource.Opener
	Filter       logsource.Filter
	Triggers     []TriggerSpec
	PollInterval time.Duration
	MaxEvents    int
	MaxBytes     int
	SeenLimit    int
	GapsLimit    int
	Now          func() time.Time
	OnEvent      func(logsource.Event)
	OnGap        func(Gap)
	OnTrigger    func(TriggerState)
}

// Buffered is an emitted event with its watcher sequence number.
type Buffered struct {
	Seq   uint64          `json:"seq"`
	Event logsource.Event `json:"event"`
	At    time.Time       `json:"at"`
}

// Stats summarizes a watcher.
type Stats struct {
	Name          string    `json:"name"`
	Running       bool      `json:"running"`
	Paused        bool      `json:"paused"`
	Polls         uint64    `json:"polls"`
	Emitted       uint64    `json:"emitted"`
	Duplicates    uint64    `json:"duplicates"`
	Dropped       uint64    `json:"dropped"`
	Buffered      int       `json:"buffered"`
	BufferedBytes int       `json:"buffered_bytes"`
	BufferLimit   int       `json:"buffer_bytes_limit"`
	MaxEvents     int       `json:"max_events"`
	Gaps          int       `json:"gaps"`
	TriggersFired int       `json:"triggers_fired"`
	LastPoll      time.Time `json:"last_poll,omitempty"`
	LastError     string    `json:"last_error,omitempty"`
}

type triggerRuntime struct {
	spec         TriggerSpec
	filter       *logsource.CompiledFilter
	kind         string
	fired        bool
	firedAt      time.Time
	fireCount    int
	matches      []time.Time
	lastActivity time.Time
	started      time.Time
	message      string
	done         chan struct{}
}

// Watcher independently tails sources, buffers events and evaluates triggers.
type Watcher struct {
	mu           sync.Mutex
	cfg          Config
	now          func() time.Time
	filter       *logsource.CompiledFilter
	positions    map[string]*Position
	events       []Buffered
	eventBytes   int
	gaps         []Gap
	gapSeq       uint64
	seq          uint64
	seen         map[string]int
	seenFIFO     []string
	seenNext     int
	triggers     []*triggerRuntime
	triggerByID  map[string]*triggerRuntime
	disconnected map[string]bool
	paused       bool
	running      bool
	cancel       context.CancelFunc
	done         chan struct{}
	polls        uint64
	emitted      uint64
	duplicates   uint64
	dropped      uint64
	totalFires   int
	lastPoll     time.Time
	lastError    string
	callbacks    []func()
	watchName    string
}

func (w *Watcher) nowTime() time.Time {
	if w.now != nil {
		return w.now()
	}
	return time.Now()
}

// New validates cfg and returns a watcher.
func New(cfg Config) (*Watcher, error) {
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 500 * time.Millisecond
	}
	if cfg.MaxEvents <= 0 {
		cfg.MaxEvents = 2000
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = 10 << 20
	}
	if cfg.SeenLimit <= 0 {
		cfg.SeenLimit = 20000
	}
	if cfg.GapsLimit <= 0 {
		cfg.GapsLimit = 1000
	}
	filter, err := logsource.CompileFilter(cfg.Filter)
	if err != nil {
		return nil, fmt.Errorf("logwatch: filter: %w", err)
	}
	w := &Watcher{
		cfg:          cfg,
		now:          cfg.Now,
		filter:       filter,
		positions:    map[string]*Position{},
		seen:         map[string]int{},
		triggerByID:  map[string]*triggerRuntime{},
		disconnected: map[string]bool{},
		watchName:    cfg.Name,
	}
	if w.watchName == "" {
		w.watchName = "watch"
	}
	start := w.nowTime()
	for _, spec := range cfg.Triggers {
		if spec.ID == "" {
			return nil, errors.New("logwatch: trigger id is required")
		}
		if _, dup := w.triggerByID[spec.ID]; dup {
			return nil, fmt.Errorf("logwatch: duplicate trigger id %q", spec.ID)
		}
		tf, err := logsource.CompileFilter(logsource.Filter{Keywords: spec.Keywords, Regex: spec.Regex, Levels: spec.Levels})
		if err != nil {
			return nil, fmt.Errorf("logwatch: trigger %s: %w", spec.ID, err)
		}
		if spec.Count > 0 && spec.Window <= 0 {
			return nil, fmt.Errorf("logwatch: trigger %s: count requires a positive window", spec.ID)
		}
		if spec.Count < 0 || spec.Window < 0 || spec.Silence < 0 {
			return nil, fmt.Errorf("logwatch: trigger %s: negative duration or count", spec.ID)
		}
		kind := "match"
		switch {
		case spec.Silence > 0:
			kind = "silence"
		case spec.Count > 0:
			kind = "threshold"
		}
		tr := &triggerRuntime{spec: spec, filter: tf, kind: kind, lastActivity: start, started: start, done: make(chan struct{})}
		w.triggers = append(w.triggers, tr)
		w.triggerByID[spec.ID] = tr
	}
	return w, nil
}

// Name returns the watch name.
func (w *Watcher) Name() string { return w.watchName }

func sourceKey(src logsource.Source) string {
	if src.Name != "" {
		return src.Name
	}
	switch src.Kind {
	case "command":
		return "cmd:" + src.Command
	case "system":
		return "system:" + src.System + src.Path
	case "container":
		return "container:" + src.Container
	case "pod":
		return "pod:" + src.Namespace + "/" + src.Pod + "/" + src.Container
	}
	return "file:" + src.Path
}

func sourceSelector(src logsource.Source) string {
	return strings.Join([]string{src.Kind, src.Path, src.Command, src.System, src.Container, src.Namespace, src.Pod}, "\x00")
}

func hashHead(data []byte) string {
	if len(data) > 512 {
		data = data[:512]
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// hashPrefix hashes the first min(512, offset) bytes of data so appends do
// not change the fingerprint of already-consumed bytes.
func hashPrefix(data []byte, offset int64) string {
	n := int64(512)
	if offset < n {
		n = offset
	}
	if int64(len(data)) < n {
		n = int64(len(data))
	}
	return hashHead(data[:n])
}

func isFileSource(src logsource.Source) bool {
	return src.Kind == "" || src.Kind == "file" || src.Kind == "rotated"
}

// Start begins polling in a goroutine until Stop or ctx is cancelled.
func (w *Watcher) Start(ctx context.Context) error {
	w.mu.Lock()
	if w.running {
		w.mu.Unlock()
		return errors.New("logwatch: watcher already running")
	}
	runCtx, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	w.done = make(chan struct{})
	w.running = true
	done := w.done
	interval := w.cfg.PollInterval
	w.mu.Unlock()
	go func() {
		defer close(done)
		drainReady := make(chan struct{})
		close(drainReady)
		pending, _ := w.poll(runCtx, nil)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			// Drain backlogged files without re-running unrelated command sources.
			var ready <-chan struct{}
			if len(pending) > 0 {
				ready = drainReady
			}
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				pending, _ = w.poll(runCtx, nil)
			case <-ready:
				pending, _ = w.poll(runCtx, pending)
			}
		}
	}()
	return nil
}

// Stop stops a running watcher.
func (w *Watcher) Stop() {
	w.mu.Lock()
	cancel := w.cancel
	done := w.done
	w.running = false
	w.cancel = nil
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// Pause stops reading new data while keeping positions and buffers.
func (w *Watcher) Pause() {
	w.mu.Lock()
	w.paused = true
	w.mu.Unlock()
}

// Resume resumes a paused watcher.
func (w *Watcher) Resume() {
	w.mu.Lock()
	w.paused = false
	w.mu.Unlock()
}

// Paused reports pause state.
func (w *Watcher) Paused() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.paused
}

// SetFilter replaces the event filter.
func (w *Watcher) SetFilter(f logsource.Filter) error {
	cf, err := logsource.CompileFilter(f)
	if err != nil {
		return err
	}
	w.mu.Lock()
	w.filter = cf
	w.mu.Unlock()
	return nil
}

// PollOnce reads every source once and evaluates silence triggers.
func (w *Watcher) PollOnce(ctx context.Context) error {
	_, err := w.poll(ctx, nil)
	return err
}

func (w *Watcher) poll(ctx context.Context, only map[string]bool) (map[string]bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	w.mu.Lock()
	if w.paused {
		w.mu.Unlock()
		return nil, nil
	}
	now := w.nowTime()
	sources := append([]logsource.Source(nil), w.cfg.Sources...)
	pending := make(map[string]bool)
	var errs []string
	for _, src := range sources {
		if only != nil && !only[sourceKey(src)] {
			continue
		}
		if err := ctx.Err(); err != nil {
			errs = append(errs, err.Error())
			break
		}
		if err := w.pollSourceLocked(ctx, src, now, pending); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", sourceKey(src), err))
		}
	}
	w.evaluateSilenceLocked(now)
	w.polls++
	w.lastPoll = now
	if len(errs) > 0 {
		w.lastError = strings.Join(errs, "; ")
	} else {
		w.lastError = ""
	}
	callbacks := w.callbacks
	w.callbacks = nil
	w.mu.Unlock()
	for _, cb := range callbacks {
		cb()
	}
	if len(errs) > 0 {
		return pending, errors.New("logwatch: poll: " + strings.Join(errs, "; "))
	}
	return pending, nil
}

func (w *Watcher) sourceFailedLocked(key string, _ logsource.Source, now time.Time, err error) {
	if !w.disconnected[key] {
		w.disconnected[key] = true
		w.addGapLocked(Gap{Source: key, Kind: GapDisconnected, Detail: err.Error(), At: now, ToSeq: w.seq})
	}
}

func (w *Watcher) addGapLocked(g Gap) {
	w.gapSeq++
	g.Seq = w.gapSeq
	if g.At.IsZero() {
		g.At = w.nowTime()
	}
	w.gaps = append(w.gaps, g)
	if len(w.gaps) > w.cfg.GapsLimit {
		w.gaps = w.gaps[len(w.gaps)-w.cfg.GapsLimit:]
	}
	cb := w.cfg.OnGap
	if cb != nil {
		w.callbacks = append(w.callbacks, func() { cb(g) })
	}
}

func (w *Watcher) pollSourceLocked(ctx context.Context, src logsource.Source, now time.Time, pending map[string]bool) error {
	if w.cfg.Opener == nil {
		err := errors.New("no opener configured")
		w.sourceFailedLocked(sourceKey(src), src, now, err)
		return err
	}
	key := sourceKey(src)
	pos := w.positions[key]
	file := isFileSource(src)
	compressed := logsource.IsCompressedSource(src)
	var st logsource.FileStat
	if file {
		if stater, ok := w.cfg.Opener.(logsource.Stater); ok {
			var err error
			st, err = stater.Stat(ctx, src)
			if err != nil {
				w.sourceFailedLocked(key, src, now, err)
				return err
			}
		}
	}
	if pos != nil && file {
		if (st.Dev != 0 || st.Ino != 0) && (pos.Dev != 0 || pos.Ino != 0) && (pos.Dev != st.Dev || pos.Ino != st.Ino) {
			// File was rotated or recreated: missing bytes between the last
			// offset and the old file's end are reported as a rotation gap.
			w.addGapLocked(Gap{Source: key, Kind: GapRotation,
				Detail: fmt.Sprintf("file identity changed (dev %d ino %d -> dev %d ino %d); restarting at the new file", pos.Dev, pos.Ino, st.Dev, st.Ino),
				At:     now, FromSeq: w.seq + 1})
			pos = nil
		} else if !compressed && st.Size > 0 && pos.Offset > st.Size {
			w.addGapLocked(Gap{Source: key, Kind: GapTruncation,
				Detail: fmt.Sprintf("file shrank from %d to %d bytes; restarting at offset 0", pos.Offset, st.Size),
				At:     now, FromSeq: w.seq + 1})
			pos = nil
		}
	}
	if compressed {
		if r, ok := w.cfg.Opener.(archiveRangeSource); ok && file {
			archiveSrc := src
			archiveSrc.Compressed = true
			err := w.pollArchiveLocked(ctx, r, archiveSrc, st, pos, now, pending)
			if err != nil {
				w.sourceFailedLocked(key, src, now, err)
			}
			return err
		}
	}
	if r, ok := w.cfg.Opener.(rangeSource); ok && file && !src.Compressed && !strings.HasSuffix(strings.ToLower(src.Path), ".gz") {
		err := w.pollWindowLocked(ctx, r, src, st, pos, now, pending)
		if err != nil {
			w.sourceFailedLocked(key, src, now, err)
		}
		return err
	}
	rc, err := w.cfg.Opener.Open(ctx, src)
	if err != nil {
		w.sourceFailedLocked(key, src, now, err)
		return err
	}
	data, rerr := io.ReadAll(io.LimitReader(rc, logsource.MaxRangeBytes+1))
	if rerr == nil && len(data) > logsource.MaxRangeBytes {
		rerr = fmt.Errorf("log snapshot exceeds %d bytes", logsource.MaxRangeBytes)
	}
	_ = rc.Close()
	if rerr != nil {
		w.sourceFailedLocked(key, src, now, rerr)
		return rerr
	}
	w.reconnectedLocked(key, now)
	opts := src.ParseOptions()
	if file {
		complete := bytes.LastIndexByte(data, '\n') + 1
		if complete == 0 {
			// No complete line yet.
			w.positions[key] = w.updatedPosition(pos, key, src, st, now, 0, 0, 0, "", nil)
			return nil
		}
		completeData := data[:complete]
		if pos != nil && int64(complete) < pos.Offset {
			w.addGapLocked(Gap{Source: key, Kind: GapTruncation,
				Detail: fmt.Sprintf("readable bytes (%d) below saved offset (%d); restarting at offset 0", complete, pos.Offset),
				At:     now, FromSeq: w.seq + 1, ToSeq: w.seq})
			pos = nil
		}
		if pos != nil && pos.HeadHash != "" && pos.Offset > 0 && hashPrefix(completeData, pos.Offset) != pos.HeadHash {
			// Same identity and size or larger, but the head changed: the file
			// was truncated and rewritten between polls.
			w.addGapLocked(Gap{Source: key, Kind: GapTruncation,
				Detail: "file content was rewritten (head changed); restarting at offset 0",
				At:     now, FromSeq: w.seq + 1, ToSeq: w.seq})
			pos = nil
		}
		prevLines := 0
		if pos != nil {
			prevLines = pos.Lines
		}
		events, perr := logsource.Parse(bytes.NewReader(completeData), opts)
		if perr != nil {
			w.sourceFailedLocked(key, src, now, perr)
			return perr
		}
		var emitted uint64
		lastID := ""
		for _, ev := range events {
			if ev.StartLine <= prevLines {
				continue // already consumed, or continuation of an emitted event
			}
			if w.deliverLocked(src, ev, now, false) {
				emitted++
				lastID = ev.ID
			}
		}
		lines := bytes.Count(completeData, []byte("\n"))
		p := w.updatedPosition(pos, key, src, st, now, int64(complete), lines, emitted, lastID, nil)
		p.HeadHash = hashPrefix(completeData, int64(complete))
		w.positions[key] = p
		return nil
	}
	// Non-file sources (system, container, pod, command): re-read and dedupe.
	var tail string
	if len(data) > 512 {
		tail = string(data[len(data)-512:])
	} else {
		tail = string(data)
	}
	if pos != nil && pos.Tail != "" && len(data) > 0 && !strings.Contains(string(data), pos.Tail) && len(pos.Tail) >= 16 {
		w.addGapLocked(Gap{Source: key, Kind: GapRestarted, Detail: "source output no longer overlaps the previous tail; positions reset", At: now, FromSeq: w.seq + 1})
	}
	events, perr := logsource.Parse(bytes.NewReader(data), opts)
	if perr != nil {
		w.sourceFailedLocked(key, src, now, perr)
		return perr
	}
	var emitted uint64
	lastID := ""
	// A checkpoint can suppress an unchanged prefix even after the bounded
	// fingerprint cache has evicted entries or the daemon restarted.
	prefixLines := 0
	if pos != nil && pos.Offset > 0 && pos.Offset <= int64(len(data)) {
		prefix := data[:pos.Offset]
		digest := sha256.Sum256(prefix)
		if hex.EncodeToString(digest[:]) == pos.Fingerprint {
			prefixLines = bytes.Count(prefix, []byte("\n"))
			if len(prefix) == len(data) {
				prefixLines++
			}
		}
	}
	occurrence := map[string]int{}
	for _, ev := range events {
		fp := ev.Fingerprint()
		occurrence[fp]++
		if _, exists := w.seen[fp]; !exists {
			if len(w.seenFIFO) < w.cfg.SeenLimit {
				w.seenFIFO = append(w.seenFIFO, fp)
			} else {
				delete(w.seen, w.seenFIFO[w.seenNext])
				w.seenFIFO[w.seenNext] = fp
				w.seenNext = (w.seenNext + 1) % w.cfg.SeenLimit
			}
		}
		if occurrence[fp] <= w.seen[fp] {
			w.duplicates++
			continue
		}
		w.seen[fp] = occurrence[fp]
		if ev.EndLine <= prefixLines {
			w.duplicates++
			continue
		}
		if w.deliverLocked(src, ev, now, false) {
			emitted++
			lastID = ev.ID
		}
	}
	sum := sha256.Sum256(data)
	fp := hex.EncodeToString(sum[:])
	p := w.updatedPosition(pos, key, src, st, now, int64(len(data)), bytes.Count(data, []byte("\n")), emitted, lastID, &fp)
	p.Tail = tail
	w.positions[key] = p
	return nil
}

func (w *Watcher) updatedPosition(prev *Position, key string, src logsource.Source, st logsource.FileStat, now time.Time, offset int64, lines int, emitted uint64, lastID string, fingerprint *string) *Position {
	p := &Position{Source: key, Offset: offset, Lines: lines, UpdatedAt: now}
	if prev != nil {
		*p = *prev
		p.Offset = offset
		if lines >= prev.Lines || offset == 0 {
			p.Lines = lines
		}
	}
	if isFileSource(src) {
		if st.Dev != 0 || st.Ino != 0 {
			p.Dev, p.Ino = st.Dev, st.Ino
		}
	} else {
		p.Dev, p.Ino = 0, 0
	}
	p.Events += emitted
	if emitted > 0 && lastID != "" {
		p.LastEventID = lastID
		p.LastTime = now
	}
	if fingerprint != nil {
		p.Fingerprint = *fingerprint
	}
	p.Source = key
	return p
}

// deliverLocked buffers and triggers on one parsed event. It returns true
// when the event was emitted (not filtered out).
func (w *Watcher) deliverLocked(src logsource.Source, ev logsource.Event, now time.Time, _ bool) bool {
	if w.filter != nil && !w.filter.Match(ev) {
		return false
	}
	w.seq++
	b := Buffered{Seq: w.seq, Event: ev, At: now}
	w.events = append(w.events, b)
	w.eventBytes += len(ev.Raw)
	w.emitted++
	for len(w.events) > w.cfg.MaxEvents || w.eventBytes > w.cfg.MaxBytes {
		w.dropped++
		w.eventBytes -= len(w.events[0].Event.Raw)
		w.events[0] = Buffered{}
		w.events = w.events[1:]
	}
	cb := w.cfg.OnEvent
	if cb != nil {
		w.callbacks = append(w.callbacks, func() { cb(ev) })
	}
	w.evaluateEventLocked(src, ev, now)
	return true
}

// UpdateSources replaces the watched source list. A changed pod/container or
// other identity for the same source name records an explicit gap (Q67).
func (w *Watcher) UpdateSources(sources []logsource.Source) {
	w.mu.Lock()
	defer w.mu.Unlock()
	old := map[string]logsource.Source{}
	for _, s := range w.cfg.Sources {
		old[sourceKey(s)] = s
	}
	now := w.nowTime()
	for _, s := range sources {
		key := sourceKey(s)
		if prev, ok := old[key]; ok && sourceSelector(prev) != sourceSelector(s) {
			kind := GapSourceChanged
			if prev.Pod != s.Pod || prev.Container != s.Container || prev.Namespace != s.Namespace {
				kind = GapPodReplaced
			}
			delete(w.positions, key)
			delete(w.disconnected, key)
			w.addGapLocked(Gap{Source: key, Kind: kind, Detail: fmt.Sprintf("source changed from [%s] to [%s]", sourceSelector(prev), sourceSelector(s)), At: now, FromSeq: w.seq + 1})
		}
	}
	w.cfg.Sources = append([]logsource.Source(nil), sources...)
}

// Events returns buffered events with Seq > sinceSeq, the current cursor and
// whether events between sinceSeq and the retained buffer were dropped.
func (w *Watcher) Events(sinceSeq uint64) ([]Buffered, uint64, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []Buffered
	dropped := false
	if sinceSeq > w.seq {
		return nil, w.seq, false
	}
	oldest := w.seq + 1
	if len(w.events) > 0 {
		oldest = w.events[0].Seq
	}
	if sinceSeq+1 < oldest {
		dropped = true
	}
	for _, b := range w.events {
		if b.Seq > sinceSeq {
			out = append(out, b)
		}
	}
	return out, w.seq, dropped
}

// Cursor returns the last assigned event sequence.
func (w *Watcher) Cursor() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.seq
}

// Gaps returns a copy of recorded gaps.
func (w *Watcher) Gaps() []Gap {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]Gap(nil), w.gaps...)
}

// Stats returns a snapshot.
func (w *Watcher) Stats() Stats {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := Stats{
		Name: w.watchName, Running: w.running, Paused: w.paused, Polls: w.polls, Emitted: w.emitted,
		Duplicates: w.duplicates, Dropped: w.dropped, Buffered: len(w.events), BufferedBytes: w.eventBytes,
		BufferLimit: w.cfg.MaxBytes, MaxEvents: w.cfg.MaxEvents, Gaps: len(w.gaps), LastPoll: w.lastPoll, LastError: w.lastError,
	}
	s.TriggersFired = w.totalFires
	return s
}

// Sources returns the watched sources.
func (w *Watcher) Sources() []logsource.Source {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]logsource.Source(nil), w.cfg.Sources...)
}

// evaluateEventLocked evaluates immediate and threshold triggers.
func (w *Watcher) evaluateEventLocked(src logsource.Source, ev logsource.Event, now time.Time) {
	for _, t := range w.triggers {
		if t.spec.Source != "" && t.spec.Source != src.Name && t.spec.Source != sourceKey(src) {
			continue
		}
		if t.kind == "silence" {
			if t.filter.Match(ev) {
				t.lastActivity = now
			}
			continue
		}
		if !t.filter.Match(ev) {
			continue
		}
		t.matches = append(t.matches, now)
		if t.kind == "match" {
			if !t.fired {
				w.fireLocked(t, now, fmt.Sprintf("log event matched trigger %s", t.spec.ID))
			}
			continue
		}
		if t.kind == "threshold" {
			cutoff := now.Add(-t.spec.Window)
			keep := t.matches[:0]
			for _, m := range t.matches {
				if !m.Before(cutoff) {
					keep = append(keep, m)
				}
			}
			t.matches = keep
			if !t.fired && len(t.matches) >= t.spec.Count {
				w.fireLocked(t, now, fmt.Sprintf("%d matching events within %s", len(t.matches), t.spec.Window))
			}
		}
	}
}

// evaluateSilenceLocked fires silence triggers whose quiet period elapsed.
func (w *Watcher) evaluateSilenceLocked(now time.Time) {
	for _, t := range w.triggers {
		if t.kind != "silence" || t.fired {
			continue
		}
		if !now.Before(t.lastActivity.Add(t.spec.Silence)) {
			w.fireLocked(t, now, fmt.Sprintf("no matching event for %s", t.spec.Silence))
		}
	}
}

func (w *Watcher) fireLocked(t *triggerRuntime, now time.Time, msg string) {
	t.fired = true
	t.firedAt = now
	t.fireCount++
	w.totalFires++
	t.message = msg
	close(t.done)
	st := w.triggerStateLocked(t)
	cb := w.cfg.OnTrigger
	if cb != nil {
		w.callbacks = append(w.callbacks, func() { cb(st) })
	}
}

func (w *Watcher) triggerStateLocked(t *triggerRuntime) TriggerState {
	return TriggerState{ID: t.spec.ID, Kind: t.kind, Source: t.spec.Source, Fired: t.fired, FiredAt: t.firedAt,
		FireCount: t.fireCount, Count: len(t.matches), Message: t.message}
}

// Triggers returns trigger states sorted by id.
func (w *Watcher) Triggers() []TriggerState {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]TriggerState, 0, len(w.triggers))
	for _, t := range w.triggers {
		out = append(out, w.triggerStateLocked(t))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// WaitTrigger blocks until the named trigger fires or ctx ends.
func (w *Watcher) WaitTrigger(ctx context.Context, id string) error {
	w.mu.Lock()
	t, ok := w.triggerByID[id]
	if !ok {
		w.mu.Unlock()
		return fmt.Errorf("logwatch: unknown trigger %q", id)
	}
	if t.fired {
		w.mu.Unlock()
		return nil
	}
	done := t.done
	w.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ResetTrigger re-arms a fired trigger.
func (w *Watcher) ResetTrigger(id string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	t, ok := w.triggerByID[id]
	if !ok {
		return fmt.Errorf("logwatch: unknown trigger %q", id)
	}
	wasFired := t.fired
	t.fired = false
	t.firedAt = time.Time{}
	t.matches = nil
	t.message = ""
	// Only allocate a new done channel if the previous one was already closed;
	// replacing an open channel orphans concurrent WaitTrigger callers (CON-19).
	if wasFired || t.done == nil {
		t.done = make(chan struct{})
	}
	return nil
}

func (w *Watcher) reconnectedLocked(key string, now time.Time) {
	if w.disconnected[key] {
		delete(w.disconnected, key)
		w.addGapLocked(Gap{Source: key, Kind: GapReconnected, Detail: "source readable again; resuming from the last checkpoint", At: now, FromSeq: w.seq + 1})
	}
}
