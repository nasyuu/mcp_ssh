// Package lease implements the single-writer lease that guards who may
// send input to a terminal session (Q30-Q33). Observers never need a lease.
//
// Every lease carries an epoch: a counter that increases each time a session's
// writer changes. A writer presents (holder, epoch) for every write; a write
// with a stale epoch is rejected, so a client that lost the lease (expiry,
// takeover) can never inject input after the fact. The epoch is checked and
// the write performed under one lock so a takeover cannot interleave between
// the check and the write.
package lease

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// Mode describes how the lease was obtained.
// Mode records how a lease was obtained.
type Mode string

// Modes of lease acquisition.
const (
	ModeAcquired  Mode = "acquired"  // normal acquisition of a free session
	ModeRenewed   Mode = "renewed"   // renewal by the current holder
	ModeTakeover  Mode = "takeover"  // forced by a human or an authorised agent
	ModeReclaimed Mode = "reclaimed" // acquired after the previous lease expired
)

// Errors returned by the manager.
var (
	ErrTaken     = errors.New("lease: session is held by another writer")
	ErrStale     = errors.New("lease: epoch is stale")
	ErrNotHolder = errors.New("lease: caller is not the lease holder")
	ErrExpired   = errors.New("lease: lease expired")
	ErrNone      = errors.New("lease: session has no lease")
	ErrReleased  = errors.New("lease: lease was released")
)

