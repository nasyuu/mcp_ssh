// Package approval is the human approval queue (Q129–Q134). Requests that
// the policy engine marks ASK are parked here until a verified human
// approves or denies them; the requester can never approve its own request,
// approvals expire, and a once-scoped approval is consumed by exactly one
// dispatch bound to the reviewed content.
package approval

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Status of an item.
type Status string

// Statuses of an approval item.
const (
	StatusPending   Status = "pending"
	StatusApproved  Status = "approved"
	StatusDenied    Status = "denied"
	StatusRevoked   Status = "revoked"
	StatusExpired   Status = "expired"
	StatusCancelled Status = "cancelled"
)

// Valid reports whether s is a known status.
func (s Status) Valid() bool {
	switch s {
	case StatusPending, StatusApproved, StatusDenied, StatusRevoked, StatusExpired, StatusCancelled:
		return true
	}
	return false
}

// Scope limits how often an approval may be used (Q131).
type Scope string

// Scopes limiting how often an approval may be consumed.
const (
	ScopeOnce     Scope = "once"
	ScopeTask     Scope = "task"
	ScopeSession  Scope = "session"
	ScopeTime     Scope = "time"
	ScopePlan     Scope = "plan"
	ScopeTemplate Scope = "template"
)

// DefaultTTL applies when a request does not set one.
const DefaultTTL = 10 * time.Minute

// Errors.
var (
	ErrInvalidRequest = errors.New("approval: invalid request")
	ErrNotFound       = errors.New("approval: not found")
	ErrNotPending     = errors.New("approval: item is not pending")
	ErrSelfApproval   = errors.New("approval: requester cannot approve its own request")
	ErrNotHuman       = errors.New("approval: only a verified human may decide")
	ErrExpired        = errors.New("approval: item has expired")
	ErrNotApproved    = errors.New("approval: item is not approved")
	ErrAlreadyUsed    = errors.New("approval: already used")
	ErrPlanChanged    = errors.New("approval: plan content changed since approval")
)

// Item is one approval request.
type Item struct {
	ID             string
	Requester      string
	Action         string
	Subject        string // canonical JSON describing what will be done
	Reason         string
	Scope          Scope
	PlanHash       string // hash of the reviewed plan/template content (Q132)
	Status         Status
	CreatedAt      time.Time
	DecidedAt      time.Time
	ExpiresAt      time.Time
	UsedAt         time.Time // first consumption (zero = unused)
	Approver       string
	DecisionReason string
}

// Pending reports whether the item still waits for a decision.
func (it Item) Pending() bool { return it.Status == StatusPending }

// Approver is the identity deciding a request.
type Approver struct {
	ID    string
	Human bool // verified by the daemon from the client registration
}

// Request describes the action that needs approval.
type Request struct {
	Requester string
	Action    string
	Subject   string
	Reason    string
	Scope     Scope // empty = once
	PlanHash  string
	TTL       time.Duration // <= 0 = DefaultTTL
}

// Store persists items. Implementations must reject decisions on items that
// are no longer pending (ErrNotPending), except revoking an approved item.
type Store interface {
	Enqueue(ctx context.Context, it Item) (Item, error)
	Get(ctx context.Context, id string) (Item, error)
	Pending(ctx context.Context) ([]Item, error)
	List(ctx context.Context) ([]Item, error)
	Decide(ctx context.Context, id string, status Status, approver, reason string, at time.Time) (Item, error)
	MarkUsed(ctx context.Context, id string, at time.Time) (Item, error)
	Expire(ctx context.Context, now time.Time) (int, error)
}

// Service implements the queue rules on top of a Store.
type Service struct {
	store Store
	now   func() time.Time
	mu    sync.Mutex
	subs  map[string][]chan Item
}

// NewService wraps a store.
func NewService(store Store) *Service {
	return &Service{store: store, now: time.Now, subs: map[string][]chan Item{}}
}

// SetClock overrides the clock (tests).
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// Now returns the service clock's current time.
func (s *Service) Now() time.Time { return s.now() }

// Request parks a new approval request and returns the pending item.
func (s *Service) Request(ctx context.Context, r Request) (Item, error) {
	if r.Requester == "" || r.Action == "" || r.Subject == "" || r.TTL < 0 {
		return Item{}, fmt.Errorf("%w: requester, action and subject are required and ttl must not be negative", ErrInvalidRequest)
	}
	scope := r.Scope
	if scope == "" {
		scope = ScopeOnce
	}
	switch scope {
	case ScopeOnce, ScopeTask, ScopeSession, ScopeTime, ScopePlan, ScopeTemplate:
	default:
		return Item{}, fmt.Errorf("%w: unknown scope %q", ErrInvalidRequest, scope)
	}
	ttl := r.TTL
	if ttl == 0 {
		ttl = DefaultTTL
	}
	now := s.now()
	it := Item{
		ID:        newID(),
		Requester: r.Requester, Action: r.Action, Subject: r.Subject, Reason: r.Reason,
		Scope: scope, PlanHash: r.PlanHash, Status: StatusPending,
		CreatedAt: now, ExpiresAt: now.Add(ttl),
	}
	return s.store.Enqueue(ctx, it)
}

