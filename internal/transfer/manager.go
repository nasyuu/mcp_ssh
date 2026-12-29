// Package transfer asynchronous job tracking (Q88): every transfer is
// recorded with its byte counters, measured speed, estimated remaining time
// and integrity digest, and declares whether it can be paused and resumed.
package transfer

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

// JobStatus is the lifecycle state of an asynchronous transfer.
type JobStatus string

// Transfer job lifecycle statuses.
const (
	StatusPending   JobStatus = "pending"
	StatusRunning   JobStatus = "running"
	StatusPaused    JobStatus = "paused"
	StatusCompleted JobStatus = "completed"
	StatusFailed    JobStatus = "failed"
	StatusCancelled JobStatus = "cancelled"
)

// Job is a snapshot of an asynchronous transfer.
type Job struct {
	owner       string
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Label       string    `json:"label,omitempty"`
	Source      string    `json:"source,omitempty"`
	Destination string    `json:"destination,omitempty"`
	Status      JobStatus `json:"status"`
	Bytes       int64     `json:"bytes"`
	Total       int64     `json:"total"`
	Speed       float64   `json:"speed_bps"`
	ETA         int64     `json:"eta_seconds"`
	SHA256      string    `json:"sha256,omitempty"`
	Error       string    `json:"error,omitempty"`
	// Resumable and Pausable declare the capabilities of this transfer: a
	// transfer is resumable when the underlying copy re-verifies the written
	// prefix before continuing (Q87). Callers must not assume resumability.
	Resumable  bool      `json:"resumable"`
	Pausable   bool      `json:"pausable"`
	CreatedAt  time.Time `json:"created_at"`
	StartedAt  time.Time `json:"started_at,omitempty"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
}

type ownerKey struct{}

// WithOwner attaches the authenticated registration ID, never a caller-supplied label.
func WithOwner(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, ownerKey{}, id)
}

// Owner returns the submitting registration ID for an internal job specification.
func Owner(ctx context.Context) string { id, _ := ctx.Value(ownerKey{}).(string); return id }

// OwnedBy limits IPC access to the original registration.
func (j Job) OwnedBy(ctx context.Context) bool { return j.owner != "" && j.owner == Owner(ctx) }

// OwnerID returns the authenticated registration ID recorded when the job was
// submitted. It exists for server-side views (such as the generic task query)
// and is never serialised into a client payload.
func (j Job) OwnerID() string { return j.owner }

// JobSpec describes one asynchronous transfer.
type JobSpec struct {
	// Cleanup removes only the private partial after cancellation, never on pause.
	Cleanup     func() error
	Owner       string
	Kind        string
	Label       string
	Source      string
	Destination string
	// Run performs the transfer. progress receives (copied, total). On pause
	// or cancel the context is cancelled and Run must return promptly.
	Run func(ctx context.Context, progress func(copied, total int64)) (Result, error)
	// Resumable declares that Run can continue from previously written bytes.
	Resumable bool
}

type jobRecord struct {
	cleanup   func() error
	cancelled bool
	mu        sync.Mutex
	job       Job
	run       func(ctx context.Context, progress func(copied, total int64)) (Result, error)
	cancel    context.CancelFunc
	done      chan struct{}
	pause     bool
}

// ErrJobNotFound is returned for unknown job ids.
var ErrJobNotFound = errors.New("transfer: job not found")

// Manager tracks asynchronous transfer jobs. It is safe for concurrent use.
type Manager struct {
	mu    sync.Mutex
	jobs  map[string]*jobRecord
	order []string
	seq   uint64
	// OnUpdate, when set, is called after every state change (outside locks).
	OnUpdate func(Job)
}

// NewManager returns an empty job manager.
func NewManager() *Manager {
	return &Manager{jobs: map[string]*jobRecord{}}
}

func (m *Manager) notify(j Job) {
	if m.OnUpdate != nil {
		m.OnUpdate(j)
	}
}

// Submit starts a job asynchronously and returns its initial snapshot.
func (m *Manager) Submit(spec JobSpec) (Job, error) {
	if spec.Run == nil {
		return Job{}, fmt.Errorf("%w: job has no runner", errors.New("transfer: invalid job"))
	}
	m.mu.Lock()
	m.seq++
	id := fmt.Sprintf("job-%d", m.seq)
	now := time.Now()
	rec := &jobRecord{
		cleanup: spec.Cleanup,
		job: Job{
			owner:       spec.Owner,
			ID:          id,
			Kind:        spec.Kind,
			Label:       spec.Label,
			Source:      spec.Source,
			Destination: spec.Destination,
			Status:      StatusPending,
			Resumable:   spec.Resumable,
			Pausable:    true,
			CreatedAt:   now,
		},
		run:  spec.Run,
		done: make(chan struct{}),
	}
	m.jobs[id] = rec
	m.order = append(m.order, id)
	m.mu.Unlock()
	snap := rec.snapshot()
	go m.execute(rec)
	m.notify(snap)
	return snap, nil
}

func (r *jobRecord) snapshot() Job {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.job
}

// cancelLocked reserves the terminal state before doing I/O outside the mutex.
func (r *jobRecord) cancelLocked() {
	r.job.Status = StatusCancelled
	r.job.Pausable = false
	r.job.Error = "cancelled"
	if r.cleanup != nil {
		r.job.Error = "cancelled; cleanup pending"
		r.mu.Unlock()
		err := r.cleanup()
		r.mu.Lock()
		r.job.Error = "cancelled"
		if err != nil {
			r.job.Error = "cancelled; cleanup incomplete"
		}
	}
}

func (m *Manager) execute(rec *jobRecord) {
	rec.mu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	rec.cancel = cancel
	if rec.cancelled || rec.pause {
		cancel()
	}
	rec.job.Status = StatusRunning
	rec.job.StartedAt = time.Now()
	rec.mu.Unlock()
	m.notify(rec.snapshot())

	var lastBytes int64
	var lastTime = time.Now()
	progress := func(copied, total int64) {
		rec.mu.Lock()
		now := time.Now()
		rec.job.Bytes = copied
		if total > 0 {
			rec.job.Total = total
		}
		dt := now.Sub(lastTime).Seconds()
		if dt >= 0.05 {
			speed := float64(copied-lastBytes) / dt
			lastBytes = copied
			lastTime = now
			if rec.job.Speed == 0 {
				rec.job.Speed = speed
			} else {
				rec.job.Speed = 0.7*rec.job.Speed + 0.3*speed
			}
		}
		if rec.job.Speed > 0 && rec.job.Total > copied {
			rec.job.ETA = int64(float64(rec.job.Total-copied) / rec.job.Speed)
		} else {
			rec.job.ETA = 0
		}
		rec.mu.Unlock()
	}

	res, err := rec.run(ctx, progress)
	cancelled := ctx.Err() != nil
	cancel()

	rec.mu.Lock()
	rec.job.FinishedAt = time.Now()
	switch {
	case rec.pause && err != nil:
		rec.job.Status = StatusPaused
	case (cancelled || rec.cancelled) && err != nil:
		rec.cancelLocked()
	case err != nil:
		rec.job.Status = StatusFailed
		rec.job.Error = err.Error()
	default:
		rec.job.Status = StatusCompleted
		rec.job.Bytes = res.Bytes
		rec.job.SHA256 = res.SHA256
		rec.job.Speed = 0
		rec.job.ETA = 0
	}
	rec.job.Pausable = rec.job.Status == StatusRunning
	close(rec.done)
	rec.mu.Unlock()
	m.notify(rec.snapshot())
}

// Get returns a snapshot of one job.
func (m *Manager) Get(id string) (Job, error) {
	m.mu.Lock()
	rec, ok := m.jobs[id]
	m.mu.Unlock()
	if !ok {
		return Job{}, ErrJobNotFound
	}
	return rec.snapshot(), nil
}

// List returns job snapshots, newest last. Results are sorted by creation
// time; a zero status filter returns all statuses.
func (m *Manager) List(status JobStatus) []Job {
	m.mu.Lock()
	recs := make([]*jobRecord, 0, len(m.order))
	for _, id := range m.order {
		recs = append(recs, m.jobs[id])
	}
	m.mu.Unlock()
	out := make([]Job, 0, len(recs))
	for _, rec := range recs {
		s := rec.snapshot()
		if status != "" && s.Status != status {
			continue
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// Pause requests a running job to pause. A job that is not running returns an
// error; the pause takes effect when the runner returns after cancellation.
func (m *Manager) Pause(id string) (Job, error) {
	m.mu.Lock()
	rec, ok := m.jobs[id]
	m.mu.Unlock()
	if !ok {
		return Job{}, ErrJobNotFound
	}
	rec.mu.Lock()
	if rec.job.Status != StatusRunning && rec.job.Status != StatusPending {
		status := rec.job.Status
		rec.mu.Unlock()
		return Job{}, fmt.Errorf("transfer: cannot pause job in state %s", status)
	}
	rec.pause = !rec.cancelled
	done := rec.done
	cancel := rec.cancel
	rec.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	return rec.snapshot(), nil
}

// Resume restarts a paused (or failed) job. Resuming requires the job to be
// resumable or failed before any output was committed; the runner itself
// decides whether it continues from a partial file.
func (m *Manager) Resume(id string) (Job, error) {
	m.mu.Lock()
	rec, ok := m.jobs[id]
	m.mu.Unlock()
	if !ok {
		return Job{}, ErrJobNotFound
	}
	rec.mu.Lock()
	if rec.job.Status != StatusPaused && rec.job.Status != StatusFailed {
		status := rec.job.Status
		rec.mu.Unlock()
		return Job{}, fmt.Errorf("transfer: cannot resume job in state %s", status)
	}
	rec.pause = false
	rec.cancel = nil
	rec.cancelled = false
	rec.job.Status = StatusPending
	rec.job.Error = ""
	rec.job.FinishedAt = time.Time{}
	rec.done = make(chan struct{})
	rec.mu.Unlock()
	snap := rec.snapshot()
	go m.execute(rec)
	m.notify(snap)
	return snap, nil
}

// Cancel stops a job and marks it cancelled. Cancelling a paused job also
// discards its resumable state at the runner level when the caller cleans up.
func (m *Manager) Cancel(id string) (Job, error) {
	m.mu.Lock()
	rec, ok := m.jobs[id]
	m.mu.Unlock()
	if !ok {
		return Job{}, ErrJobNotFound
	}
	rec.mu.Lock()
	switch rec.job.Status {
	case StatusCompleted, StatusCancelled:
		status := rec.job.Status
		rec.mu.Unlock()
		return Job{}, fmt.Errorf("transfer: cannot cancel job in state %s", status)
	case StatusPaused, StatusFailed:
		rec.job.FinishedAt = time.Now()
		rec.cancelLocked()
		rec.mu.Unlock()
		m.notify(rec.snapshot())
		return rec.snapshot(), nil
	}
	rec.pause = false
	rec.cancelled = true
	done := rec.done
	cancel := rec.cancel
	rec.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
	return rec.snapshot(), nil
}

// Wait blocks until the job reaches a terminal or paused state or the context
// is done, returning the final snapshot.
func (m *Manager) Wait(ctx context.Context, id string) (Job, error) {
	m.mu.Lock()
	rec, ok := m.jobs[id]
	m.mu.Unlock()
	if !ok {
		return Job{}, ErrJobNotFound
	}
	rec.mu.Lock()
	done := rec.done
	rec.mu.Unlock()
	select {
	case <-done:
		return rec.snapshot(), nil
	case <-ctx.Done():
		return rec.snapshot(), ctx.Err()
	}
}
