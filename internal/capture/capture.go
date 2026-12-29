// Package capture organizes evidence collection for diagnosis: sources,
// business marks, time windows and linked tasks, bounded local storage and
// redacted local-only diagnostic bundles (Q73–Q74).
//
// A capture never executes anything and never uploads evidence; export only
// writes to a local directory chosen by the caller.
package capture

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"mssh/internal/diagnosis"
	"mssh/internal/errcode"
	"mssh/internal/logwatch"
	"mssh/internal/redact"
)

// Status values of a capture.
const (
	StatusRecording = "recording"
	StatusStopped   = "stopped"
)

// SourceInfo describes a capture source (a node and its log endpoint).
type SourceInfo struct {
	Node        string        `json:"node"`
	Source      string        `json:"source"`
	Kind        string        `json:"kind,omitempty"`
	Timezone    string        `json:"timezone,omitempty"`
	ClockOffset time.Duration `json:"clock_offset,omitempty"`
}

// Window is the capture time range. A zero To means "open" until stop.
type Window struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to,omitempty"`
}

// Contains reports whether t falls inside the window.
func (w Window) Contains(t time.Time) bool {
	if !w.From.IsZero() && t.Before(w.From) {
		return false
	}
	if !w.To.IsZero() && t.After(w.To) {
		return false
	}
	return true
}

// Mark is a business mark placed on the capture timeline (Q73).
type Mark struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Detail  string    `json:"detail,omitempty"`
	At      time.Time `json:"at"`
	TaskID  string    `json:"task_id,omitempty"`
	EventID string    `json:"event_id,omitempty"`
	By      string    `json:"by,omitempty"`
}

// Capture is the persisted capture record.
type Capture struct {
	owner         string
	ID            string                    `json:"id"`
	Name          string                    `json:"name"`
	Purpose       string                    `json:"purpose,omitempty"`
	Status        string                    `json:"status"`
	Window        Window                    `json:"window"`
	Sources       []SourceInfo              `json:"sources,omitempty"`
	Events        []diagnosis.TimelineEvent `json:"events,omitempty"`
	Gaps          []logwatch.Gap            `json:"gaps,omitempty"`
	Marks         []Mark                    `json:"marks,omitempty"`
	Tasks         []string                  `json:"tasks,omitempty"`
	CreatedAt     time.Time                 `json:"created_at"`
	StartedAt     time.Time                 `json:"started_at"`
	StoppedAt     time.Time                 `json:"stopped_at,omitempty"`
	MaxEvents     int                       `json:"max_events,omitempty"`
	MaxBytes      int64                     `json:"max_bytes,omitempty"`
	DroppedEvents int                       `json:"dropped_events,omitempty"`
	DroppedBytes  int64                     `json:"dropped_bytes,omitempty"`
	Bytes         int64                     `json:"bytes,omitempty"`
	Notes         []string                  `json:"notes,omitempty"`
}