// Get returns an item by id.
func (s *Service) Get(ctx context.Context, id string) (Item, error) {
	it, err := s.store.Get(ctx, id)
	if err != nil {
		return Item{}, err
	}
	return it, nil
}

// Pending lists items waiting for a decision.
func (s *Service) Pending(ctx context.Context) ([]Item, error) { return s.store.Pending(ctx) }

// List returns every retained item.
func (s *Service) List(ctx context.Context) ([]Item, error) { return s.store.List(ctx) }

// Decide records a human decision. The requester can never decide its own
// request and automation identities cannot decide at all (Q129).
func (s *Service) Decide(ctx context.Context, id string, ap Approver, approve bool, reason string) (Item, error) {
	it, err := s.store.Get(ctx, id)
	if err != nil {
		return Item{}, err
	}
	if !it.Pending() {
		if it.Status == StatusExpired {
			return Item{}, ErrExpired
		}
		return Item{}, ErrNotPending
	}
	if !it.ExpiresAt.IsZero() && !s.now().Before(it.ExpiresAt) {
		return Item{}, ErrExpired
	}
	if ap.ID == "" {
		return Item{}, fmt.Errorf("%w: approver id is required", ErrInvalidRequest)
	}
	if ap.ID == it.Requester {
		return Item{}, ErrSelfApproval
	}
	if !ap.Human {
		return Item{}, ErrNotHuman
	}
	status := StatusDenied
	if approve {
		status = StatusApproved
	}
	dec, err := s.store.Decide(ctx, id, status, ap.ID, reason, s.now())
	if err != nil {
		return Item{}, err
	}
	s.notify(dec)
	return dec, nil
}

// Revoke withdraws a pending or approved item (Q129: 撤).
func (s *Service) Revoke(ctx context.Context, id string, ap Approver, reason string) (Item, error) {
	if !ap.Human {
		return Item{}, ErrNotHuman
	}
	it, err := s.store.Get(ctx, id)
	if err != nil {
		return Item{}, err
	}
	if it.Status != StatusPending && it.Status != StatusApproved {
		return Item{}, ErrNotPending
	}
	rev, err := s.store.Decide(ctx, id, StatusRevoked, ap.ID, reason, s.now())
	if err != nil {
		return Item{}, err
	}
	s.notify(rev)
	return rev, nil
}

// Cancel lets the requester withdraw its own pending request.
func (s *Service) Cancel(ctx context.Context, id, requester string) (Item, error) {
	it, err := s.store.Get(ctx, id)
	if err != nil {
		return Item{}, err
	}
	if !it.Pending() {
		return Item{}, ErrNotPending
	}
	if it.Requester != requester {
		return Item{}, fmt.Errorf("%w: only the requester may cancel", ErrNotPending)
	}
	c, err := s.store.Decide(ctx, id, StatusCancelled, requester, "cancelled by requester", s.now())
	if err != nil {
		return Item{}, err
	}
	s.notify(c)
	return c, nil
}

// Expire moves pending items past their expiry to StatusExpired.
func (s *Service) Expire(ctx context.Context) (int, error) {
	n, err := s.store.Expire(ctx, s.now())
	if err != nil {
		return n, err
	}
	if n > 0 {
		items, err := s.store.List(ctx)
		if err != nil {
			s.notifyExpiredWaiters(ctx)
			return n, err
		}
		for _, it := range items {
			if it.Status == StatusExpired {
				s.notify(it)
			}
		}
	}
	return n, nil
}

// Consume marks an approved item as used. Once-scoped approvals can be
// consumed once; the plan hash must match the reviewed content when the
// item carries one (Q131, Q132).
func (s *Service) Consume(ctx context.Context, id, planHash string) (Item, error) {
	it, err := s.store.Get(ctx, id)
	if err != nil {
		return Item{}, err
	}
	if it.Status == StatusExpired || (!it.ExpiresAt.IsZero() && !s.now().Before(it.ExpiresAt)) {
		return Item{}, ErrExpired
	}
	if it.Status != StatusApproved {
		return Item{}, ErrNotApproved
	}
	if it.PlanHash != "" && it.PlanHash != planHash {
		return Item{}, ErrPlanChanged
	}
	if it.Scope == ScopeOnce && !it.UsedAt.IsZero() {
		return Item{}, ErrAlreadyUsed
	}
	if it.UsedAt.IsZero() {
		return s.store.MarkUsed(ctx, id, s.now())
	}
	return it, nil
}

