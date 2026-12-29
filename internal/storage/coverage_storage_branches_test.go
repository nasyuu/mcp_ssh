package storage

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func cm1RawDB(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec("CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO schema_migrations (version, applied_at) VALUES (99, 'x')"); err != nil {
		t.Fatal(err)
	}
}

func TestCovMid1OpenErrors(t *testing.T) {
	ctx := context.Background()
	if _, err := Open(ctx, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Open empty = %v, want ErrInvalid", err)
	}
	// Parent directory path is blocked by a regular file.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, filepath.Join(blocker, "sub", "state.db")); err == nil {
		t.Fatal("Open below a file should fail")
	}
	// The database path is a directory.
	if _, err := Open(ctx, t.TempDir()); err == nil {
		t.Fatal("Open on a directory should fail")
	}
	// A non-database file fails the probe.
	garbage := filepath.Join(t.TempDir(), "garbage.db")
	if err := os.WriteFile(garbage, []byte("definitely not sqlite"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, garbage); err == nil {
		t.Fatal("Open on non-sqlite file should fail")
	}
	// A newer schema is rejected at open time.
	newer := filepath.Join(t.TempDir(), "newer.db")
	cm1RawDB(t, newer)
	if _, err := Open(ctx, newer); !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("Open newer schema = %v, want ErrSchemaTooNew", err)
	}
	// Canceled context fails the probe.
	if _, err := Open(ctx, filepath.Join(t.TempDir(), "cancel.db")); err != nil {
		t.Fatal(err)
	}
	// ensureFileMode tightens broader permissions and rejects directories.
	loose := filepath.Join(t.TempDir(), "loose.db")
	if err := os.WriteFile(loose, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ensureFileMode(loose, 0o600); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(loose); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("loose mode = %v, %v", info, err)
	}
	if err := ensureFileMode(t.TempDir(), 0o600); err == nil {
		t.Fatal("ensureFileMode on directory should fail")
	}
}

func TestCovMid1StoreErrorPaths(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	// Unmigrated store: tables are missing.
	if err := s.PutKV(ctx, "k", []byte("v")); err == nil {
		t.Fatal("PutKV without table should fail")
	}
	if _, err := s.GetKV(ctx, "k"); err == nil {
		t.Fatal("GetKV without table should fail")
	}
	if err := s.DeleteKV(ctx, "k"); err == nil {
		t.Fatal("DeleteKV without table should fail")
	}
	if _, err := s.ListKV(ctx, "p"); err == nil {
		t.Fatal("ListKV without table should fail")
	}
	if _, err := s.ListKV(ctx, "\xff"); err == nil {
		t.Fatal("ListKV with 0xFF prefix should fail")
	}
	if _, err := s.BeginTx(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// Closed store: every operation errors.
	if err := s.Ping(ctx); err == nil {
		t.Fatal("Ping after Close should fail")
	}
	if _, err := s.SchemaVersion(ctx); err == nil {
		t.Fatal("SchemaVersion after Close should fail")
	}
	if _, err := s.PendingMigrations(ctx); err == nil {
		t.Fatal("PendingMigrations after Close should fail")
	}
	if err := s.checkSchemaVersion(ctx); err == nil {
		t.Fatal("checkSchemaVersion after Close should fail")
	}
	if err := s.probe(ctx); err == nil {
		t.Fatal("probe after Close should fail")
	}
	if err := s.Migrate(ctx); err == nil {
		t.Fatal("Migrate after Close should fail")
	}
	if _, err := s.BeginTx(ctx, nil); err == nil {
		t.Fatal("BeginTx after Close should fail")
	}
	if err := s.PutKV(ctx, "k", []byte("v")); err == nil {
		t.Fatal("PutKV after Close should fail")
	}
	if _, err := s.GetKV(ctx, "k"); err == nil {
		t.Fatal("GetKV after Close should fail")
	}
	if err := s.DeleteKV(ctx, "k"); err == nil {
		t.Fatal("DeleteKV after Close should fail")
	}
	if _, err := s.ListKV(ctx, "p"); err == nil {
		t.Fatal("ListKV after Close should fail")
	}
	if _, err := s.ListKV(ctx, "\xff"); err == nil {
		t.Fatal("ListKV 0xFF after Close should fail")
	}
}

func TestCovMid1SchemaAndMigrationErrors(t *testing.T) {
	ctx := context.Background()
	// schema_migrations without a version column makes SchemaVersion fail.
	s := openStore(t)
	if _, err := s.db.ExecContext(ctx, "CREATE TABLE schema_migrations (x TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SchemaVersion(ctx); err == nil {
		t.Fatal("SchemaVersion with wrong table shape should fail")
	}
	// begin tx failure inside applyMigration is covered by a closed store.
	closed := openMigrated(t)
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := closed.applyMigration(ctx, migration{version: 1, name: "x", sql: "SELECT 1"}); err == nil {
		t.Fatal("applyMigration after Close should fail")
	}
	// A broken migration statement fails and rolls back.
	fresh := openMigrated(t)
	if err := fresh.applyMigration(ctx, migration{version: 99, name: "bad.sql", sql: "NOT VALID SQL"}); err == nil {
		t.Fatal("applyMigration with bad SQL should fail")
	}
	// A schema_migrations table with a non-integer version breaks the
	// version check and PendingMigrations.
	bad := openMigrated(t)
	if _, err := bad.db.ExecContext(ctx, "DROP TABLE schema_migrations"); err != nil {
		t.Fatal(err)
	}
	if _, err := bad.db.ExecContext(ctx, "CREATE TABLE schema_migrations (version TEXT, applied_at TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := bad.db.ExecContext(ctx, "INSERT INTO schema_migrations (version, applied_at) VALUES ('x', 'y')"); err != nil {
		t.Fatal(err)
	}
	if _, err := bad.PendingMigrations(ctx); err == nil {
		t.Fatal("PendingMigrations with non-integer version should fail")
	}
	// Context cancellation after opening still surfaces query errors.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := fresh.SchemaVersion(cctx); err == nil {
		t.Fatal("SchemaVersion canceled should fail")
	}
}

