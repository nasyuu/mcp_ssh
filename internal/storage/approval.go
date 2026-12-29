package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Approval statuses (Q129): a record is pending until it is approved, denied,
// cancelled (withdrawn) or expired, and it never returns to pending.
const (
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusDenied    = "denied"
	StatusCancelled = "cancelled"
	StatusRevoked   = "revoked"
	StatusExpired   = "expired"
)

// Approval scopes (Q130): once is the default; the others limit a decision to
// a task, a session, a period, a plan or a template version.
const (
	ScopeOnce     = "once"
	ScopeTask     = "task"
	ScopeSession  = "session"
	ScopeTime     = "time"
	ScopePlan     = "plan"
	ScopeTemplate = "template"
)

var scopes = []string{ScopeOnce, ScopeTask, ScopeSession, ScopeTime, ScopePlan, ScopeTemplate}

// ApprovalRecord is one entry of the approval queue. Subject is the JSON
// document describing what is being approved and is opaque to the store.
// DecidedAt is zero until the record leaves pending; ExpiresAt zero means no
// expiry.
type ApprovalRecord struct {
	ID             string
	Requester      string
	Approver       string
	Action         string
	Subject        string
	Reason         string
	Scope          string
	PlanHash       string
	Status         string
	CreatedAt      time.Time
	DecidedAt      time.Time
	ExpiresAt      time.Time
	DecisionReason string
	UsedAt         time.Time // zero until a once-scoped approval is consumed (Q130)
}

// ApprovalRepo persists the approval queue. It enforces the queue's invariants
// itself: an approval is created pending, only pending records can be decided,
// and the requester can never be the approver (no self-approval).
type ApprovalRepo struct {
	db  *sql.DB
	now func() time.Time
}

// NewApprovalRepo returns a repository backed by db, which must have the
// schema migrated.
func NewApprovalRepo(db *sql.DB) *ApprovalRepo {
	return &ApprovalRepo{db: db, now: time.Now}
}

const approvalColumns = "id, requester, approver, action, subject, reason, scope, plan_hash, status, " +
	"created_at, decided_at, expires_at, decision_reason, used_at"

// Enqueue adds rec to the queue as a pending record and returns it with the
// fields the store assigns: a random ID when rec.ID is empty and CreatedAt
// when it is zero. Status, Approver, DecidedAt and DecisionReason are
// discarded so a queued request always starts undecided.
//
// ErrInvalid is returned for an empty requester, action or subject, or for a
// scope outside the known scopes. ErrDuplicate is returned while a pending
// record for the same action and subject exists; after that record is decided
// the same request can be queued again.
func (r *ApprovalRepo) Enqueue(ctx context.Context, rec ApprovalRecord) (ApprovalRecord, error) {
	if rec.Requester == "" || rec.Action == "" || rec.Subject == "" {
		return ApprovalRecord{}, fmt.Errorf("%w: requester, action and subject must not be empty", ErrInvalid)
	}
	if !validScope(rec.Scope) {
		return ApprovalRecord{}, fmt.Errorf("%w: scope %q is not one of %s", ErrInvalid, rec.Scope, strings.Join(scopes, ", "))
	}
	if rec.ID == "" {
		id, err := newID()
		if err != nil {
			return ApprovalRecord{}, err
		}
		rec.ID = id
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = r.now().UTC()
	}
	rec.Status = StatusPending
	rec.Approver = ""
	rec.DecidedAt = time.Time{}
	rec.DecisionReason = ""

	const q = "INSERT INTO approvals (" + approvalColumns + ") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"
	_, err := r.db.ExecContext(ctx, q,
		rec.ID, rec.Requester, rec.Approver, rec.Action, rec.Subject, rec.Reason, rec.Scope, rec.PlanHash, rec.Status,
		encodeTime(rec.CreatedAt), encodeNullTime(rec.DecidedAt), encodeNullTime(rec.ExpiresAt), rec.DecisionReason, encodeNullTime(rec.UsedAt))
	if err != nil {
		if isUniqueConstraintError(err) {
			return ApprovalRecord{}, fmt.Errorf("%w: a pending approval for action %q and subject %q already exists",
				ErrDuplicate, rec.Action, rec.Subject)
		}
		return ApprovalRecord{}, fmt.Errorf("storage: enqueue approval: %w", err)
	}
	return rec, nil
}

