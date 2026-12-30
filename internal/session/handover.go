// Control, observation and handover (Q28-Q34).
//
// A session has exactly one control holder (the writer lease). Any number
// of viewers may observe live and recent output; authentication input is
// hidden from them. Humans may force a takeover; agents may only queue a
// request. Handing control back verifies the actual identity and layers of
// the session and attaches a redacted summary. Sessions are isolated
// between clients: another client (agent) cannot observe, write or request
// control unless a human authorised a transfer and the recipient accepted
// the report.

package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/lease"
	"mssh/internal/policy"
)

// Status values of a control request.
const (
	TakeoverPending   = "pending"
	TakeoverGranted   = "granted"
	TakeoverDenied    = "denied"
	TakeoverExpired   = "expired"
	TakeoverCancelled = "cancelled"
)

// Modes of a granted control request.
const (
	TakeoverDirect = "direct" // the session had no holder
	TakeoverForce  = "force"  // human forced the previous holder out
	TakeoverQueue  = "queue"  // granted after the previous holder released
)

// Status values of a handover report (a control transfer under review).
const (
	TransferPending  = "pending"
	TransferAccepted = "accepted"
	TransferExpired  = "expired"
)

// ControlRequest is an agent's queued request for session control (Q31).
type ControlRequest struct {
	ID              string    `json:"id"`
	Session         ID        `json:"session"`
	Requester       string    `json:"requester"`
	Reason          string    `json:"reason,omitempty"`
	Status          string    `json:"status"`
	Mode            string    `json:"mode,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	ExpiresAt       time.Time `json:"expires_at"`
	DecidedAt       time.Time `json:"decided_at,omitzero"`
	requesterClient policy.ClientInfo
}

// HandoverReport documents a control transfer: what was verified when the
// previous holder handed control back, and a redacted summary of recent
// activity (Q32).
type HandoverReport struct {
	ID           string    `json:"id"`
	Session      ID        `json:"session"`
	From         string    `json:"from"`
	To           string    `json:"to"`
	Status       string    `json:"status"`
	Verified     bool      `json:"verified"`
	Layers       []Layer   `json:"layers"`
	VerifiedUser string    `json:"verified_user,omitempty"`
	VerifiedHost string    `json:"verified_host,omitempty"`
	VerifiedCwd  string    `json:"verified_cwd,omitempty"`
	Detail       string    `json:"detail,omitempty"`
	Summary      string    `json:"summary"`
	Note         string    `json:"note,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	DecidedAt    time.Time `json:"decided_at,omitzero"`
}

// TransferAuthorizer decides whether control may move between two
// clients. A nil authoriser denies every transfer to a non-human client
// (Q34: cross-agent isolation is the default).
type TransferAuthorizer func(ctx context.Context, from, to policy.ClientInfo) error

// Observation is a read-only attachment (Q28).
type Observation struct {
	Attachment
	redact func(string) string
}

// Recent returns the recent output with the configured redaction applied.
func (o *Observation) Recent() []byte {
	b := o.Viewer.Recent()
	if o.redact == nil {
		return b
	}
	return []byte(o.redact(string(b)))
}

// Output receives live output; authentication windows appear as
// HiddenInput instead of the echo.
func (o *Observation) Output() <-chan []byte { return o.Viewer.Output() }

// Write always fails: an observation is read-only.
func (o *Observation) Write([]byte) error {
	return errcode.Wrap(errcode.CodePermissionDenied, "observation is read-only", nil)
}

// HiddenInput is what viewers see instead of the output produced while a
// secret is being entered.
const HiddenInput = "[input hidden]\n"

// Observe attaches a read-only viewer. Another client's session is only
// observable by its owner, a verified human, or the accepted recipient of
// a transfer.
func (m *Manager) Observe(id ID, who policy.ClientInfo) (*Observation, error) {
	s, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	if err := m.canAccess(s, who); err != nil {
		return nil, err
	}
	a, err := m.Attach(id, AttachOptions{Viewer: who.Name, Info: who})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	redact := m.opts.Redact
	s.mu.Unlock()
	return &Observation{Attachment: *a, redact: redact}, nil
}

// canAccess enforces client isolation (Q33, Q34).
func (m *Manager) canAccess(s *Session, who policy.ClientInfo) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.canAccessLocked(who)
}

func (s *Session) canAccessLocked(who policy.ClientInfo) error {
	switch {
	case who.Human:
		return nil
	case s.rec.Client == who.Name:
		return nil
	case s.transfer != nil && s.transfer.Status == TransferAccepted && s.transfer.To == who.Name:
		return nil
	}
	return errcode.Wrap(errcode.CodePermissionDenied, fmt.Sprintf("session %s belongs to another client", s.ID), nil)
}

