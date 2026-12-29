package session

import (
	"errors"

	"mssh/internal/errcode"
	"mssh/internal/lease"
	"mssh/internal/policy"
)

// CheckAccess reports whether who may access the session (Q33, Q34): a
// human client, the session's owner or a client that was handed control.
func (m *Manager) CheckAccess(id ID, who policy.ClientInfo) error {
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	return m.canAccess(s, who)
}

// Lease returns a copy of the session's current write lease. The second
// result is false when no lease was ever taken for the session.
func (s *Session) Lease() (lease.Lease, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.leases.Current(string(s.ID))
	if !ok || l == nil {
		return lease.Lease{}, false
	}
	return *l, true
}

// AcquireControl acquires or renews the single-writer lease for who. Access
// is enforced (Q34); an active lease held by another client fails with
// PERMISSION_DENIED.
func (m *Manager) AcquireControl(id ID, who policy.ClientInfo) (*lease.Lease, error) {
	s, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	if err := m.canAccess(s, who); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.holder == nil || s.status != StatusReady {
		return nil, errcode.Wrap(errcode.CodeSessionExpired, "", ErrNotReady)
	}
	l, err := s.leases.Acquire(string(id), who.Name, m.leaseTTL())
	if err != nil {
		return nil, leaseDenied(err)
	}
	s.rec.LastActive = m.opts.Now()
	return l, nil
}

// Write sends b to the session shell under the caller's write lease (Q29,
// Q30). The lease is validated atomically with the send so a takeover cannot
// interleave between the check and the write.
func (s *Session) Write(holder string, epoch uint64, b []byte) error {
	s.mu.Lock()
	h, status, paused := s.holder, s.status, s.paused
	cur, has := s.leases.Current(string(s.ID))
	s.mu.Unlock()
	if h == nil || status != StatusReady {
		return errcode.Wrap(errcode.CodeSessionExpired, "", ErrNotReady)
	}
	if paused {
		return errcode.Wrap(errcode.CodePermissionDenied, "", ErrWritePaused)
	}
	if has && cur != nil && epoch < cur.Epoch {
		return errcode.Wrap(errcode.CodeSessionTakenOver, "control was taken over by another client", lease.ErrStale)
	}
	err := s.leases.WithWrite(string(s.ID), holder, epoch, func() error { return h.Shell().Send(b) })
	if err != nil {
		switch {
		case errors.Is(err, lease.ErrNone), errors.Is(err, lease.ErrReleased):
			return errcode.Wrap(errcode.CodeSessionTakenOver, "control lease expired", err)
		}
		return leaseDenied(err)
	}
	s.mu.Lock()
	s.rec.LastActive = s.m.opts.Now()
	s.mu.Unlock()
	return nil
}

// Resize changes the session PTY size under the caller's write lease.
func (s *Session) Resize(holder string, epoch uint64, rows, cols uint16) error {
	s.mu.Lock()
	h, status, paused := s.holder, s.status, s.paused
	s.mu.Unlock()
	if h == nil || status != StatusReady {
		return errcode.Wrap(errcode.CodeSessionExpired, "", ErrNotReady)
	}
	if paused {
		return errcode.Wrap(errcode.CodePermissionDenied, "", ErrWritePaused)
	}
	err := s.leases.WithWrite(string(s.ID), holder, epoch, func() error { return h.Shell().Resize(rows, cols) })
	if err != nil {
		switch {
		case errors.Is(err, lease.ErrNone), errors.Is(err, lease.ErrReleased):
			return errcode.Wrap(errcode.CodeSessionTakenOver, "control lease expired", err)
		}
		return leaseDenied(err)
	}
	return nil
}

// PendingControllers returns the names of the clients whose control requests
// on the session are still pending.
func (m *Manager) PendingControllers(id ID) []string {
	reqs := m.ControlRequests(id)
	out := make([]string, 0, len(reqs))
	for _, r := range reqs {
		if r.Status == TakeoverPending {
			out = append(out, r.Requester)
		}
	}
	return out
}