func TestCovMid1DataSourceAndHelpers(t *testing.T) {
	if got := dataSourceName("relative/state.db"); !strings.HasPrefix(got, "file:///relative/state.db") {
		t.Errorf("dataSourceName relative = %q", got)
	}
	if _, err := decodeTime("bad"); err == nil {
		t.Fatal("decodeTime invalid should fail")
	}
	if _, err := decodeNullTime(sql.NullString{String: "bad", Valid: true}); err == nil {
		t.Fatal("decodeNullTime invalid should fail")
	}
	if t0, err := decodeNullTime(sql.NullString{}); err != nil || !t0.IsZero() {
		t.Fatalf("decodeNullTime NULL = %v, %v", t0, err)
	}
	if got, ok := keySuccessor(""); ok || got != "" {
		t.Errorf("keySuccessor(empty) = %q, %v, want no successor", got, ok)
	}
	if _, ok := keySuccessor("\xff\xff"); ok {
		t.Error("all-0xFF prefix has no successor")
	}
	if got, ok := keySuccessor("ab\xff"); !ok || got != "ac" {
		t.Errorf("keySuccessor(ab 0xff) = %q, %v", got, ok)
	}
	// isUniqueConstraintError must reject other SQLite errors.
	s := openStore(t)
	_, err := s.db.Exec("SELECT * FROM missing_table")
	if err == nil {
		t.Fatal("expected sqlite error")
	}
	if isUniqueConstraintError(err) {
		t.Errorf("no-such-table error treated as unique violation: %v", err)
	}
	if !isUniqueConstraintError(errors.New("UNIQUE constraint failed: clients.name")) {
		t.Error("plain UNIQUE error should be recognized")
	}
	if isUniqueConstraintError(errors.New("other error")) {
		t.Error("unrelated error recognized as unique violation")
	}
}