// RequestControl asks for the writer lease. A human may force the current
// holder out (Q30); an agent is queued behind the holder (Q31) unless the
// session has no holder.
func (m *Manager) RequestControl(id ID, who policy.ClientInfo, reason string) (*ControlRequest, error) {
	s, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	// Another client may only queue a request behind the current holder
	// (Q31); direct grants and forced takeovers need access (Q34).
	accessErr := m.canAccess(s, who)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.holder == nil || s.status != StatusReady {
		return nil, errcode.Wrap(errcode.CodeSessionExpired, "", ErrNotReady)
	}
	now := m.opts.Now()
	cur, has := s.leases.Current(string(id))
	req := &ControlRequest{
		ID: newRequestID(), Session: id, Requester: who.Name, Reason: reason,
		Status: TakeoverGranted, CreatedAt: now,
		requesterClient: policy.ClientInfo{ID: who.ID, Name: who.Name, Kind: who.Kind, Human: false},
	}
	if accessErr != nil && has && !cur.Released && cur.Remaining(now) > 0 {
		req.Status = TakeoverPending
		req.Mode = TakeoverQueue
		req.ExpiresAt = now.Add(m.queueTTL())
		s.requests = append(s.requests, req)
		return req, nil
	}
	if accessErr != nil {
		return nil, accessErr
	}
	switch {
	case !has || cur.Released || cur.Remaining(now) <= 0:
		if _, err := s.leases.Acquire(string(id), who.Name, m.leaseTTL()); err != nil {
			return nil, leaseDenied(err)
		}
		req.Mode = TakeoverDirect
	case cur.Holder == who.Name:
		if _, err := s.leases.Acquire(string(id), who.Name, m.leaseTTL()); err != nil {
			return nil, leaseDenied(err)
		}
		req.Mode = TakeoverDirect
	case who.Human:
		if _, err := s.leases.ForceTakeover(string(id), who.Name, reason); err != nil {
			return nil, leaseDenied(err)
		}
		req.Mode = TakeoverForce
	default:
		req.Status = TakeoverPending
		req.Mode = TakeoverQueue
		req.ExpiresAt = now.Add(m.queueTTL())
		s.requests = append(s.requests, req)
	}
	return req, nil
}

// ReleaseControl gives up the writer lease; the oldest queued request is
// granted next.
func (m *Manager) ReleaseControl(id ID, who policy.ClientInfo) error {
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, has := s.leases.Current(string(id))
	if !has || cur.Holder != who.Name {
		return errcode.Wrap(errcode.CodePermissionDenied, "only the control holder can release control", nil)
	}
	if err := s.leases.Release(string(id), who.Name, cur.Epoch); err != nil {
		return leaseDenied(err)
	}
	s.grantNextLocked()
	return nil
}

// grantNextLocked hands the freed lease to the oldest live request.
func (s *Session) grantNextLocked() {
	now := s.m.opts.Now()
	for _, r := range s.requests {
		if r.Status != TakeoverPending {
			continue
		}
		if !r.ExpiresAt.IsZero() && now.After(r.ExpiresAt) {
			r.Status = TakeoverExpired
			r.DecidedAt = now
			continue
		}
		if r.Requester != s.rec.Client && s.m.transferAuth != nil {
			to := r.requesterClient
			if to.Name == "" {
				to = policy.ClientInfo{Name: r.Requester}
			}
			if err := s.m.transferAuth(context.Background(), s.info, to); err != nil {
				r.Status = TakeoverDenied
				r.DecidedAt = now
				continue
			}
		}
		if _, err := s.leases.Acquire(string(s.ID), r.Requester, s.m.leaseTTL()); err != nil {
			continue
		}
		r.Status = TakeoverGranted
		r.Mode = TakeoverQueue
		r.DecidedAt = now
		// Releasing control to a queued requester is an explicit handover
		// by the previous holder: ownership moves with it.
		s.rec.Client = r.Requester
		if r.requesterClient.Name != "" {
			s.info = r.requesterClient
		} else {
			s.info = policy.ClientInfo{Name: r.Requester}
		}
		s.m.saveRecord(s.snapshotLocked())
		return
	}
}

// CancelControlRequest withdraws a queued request.
func (m *Manager) CancelControlRequest(id ID, requestID string, who policy.ClientInfo) error {
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.requests {
		if r.ID != requestID {
			continue
		}
		if r.Requester != who.Name && !who.Human {
			return errcode.Wrap(errcode.CodePermissionDenied, "only the requester or a human can cancel", nil)
		}
		if r.Status == TakeoverPending {
			r.Status = TakeoverCancelled
			r.DecidedAt = m.opts.Now()
		}
		return nil
	}
	return errcode.Wrap(errcode.CodeNotFound, "", ErrNotFound)
}

