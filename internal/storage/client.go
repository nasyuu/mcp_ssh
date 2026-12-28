package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ClientRecord is a registered client (Q142). TokenHash holds the hex-encoded
// SHA-256 digest of the client's token; the token itself is never stored.
// LastSeenAt and RevokedAt are zero when unset.
type ClientRecord struct {
	ID         string
	Name       string
	Kind       string
	Human      bool
	TokenHash  string
	CreatedAt  time.Time
	LastSeenAt time.Time
	RevokedAt  time.Time
}

// Active reports whether the client has not been revoked.
func (r *ClientRecord) Active() bool {
	return r.RevokedAt.IsZero()
}

// ClientRepo persists client registrations.
type ClientRepo struct {
	db  *sql.DB
	now func() time.Time
}

// NewClientRepo returns a repository backed by db, which must have the schema
// migrated.
func NewClientRepo(db *sql.DB) *ClientRepo {
	return &ClientRepo{db: db, now: time.Now}
}

const clientColumns = "id, name, kind, human, token_hash, created_at, last_seen_at, revoked_at"

// Create registers rec and returns it with the fields the store assigns: a
// random ID when rec.ID is empty and CreatedAt when it is zero. It fails with
// ErrDuplicate when a client with the same name and kind, or the same token
// hash, is already registered, and with ErrInvalid when name, kind or token
// hash is empty.
func (r *ClientRepo) Create(ctx context.Context, rec ClientRecord) (ClientRecord, error) {
	if rec.Name == "" || rec.Kind == "" || rec.TokenHash == "" {
		return ClientRecord{}, fmt.Errorf("%w: client name, kind and token hash must not be empty", ErrInvalid)
	}
	if rec.ID == "" {
		id, err := newID()
		if err != nil {
			return ClientRecord{}, err
		}
		rec.ID = id
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = r.now().UTC()
	}
	human := 0
	if rec.Human {
		human = 1
	}
	const q = "INSERT INTO clients (" + clientColumns + ") VALUES (?, ?, ?, ?, ?, ?, ?, ?)"
	_, err := r.db.ExecContext(ctx, q,
		rec.ID, rec.Name, rec.Kind, human, rec.TokenHash,
		encodeTime(rec.CreatedAt), encodeNullTime(rec.LastSeenAt), encodeNullTime(rec.RevokedAt))
	if err != nil {
		if isUniqueConstraintError(err) {
			return ClientRecord{}, fmt.Errorf("%w: client %q (%s) or its token hash is already registered", ErrDuplicate, rec.Name, rec.Kind)
		}
		return ClientRecord{}, fmt.Errorf("storage: create client: %w", err)
	}
	return rec, nil
}

// Get returns the client with the given ID.
func (r *ClientRepo) Get(ctx context.Context, id string) (ClientRecord, error) {
	return r.one(ctx, "SELECT "+clientColumns+" FROM clients WHERE id = ?", id)
}

// ByTokenHash returns the client whose token hash equals hash.
func (r *ClientRepo) ByTokenHash(ctx context.Context, hash string) (ClientRecord, error) {
	return r.one(ctx, "SELECT "+clientColumns+" FROM clients WHERE token_hash = ?", hash)
}

// Touch records at as the last time the client was seen, or now when at is
// zero.
func (r *ClientRepo) Touch(ctx context.Context, id string, at time.Time) error {
	if at.IsZero() {
		at = r.now()
	}
	res, err := r.db.ExecContext(ctx, "UPDATE clients SET last_seen_at = ? WHERE id = ?", encodeTime(at), id)
	if err != nil {
		return fmt.Errorf("storage: touch client %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storage: touch client %q: %w", id, err)
	}
	if n == 0 {
		return r.requireClient(ctx, id)
	}
	return nil
}

// Revoke revokes the client at the given time, or now when at is zero.
// Revoking an already revoked client is a no-op that keeps the original
// revocation time.
func (r *ClientRepo) Revoke(ctx context.Context, id string, at time.Time) error {
	if at.IsZero() {
		at = r.now()
	}
	res, err := r.db.ExecContext(ctx, "UPDATE clients SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL", encodeTime(at), id)
	if err != nil {
		return fmt.Errorf("storage: revoke client %q: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storage: revoke client %q: %w", id, err)
	}
	if n == 0 {
		// Either the client does not exist or it was revoked before.
		return r.requireClient(ctx, id)
	}
	return nil
}

// List returns every client, oldest first.
func (r *ClientRepo) List(ctx context.Context) ([]ClientRecord, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT "+clientColumns+" FROM clients ORDER BY created_at, id")
	if err != nil {
		return nil, fmt.Errorf("storage: list clients: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var clients []ClientRecord
	for rows.Next() {
		rec, err := scanClient(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: list clients: %w", err)
		}
		clients = append(clients, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list clients: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("storage: list clients: %w", err)
	}
	return clients, nil
}

func (r *ClientRepo) one(ctx context.Context, query, arg string) (ClientRecord, error) {
	rec, err := scanClient(r.db.QueryRowContext(ctx, query, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return ClientRecord{}, fmt.Errorf("%w: client %q", ErrNotFound, arg)
	}
	if err != nil {
		return ClientRecord{}, fmt.Errorf("storage: read client: %w", err)
	}
	return rec, nil
}

// requireClient returns ErrNotFound when no client has the given ID.
func (r *ClientRepo) requireClient(ctx context.Context, id string) error {
	var present int
	if err := r.db.QueryRowContext(ctx, "SELECT count(*) FROM clients WHERE id = ?", id).Scan(&present); err != nil {
		return fmt.Errorf("storage: read client %q: %w", id, err)
	}
	if present == 0 {
		return fmt.Errorf("%w: client %q", ErrNotFound, id)
	}
	return nil
}

func scanClient(row scanner) (ClientRecord, error) {
	var rec ClientRecord
	var human int
	var createdAt string
	var lastSeen, revoked sql.NullString
	if err := row.Scan(&rec.ID, &rec.Name, &rec.Kind, &human, &rec.TokenHash, &createdAt, &lastSeen, &revoked); err != nil {
		return ClientRecord{}, err
	}
	var err error
	if rec.CreatedAt, err = decodeTime(createdAt); err != nil {
		return ClientRecord{}, err
	}
	if rec.LastSeenAt, err = decodeNullTime(lastSeen); err != nil {
		return ClientRecord{}, err
	}
	if rec.RevokedAt, err = decodeNullTime(revoked); err != nil {
		return ClientRecord{}, err
	}
	rec.Human = human != 0
	return rec, nil
}
