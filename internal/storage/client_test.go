package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

var idPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// tokenHash returns the SHA-256 hex digest that a client registration stores
// in place of the token itself.
func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func newClientRepo(t *testing.T) (*Store, *ClientRepo) {
	t.Helper()
	s := openMigrated(t)
	return s, NewClientRepo(s.db)
}

func assertClientEqual(t *testing.T, got, want ClientRecord) {
	t.Helper()
	if got.ID != want.ID || got.Name != want.Name || got.Kind != want.Kind || got.Human != want.Human || got.TokenHash != want.TokenHash {
		t.Errorf("client identity = %+v, want %+v", got, want)
	}
	if !got.CreatedAt.Equal(want.CreatedAt) {
		t.Errorf("CreatedAt = %v, want %v", got.CreatedAt, want.CreatedAt)
	}
	if !got.LastSeenAt.Equal(want.LastSeenAt) {
		t.Errorf("LastSeenAt = %v, want %v", got.LastSeenAt, want.LastSeenAt)
	}
	if !got.RevokedAt.Equal(want.RevokedAt) {
		t.Errorf("RevokedAt = %v, want %v", got.RevokedAt, want.RevokedAt)
	}
}

func TestClientCreateGetAndTokenHashOnly(t *testing.T) {
	s, r := newClientRepo(t)
	ctx := testCtx()

	const token = "sentinel-token-7f3a-DO-NOT-STORE"
	hash := tokenHash(token)
	created := time.Date(2026, 12, 29, 1, 2, 3, 456789012, time.FixedZone("X", 8*3600))

	rec, err := r.Create(ctx, ClientRecord{ID: "cli-1", Name: "codex", Kind: "agent", TokenHash: hash, CreatedAt: created})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if rec.ID != "cli-1" {
		t.Errorf("Create returned ID %q, want %q (given IDs are kept)", rec.ID, "cli-1")
	}
	if !rec.CreatedAt.Equal(created) {
		t.Errorf("Create returned CreatedAt %v, want %v", rec.CreatedAt, created)
	}
	if !rec.Active() {
		t.Error("a freshly created client is not active")
	}

	got, err := r.Get(ctx, "cli-1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	assertClientEqual(t, got, ClientRecord{ID: "cli-1", Name: "codex", Kind: "agent", TokenHash: hash, CreatedAt: created})

	byHash, err := r.ByTokenHash(ctx, hash)
	if err != nil {
		t.Fatalf("ByTokenHash: %v", err)
	}
	if byHash.ID != "cli-1" {
		t.Errorf("ByTokenHash returned client %q, want cli-1", byHash.ID)
	}
	if _, err := r.ByTokenHash(ctx, tokenHash("some-other-token")); !errors.Is(err, ErrNotFound) {
		t.Errorf("ByTokenHash(unknown) error = %v, want ErrNotFound", err)
	}

	// A human client round-trips the Human flag.
	humanRec, err := r.Create(ctx, ClientRecord{Name: "alice", Kind: "human", Human: true, TokenHash: tokenHash("alice-token"), CreatedAt: created})
	if err != nil {
		t.Fatalf("Create human: %v", err)
	}
	human, err := r.Get(ctx, humanRec.ID)
	if err != nil {
		t.Fatalf("Get human: %v", err)
	}
	if !human.Human {
		t.Error("Human flag did not round-trip")
	}

	// The raw token must never appear in any column of the clients table.
	rows, err := s.db.QueryContext(ctx, "SELECT id, name, kind, human, token_hash, created_at, last_seen_at, revoked_at FROM clients")
	if err != nil {
		t.Fatalf("select clients: %v", err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns: %v", err)
	}
	cells := make([]any, len(cols))
	targets := make([]any, len(cols))
	for i := range cells {
		targets[i] = &cells[i]
	}
	count := 0
	for rows.Next() {
		if err := rows.Scan(targets...); err != nil {
			t.Fatalf("scan row: %v", err)
		}
		count++
		var joined strings.Builder
		for _, c := range cells {
			fmt.Fprintf(&joined, "%v|", c)
		}
		if strings.Contains(joined.String(), token) {
			t.Errorf("clients row %d contains the raw token: %s", count, joined.String())
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate clients: %v", err)
	}
	if count != 2 {
		t.Errorf("clients table holds %d rows, want 2", count)
	}

	var stored string
	if err := s.db.QueryRowContext(ctx, "SELECT token_hash FROM clients WHERE id = 'cli-1'").Scan(&stored); err != nil {
		t.Fatalf("read token_hash: %v", err)
	}
	if stored != hash {
		t.Errorf("stored token_hash = %q, want the sha256 hex digest %q", stored, hash)
	}
}

func TestClientCreateGeneratesIDAndStampsCreatedAt(t *testing.T) {
	_, r := newClientRepo(t)
	ctx := testCtx()

	before := time.Now()
	rec, err := r.Create(ctx, ClientRecord{Name: "codex", Kind: "agent", TokenHash: tokenHash("t")})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	after := time.Now()
	if !idPattern.MatchString(rec.ID) {
		t.Errorf("generated ID %q does not look like 16 random bytes in hex", rec.ID)
	}
	if rec.CreatedAt.IsZero() {
		t.Error("Create left CreatedAt zero")
	}
	if rec.CreatedAt.Before(before) || rec.CreatedAt.After(after) {
		t.Errorf("CreatedAt %v is outside [%v, %v]", rec.CreatedAt, before, after)
	}
}

func TestClientCreateRejectsDuplicates(t *testing.T) {
	_, r := newClientRepo(t)
	ctx := testCtx()
	created := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)

	if _, err := r.Create(ctx, ClientRecord{Name: "codex", Kind: "agent", TokenHash: tokenHash("t1"), CreatedAt: created}); err != nil {
		t.Fatalf("Create first: %v", err)
	}

	tests := []struct {
		name string
		rec  ClientRecord
	}{
		{
			name: "same name and kind",
			rec:  ClientRecord{Name: "codex", Kind: "agent", TokenHash: tokenHash("t2"), CreatedAt: created},
		},
		{
			name: "same token hash under another name",
			rec:  ClientRecord{Name: "codex-2", Kind: "agent", TokenHash: tokenHash("t1"), CreatedAt: created},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := r.Create(ctx, tc.rec); !errors.Is(err, ErrDuplicate) {
				t.Errorf("Create error = %v, want ErrDuplicate", err)
			}
		})
	}

	// The same name with a different kind is a different client.
	if _, err := r.Create(ctx, ClientRecord{Name: "codex", Kind: "human", TokenHash: tokenHash("t3"), CreatedAt: created}); err != nil {
		t.Errorf("Create with a different kind: %v", err)
	}
}

func TestClientCreateRejectsInvalidRecords(t *testing.T) {
	_, r := newClientRepo(t)
	ctx := testCtx()
	created := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name string
		rec  ClientRecord
	}{
		{name: "empty name", rec: ClientRecord{Kind: "agent", TokenHash: tokenHash("t"), CreatedAt: created}},
		{name: "empty kind", rec: ClientRecord{Name: "codex", TokenHash: tokenHash("t"), CreatedAt: created}},
		{name: "empty token hash", rec: ClientRecord{Name: "codex", Kind: "agent", CreatedAt: created}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := r.Create(ctx, tc.rec); !errors.Is(err, ErrInvalid) {
				t.Errorf("Create error = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestClientTouch(t *testing.T) {
	_, r := newClientRepo(t)
	ctx := testCtx()
	created := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	rec, err := r.Create(ctx, ClientRecord{Name: "codex", Kind: "agent", TokenHash: tokenHash("t"), CreatedAt: created})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	seen := created.Add(90 * time.Second)
	if err := r.Touch(ctx, rec.ID, seen); err != nil {
		t.Fatalf("Touch: %v", err)
	}
	got, err := r.Get(ctx, rec.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !got.LastSeenAt.Equal(seen) {
		t.Errorf("LastSeenAt = %v, want %v", got.LastSeenAt, seen)
	}

	if err := r.Touch(ctx, "missing", seen); !errors.Is(err, ErrNotFound) {
		t.Errorf("Touch(missing) error = %v, want ErrNotFound", err)
	}

	// A zero time stamps now.
	before := time.Now()
	if err := r.Touch(ctx, rec.ID, time.Time{}); err != nil {
		t.Fatalf("Touch(now): %v", err)
	}
	got, err = r.Get(ctx, rec.ID)
	if err != nil {
		t.Fatalf("Get after Touch(now): %v", err)
	}
	if got.LastSeenAt.Before(before) || got.LastSeenAt.After(time.Now()) {
		t.Errorf("LastSeenAt after Touch(now) = %v, want a time close to now", got.LastSeenAt)
	}
}

func TestClientRevoke(t *testing.T) {
	_, r := newClientRepo(t)
	ctx := testCtx()
	created := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	rec, err := r.Create(ctx, ClientRecord{Name: "codex", Kind: "agent", TokenHash: tokenHash("t"), CreatedAt: created})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	revoked := created.Add(time.Hour)
	if err := r.Revoke(ctx, rec.ID, revoked); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	got, err := r.Get(ctx, rec.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !got.RevokedAt.Equal(revoked) {
		t.Errorf("RevokedAt = %v, want %v", got.RevokedAt, revoked)
	}
	if got.Active() {
		t.Error("revoked client reports Active")
	}

	// Revoking again is a no-op and keeps the original revocation time.
	if err := r.Revoke(ctx, rec.ID, revoked.Add(time.Hour)); err != nil {
		t.Errorf("second Revoke: %v, want nil", err)
	}
	got, err = r.Get(ctx, rec.ID)
	if err != nil {
		t.Fatalf("Get after second Revoke: %v", err)
	}
	if !got.RevokedAt.Equal(revoked) {
		t.Errorf("RevokedAt after second Revoke = %v, want %v", got.RevokedAt, revoked)
	}

	if err := r.Revoke(ctx, "missing", revoked); !errors.Is(err, ErrNotFound) {
		t.Errorf("Revoke(missing) error = %v, want ErrNotFound", err)
	}
}

func TestClientList(t *testing.T) {
	_, r := newClientRepo(t)
	ctx := testCtx()
	base := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)

	// Creation order differs from name order so the test proves the sort.
	steps := []struct {
		name string
		at   time.Time
	}{
		{name: "zeta", at: base},
		{name: "alpha", at: base.Add(2 * time.Second)},
		{name: "mid", at: base.Add(1 * time.Second)},
	}
	ids := make(map[string]string, len(steps))
	for i, st := range steps {
		id := fmt.Sprintf("cli-%d", i)
		if _, err := r.Create(ctx, ClientRecord{ID: id, Name: st.name, Kind: "agent", TokenHash: tokenHash(st.name), CreatedAt: st.at}); err != nil {
			t.Fatalf("Create %s: %v", st.name, err)
		}
		ids[st.name] = id
	}
	if err := r.Revoke(ctx, ids["zeta"], base.Add(time.Hour)); err != nil {
		t.Fatalf("Revoke zeta: %v", err)
	}

	list, err := r.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != len(steps) {
		t.Fatalf("List returned %d clients, want %d", len(list), len(steps))
	}
	wantOrder := []string{"zeta", "mid", "alpha"}
	for i, want := range wantOrder {
		if list[i].Name != want {
			t.Errorf("List[%d] = %q, want %q", i, list[i].Name, want)
		}
	}
	if list[0].Active() {
		t.Error("List reports the revoked client as active")
	}
}
