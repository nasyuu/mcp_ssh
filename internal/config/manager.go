package config

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// ManagerOptions configures a configuration manager.
type ManagerOptions struct {
	Loader       *Loader
	PollInterval time.Duration // zero disables automatic reload
	Logger       *slog.Logger
}

// Manager owns the active configuration snapshot (Q181): it reloads on
// change, keeps the last valid snapshot when a reload fails and notifies
// subscribers of every successful swap.
type Manager struct {
	loader *Loader
	poll   time.Duration
	log    *slog.Logger

	mu        sync.RWMutex
	snapshot  *Snapshot
	errs      []error
	subs      map[int]chan *Snapshot
	nextSub   int
	closed    bool
	stop      chan struct{}
	stopped   chan struct{}
	reloadNow chan chan struct{}
}

// NewManager loads the initial configuration synchronously and starts the
// background reloader. A configuration that is invalid at startup is a hard
// error: the daemon must not start with a half-applied configuration.
func NewManager(opt ManagerOptions) (*Manager, error) {
	if opt.Loader == nil {
		return nil, errors.New("config: manager needs a loader")
	}
	log := opt.Logger
	if log == nil {
		log = slog.Default()
	}
	snap, err := opt.Loader.Load(context.Background())
	if err != nil {
		return nil, err
	}
	m := &Manager{
		loader:    opt.Loader,
		poll:      opt.PollInterval,
		log:       log,
		snapshot:  snap,
		subs:      map[int]chan *Snapshot{},
		stop:      make(chan struct{}),
		stopped:   make(chan struct{}),
		reloadNow: make(chan chan struct{}, 1),
	}
	go m.loop()
	return m, nil
}

// Snapshot returns the current configuration. The returned pointer is
// immutable and never modified in place.
func (m *Manager) Snapshot() *Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.snapshot
}

// Errors returns the reload errors recorded since the last successful load.
func (m *Manager) Errors() []error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]error(nil), m.errs...)
}

// PollInterval reports the automatic reload interval (zero = manual only).
func (m *Manager) PollInterval() time.Duration { return m.poll }

// Subscribe delivers the current snapshot and every subsequent one to the
// returned channel. Slow receivers miss intermediate snapshots; the channel
// is closed by cancel or Close.
func (m *Manager) Subscribe() (<-chan *Snapshot, func()) {
	ch := make(chan *Snapshot, 8)
	m.mu.Lock()
	if m.closed {
		close(ch)
		m.mu.Unlock()
		return ch, func() {}
	}
	id := m.nextSub
	m.nextSub++
	m.subs[id] = ch
	snap := m.snapshot
	m.mu.Unlock()
	ch <- snap
	return ch, func() {
		m.mu.Lock()
		if c, ok := m.subs[id]; ok {
			delete(m.subs, id)
			close(c)
		}
		m.mu.Unlock()
	}
}

// Reload rebuilds the configuration from its sources right now. On failure
// the previous snapshot stays active and the error is returned (and kept in
// Errors until the next successful load).
func (m *Manager) Reload(ctx context.Context) error {
	done := make(chan struct{})
	select {
	case m.reloadNow <- done:
	case <-m.stop:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-done:
	case <-m.stop:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return errors.Join(m.errs...)
}

// ErrClosed is returned by operations on a closed manager.
var ErrClosed = errors.New("config: manager is closed")

// Close stops the background reloader and closes every subscriber channel.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	m.mu.Unlock()
	close(m.stop)
	<-m.stopped
	m.mu.Lock()
	for id, ch := range m.subs {
		delete(m.subs, id)
		close(ch)
	}
	m.mu.Unlock()
}

func (m *Manager) loop() {
	defer close(m.stopped)
	var ticks <-chan time.Time
	if m.poll > 0 {
		ticker := time.NewTicker(m.poll)
		defer ticker.Stop()
		ticks = ticker.C
	}
	last := m.snapshot
	for {
		select {
		case <-m.stop:
			return
		case done := <-m.reloadNow:
			m.reloadOnce(&last)
			close(done)
		case <-ticks:
			m.reloadOnce(&last)
		}
	}
}

// reloadOnce reloads when any source changed; last tracks the last loaded
// revision so unchanged files are not re-parsed on every tick.
func (m *Manager) reloadOnce(last **Snapshot) {
	changed, err := m.loader.ChangedSince(*last)
	if err != nil {
		m.record(err)
		return
	}
	if !changed {
		return
	}
	snap, err := m.loader.Load(context.Background())
	if err != nil {
		m.record(err)
		m.log.Warn("configuration reload failed, keeping previous snapshot", "error", err)
		return
	}
	m.record(nil)
	m.mu.Lock()
	m.snapshot = snap
	subs := make([]chan *Snapshot, 0, len(m.subs))
	for _, ch := range m.subs {
		subs = append(subs, ch)
	}
	m.mu.Unlock()
	*last = snap
	for _, ch := range subs {
		select {
		case ch <- snap:
		default:
		}
	}
	m.log.Info("configuration reloaded", "revision", snap.Revision)
}

// record stores (or clears) the error state.
func (m *Manager) record(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		m.errs = nil
		return
	}
	m.errs = append(m.errs, err)
}

// ChangedSince reports whether any source of the snapshot has changed
// (different path set, size, hash or modification time) without building a
// new snapshot.
func (l *Loader) ChangedSince(snap *Snapshot) (bool, error) {
	docs, _, err := l.documents(context.Background())
	if err != nil {
		return false, err
	}
	if len(docs) != len(snap.Sources) {
		return true, nil
	}
	for i, d := range docs {
		if !sameSource(d.source(), snap.Sources[i]) {
			return true, nil
		}
	}
	return false, nil
}

func sameSource(a, b Source) bool {
	return a.Layer == b.Layer && a.Path == b.Path && a.SHA256 == b.SHA256 && a.Size == b.Size && a.ModTime.Equal(b.ModTime)
}