// Wait blocks until the item leaves the pending state or ctx ends.
func (s *Service) Wait(ctx context.Context, id string) (Item, error) {
	it, err := s.store.Get(ctx, id)
	if err != nil {
		return Item{}, err
	}
	if !it.Pending() {
		return it, nil
	}
	ch := s.subscribe(id)
	defer s.unsubscribe(id, ch)
	for {
		select {
		case got := <-ch:
			return got, nil
		case <-ctx.Done():
			return Item{}, ctx.Err()
		}
	}
}

// notifyExpiredWaiters releases waiters whose item already left the pending
// state when the store cannot list items after an expiry (for example a
// transient read error). Without it Wait would block until its context ends
// even though the item is already expired.
func (s *Service) notifyExpiredWaiters(ctx context.Context) {
	s.mu.Lock()
	ids := make([]string, 0, len(s.subs))
	for id := range s.subs {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, id := range ids {
		it, err := s.store.Get(ctx, id)
		if err != nil || it.Pending() {
			continue
		}
		s.notify(it)
	}
}

func (s *Service) subscribe(id string) chan Item {
	ch := make(chan Item, 1)
	s.mu.Lock()
	s.subs[id] = append(s.subs[id], ch)
	s.mu.Unlock()
	return ch
}

func (s *Service) unsubscribe(id string, ch chan Item) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.subs[id]
	for i, c := range list {
		if c == ch {
			s.subs[id] = append(list[:i:i], list[i+1:]...)
			break
		}
	}
	if len(s.subs[id]) == 0 {
		delete(s.subs, id)
	}
}

func (s *Service) notify(it Item) {
	s.mu.Lock()
	list := append([]chan Item(nil), s.subs[it.ID]...)
	s.mu.Unlock()
	for _, ch := range list {
		select {
		case ch <- it:
		default:
		}
	}
}

func newID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// MemoryStore is an in-memory Store for tests and for the portable fallback.
type MemoryStore struct {
	mu    sync.Mutex
	items map[string]Item
}

// NewMemoryStore returns an empty store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{items: map[string]Item{}}
}

// Enqueue stores a new pending item.
func (m *MemoryStore) Enqueue(_ context.Context, it Item) (Item, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.items[it.ID]; dup {
		return Item{}, errors.New("approval: duplicate id")
	}
	m.items[it.ID] = it
	return it, nil
}

// Get returns an item.
func (m *MemoryStore) Get(_ context.Context, id string) (Item, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[id]
	if !ok {
		return Item{}, ErrNotFound
	}
	return it, nil
}

// Pending lists pending items.
func (m *MemoryStore) Pending(_ context.Context) ([]Item, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Item
	for _, it := range m.items {
		if it.Pending() {
			out = append(out, it)
		}
	}
	sortItems(out)
	return out, nil
}

// List returns every item.
func (m *MemoryStore) List(_ context.Context) ([]Item, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Item, 0, len(m.items))
	for _, it := range m.items {
		out = append(out, it)
	}
	sortItems(out)
	return out, nil
}

// Decide records a status transition for a pending item.
func (m *MemoryStore) Decide(_ context.Context, id string, status Status, approver, reason string, at time.Time) (Item, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[id]
	if !ok {
		return Item{}, ErrNotFound
	}
	if !it.Pending() && (it.Status != StatusApproved || status != StatusRevoked) {
		return Item{}, ErrNotPending
	}
	it.Status, it.Approver, it.DecisionReason, it.DecidedAt = status, approver, reason, at
	m.items[id] = it
	return it, nil
}

// MarkUsed records the first use.
func (m *MemoryStore) MarkUsed(_ context.Context, id string, at time.Time) (Item, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[id]
	if !ok {
		return Item{}, ErrNotFound
	}
	if it.Status != StatusApproved {
		return Item{}, ErrNotApproved
	}
	if !it.UsedAt.IsZero() && it.Scope == ScopeOnce {
		return Item{}, ErrAlreadyUsed
	}
	if it.UsedAt.IsZero() {
		it.UsedAt = at
	}
	m.items[id] = it
	return it, nil
}

// Expire moves pending items past their expiry.
func (m *MemoryStore) Expire(_ context.Context, now time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for id, it := range m.items {
		if it.Pending() && !now.Before(it.ExpiresAt) {
			it.Status = StatusExpired
			m.items[id] = it
			n++
		}
	}
	return n, nil
}

func sortItems(items []Item) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j].CreatedAt.Before(items[j-1].CreatedAt); j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}
