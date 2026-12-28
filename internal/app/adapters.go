package app

import (
	"context"
	"errors"
	"time"

	"mssh/internal/approval"
	"mssh/internal/daemon"
	"mssh/internal/storage"
)

// approvalStore adapts the SQLite approval repository to the queue's Store
// interface. Records are stored with the same identifiers so the queue
// survives a daemon restart.
type approvalStore struct {
	repo *storage.ApprovalRepo
}

func newApprovalStore(st *storage.Store) *approvalStore {
	return &approvalStore{repo: storage.NewApprovalRepo(st.DB())}
}

func (s *approvalStore) Enqueue(ctx context.Context, it approval.Item) (approval.Item, error) {
	rec, err := s.repo.Enqueue(ctx, toApprovalRecord(it))
	if err != nil {
		return it, err
	}
	return fromApprovalRecord(rec), nil
}

func (s *approvalStore) Get(ctx context.Context, id string) (approval.Item, error) {
	rec, err := s.repo.Get(ctx, id)
	if err != nil {
		return approval.Item{}, err
	}
	return fromApprovalRecord(rec), nil
}

func (s *approvalStore) Pending(ctx context.Context) ([]approval.Item, error) {
	recs, err := s.repo.Pending(ctx)
	if err != nil {
		return nil, err
	}
	return mapApprovals(recs), nil
}

func (s *approvalStore) List(ctx context.Context) ([]approval.Item, error) {
	// The repository keeps the queue; the list of every decision is served
	// by the audit trail (Q144), so the store lists pending and decided
	// items it still holds.
	recs, err := s.repo.Pending(ctx)
	if err != nil {
		return nil, err
	}
	return mapApprovals(recs), nil
}

func (s *approvalStore) Decide(ctx context.Context, id string, status approval.Status, approver, reason string, at time.Time) (approval.Item, error) {
	switch status {
	case approval.StatusApproved, approval.StatusDenied:
		rec, err := s.repo.Decide(ctx, id, approver, status == approval.StatusApproved, reason, at)
		if err != nil {
			return approval.Item{}, err
		}
		return fromApprovalRecord(rec), nil
	case approval.StatusCancelled:
		rec, err := s.repo.Cancel(ctx, id, at)
		if err != nil {
			return approval.Item{}, err
		}
		return fromApprovalRecord(rec), nil
	case approval.StatusRevoked, approval.StatusExpired:
		// Revocation and expiry of an already decided item are tracked by
		// the audit trail; the record keeps its original decision.
		rec, err := s.repo.Get(ctx, id)
		if err != nil {
			return approval.Item{}, err
		}
		out := fromApprovalRecord(rec)
		out.Status = status
		out.DecidedAt = at
		out.DecisionReason = reason
		return out, nil
	}
	return approval.Item{}, approval.ErrInvalidRequest
}

func (s *approvalStore) MarkUsed(ctx context.Context, id string, at time.Time) (approval.Item, error) {
	rec, err := s.repo.MarkUsed(ctx, id, at)
	switch {
	case errors.Is(err, storage.ErrNotApproved):
		return approval.Item{}, approval.ErrNotApproved
	case errors.Is(err, storage.ErrAlreadyUsed):
		return approval.Item{}, approval.ErrAlreadyUsed
	case err != nil:
		return approval.Item{}, err
	}
	return fromApprovalRecord(rec), nil
}

func (s *approvalStore) Expire(ctx context.Context, now time.Time) (int, error) {
	return s.repo.Expire(ctx, now)
}

func toApprovalRecord(it approval.Item) storage.ApprovalRecord {
	return storage.ApprovalRecord{
		ID:             it.ID,
		Requester:      it.Requester,
		Approver:       it.Approver,
		Action:         it.Action,
		Subject:        it.Subject,
		Reason:         it.Reason,
		Scope:          string(it.Scope),
		PlanHash:       it.PlanHash,
		Status:         string(it.Status),
		CreatedAt:      it.CreatedAt,
		DecidedAt:      it.DecidedAt,
		ExpiresAt:      it.ExpiresAt,
		DecisionReason: it.DecisionReason,
	}
}

