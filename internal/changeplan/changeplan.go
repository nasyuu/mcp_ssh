// Package changeplan owns the lifecycle of a previewed change plan (Q97,
// Q131): creation freezes the operation scope, arguments and configuration
// revision under a content hash; the plan can be queried, executed and
// cancelled, and execution and cancellation race towards one terminal state.
//
// The package is intentionally domain-neutral: callers store their frozen
// request and preview diff as opaque JSON so the same lifecycle serves file
// synchronisation and host configuration changes.
package changeplan

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"sync"
	"time"
)

// Status is the lifecycle state of a plan.
type Status string

// Plan states.
const (
	Pending   Status = "pending"
	Running   Status = "running"
	Applied   Status = "applied"
	Cancelled Status = "cancelled"
	Failed    Status = "failed"
	Expired   Status = "expired"
)

// Terminal reports whether the plan has reached a final state that can never
// change again.
func (s Status) Terminal() bool {
	switch s {
	case Applied, Cancelled, Failed, Expired:
		return true
	}
	return false
}

// DefaultTTL is how long an unexecuted plan stays valid by default.
const DefaultTTL = 30 * time.Minute

// Lifecycle errors. Callers map them onto their stable error codes.
var (
	ErrNotFound = errors.New("changeplan: plan not found")
	ErrExpired  = errors.New("changeplan: plan expired")
	ErrConflict = errors.New("changeplan: plan state conflict")
	ErrTerminal = errors.New("changeplan: plan already finished")
	ErrInvalid  = errors.New("changeplan: invalid plan")
)