// Get returns the approval with the given ID.
func (r *ApprovalRepo) Get(ctx context.Context, id string) (ApprovalRecord, error) {
	rec, err := scanApproval(r.db.QueryRowContext(ctx, "SELECT "+approvalColumns+" FROM approvals WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return ApprovalRecord{}, fmt.Errorf("%w: approval %q", ErrNotFound, id)
	}
	if err != nil {
		return ApprovalRecord{}, fmt.Errorf("storage: read approval: %w", err)
	}
	return rec, nil
}

// Pending returns the pending approvals, oldest first.
func (r *ApprovalRepo) Pending(ctx context.Context) ([]ApprovalRecord, error) {
	return r.list(ctx, true)
}

// List returns the retained history, including revoked and consumed items.
func (r *ApprovalRepo) List(ctx context.Context) ([]ApprovalRecord, error) {
	return r.list(ctx, false)
}

func (r *ApprovalRepo) list(ctx context.Context, pendingOnly bool) ([]ApprovalRecord, error) {
	q := "SELECT " + approvalColumns + " FROM approvals"
	if pendingOnly {
		q += " WHERE status = 'pending'"
	}
	rows, err := r.db.QueryContext(ctx, q+" ORDER BY created_at, id")
	if err != nil {
		return nil, fmt.Errorf("storage: list approvals: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var records []ApprovalRecord
	for rows.Next() {
		rec, err := scanApproval(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: list approvals: %w", err)
		}
		records = append(records, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list approvals: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("storage: list approvals: %w", err)
	}
	return records, nil
}

// Decide settles the pending approval id: approved when approve is true and
// denied otherwise, recording approver, reason and the decision time at (now
// when at is zero).
//
// ErrSelfApproval is returned when approver is the requester, ErrNotPending
// when the approval is not pending and ErrInvalid when approver is empty.
func (r *ApprovalRepo) Decide(ctx context.Context, id, approver string, approve bool, reason string, at time.Time) (ApprovalRecord, error) {
	if approver == "" {
		return ApprovalRecord{}, fmt.Errorf("%w: approver must not be empty", ErrInvalid)
	}
	status := StatusDenied
	if approve {
		status = StatusApproved
	}
	if at.IsZero() {
		at = r.now()
	}
	return r.settle(ctx, id, settleParams{status: status, approver: approver, reason: reason, at: at})
}

// MarkUsed records the first use of an approved approval and returns the
// updated record. Pending, denied, cancelled and expired records are not
// usable (ErrNotApproved); an already used record fails with ErrAlreadyUsed.
func (r *ApprovalRepo) MarkUsed(ctx context.Context, id string, at time.Time) (ApprovalRecord, error) {
	if at.IsZero() {
		at = r.now()
	}
	res, err := r.db.ExecContext(ctx, "UPDATE approvals SET used_at = ? WHERE id = ? AND status = ? AND used_at IS NULL",
		encodeTime(at), id, StatusApproved)
	if err != nil {
		return ApprovalRecord{}, fmt.Errorf("storage: mark approval used: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return ApprovalRecord{}, fmt.Errorf("storage: mark approval used: %w", err)
	}
	switch n {
	case 0:
		rec, err := r.Get(ctx, id)
		if err != nil {
			return ApprovalRecord{}, err
		}
		if rec.Status != StatusApproved {
			return ApprovalRecord{}, fmt.Errorf("%w: approval %q is %s", ErrNotApproved, id, rec.Status)
		}
		return ApprovalRecord{}, fmt.Errorf("%w: approval %q", ErrAlreadyUsed, id)
	case 1:
		return r.Get(ctx, id)
	default:
		return ApprovalRecord{}, fmt.Errorf("%w: %d rows changed for approval %q", ErrInvalid, n, id)
	}
}

// Cancel withdraws the pending approval id at the given time (now when at is
// zero). It fails with ErrNotPending when the approval is not pending.
func (r *ApprovalRepo) Cancel(ctx context.Context, id string, at time.Time) (ApprovalRecord, error) {
	if at.IsZero() {
		at = r.now()
	}
	return r.settle(ctx, id, settleParams{status: StatusCancelled, at: at})
}

// Withdraw records revocation or expiry without reopening a settled item.
func (r *ApprovalRepo) Withdraw(ctx context.Context, id, status, actor, reason string, at time.Time) (ApprovalRecord, error) {
	if status != StatusRevoked && status != StatusExpired {
		return ApprovalRecord{}, ErrInvalid
	}
	if at.IsZero() {
		at = r.now()
	}
	return r.settle(ctx, id, settleParams{status: status, approver: actor, reason: reason, at: at})
}

// settle moves an approval to its next status inside a transaction,
// re-reading the record under the write so a concurrent decision cannot be
// overwritten.
type settleParams struct {
	status   string
	at       time.Time
	approver string
	reason   string
}

func (r *ApprovalRepo) settle(ctx context.Context, id string, p settleParams) (ApprovalRecord, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return ApprovalRecord{}, fmt.Errorf("storage: settle approval %q: %w", id, err)
	}
	rec, err := scanApproval(tx.QueryRowContext(ctx, "SELECT "+approvalColumns+" FROM approvals WHERE id = ?", id))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_ = tx.Rollback()
		return ApprovalRecord{}, fmt.Errorf("%w: approval %q", ErrNotFound, id)
	case err != nil:
		_ = tx.Rollback()
		return ApprovalRecord{}, fmt.Errorf("storage: settle approval %q: %w", id, err)
	}
	if rec.Status != StatusPending && !(p.status == StatusRevoked && rec.Status == StatusApproved) {
		_ = tx.Rollback()
		return ApprovalRecord{}, fmt.Errorf("%w: approval %q is %s", ErrNotPending, id, rec.Status)
	}
	if (p.status == StatusApproved || p.status == StatusDenied) && p.approver == rec.Requester {
		_ = tx.Rollback()
		return ApprovalRecord{}, fmt.Errorf("%w: requester %q cannot decide approval %q", ErrSelfApproval, rec.Requester, id)
	}

	const q = "UPDATE approvals SET status = ?, approver = ?, decided_at = ?, decision_reason = ? " +
		"WHERE id = ? AND status = ?"
	res, err := tx.ExecContext(ctx, q, p.status, p.approver, encodeTime(p.at), p.reason, id, rec.Status)
	if err != nil {
		_ = tx.Rollback()
		return ApprovalRecord{}, fmt.Errorf("storage: settle approval %q: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		_ = tx.Rollback()
		return ApprovalRecord{}, fmt.Errorf("storage: settle approval %q: %w", id, err)
	} else if n == 0 {
		_ = tx.Rollback()
		return ApprovalRecord{}, fmt.Errorf("%w: approval %q", ErrNotPending, id)
	}
	if err := tx.Commit(); err != nil {
		return ApprovalRecord{}, fmt.Errorf("storage: settle approval %q: %w", id, err)
	}

	rec.Status = p.status
	rec.Approver = p.approver
	rec.DecidedAt = p.at
	rec.DecisionReason = p.reason
	return rec, nil
}

// Expire moves every pending approval whose ExpiresAt is at or before now to
// expired, recording now as its decision time, and returns how many records
// changed.
func (r *ApprovalRepo) Expire(ctx context.Context, now time.Time) (int, error) {
	if now.IsZero() {
		now = r.now()
	}
	const q = "UPDATE approvals SET status = ?, decided_at = ? " +
		"WHERE status = ? AND expires_at IS NOT NULL AND expires_at <= ?"
	res, err := r.db.ExecContext(ctx, q, StatusExpired, encodeTime(now), StatusPending, encodeTime(now))
	if err != nil {
		return 0, fmt.Errorf("storage: expire approvals: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("storage: expire approvals: %w", err)
	}
	return int(n), nil
}

func validScope(scope string) bool {
	for _, s := range scopes {
		if s == scope {
			return true
		}
	}
	return false
}

func scanApproval(row scanner) (ApprovalRecord, error) {
	var rec ApprovalRecord
	var createdAt string
	var decidedAt, expiresAt, usedAt sql.NullString
	err := row.Scan(&rec.ID, &rec.Requester, &rec.Approver, &rec.Action, &rec.Subject, &rec.Reason,
		&rec.Scope, &rec.PlanHash, &rec.Status, &createdAt, &decidedAt, &expiresAt, &rec.DecisionReason, &usedAt)
	if err != nil {
		return ApprovalRecord{}, err
	}
	if rec.UsedAt, err = decodeNullTime(usedAt); err != nil {
		return ApprovalRecord{}, err
	}
	if rec.CreatedAt, err = decodeTime(createdAt); err != nil {
		return ApprovalRecord{}, err
	}
	if rec.DecidedAt, err = decodeNullTime(decidedAt); err != nil {
		return ApprovalRecord{}, err
	}
	if rec.ExpiresAt, err = decodeNullTime(expiresAt); err != nil {
		return ApprovalRecord{}, err
	}
	return rec, nil
}