// PendingControl lists the queued requests of a session.
func (m *Manager) PendingControl(id ID) []ControlRequest {
	return m.controlRequests(id, func(r *ControlRequest) bool { return r.Status == TakeoverPending })
}

// ControlRequests lists every request of a session.
func (m *Manager) ControlRequests(id ID) []ControlRequest {
	return m.controlRequests(id, func(*ControlRequest) bool { return true })
}

func (m *Manager) controlRequests(id ID, keep func(*ControlRequest) bool) []ControlRequest {
	s, err := m.Get(id)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []ControlRequest
	for _, r := range s.requests {
		if keep(r) {
			out = append(out, *r)
		}
	}
	return out
}

// HandBack moves control from the current holder to another client after
// verifying the session's layers and identity. The recipient must review
// the report and accept it (AcceptHandover) before it gains control. A
// transfer to another agent requires the transfer authoriser (Q34).
func (m *Manager) HandBack(id ID, from, to policy.ClientInfo, note string) (*HandoverReport, error) {
	s, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	if err := m.canAccess(s, from); err != nil {
		return nil, err
	}
	if !to.Human {
		s.mu.Lock()
		auth := m.transferAuth
		owned := s.rec.Client == to.Name
		s.mu.Unlock()
		if !owned && auth == nil {
			return nil, errcode.Wrap(errcode.CodePermissionDenied, "cross-agent transfer requires explicit authorisation", nil)
		}
		if !owned {
			if err := auth(context.Background(), from, to); err != nil {
				return nil, errcode.Wrap(errcode.CodePermissionDenied, "transfer not authorised", err)
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.holder == nil || s.status != StatusReady {
		return nil, errcode.Wrap(errcode.CodeSessionExpired, "", ErrNotReady)
	}
	cur, has := s.leases.Current(string(id))
	if !has || cur.Holder != from.Name {
		return nil, errcode.Wrap(errcode.CodePermissionDenied, "only the control holder can hand back control", nil)
	}
	now := m.opts.Now()
	layers := s.layersSnapshotLocked()
	top := layers[len(layers)-1]
	layer, err := s.verify(context.Background(), s.holder.Shell(), top.User)
	rep := &HandoverReport{
		ID: newRequestID(), Session: id, From: from.Name, To: to.Name, Status: TransferPending,
		Layers: layers, Note: note, CreatedAt: now, ExpiresAt: now.Add(m.transferTTL()),
	}
	if err != nil {
		rep.Detail = "identity could not be verified: " + err.Error()
		s.reports = append(s.reports, rep)
		return rep, errcode.Wrap(errcode.CodeResultUnknown, "hand back refused: "+rep.Detail, ErrVerification)
	}
	layer.Kind = top.Kind
	layer.Index = top.Index
	rep.Verified = true
	rep.VerifiedUser, rep.VerifiedHost, rep.VerifiedCwd = layer.User, layer.Host, layer.Cwd
	rep.Summary = m.summarizeLocked(s, 2048)
	if err := s.leases.Release(string(id), from.Name, cur.Epoch); err != nil {
		return nil, leaseDenied(err)
	}
	s.transfer = rep
	s.reports = append(s.reports, rep)
	s.m.saveRecord(s.snapshotLocked())
	return rep, nil
}

// AcceptHandover lets the recipient take the control it was offered.
func (m *Manager) AcceptHandover(id ID, reportID string, to policy.ClientInfo) error {
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.transfer == nil || s.transfer.ID != reportID {
		return errcode.Wrap(errcode.CodeNotFound, "no such transfer", ErrNotFound)
	}
	if s.transfer.To != to.Name && !to.Human {
		return errcode.Wrap(errcode.CodePermissionDenied, "transfer was offered to another client", nil)
	}
	if s.transfer.Status != TransferPending {
		return errcode.Wrap(errcode.CodeInvalidArgument, fmt.Sprintf("transfer is %s", s.transfer.Status), nil)
	}
	if m.opts.Now().After(s.transfer.ExpiresAt) {
		return errcode.Wrap(errcode.CodeInvalidArgument, "transfer offer expired", nil)
	}
	if _, err := s.leases.Acquire(string(id), to.Name, m.leaseTTL()); err != nil {
		return leaseDenied(err)
	}
	s.transfer.Status = TransferAccepted
	s.transfer.DecidedAt = m.opts.Now()
	s.rec.Client = to.Name
	s.info = policy.ClientInfo{ID: to.ID, Name: to.Name, Kind: to.Kind, Human: to.Human}
	s.m.saveRecord(s.snapshotLocked())
	return nil
}

// HandoverReports lists the transfers recorded for a session.
func (m *Manager) HandoverReports(id ID) []HandoverReport {
	s, err := m.Get(id)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]HandoverReport, 0, len(s.reports))
	for _, r := range s.reports {
		out = append(out, *r)
	}
	return out
}

// ExpireHandovers times out queued requests and unaccepted transfers.
func (m *Manager) ExpireHandovers(now time.Time) {
	m.mu.Lock()
	sessions := slices.Collect(maps.Values(m.sess))
	m.mu.Unlock()
	for _, s := range sessions {
		s.mu.Lock()
		for _, r := range s.requests {
			if r.Status == TakeoverPending && now.After(r.ExpiresAt) {
				r.Status = TakeoverExpired
				r.DecidedAt = now
			}
		}
		if s.transfer != nil && s.transfer.Status == TransferPending && now.After(s.transfer.ExpiresAt) {
			s.transfer.Status = TransferExpired
			s.transfer.DecidedAt = now
			s.transfer = nil
		}
		s.mu.Unlock()
	}
}

// SetTransferAuthorizer installs (or removes, with nil) the authoriser
// for cross-agent transfers.
func (m *Manager) SetTransferAuthorizer(auth TransferAuthorizer) {
	m.mu.Lock()
	m.transferAuth = auth
	m.mu.Unlock()
}

// Now returns the manager clock (tests).
func (m *Manager) Now() time.Time { return m.opts.Now() }

func (m *Manager) leaseTTL() time.Duration {
	if m.opts.LeaseTTL > 0 {
		return m.opts.LeaseTTL
	}
	return DefaultLeaseTTL
}

func (m *Manager) queueTTL() time.Duration {
	if m.opts.TakeoverQueueTTL > 0 {
		return m.opts.TakeoverQueueTTL
	}
	return DefaultTakeoverQueueTTL
}

func (m *Manager) transferTTL() time.Duration {
	if m.opts.TransferTTL > 0 {
		return m.opts.TransferTTL
	}
	return DefaultTransferTTL
}

func (m *Manager) summarizeLocked(s *Session, limit int) string {
	recent := string(s.holder.Shell().Recent())
	if m.opts.Redact != nil {
		recent = m.opts.Redact(recent)
	}
	recent = strings.TrimSpace(recent)
	if len(recent) > limit {
		recent = "…" + recent[len(recent)-limit:]
	}
	return recent
}

func (s *Session) layersSnapshotLocked() []Layer {
	out := make([]Layer, len(s.layers))
	copy(out, s.layers)
	return out
}

// leaseDenied maps lease errors to stable error codes.
func leaseDenied(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, lease.ErrTaken), errors.Is(err, lease.ErrNotHolder):
		return errcode.Wrap(errcode.CodePermissionDenied, "", err)
	case errors.Is(err, lease.ErrStale):
		return errcode.Wrap(errcode.CodeSessionTakenOver, "control was taken over by another client", err)
	case errors.Is(err, lease.ErrExpired):
		return errcode.Wrap(errcode.CodeSessionTakenOver, "control lease expired", err)
	case errors.Is(err, lease.ErrReleased):
		return errcode.Wrap(errcode.CodePermissionDenied, "control lease was revoked", err)
	default:
		return err
	}
}

// newRequestID returns a short opaque identifier.
func newRequestID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("r-%d", time.Now().UnixNano())
	}
	return "r-" + hex.EncodeToString(b[:])
}

// WriteSecret sends an authentication input while hiding the output
// produced until the end of that line from every viewer (Q28).
func (a *Attachment) WriteSecret(b []byte) error {
	if err := a.write(b, true); err != nil {
		return err
	}
	return nil
}

func (a *Attachment) write(b []byte, secret bool) error {
	if a.Lease == nil {
		return errcode.Wrap(errcode.CodePermissionDenied, "attachment is read-only", nil)
	}
	a.Session.mu.Lock()
	h := a.Session.holder
	a.Session.mu.Unlock()
	if secret && h != nil {
		h.HideInput()
	}
	if cur, ok := a.Session.leases.Current(string(a.Session.ID)); ok && a.Lease != nil && cur.Epoch > a.Lease.Epoch && cur.Holder != a.Lease.Holder {
		return errcode.Wrap(errcode.CodeSessionTakenOver, "control was taken over by another client", nil)
	}
	return leaseDenied(a.Session.leases.WithWrite(string(a.Session.ID), a.Lease.Holder, a.Lease.Epoch, func() error {
		return a.Viewer.Send(b)
	}))
}