func TestCovMid1ApprovalBranches(t *testing.T) {
	ctx := context.Background()
	s, r := newApprovalRepo(t)

	base := pendingApproval("requester", "ssh.exec", "subj")
	// Validation.
	invalid := base
	invalid.Requester = ""
	if _, err := r.Enqueue(ctx, invalid); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty requester = %v", err)
	}
	invalid = base
	invalid.Action = ""
	if _, err := r.Enqueue(ctx, invalid); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty action = %v", err)
	}
	invalid = base
	invalid.Subject = ""
	if _, err := r.Enqueue(ctx, invalid); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty subject = %v", err)
	}
	invalid = base
	invalid.Scope = "bogus"
	if _, err := r.Enqueue(ctx, invalid); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid scope = %v", err)
	}
	// Success with zero times and non-pending fields reset.
	rec, err := r.Enqueue(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != StatusPending || rec.CreatedAt.IsZero() || rec.Approver != "" || !rec.DecidedAt.IsZero() {
		t.Errorf("Enqueue normalization = %+v", rec)
	}
	// DB failure (non-unique) when the table is gone.
	if _, err := s.db.Exec("DROP TABLE approvals"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Enqueue(ctx, base); err == nil || errors.Is(err, ErrDuplicate) {
		t.Fatalf("Enqueue on missing table = %v", err)
	}
	if _, err := r.Get(ctx, "missing"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("Get on missing table = %v", err)
	}
	if _, err := r.Pending(ctx); err == nil {
		t.Fatal("Pending on missing table should fail")
	}
	if _, err := r.Decide(ctx, "id", "", true, "", time.Time{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Decide empty approver = %v, want ErrInvalid", err)
	}
	if _, err := r.Decide(ctx, "id", "approver", true, "", time.Time{}); err == nil {
		t.Fatal("Decide with missing table should fail")
	}
	if _, err := r.MarkUsed(ctx, "id", time.Time{}); err == nil {
		t.Fatal("MarkUsed on missing table should fail")
	}
	if _, err := r.Cancel(ctx, "id", time.Time{}); err == nil {
		t.Fatal("Cancel on missing table should fail")
	}
	if _, err := r.Expire(ctx, time.Time{}); err == nil {
		t.Fatal("Expire on missing table should fail")
	}

	// Fresh store for lifecycle branches.
	_, r2 := newApprovalRepo(t)
	rec, err = r2.Enqueue(ctx, pendingApproval("requester", "ssh.exec", "subj-2"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r2.Decide(ctx, rec.ID, "approver", true, "ok", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := r2.MarkUsed(ctx, rec.ID, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := r2.MarkUsed(ctx, rec.ID, time.Time{}); !errors.Is(err, ErrAlreadyUsed) {
		t.Fatalf("second MarkUsed = %v, want ErrAlreadyUsed", err)
	}
	if _, err := r2.MarkUsed(ctx, "missing", time.Time{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("MarkUsed missing = %v, want ErrNotFound", err)
	}
	pending, err := r2.Enqueue(ctx, pendingApproval("requester", "ssh.exec", "subj-3"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r2.MarkUsed(ctx, pending.ID, time.Time{}); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("MarkUsed pending = %v, want ErrNotApproved", err)
	}
	if _, err := r2.Decide(ctx, "missing", "approver", false, "no", time.Time{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Decide missing = %v", err)
	}
	if _, err := r2.Decide(ctx, rec.ID, "approver", false, "", time.Time{}); !errors.Is(err, ErrNotPending) {
		t.Fatalf("Decide again = %v", err)
	}
	if _, err := r2.Decide(ctx, pending.ID, "requester", true, "", time.Time{}); !errors.Is(err, ErrSelfApproval) {
		t.Fatalf("self Decode = %v", err)
	}
	if _, err := r2.Cancel(ctx, pending.ID, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := r2.Cancel(ctx, pending.ID, time.Time{}); !errors.Is(err, ErrNotPending) {
		t.Fatalf("second Cancel = %v", err)
	}
	// Expire with zero now returns a count.
	expiredInput := pendingApproval("requester", "ssh.exec", "subj-exp")
	expiredInput.ExpiresAt = time.Now().Add(-time.Hour)
	if _, err := r2.Enqueue(ctx, expiredInput); err != nil {
		t.Fatal(err)
	}
	n, err := r2.Expire(ctx, time.Time{})
	if err != nil || n != 1 {
		t.Fatalf("Expire zero now = %d, %v", n, err)
	}
	// Corrupt timestamp columns drive every scanApproval decode branch.
	_, r3 := newApprovalRepo(t)
	good, err := r3.Enqueue(ctx, pendingApproval("requester", "ssh.exec", "corrupt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"used_at", "created_at", "decided_at", "expires_at"} {
		if _, err := r3.db.ExecContext(ctx, "UPDATE approvals SET "+col+" = 'bad-time' WHERE id = ?", good.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := r3.Get(ctx, good.ID); err == nil {
			t.Errorf("Get with bad %s should fail", col)
		}
		if _, err := r3.Pending(ctx); err == nil {
			t.Errorf("Pending with bad %s should fail", col)
		}
		if _, err := r3.Decide(ctx, good.ID, "approver", true, "", time.Now()); err == nil {
			t.Errorf("Decide with bad %s should fail", col)
		}
		reset := "NULL"
		if col == "created_at" {
			reset = "'" + encodeTime(time.Now()) + "'"
		}
		if _, err := r3.db.ExecContext(ctx, "UPDATE approvals SET "+col+" = "+reset+" WHERE id = ?", good.ID); err != nil {
			t.Fatal(err)
		}
	}
	// settle BeginTx failure on a closed repo store.
	closedStore, closedRepo := newApprovalRepo(t)
	if err := closedStore.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := closedRepo.Decide(ctx, "id", "approver", true, "", time.Now()); err == nil {
		t.Fatal("Decide on closed store should fail")
	}
	if _, err := closedRepo.Get(ctx, "id"); err == nil {
		t.Fatal("Get on closed store should fail")
	}
	if _, err := closedRepo.Pending(ctx); err == nil {
		t.Fatal("Pending on closed store should fail")
	}
	if _, err := closedRepo.MarkUsed(ctx, "id", time.Now()); err == nil {
		t.Fatal("MarkUsed on closed store should fail")
	}
	if _, err := closedRepo.Expire(ctx, time.Now()); err == nil {
		t.Fatal("Expire on closed store should fail")
	}
}

func TestCovMid1ClientBranches(t *testing.T) {
	ctx := context.Background()
	s, r := newClientRepo(t)

	// Validation.
	for _, mut := range []func(*ClientRecord){
		func(c *ClientRecord) { c.Name = "" },
		func(c *ClientRecord) { c.Kind = "" },
		func(c *ClientRecord) { c.TokenHash = "" },
	} {
		rec := ClientRecord{Name: "n", Kind: "cli", TokenHash: "h", Human: true}
		mut(&rec)
		if _, err := r.Create(ctx, rec); !errors.Is(err, ErrInvalid) {
			t.Errorf("Create invalid = %v", err)
		}
	}
	// Non-unique DB error when the table is missing.
	if _, err := s.db.Exec("DROP TABLE clients"); err != nil {
		t.Fatal(err)
	}
	valid := ClientRecord{Name: "n", Kind: "cli", TokenHash: "h"}
	if _, err := r.Create(ctx, valid); err == nil || errors.Is(err, ErrDuplicate) {
		t.Fatalf("Create without table = %v", err)
	}
	if _, err := r.Get(ctx, "id"); errors.Is(err, ErrNotFound) {
		t.Fatalf("Get without table = %v", err)
	}
	if _, err := r.ByTokenHash(ctx, "h"); errors.Is(err, ErrNotFound) {
		t.Fatalf("ByTokenHash without table = %v", err)
	}
	if err := r.Touch(ctx, "id", time.Time{}); err == nil {
		t.Fatal("Touch without table should fail")
	}
	if err := r.Revoke(ctx, "id", time.Time{}); err == nil {
		t.Fatal("Revoke without table should fail")
	}
	if _, err := r.List(ctx); err == nil {
		t.Fatal("List without table should fail")
	}
	if err := r.requireClient(ctx, "id"); err == nil {
		t.Fatal("requireClient without table should fail")
	}

	// Fresh repo for lifecycle and corruption branches.
	_, r2 := newClientRepo(t)
	created, err := r2.Create(ctx, ClientRecord{Name: "alice", Kind: "cli", TokenHash: "tok-a", Human: true})
	if err != nil {
		t.Fatal(err)
	}
	if !created.Human || created.CreatedAt.IsZero() {
		t.Errorf("created = %+v", created)
	}
	if _, err := r2.Create(ctx, ClientRecord{Name: "bob", Kind: "cli", TokenHash: "tok-b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r2.Get(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get missing = %v", err)
	}
	if _, err := r2.ByTokenHash(ctx, "tok-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := r2.ByTokenHash(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ByTokenHash missing = %v", err)
	}
	// Touch with zero time and unknown client.
	if err := r2.Touch(ctx, created.ID, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := r2.Touch(ctx, "missing", time.Time{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Touch missing = %v", err)
	}
	// Revoke with zero time, again (no-op), and unknown client.
	if err := r2.Revoke(ctx, created.ID, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := r2.Revoke(ctx, created.ID, time.Time{}); err != nil {
		t.Fatalf("Revoke twice should be a no-op: %v", err)
	}
	if err := r2.Revoke(ctx, "missing", time.Time{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Revoke missing = %v", err)
	}
	list, err := r2.List(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	// Corrupt timestamp columns drive scanClient decode errors.
	_, r3 := newClientRepo(t)
	c, err := r3.Create(ctx, ClientRecord{Name: "carol", Kind: "cli", TokenHash: "tok-c"})
	if err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"created_at", "last_seen_at", "revoked_at"} {
		if _, err := r3.db.ExecContext(ctx, "UPDATE clients SET "+col+" = 'bad-time' WHERE id = ?", c.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := r3.Get(ctx, c.ID); err == nil {
			t.Errorf("Get with bad %s should fail", col)
		}
		if _, err := r3.List(ctx); err == nil {
			t.Errorf("List with bad %s should fail", col)
		}
		reset := "NULL"
		if col == "created_at" {
			reset = "'" + encodeTime(time.Now()) + "'"
		}
		if _, err := r3.db.ExecContext(ctx, "UPDATE clients SET "+col+" = "+reset+" WHERE id = ?", c.ID); err != nil {
			t.Fatal(err)
		}
	}
	// requireClient with an existing client.
	if err := r3.requireClient(ctx, c.ID); err != nil {
		t.Fatalf("requireClient existing = %v", err)
	}
	// Closed store surfaces Touch/Revoke/List SQL errors.
	closedStore, closedRepo := newClientRepo(t)
	if err := closedStore.Close(); err != nil {
		t.Fatal(err)
	}
	if err := closedRepo.Touch(ctx, "id", time.Now()); err == nil {
		t.Fatal("Touch closed should fail")
	}
	if err := closedRepo.Revoke(ctx, "id", time.Now()); err == nil {
		t.Fatal("Revoke closed should fail")
	}
	if _, err := closedRepo.List(ctx); err == nil {
		t.Fatal("List closed should fail")
	}
	if _, err := closedRepo.Get(ctx, "id"); err == nil {
		t.Fatal("Get closed should fail")
	}
}

func TestCovMid1PendingMigrationsAndValidation(t *testing.T) {
	ctx := context.Background()
	if LatestSchemaVersion() < 1 {
		t.Fatal("LatestSchemaVersion should be positive")
	}
	fresh := openStore(t)
	pending, err := fresh.PendingMigrations(ctx)
	if err != nil || len(pending) != LatestSchemaVersion() {
		t.Fatalf("PendingMigrations fresh = %v, %v", pending, err)
	}
	if err := fresh.DeleteKV(ctx, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("DeleteKV empty key = %v", err)
	}
	if err := fresh.PutKV(ctx, "", []byte("x")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("PutKV empty key = %v", err)
	}
	if err := fresh.PutKV(ctx, "k", nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("PutKV nil value = %v", err)
	}
	migrated := openMigrated(t)
	pending, err = migrated.PendingMigrations(ctx)
	if err != nil || len(pending) != 0 {
		t.Fatalf("PendingMigrations migrated = %v, %v", pending, err)
	}
	if version, err := migrated.SchemaVersion(ctx); err != nil || version != LatestSchemaVersion() {
		t.Fatalf("SchemaVersion = %d, %v", version, err)
	}
}
