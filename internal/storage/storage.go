// Package storage provides the daemon's embedded SQLite store: schema
// migrations, the client and approval repositories (Q129/Q130/Q142) and a
// key/value table for daemon state such as leases, cursors and idempotency
// keys.
//
// The store never persists secrets. Client registrations hold only the SHA-256
// hash of their token (ClientRecord.TokenHash); callers hash the token before
// calling the repository and discard the token itself.
package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	// Importing the pure-Go SQLite driver registers it under the name
	// "sqlite" and exposes its error type for constraint classification.
	"modernc.org/sqlite"
)

// Sentinel errors returned by the store and the repositories. Errors are
// wrapped with context, so callers test with errors.Is.
var (
	// ErrNotFound reports that a record does not exist.
	ErrNotFound = errors.New("storage: not found")
	// ErrNotPending reports a decision on an approval that already left the
	// pending state.
	ErrNotPending = errors.New("storage: approval is not pending")
	// ErrSelfApproval reports a decision by the same identity that requested
	// the approval.
	ErrSelfApproval = errors.New("storage: approver must differ from requester")
	// ErrDuplicate reports a record that would collide with an existing one,
	// such as a client registered twice or a second open approval for the same
	// action and subject.
	ErrDuplicate = errors.New("storage: duplicate record")
	// ErrInvalid reports an argument or record the store refuses to persist.
	ErrInvalid = errors.New("storage: invalid argument")
	// ErrNotApproved reports a use of an approval that was not approved.
	ErrNotApproved = errors.New("storage: approval is not approved")
	// ErrAlreadyUsed reports that a once-scoped approval was consumed already.
	ErrAlreadyUsed = errors.New("storage: approval already used")
	// ErrSchemaTooNew reports a database created by a newer build. Opening
	// and writing it is refused so old binaries cannot corrupt new schemas
	// (Q185).
	ErrSchemaTooNew = errors.New("storage: database schema is newer than this build")
)

const (
	driverName = "sqlite"

	// dsnQuery is applied to every connection the pool opens: a five second busy
	// timeout so concurrent writers wait instead of failing, WAL journaling so
	// readers do not block writers, and foreign-key enforcement.
	dsnQuery = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)"

	// Owner-only permissions for the database file and the directories created
	// for it.
	dirPerm  os.FileMode = 0o700
	filePerm os.FileMode = 0o600

	// timeLayout is a fixed-width RFC 3339 form in UTC. The fixed width keeps
	// lexicographic ordering of TEXT timestamps equal to chronological ordering,
	// which the repositories rely on in SQL comparisons.
	timeLayout = "2006-01-02T15:04:05.000000000Z07:00"

	// sqliteConstraint is the primary SQLite result code for constraint
	// violations (SQLITE_CONSTRAINT); extended codes share its low byte.
	sqliteConstraint = 19
)

// latestSchemaVersion is the version of the newest embedded migration.
const latestSchemaVersion = 2

// LatestSchemaVersion returns the newest schema version understood by this
// build.
func LatestSchemaVersion() int { return latestSchemaVersion }

// migrationFS holds the embedded schema migrations, one file per version.
//
//go:embed migrations/*.sql
var migrationFS embed.FS

// Store is an open SQLite database. All methods are safe for concurrent use.
type Store struct {
	db   *sql.DB
	path string
}