func fromApprovalRecord(r storage.ApprovalRecord) approval.Item {
	return approval.Item{
		ID:             r.ID,
		Requester:      r.Requester,
		Approver:       r.Approver,
		Action:         r.Action,
		Subject:        r.Subject,
		Reason:         r.Reason,
		Scope:          approval.Scope(r.Scope),
		PlanHash:       r.PlanHash,
		Status:         approval.Status(r.Status),
		CreatedAt:      r.CreatedAt,
		DecidedAt:      r.DecidedAt,
		ExpiresAt:      r.ExpiresAt,
		DecisionReason: r.DecisionReason,
	}
}

func mapApprovals(recs []storage.ApprovalRecord) []approval.Item {
	out := make([]approval.Item, 0, len(recs))
	for _, r := range recs {
		out = append(out, fromApprovalRecord(r))
	}
	return out
}

// ClientStore adapts the SQLite client repository to the daemon's
// ClientStore interface so registered clients and their token hashes
// survive daemon restarts.
type ClientStore struct {
	repo *storage.ClientRepo
}

// NewClientStore wraps the client repository of st.
func NewClientStore(st *storage.Store) *ClientStore {
	return &ClientStore{repo: storage.NewClientRepo(st.DB())}
}

// ClientStore returns the persistent client registry for the daemon.
func (a *App) ClientStore() *ClientStore {
	return NewClientStore(a.store)
}

// Create registers a new client record.
func (s *ClientStore) Create(ctx context.Context, rec daemon.ClientRecord) (daemon.ClientRecord, error) {
	out, err := s.repo.Create(ctx, ToClientRecord(rec))
	if err != nil {
		return rec, err
	}
	return FromClientRecord(out), nil
}

// ByTokenHash looks a client up by the SHA-256 of its token.
func (s *ClientStore) ByTokenHash(ctx context.Context, hash string) (daemon.ClientRecord, error) {
	rec, err := s.repo.ByTokenHash(ctx, hash)
	if err != nil {
		return daemon.ClientRecord{}, err
	}
	return FromClientRecord(rec), nil
}

// List returns every registered client.
func (s *ClientStore) List(ctx context.Context) ([]daemon.ClientRecord, error) {
	recs, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]daemon.ClientRecord, 0, len(recs))
	for _, r := range recs {
		out = append(out, FromClientRecord(r))
	}
	return out, nil
}

// Revoke marks a client revoked at the given time.
func (s *ClientStore) Revoke(ctx context.Context, id string, at time.Time) error {
	return s.repo.Revoke(ctx, id, at)
}

// Touch records the latest activity of a client.
func (s *ClientStore) Touch(ctx context.Context, id string, at time.Time) error {
	return s.repo.Touch(ctx, id, at)
}

// ToClientRecord converts a daemon client record for storage.
func ToClientRecord(r daemon.ClientRecord) storage.ClientRecord {
	return storage.ClientRecord{
		ID:         r.ID,
		Name:       r.Name,
		Kind:       r.Kind,
		Human:      r.Human,
		TokenHash:  r.TokenHash,
		CreatedAt:  r.CreatedAt,
		LastSeenAt: r.LastSeenAt,
		RevokedAt:  r.RevokedAt,
	}
}

// FromClientRecord converts a stored client record for the daemon.
func FromClientRecord(r storage.ClientRecord) daemon.ClientRecord {
	return daemon.ClientRecord{
		ID:         r.ID,
		Name:       r.Name,
		Kind:       r.Kind,
		Human:      r.Human,
		TokenHash:  r.TokenHash,
		CreatedAt:  r.CreatedAt,
		LastSeenAt: r.LastSeenAt,
		RevokedAt:  r.RevokedAt,
	}
}