// Summary is the aggregate view of a capture.
type Summary struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	Status        string         `json:"status"`
	Window        Window         `json:"window"`
	Events        int            `json:"events"`
	Bytes         int64          `json:"bytes"`
	DroppedEvents int            `json:"dropped_events,omitempty"`
	Gaps          int            `json:"gaps"`
	Marks         int            `json:"marks"`
	Tasks         []string       `json:"tasks,omitempty"`
	Nodes         map[string]int `json:"nodes,omitempty"`
	Sources       map[string]int `json:"sources,omitempty"`
	Levels        map[string]int `json:"levels,omitempty"`
	First         time.Time      `json:"first,omitempty"`
	Last          time.Time      `json:"last,omitempty"`
	Traces        int            `json:"traces,omitempty"`
	Clusters      int            `json:"clusters,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
}

// StartOptions configures a new capture.
type StartOptions struct {
	Owner     string
	Name      string
	Purpose   string
	Sources   []SourceInfo
	Window    *Window
	Tasks     []string
	MaxEvents int
	MaxBytes  int64
	By        string
}

// Options configures a Manager.
type Options struct {
	// DataDir stores capture state under captures/ and bundles by default.
	DataDir string
	// BundlesDir overrides the default bundle output directory.
	BundlesDir string
	// Now overrides the clock (tests).
	Now func() time.Time
	// Redactor is applied to every bundle export. Nil uses redact.New().
	Redactor *redact.Redactor
	// MaxEvents and MaxBytes are the default per-capture bounds.
	MaxEvents int
	MaxBytes  int64
	// MaxBundleBytes bounds a single exported bundle (default 64 MiB).
	MaxBundleBytes int64
}

const (
	defaultMaxEvents      = 20000
	defaultMaxBytes       = 64 << 20
	defaultMaxBundleBytes = 128 << 20
)

// ErrNotFound is returned when a capture id does not exist.
var ErrNotFound = errors.New("capture not found")

// Manager owns captures for one daemon instance.
type Manager struct {
	mu       sync.Mutex
	opts     Options
	dir      string
	now      func() time.Time
	captures map[string]*Capture
	seq      int
}

// NewManager creates a manager and loads previously persisted captures.
func NewManager(opts Options) (*Manager, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.MaxEvents <= 0 {
		opts.MaxEvents = defaultMaxEvents
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = defaultMaxBytes
	}
	if opts.MaxBundleBytes <= 0 {
		opts.MaxBundleBytes = defaultMaxBundleBytes
	}
	if opts.Redactor == nil {
		opts.Redactor = redact.New()
	}
	m := &Manager{opts: opts, now: opts.Now, captures: map[string]*Capture{}}
	if strings.TrimSpace(opts.DataDir) != "" {
		m.dir = filepath.Join(opts.DataDir, "captures")
		if err := os.MkdirAll(m.dir, 0o700); err != nil {
			return nil, fmt.Errorf("capture: create data dir: %w", err)
		}
		entries, err := os.ReadDir(m.dir)
		if err != nil {
			return nil, fmt.Errorf("capture: read data dir: %w", err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(m.dir, e.Name()))
			if err != nil {
				continue
			}
			var saved persistedCapture
			if err := json.Unmarshal(data, &saved); err != nil || saved.ID == "" {
				continue
			}
			saved.Capture.owner = saved.Owner
			m.captures[saved.ID] = &saved.Capture
		}
	}
	return m, nil
}

// Start opens a new capture.
func (m *Manager) Start(opts StartOptions) (*Capture, error) {
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "capture name is required")
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.newIDLocked(now)
	c := &Capture{
		owner:     opts.Owner,
		ID:        id,
		Name:      name,
		Purpose:   strings.TrimSpace(opts.Purpose),
		Status:    StatusRecording,
		Sources:   append([]SourceInfo(nil), opts.Sources...),
		Tasks:     dedupeStrings(opts.Tasks),
		CreatedAt: now,
		StartedAt: now,
		MaxEvents: m.opts.MaxEvents,
		MaxBytes:  m.opts.MaxBytes,
	}
	if opts.MaxEvents > 0 && opts.MaxEvents < c.MaxEvents {
		c.MaxEvents = opts.MaxEvents
	}
	if opts.MaxBytes > 0 && opts.MaxBytes < c.MaxBytes {
		c.MaxBytes = opts.MaxBytes
	}
	if opts.Window != nil {
		c.Window = *opts.Window
	}
	if c.Window.From.IsZero() {
		c.Window.From = now
	}
	if opts.By != "" {
		c.Notes = append(c.Notes, "started by "+opts.By)
	}
	m.captures[id] = c
	if err := m.persistLocked(c); err != nil {
		delete(m.captures, id)
		return nil, err
	}
	return cloneCapture(c), nil
}

// Get returns a capture by id.
func (m *Manager) Get(id string) (*Capture, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.captures[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return cloneCapture(c), nil
}

// persistedCapture keeps registration IDs on disk, out of public payloads.
type persistedCapture struct {
	Capture
	Owner string `json:"owner,omitempty"`
}

// OwnedBy checks the immutable registration assigned on creation. Legacy
// captures without ownership metadata are not granted to arbitrary clients.
func (m *Manager) OwnedBy(id, owner string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.captures[id]
	return owner != "" && c != nil && c.owner == owner
}

// ListOwned returns only summaries belonging to a registration.
func (m *Manager) ListOwned(owner string) []Summary {
	if owner == "" {
		return nil
	}
	return m.list(owner)
}

// List returns summary views ordered by creation time.
func (m *Manager) List() []Summary { return m.list("") }

func (m *Manager) list(owner string) []Summary {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Summary, 0, len(m.captures))
	for _, c := range m.captures {
		if owner == "" || c.owner == owner {
			out = append(out, summarize(c))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// AddEvents appends timeline events within the capture window, keeping the
// buffer bounded by MaxEvents and MaxBytes. Oldest events are dropped first
// and accounted in DroppedEvents/DroppedBytes.
func (m *Manager) AddEvents(id string, events []diagnosis.TimelineEvent) (*Capture, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.captures[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if c.Status != StatusRecording {
		return nil, errcode.New(errcode.CodeInvalidArgument, "capture is not recording")
	}
	changed := false
	for _, e := range events {
		if !c.Window.Contains(e.Time) {
			continue
		}
		c.Events = append(c.Events, e)
		c.Bytes += int64(len(eventBytes(e)))
		changed = true
	}
	if changed {
		sort.SliceStable(c.Events, func(i, j int) bool {
			if !c.Events[i].Time.Equal(c.Events[j].Time) {
				return c.Events[i].Time.Before(c.Events[j].Time)
			}
			if c.Events[i].Node != c.Events[j].Node {
				return c.Events[i].Node < c.Events[j].Node
			}
			return c.Events[i].ID < c.Events[j].ID
		})
		for len(c.Events) > c.MaxEvents || (c.MaxBytes > 0 && c.Bytes > c.MaxBytes && len(c.Events) > 0) {
			ev := c.Events[0]
			c.Events = c.Events[1:]
			sz := int64(len(eventBytes(ev)))
			c.Bytes -= sz
			if c.Bytes < 0 {
				c.Bytes = 0
			}
			c.DroppedEvents++
			c.DroppedBytes += sz
		}
		if err := m.persistLocked(c); err != nil {
			return nil, err
		}
	}
	return cloneCapture(c), nil
}

// AddGap appends an evidence gap.
func (m *Manager) AddGap(id string, gap logwatch.Gap) (*Capture, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.captures[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if c.Status != StatusRecording {
		return nil, errcode.New(errcode.CodeInvalidArgument, "capture is not recording")
	}
	c.Gaps = append(c.Gaps, gap)
	if err := m.persistLocked(c); err != nil {
		return nil, err
	}
	return cloneCapture(c), nil
}

// AddMark records a business mark (Q73).
func (m *Manager) AddMark(id string, mark Mark) (*Mark, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.captures[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if strings.TrimSpace(mark.Name) == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "mark name is required")
	}
	mark.Name = strings.TrimSpace(mark.Name)
	mark.Detail = strings.TrimSpace(mark.Detail)
	if mark.At.IsZero() {
		mark.At = m.now()
	}
	mark.ID = "mark-" + itoa(len(c.Marks)+1)
	if mark.TaskID != "" {
		c.Tasks = dedupeStrings(append(c.Tasks, mark.TaskID))
	}
	c.Marks = append(c.Marks, mark)
	if err := m.persistLocked(c); err != nil {
		return nil, err
	}
	out := mark
	return &out, nil
}

// LinkTask associates a task id with the capture.
func (m *Manager) LinkTask(id, taskID string) (*Capture, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.captures[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "task id is required")
	}
	c.Tasks = dedupeStrings(append(c.Tasks, taskID))
	if err := m.persistLocked(c); err != nil {
		return nil, err
	}
	return cloneCapture(c), nil
}

// Stop freezes the capture window and status.
func (m *Manager) Stop(id string) (*Capture, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.captures[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if c.Status == StatusStopped {
		return cloneCapture(c), nil
	}
	c.Status = StatusStopped
	c.StoppedAt = m.now()
	if c.Window.To.IsZero() {
		c.Window.To = c.StoppedAt
	}
	if err := m.persistLocked(c); err != nil {
		return nil, err
	}
	return cloneCapture(c), nil
}

// Summary returns the aggregate summary for id.
func (m *Manager) Summary(id string) (*Summary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.captures[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	s := summarize(c)
	return &s, nil
}

// Summary returns a summary of this snapshot.
func (c *Capture) Summary() *Summary { s := summarize(c); return &s }

func summarize(c *Capture) Summary {
	s := Summary{
		ID: c.ID, Name: c.Name, Status: c.Status, Window: c.Window,
		Events: len(c.Events), Bytes: c.Bytes, DroppedEvents: c.DroppedEvents,
		Gaps: len(c.Gaps), Marks: len(c.Marks), Tasks: append([]string(nil), c.Tasks...),
		Nodes: map[string]int{}, Sources: map[string]int{}, Levels: map[string]int{},
		CreatedAt: c.CreatedAt,
	}
	for _, e := range c.Events {
		s.Nodes[e.Node]++
		if e.Source != "" {
			s.Sources[e.Source]++
		}
		lvl := strings.ToLower(e.Level)
		if lvl == "" {
			lvl = "unknown"
		}
		s.Levels[lvl]++
		if !e.Time.IsZero() {
			if s.First.IsZero() || e.Time.Before(s.First) {
				s.First = e.Time
			}
			if s.Last.IsZero() || e.Time.After(s.Last) {
				s.Last = e.Time
			}
		}
	}
	corr := diagnosis.Correlate(c.Events, diagnosis.DefaultTraceFields())
	s.Traces = len(corr.Traces)
	s.Clusters = len(diagnosis.ClusterAnomalies(c.Events, diagnosis.ClusterOptions{}))
	return s
}

// Span returns the capture window as a comparison span.
func (c *Capture) Span() diagnosis.Span {
	return diagnosis.Span{Label: c.Name, From: c.Window.From, To: c.Window.To}
}

// Compare compares two captures over their windows (Q72).
func (m *Manager) Compare(aID, bID string, ignoreFields []string) (*diagnosis.CompareResult, error) {
	a, err := m.Get(aID)
	if err != nil {
		return nil, err
	}
	b, err := m.Get(bID)
	if err != nil {
		return nil, err
	}
	return diagnosis.Compare(a.Events, b.Events, diagnosis.CompareOptions{
		A: a.Span(), B: b.Span(), IgnoreFields: ignoreFields, IgnoreDynamic: true,
	}), nil
}

func (m *Manager) newIDLocked(now time.Time) string {
	for {
		m.seq++
		var b [3]byte
		_, _ = rand.Read(b[:])
		id := fmt.Sprintf("cap-%d-%d-%s", now.Unix(), m.seq, hex.EncodeToString(b[:]))
		if _, exists := m.captures[id]; !exists {
			return id
		}
	}
}

func (m *Manager) persistLocked(c *Capture) error {
	if m.dir == "" {
		return nil
	}
	data, err := json.MarshalIndent(persistedCapture{Capture: *c, Owner: c.owner}, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(m.dir, "."+c.ID+".tmp")
	final := filepath.Join(m.dir, c.ID+".json")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, final)
}

func cloneCapture(c *Capture) *Capture {
	data, _ := json.Marshal(c)
	var out Capture
	_ = json.Unmarshal(data, &out)
	return &out
}

func eventBytes(e diagnosis.TimelineEvent) []byte {
	data, _ := json.Marshal(e)
	return data
}

func dedupeStrings(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func itoa(n int) string {
	return fmt.Sprintf("%d", n)
}

// sha256Hex is shared by bundle manifests.
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ensure context is referenced for future streaming APIs.
var _ = context.Background