// Open opens the database at path, creating it (and its parent directories)
// when missing. The file is created owner-only (0600) and the directories
// owner-only (0700); a pre-existing database file with broader permissions is
// tightened to 0600. Open fails if path is empty, cannot be created, or is not
// a SQLite database.
func Open(ctx context.Context, path string) (*Store, error) {
	if path == "" {
		return nil, fmt.Errorf("%w: database path must not be empty", ErrInvalid)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("storage: resolve database path %q: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(abs), dirPerm); err != nil {
		return nil, fmt.Errorf("storage: create directory for %q: %w", abs, err)
	}
	// SQLite creates the database file with the process umask, so the file is
	// created here first to guarantee owner-only permissions.
	if err := ensureFileMode(abs, filePerm); err != nil {
		return nil, fmt.Errorf("storage: prepare database file %q: %w", abs, err)
	}

	db, err := sql.Open(driverName, dataSourceName(abs))
	if err != nil {
		return nil, fmt.Errorf("storage: open %q: %w", abs, err)
	}
	s := &Store{db: db, path: abs}
	// sql.Open only validates the name; probe the file so a missing, unreadable
	// or non-database file fails here instead of at first use.
	if err := s.probe(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("storage: open %q: %w", abs, err)
	}
	if err := s.checkSchemaVersion(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("storage: open %q: %w", abs, err)
	}
	return s, nil
}

// DB exposes the underlying database for repositories that live outside
// this package (they must not change the schema).
func (s *Store) DB() *sql.DB { return s.db }

// Path returns the absolute path of the database file.
func (s *Store) Path() string {
	return s.path
}

// Close closes the database. It is idempotent: subsequent calls return nil and
// every other method returns an error afterwards.
func (s *Store) Close() error {
	return s.db.Close()
}

// Ping verifies that the database is reachable.
func (s *Store) Ping(ctx context.Context) error {
	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("storage: ping: %w", err)
	}
	return nil
}

// SchemaVersion returns the highest applied migration version, or 0 when no
// migration has been applied yet.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var present int
	err := s.db.QueryRowContext(ctx,
		"SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'").Scan(&present)
	if err != nil {
		return 0, fmt.Errorf("storage: inspect schema_migrations: %w", err)
	}
	if present == 0 {
		return 0, nil
	}
	var version int
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&version); err != nil {
		return 0, fmt.Errorf("storage: read schema version: %w", err)
	}
	return version, nil
}

// Migrate applies every embedded migration that has not been applied yet, in
// version order. Each migration runs in its own transaction together with the
// schema_migrations row recording it, so an interrupted Migrate leaves only
// fully applied versions behind. Running it again is a no-op.
func (s *Store) Migrate(ctx context.Context) error {
	if err := s.checkSchemaVersion(ctx); err != nil {
		return err
	}
	migrations, err := loadMigrations()
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS schema_migrations ("+
		"version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)"); err != nil {
		return fmt.Errorf("storage: ensure schema_migrations: %w", err)
	}
	for _, m := range migrations {
		if err := s.applyMigration(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

// BeginTx starts a transaction for callers that must write several tables
// atomically.
func (s *Store) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	tx, err := s.db.BeginTx(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("storage: begin transaction: %w", err)
	}
	return tx, nil
}

// PutKV stores value under key, replacing any previous value.
func (s *Store) PutKV(ctx context.Context, key string, value []byte) error {
	if key == "" {
		return fmt.Errorf("%w: key must not be empty", ErrInvalid)
	}
	if value == nil {
		return fmt.Errorf("%w: value for key %q must not be nil", ErrInvalid, key)
	}
	const q = "INSERT INTO kv (key, value) VALUES (?, ?) " +
		"ON CONFLICT (key) DO UPDATE SET value = excluded.value"
	if _, err := s.db.ExecContext(ctx, q, key, value); err != nil {
		return fmt.Errorf("storage: put key %q: %w", key, err)
	}
	return nil
}

// GetKV returns the value stored under key, or ErrNotFound when the key does
// not exist.
func (s *Store) GetKV(ctx context.Context, key string) ([]byte, error) {
	var value []byte
	err := s.db.QueryRowContext(ctx, "SELECT value FROM kv WHERE key = ?", key).Scan(&value)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, fmt.Errorf("%w: key %q", ErrNotFound, key)
	case err != nil:
		return nil, fmt.Errorf("storage: get key %q: %w", key, err)
	}
	return value, nil
}

// DeleteKV removes key. Removing a key that does not exist is not an error.
func (s *Store) DeleteKV(ctx context.Context, key string) error {
	if key == "" {
		return fmt.Errorf("%w: key must not be empty", ErrInvalid)
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM kv WHERE key = ?", key); err != nil {
		return fmt.Errorf("storage: delete key %q: %w", key, err)
	}
	return nil
}

// ListKV returns every key that starts with prefix, with its value. An empty
// prefix lists all keys. The result is never nil.
func (s *Store) ListKV(ctx context.Context, prefix string) (map[string][]byte, error) {
	rows, err := s.listKV(ctx, prefix)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string][]byte)
	for rows.Next() {
		var key string
		var value []byte
		if err := rows.Scan(&key, &value); err != nil {
			return nil, fmt.Errorf("storage: scan key list: %w", err)
		}
		out[key] = value
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list keys with prefix %q: %w", prefix, err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("storage: list keys with prefix %q: %w", prefix, err)
	}
	return out, nil
}