// Plan is the immutable request plus its mutable lifecycle record. Frozen
// holds the exact operation (scope, arguments, revision) the preview was
// computed from; Diff holds the previewed changes. Both are opaque JSON.
type Plan struct {
	ID              string          `json:"id"`
	Kind            string          `json:"kind"`
	Owner           string          `json:"owner"`
	Status          Status          `json:"status"`
	Hash            string          `json:"hash"`
	Revision        string          `json:"revision,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
	ExpiresAt       time.Time       `json:"expires_at,omitempty"`
	StartedAt       time.Time       `json:"started_at,omitempty"`
	FinishedAt      time.Time       `json:"finished_at,omitempty"`
	ApprovalID      string          `json:"approval_id,omitempty"`
	CancelRequested bool            `json:"cancel_requested,omitempty"`
	Frozen          json.RawMessage `json:"frozen,omitempty"`
	Diff            json.RawMessage `json:"diff,omitempty"`
	Result          json.RawMessage `json:"result,omitempty"`
	Error           string          `json:"error,omitempty"`
}

func (p Plan) clone() Plan {
	c := p
	c.Frozen = cloneRaw(p.Frozen)
	c.Diff = cloneRaw(p.Diff)
	c.Result = cloneRaw(p.Result)
	return c
}

func cloneRaw(b json.RawMessage) json.RawMessage {
	if b == nil {
		return nil
	}
	return append(json.RawMessage(nil), b...)
}

// Store persists plans across daemon restarts. Save is called after every
// state change.
type Store interface {
	Load(ctx context.Context) ([]Plan, error)
	Save(ctx context.Context, p Plan) error
}

// Options configures Open.
type Options struct {
	Now   func() time.Time
	TTL   time.Duration
	Store Store
}

// Spec is the input of Create. Hash may be supplied by the caller; when
// empty it is derived from Kind, Revision, Frozen and Diff.
type Spec struct {
	Owner      string
	Kind       string
	Revision   string
	Hash       string
	ApprovalID string
	Frozen     json.RawMessage
	Diff       json.RawMessage
	// TTL overrides the manager default for this plan.
	TTL time.Duration
}

// Manager owns all plans in memory and mirrors every change to the Store.
type Manager struct {
	mu      sync.Mutex
	plans   map[string]*Plan
	now     func() time.Time
	ttl     time.Duration
	store   Store
	cancels map[string]context.CancelFunc
}

// Open loads persisted plans and settles any plan that was running when the
// daemon stopped: it can never finish, so it becomes terminal (cancelled if
// cancellation was requested, failed otherwise) instead of staying stuck.
func Open(ctx context.Context, opts Options) (*Manager, error) {
	m := &Manager{
		plans:   map[string]*Plan{},
		now:     opts.Now,
		ttl:     opts.TTL,
		store:   opts.Store,
		cancels: map[string]context.CancelFunc{},
	}
	if m.now == nil {
		m.now = time.Now
	}
	if m.ttl <= 0 {
		m.ttl = DefaultTTL
	}
	if m.store != nil {
		loaded, err := m.store.Load(ctx)
		if err != nil {
			return nil, err
		}
		for i := range loaded {
			p := loaded[i].clone()
			m.plans[p.ID] = &p
		}
		for _, p := range m.plans {
			if p.Status != Running {
				continue
			}
			now := m.now()
			p.FinishedAt = now
			p.UpdatedAt = now
			if p.CancelRequested {
				p.Status = Cancelled
			} else {
				p.Status = Failed
				p.Error = "interrupted by daemon restart"
			}
			p.Result = nil
			if err := m.save(ctx, *p); err != nil {
				return nil, err
			}
		}
	}
	return m, nil
}

func (m *Manager) save(ctx context.Context, p Plan) error {
	if m.store == nil {
		return nil
	}
	return m.store.Save(ctx, p.clone())
}

// ComputeHash binds the plan identity, configuration revision, frozen
// arguments and previewed diff into one content hash (Q131).
func ComputeHash(kind, revision string, frozen, diff json.RawMessage) string {
	payload := struct {
		Kind     string          `json:"kind"`
		Revision string          `json:"revision"`
		Frozen   json.RawMessage `json:"frozen"`
		Diff     json.RawMessage `json:"diff"`
	}{Kind: kind, Revision: revision, Frozen: frozen, Diff: diff}
	b, _ := json.Marshal(payload)
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "plan_" + hex.EncodeToString(b[:]), nil
}

// Create freezes a new pending plan owned by spec.Owner.
func (m *Manager) Create(ctx context.Context, spec Spec) (Plan, error) {
	if spec.Owner == "" || spec.Kind == "" || len(spec.Frozen) == 0 || spec.TTL < 0 {
		return Plan{}, ErrInvalid
	}
	id, err := newID()
	if err != nil {
		return Plan{}, err
	}
	now := m.now()
	ttl := m.ttl
	if spec.TTL > 0 {
		ttl = spec.TTL
	}
	hash := spec.Hash
	if hash == "" {
		hash = ComputeHash(spec.Kind, spec.Revision, spec.Frozen, spec.Diff)
	}
	p := Plan{
		ID:         id,
		Kind:       spec.Kind,
		Owner:      spec.Owner,
		Status:     Pending,
		Hash:       hash,
		Revision:   spec.Revision,
		CreatedAt:  now,
		UpdatedAt:  now,
		ExpiresAt:  now.Add(ttl),
		ApprovalID: spec.ApprovalID,
		Frozen:     cloneRaw(spec.Frozen),
		Diff:       cloneRaw(spec.Diff),
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.save(ctx, p); err != nil {
		return Plan{}, err
	}
	stored := p.clone()
	m.plans[id] = &stored
	return p.clone(), nil
}

// owned returns the plan when id exists and belongs to owner. A missing plan
// and another owner's plan are indistinguishable (ErrNotFound).
func (m *Manager) ownedLocked(id, owner string) (*Plan, error) {
	p, ok := m.plans[id]
	if !ok || p.Owner != owner {
		return nil, ErrNotFound
	}
	return p, nil
}

// expireLocked moves a pending plan past its TTL to the expired terminal
// state. Running and terminal plans are never expired.
func (m *Manager) expireLocked(ctx context.Context, p *Plan) error {
	if p.Status != Pending {
		return nil
	}
	now := m.now()
	if now.Before(p.ExpiresAt) {
		return nil
	}
	p.Status = Expired
	p.FinishedAt = now
	p.UpdatedAt = now
	return m.save(ctx, *p)
}

// Get returns the plan for owner, settling a pending plan whose TTL elapsed.
func (m *Manager) Get(ctx context.Context, id, owner string) (Plan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.ownedLocked(id, owner)
	if err != nil {
		return Plan{}, err
	}
	if err := m.expireLocked(ctx, p); err != nil {
		return Plan{}, err
	}
	return p.clone(), nil
}

// List returns owner's plans ordered by creation time and ID.
func (m *Manager) List(ctx context.Context, owner string) ([]Plan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Plan, 0)
	for _, p := range m.plans {
		if p.Owner != owner {
			continue
		}
		if err := m.expireLocked(ctx, p); err != nil {
			return nil, err
		}
		out = append(out, p.clone())
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// Begin transitions a pending plan to running and returns a context that is
// cancelled when the owner requests cancellation. Only one caller can begin
// a plan; concurrent callers get ErrConflict.
func (m *Manager) Begin(ctx context.Context, id, owner string) (context.Context, Plan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.ownedLocked(id, owner)
	if err != nil {
		return nil, Plan{}, err
	}
	if err := m.expireLocked(ctx, p); err != nil {
		return nil, Plan{}, err
	}
	switch p.Status {
	case Pending:
	case Running:
		return nil, Plan{}, ErrConflict
	case Expired:
		return nil, Plan{}, ErrExpired
	default:
		return nil, Plan{}, ErrTerminal
	}
	now := m.now()
	p.Status = Running
	p.StartedAt = now
	p.UpdatedAt = now
	if err := m.save(ctx, *p); err != nil {
		// Roll the transition back so a failed persist never leaves a
		// phantom running plan behind.
		p.Status = Pending
		p.StartedAt = time.Time{}
		return nil, Plan{}, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	m.cancels[id] = cancel
	return runCtx, p.clone(), nil
}

// Cancel moves a pending plan straight to cancelled and requests
// cancellation of a running plan. Repeating Cancel on an already cancelled
// plan is idempotent. A plan cancelled while running settles as cancelled
// when the executor calls Finish, even if the executor reported success.
func (m *Manager) Cancel(ctx context.Context, id, owner string) (Plan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.ownedLocked(id, owner)
	if err != nil {
		return Plan{}, err
	}
	switch p.Status {
	case Pending:
		if err := m.expireLocked(ctx, p); err != nil {
			return Plan{}, err
		}
		if p.Status == Expired {
			return Plan{}, ErrTerminal
		}
		now := m.now()
		p.Status = Cancelled
		p.FinishedAt = now
		p.UpdatedAt = now
		if err := m.save(ctx, *p); err != nil {
			return Plan{}, err
		}
		return p.clone(), nil
	case Running:
		if !p.CancelRequested {
			p.CancelRequested = true
			p.UpdatedAt = m.now()
			if err := m.save(ctx, *p); err != nil {
				return Plan{}, err
			}
		}
		if cancel, ok := m.cancels[id]; ok {
			cancel()
		}
		return p.clone(), nil
	case Cancelled:
		return p.clone(), nil
	default:
		return Plan{}, ErrTerminal
	}
}

// Finish settles a running plan. It is the only path to applied/failed. If
// cancellation was requested meanwhile the terminal state is cancelled and
// the reported result is discarded, so execution and cancellation never both
// report success.
func (m *Manager) Finish(ctx context.Context, id string, status Status, result json.RawMessage, errMsg string) (Plan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.plans[id]
	if !ok {
		return Plan{}, ErrNotFound
	}
	now := m.now()
	if p.Status == Pending {
		// A caller that never began the plan cannot settle it.
		if err := m.expireLocked(ctx, p); err != nil {
			return Plan{}, err
		}
		if p.Status == Pending {
			p.Status = Failed
			p.FinishedAt = now
			p.UpdatedAt = now
			p.Error = errMsg
			if p.Error == "" {
				p.Error = "execution failed"
			}
			if err := m.save(ctx, *p); err != nil {
				return Plan{}, err
			}
			return p.clone(), nil
		}
		return Plan{}, ErrTerminal
	}
	if p.Status != Running {
		return Plan{}, ErrTerminal
	}
	switch status {
	case Applied, Failed:
	default:
		return Plan{}, ErrInvalid
	}
	if p.CancelRequested {
		p.Status = Cancelled
		p.Result = nil
		p.Error = ""
	} else {
		p.Status = status
		if status == Applied {
			p.Result = cloneRaw(result)
			p.Error = ""
		} else {
			p.Result = nil
			p.Error = errMsg
			if p.Error == "" {
				p.Error = "execution failed"
			}
		}
	}
	p.FinishedAt = now
	p.UpdatedAt = now
	if err := m.save(ctx, *p); err != nil {
		return Plan{}, err
	}
	if cancel, ok := m.cancels[id]; ok {
		cancel()
		delete(m.cancels, id)
	}
	return p.clone(), nil
}