// Lease is the write permit for one session.
type Lease struct {
	Session    string    `json:"session"`
	Holder     string    `json:"holder"`
	Epoch      uint64    `json:"epoch"`
	Mode       Mode      `json:"mode"`
	Reason     string    `json:"reason,omitempty"`
	AcquiredAt time.Time `json:"acquired_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	Released   bool      `json:"released"`
}

// Remaining reports how long the lease is still valid.
func (l *Lease) Remaining(now time.Time) time.Duration {
	if l.Released {
		return 0
	}
	if now.After(l.ExpiresAt) {
		return 0
	}
	return l.ExpiresAt.Sub(now)
}

// Manager tracks leases for many sessions.
type Manager struct {
	mu      sync.Mutex
	leases  map[string]*Lease
	epochs  map[string]uint64
	ttl     time.Duration
	now     func() time.Time
	onEvent func(Lease, string)
}

// Option configures a Manager.
type Option func(*Manager)

// WithClock overrides the time source (tests).
func WithClock(now func() time.Time) Option {
	return func(m *Manager) { m.now = now }
}

// WithObserver receives (lease, event) for every state change; event is one of
// "acquired", "renewed", "released", "takeover", "reclaimed".
func WithObserver(fn func(Lease, string)) Option {
	return func(m *Manager) { m.onEvent = fn }
}

// NewManager creates a manager with the default lease TTL.
func NewManager(ttl time.Duration, opts ...Option) *Manager {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	m := &Manager{leases: map[string]*Lease{}, epochs: map[string]uint64{}, ttl: ttl, now: time.Now}
	for _, o := range opts {
		o(m)
	}
	return m
}

// TTL returns the default lease duration.
func (m *Manager) TTL() time.Duration { return m.ttl }

func (m *Manager) emit(l *Lease, event string) {
	if m.onEvent != nil {
		m.onEvent(*l, event)
	}
}

// Acquire grants the write lease to holder. It succeeds when the session is
// free, released, or its lease has expired; the epoch increases each time.
func (m *Manager) Acquire(session, holder string, ttl time.Duration) (*Lease, error) {
	if holder == "" {
		return nil, errors.New("lease: holder must not be empty")
	}
	if ttl <= 0 {
		ttl = m.ttl
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	cur := m.leases[session]
	var mode Mode
	switch {
	case cur == nil || cur.Released:
		mode = ModeAcquired
	case now.After(cur.ExpiresAt):
		mode = ModeReclaimed
	case cur.Holder == holder:
		// Same holder re-acquiring: refresh the existing lease, keep the epoch.
		cur.ExpiresAt = now.Add(ttl)
		cur.Mode = ModeRenewed
		m.emit(cur, "renewed")
		cp := *cur
		return &cp, nil
	default:
		return nil, fmt.Errorf("%w: holder=%q epoch=%d", ErrTaken, cur.Holder, cur.Epoch)
	}
	m.epochs[session]++
	l := &Lease{Session: session, Holder: holder, Epoch: m.epochs[session], Mode: mode,
		AcquiredAt: now, ExpiresAt: now.Add(ttl)}
	m.leases[session] = l
	m.emit(l, string(mode))
	return l, nil
}

// Renew extends the current holder's lease.
func (m *Manager) Renew(session, holder string, epoch uint64, ttl time.Duration) (*Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, err := m.checkLocked(session, holder, epoch)
	if err != nil {
		return nil, err
	}
	if ttl <= 0 {
		ttl = m.ttl
	}
	now := m.now()
	l.ExpiresAt = now.Add(ttl)
	l.Mode = ModeRenewed
	m.emit(l, "renewed")
	cp := *l
	return &cp, nil
}

// Release gives the lease up. Only the current holder can release; releasing a
// stale lease reports ErrStale but is otherwise harmless.
func (m *Manager) Release(session, holder string, epoch uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, err := m.checkLocked(session, holder, epoch)
	if err != nil {
		return err
	}
	l.Released = true
	m.emit(l, "released")
	return nil
}

// Validate reports whether (holder, epoch) may still write right now.
func (m *Manager) Validate(session, holder string, epoch uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, err := m.checkLocked(session, holder, epoch)
	return err
}

// WithWrite runs fn only if (holder, epoch) currently holds the lease. The
// check and fn are atomic with respect to takeover and expiry bookkeeping.
func (m *Manager) WithWrite(session, holder string, epoch uint64, fn func() error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.checkLocked(session, holder, epoch); err != nil {
		return err
	}
	return fn()
}

// checkLocked is the common validation. Expiry is evaluated lazily against
// the clock so an expired lease is reported as expired (not stale) until
// another writer takes over.
func (m *Manager) checkLocked(session, holder string, epoch uint64) (*Lease, error) {
	l := m.leases[session]
	if l == nil {
		return nil, ErrNone
	}
	if l.Holder != holder {
		return nil, fmt.Errorf("%w: holder=%q epoch=%d", ErrTaken, l.Holder, l.Epoch)
	}
	if l.Epoch != epoch {
		return nil, fmt.Errorf("%w: have=%d current=%d", ErrStale, epoch, l.Epoch)
	}
	if l.Released {
		return nil, ErrReleased
	}
	if m.now().After(l.ExpiresAt) {
		return nil, fmt.Errorf("%w: expired_at=%s", ErrExpired, l.ExpiresAt.Format(time.RFC3339))
	}
	return l, nil
}

// ForceTakeover transfers the lease to newHolder regardless of the current
// holder (Q31: human forced takeover keeps the running command). The previous
// holder's epoch becomes stale immediately.
func (m *Manager) ForceTakeover(session, newHolder, reason string) (*Lease, error) {
	if newHolder == "" {
		return nil, errors.New("lease: holder must not be empty")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.epochs[session]++
	l := &Lease{Session: session, Holder: newHolder, Epoch: m.epochs[session], Mode: ModeTakeover,
		Reason: reason, AcquiredAt: now, ExpiresAt: now.Add(m.ttl)}
	m.leases[session] = l
	m.emit(l, "takeover")
	return l, nil
}

// Current returns a copy of the session's lease, if any.
func (m *Manager) Current(session string) (*Lease, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.leases[session]
	if l == nil {
		return nil, false
	}
	cp := *l
	return &cp, true
}

// Forget drops all bookkeeping for a session (session closed).
func (m *Manager) Forget(session string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.leases, session)
	delete(m.epochs, session)
}