func (s *Store) listKV(ctx context.Context, prefix string) (*sql.Rows, error) {
	// Keys are compared with SQLite's BINARY collation, which orders bytes the
	// same way Go compares strings, so a half-open byte range selects exactly
	// the prefixed keys and uses the primary key index.
	if upper, ok := keySuccessor(prefix); ok {
		rows, err := s.db.QueryContext(ctx,
			"SELECT key, value FROM kv WHERE key >= ? AND key < ? ORDER BY key", prefix, upper)
		if err != nil {
			return nil, fmt.Errorf("storage: list keys with prefix %q: %w", prefix, err)
		}
		return rows, nil
	}
	rows, err := s.db.QueryContext(ctx, "SELECT key, value FROM kv WHERE key >= ? ORDER BY key", prefix)
	if err != nil {
		return nil, fmt.Errorf("storage: list keys with prefix %q: %w", prefix, err)
	}
	return rows, nil
}

// probe verifies that the database file is a usable SQLite database.
// checkSchemaVersion refuses a database whose recorded schema is newer than
// the migrations embedded in this binary.
func (s *Store) checkSchemaVersion(ctx context.Context) error {
	var tables int
	if err := s.db.QueryRowContext(ctx,
		"SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'").Scan(&tables); err != nil {
		return fmt.Errorf("inspect schema_migrations: %w", err)
	}
	if tables == 0 {
		return nil
	}
	var version int
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version > latestSchemaVersion {
		return fmt.Errorf("%w: database version %d, build supports %d", ErrSchemaTooNew, version, latestSchemaVersion)
	}
	return nil
}

// PendingMigrations returns embedded migration versions not yet recorded in
// the database, in ascending order. It never writes.
func (s *Store) PendingMigrations(ctx context.Context) ([]int, error) {
	if err := s.checkSchemaVersion(ctx); err != nil {
		return nil, err
	}
	migrations, err := loadMigrations()
	if err != nil {
		return nil, err
	}
	var present int
	if err := s.db.QueryRowContext(ctx,
		"SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema_migrations'").Scan(&present); err != nil {
		return nil, err
	}
	applied := map[int]bool{}
	if present > 0 {
		rows, err := s.db.QueryContext(ctx, "SELECT version FROM schema_migrations")
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var v int
			if err := rows.Scan(&v); err != nil {
				return nil, err
			}
			applied[v] = true
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	var pending []int
	for _, m := range migrations {
		if !applied[m.version] {
			pending = append(pending, m.version)
		}
	}
	return pending, nil
}

func (s *Store) probe(ctx context.Context) error {
	if err := s.db.PingContext(ctx); err != nil {
		return fmt.Errorf("ping: %w", err)
	}
	// Ping runs "select 1", which never reads the database header; reading the
	// schema does and therefore detects a file that is not a SQLite database.
	var tables int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master").Scan(&tables); err != nil {
		return fmt.Errorf("read schema: %w", err)
	}
	return nil
}

func (s *Store) applyMigration(ctx context.Context, m migration) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: begin migration %d: %w", m.version, err)
	}
	var applied int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM schema_migrations WHERE version = ?", m.version).Scan(&applied); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: check migration %d: %w", m.version, err)
	}
	if applied > 0 {
		if err := tx.Rollback(); err != nil {
			return fmt.Errorf("storage: close migration %d check: %w", m.version, err)
		}
		return nil
	}
	if _, err := tx.ExecContext(ctx, m.sql); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: apply migration %d (%s): %w", m.version, m.name, err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)",
		m.version, encodeTime(time.Now())); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("storage: record migration %d: %w", m.version, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: commit migration %d: %w", m.version, err)
	}
	return nil
}

// migration is one embedded schema file.
type migration struct {
	version int
	name    string
	sql     string
}

// loadMigrations reads the embedded migration files in version order. File
// names are "<version>_<description>.sql".
func loadMigrations() ([]migration, error) {
	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return nil, fmt.Errorf("storage: read migrations: %w", err)
	}
	var migrations []migration
	seen := map[int]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		base := strings.TrimSuffix(e.Name(), ".sql")
		digits, _, ok := strings.Cut(base, "_")
		version, err := strconv.Atoi(digits)
		if !ok || err != nil || version < 1 {
			return nil, fmt.Errorf("storage: migration %q: name must start with a positive version number", e.Name())
		}
		if prev, dup := seen[version]; dup {
			return nil, fmt.Errorf("storage: migrations %q and %q share version %d", prev, e.Name(), version)
		}
		body, err := migrationFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return nil, fmt.Errorf("storage: read migration %q: %w", e.Name(), err)
		}
		seen[version] = e.Name()
		migrations = append(migrations, migration{version: version, name: e.Name(), sql: string(body)})
	}
	sort.Slice(migrations, func(i, j int) bool { return migrations[i].version < migrations[j].version })
	return migrations, nil
}

// dataSourceName builds the file URI passed to the driver. The path is
// percent-encoded because the driver hands "file:" names to SQLite's URI
// parser whole.
func dataSourceName(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p, RawQuery: dsnQuery}).String()
}

// ensureFileMode creates the file with perm when it does not exist and
// tightens an existing file whose permissions are broader than perm.
func ensureFileMode(path string, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, perm)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Mode().Perm() != perm {
		return os.Chmod(path, perm)
	}
	return nil
}

// keySuccessor returns the smallest string that sorts after every string
// starting with prefix, and false when prefix consists only of 0xFF bytes and
// no such upper bound exists.
func keySuccessor(prefix string) (string, bool) {
	b := []byte(prefix)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < 0xFF {
			b[i]++
			return string(b[:i+1]), true
		}
	}
	return "", false
}

// scanner is implemented by *sql.Row and *sql.Rows.
type scanner interface {
	Scan(dest ...any) error
}

// isUniqueConstraintError reports whether err is a SQLite UNIQUE constraint
// violation.
func isUniqueConstraintError(err error) bool {
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code()&0xFF != sqliteConstraint {
		return false
	}
	return strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// newID returns a random 16-byte identifier in lower-case hex.
func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("storage: generate id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// encodeTime renders t as a fixed-width UTC timestamp.
func encodeTime(t time.Time) string {
	return t.UTC().Format(timeLayout)
}

// encodeNullTime renders the zero time as NULL and any other time as a
// timestamp.
func encodeNullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return encodeTime(t)
}

// decodeTime parses a stored timestamp.
func decodeTime(s string) (time.Time, error) {
	t, err := time.Parse(timeLayout, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("storage: parse timestamp %q: %w", s, err)
	}
	return t.UTC(), nil
}

// decodeNullTime parses an optional stored timestamp; NULL decodes to the zero
// time.
func decodeNullTime(v sql.NullString) (time.Time, error) {
	if !v.Valid {
		return time.Time{}, nil
	}
	return decodeTime(v.String)
}
