package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"
)

func testCtx() context.Context {
	return context.Background()
}

// openStore opens a fresh SQLite database under a temp directory and closes it at test end.
func openStore(t *testing.T) *Store {
	t.Helper()
	return openAt(t, filepath.Join(t.TempDir(), "state.db"))
}

func openAt(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(testCtx(), path)
	if err != nil {
		t.Fatalf("Open(%q): %v", path, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// openMigrated returns a store with every embedded migration applied.
func openMigrated(t *testing.T) *Store {
	t.Helper()
	s := openStore(t)
	if err := s.Migrate(testCtx()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return s
}

// tableNames lists the application tables, leaving out SQLite's own
// bookkeeping tables (such as sqlite_sequence).
func tableNames(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.QueryContext(testCtx(), "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	if err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		names = append(names, name)
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("close rows: %v", err)
	}
	return names
}

func TestOpenCreatesFileAndDirectoryWithOwnerOnlyPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "deeper")
	path := filepath.Join(dir, "state.db")

	s := openAt(t, path)

	if got := s.Path(); got != path {
		t.Errorf("Path() = %q, want %q", got, path)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat db: %v", err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Errorf("db file mode = %o, want 600", got)
	}
	di, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat dir: %v", err)
	}
	if got := di.Mode().Perm(); got != 0o700 {
		t.Errorf("db directory mode = %o, want 700", got)
	}
}

func TestOpenTightensLoosePermissionsOnExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatalf("seed file: %v", err)
	}

	openAt(t, path)

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat db: %v", err)
	}
	if got := fi.Mode().Perm(); got != 0o600 {
		t.Errorf("db file mode = %o, want 600", got)
	}
}

func TestOpenRejectsEmptyPath(t *testing.T) {
	s, err := Open(testCtx(), "")
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("Open(\"\") error = %v, want ErrInvalid", err)
	}
	if s != nil {
		t.Errorf("Open(\"\") returned a non-nil store")
	}
}

func TestOpenRejectsFileThatIsNotADatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	if err := os.WriteFile(path, []byte("this is not a sqlite database\n"), 0o600); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	if s, err := Open(testCtx(), path); err == nil {
		_ = s.Close()
		t.Fatal("Open on a non-database file succeeded, want error")
	}
}

func TestPingAndClose(t *testing.T) {
	s := openStore(t)
	if err := s.Ping(testCtx()); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v, want nil (idempotent)", err)
	}
	if err := s.Ping(testCtx()); err == nil {
		t.Fatal("Ping after Close succeeded, want error")
	}
}

func TestSchemaVersionBeforeMigrateIsZero(t *testing.T) {
	s := openStore(t)
	v, err := s.SchemaVersion(testCtx())
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if v != 0 {
		t.Errorf("SchemaVersion before Migrate = %d, want 0", v)
	}
}

func TestMigrateIsIdempotentAndCreatesSchema(t *testing.T) {
	s := openStore(t)

	for i := 0; i < 2; i++ {
		if err := s.Migrate(testCtx()); err != nil {
			t.Fatalf("Migrate #%d: %v", i+1, err)
		}
		v, err := s.SchemaVersion(testCtx())
		if err != nil {
			t.Fatalf("SchemaVersion #%d: %v", i+1, err)
		}
		if v != latestSchemaVersion {
			t.Errorf("SchemaVersion after Migrate #%d = %d, want %d", i+1, v, latestSchemaVersion)
		}
	}

	var count int
	if err := s.db.QueryRowContext(testCtx(), "SELECT count(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if count != latestSchemaVersion {
		t.Errorf("schema_migrations has %d rows, want %d", count, latestSchemaVersion)
	}

	var version int
	var appliedAt string
	if err := s.db.QueryRowContext(testCtx(), "SELECT max(version), max(applied_at) FROM schema_migrations").Scan(&version, &appliedAt); err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	if version != latestSchemaVersion {
		t.Errorf("recorded version = %d, want %d", version, latestSchemaVersion)
	}
	if _, err := time.Parse(time.RFC3339Nano, appliedAt); err != nil {
		t.Errorf("applied_at %q is not an RFC 3339 timestamp: %v", appliedAt, err)
	}

	want := []string{"approvals", "clients", "events", "kv", "schema_migrations"}
	if got := tableNames(t, s); !equalStrings(got, want) {
		t.Errorf("tables = %v, want %v", got, want)
	}
}

func TestMigrateSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s := openAt(t, path)
	if err := s.Migrate(testCtx()); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened := openAt(t, path)
	if err := reopened.Migrate(testCtx()); err != nil {
		t.Fatalf("Migrate after reopen: %v", err)
	}
	v, err := reopened.SchemaVersion(testCtx())
	if err != nil {
		t.Fatalf("SchemaVersion: %v", err)
	}
	if v != latestSchemaVersion {
		t.Errorf("SchemaVersion after reopen = %d, want %d", v, latestSchemaVersion)
	}
	var count int
	if err := reopened.db.QueryRowContext(testCtx(), "SELECT count(*) FROM schema_migrations").Scan(&count); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if count != latestSchemaVersion {
		t.Errorf("schema_migrations has %d rows after reopening, want %d", count, latestSchemaVersion)
	}
}

func TestBeginTx(t *testing.T) {
	s := openMigrated(t)
	ctx := testCtx()

	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO kv (key, value) VALUES (?, ?)", "rollback/key", []byte("discarded")); err != nil {
		t.Fatalf("insert in tx: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if _, err := s.GetKV(ctx, "rollback/key"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetKV after rollback error = %v, want ErrNotFound", err)
	}

	tx, err = s.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO kv (key, value) VALUES (?, ?)", "commit/key", []byte("kept")); err != nil {
		t.Fatalf("insert in tx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	got, err := s.GetKV(ctx, "commit/key")
	if err != nil {
		t.Fatalf("GetKV after commit: %v", err)
	}
	if string(got) != "kept" {
		t.Errorf("value after commit = %q, want %q", got, "kept")
	}
}

func TestKVRoundTrip(t *testing.T) {
	s := openMigrated(t)
	ctx := testCtx()

	value := []byte{0x00, 0x01, 0x02, 0xff, '\n', 0x00}
	if err := s.PutKV(ctx, "lease/1", value); err != nil {
		t.Fatalf("PutKV: %v", err)
	}
	got, err := s.GetKV(ctx, "lease/1")
	if err != nil {
		t.Fatalf("GetKV: %v", err)
	}
	if !bytes.Equal(got, value) {
		t.Errorf("GetKV = %x, want %x", got, value)
	}

	if err := s.PutKV(ctx, "lease/1", []byte("replaced")); err != nil {
		t.Fatalf("PutKV overwrite: %v", err)
	}
	got, err = s.GetKV(ctx, "lease/1")
	if err != nil {
		t.Fatalf("GetKV after overwrite: %v", err)
	}
	if string(got) != "replaced" {
		t.Errorf("GetKV after overwrite = %q, want %q", got, "replaced")
	}

	if _, err := s.GetKV(ctx, "lease/missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetKV(missing) error = %v, want ErrNotFound", err)
	}

	if err := s.DeleteKV(ctx, "lease/1"); err != nil {
		t.Fatalf("DeleteKV: %v", err)
	}
	if _, err := s.GetKV(ctx, "lease/1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetKV after DeleteKV error = %v, want ErrNotFound", err)
	}
	if err := s.DeleteKV(ctx, "lease/1"); err != nil {
		t.Errorf("DeleteKV of a missing key = %v, want nil (idempotent)", err)
	}
}

func TestKVListByPrefix(t *testing.T) {
	s := openMigrated(t)
	ctx := testCtx()

	seed := map[string]string{
		"lease/a":   "A",
		"lease/b":   "B",
		"lease/b/c": "C",
		"cursor/x":  "X",
		"other":     "O",
	}
	keys := make([]string, 0, len(seed))
	for k := range seed {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := s.PutKV(ctx, k, []byte(seed[k])); err != nil {
			t.Fatalf("PutKV(%q): %v", k, err)
		}
	}

	tests := []struct {
		prefix string
		want   []string
	}{
		{prefix: "lease/", want: []string{"lease/a", "lease/b", "lease/b/c"}},
		{prefix: "lease/b", want: []string{"lease/b", "lease/b/c"}},
		{prefix: "cursor/", want: []string{"cursor/x"}},
		{prefix: "nothing/", want: []string{}},
		{prefix: "", want: keys},
	}
	for _, tc := range tests {
		t.Run("prefix="+tc.prefix, func(t *testing.T) {
			got, err := s.ListKV(ctx, tc.prefix)
			if err != nil {
				t.Fatalf("ListKV(%q): %v", tc.prefix, err)
			}
			if got == nil {
				t.Fatalf("ListKV(%q) returned nil, want a map", tc.prefix)
			}
			gotKeys := make([]string, 0, len(got))
			for k, v := range got {
				gotKeys = append(gotKeys, k)
				if string(v) != seed[k] {
					t.Errorf("ListKV value for %q = %q, want %q", k, v, seed[k])
				}
			}
			sort.Strings(gotKeys)
			if len(gotKeys) != len(tc.want) {
				t.Fatalf("ListKV(%q) returned %d keys %v, want %d", tc.prefix, len(gotKeys), gotKeys, len(tc.want))
			}
			for i := range tc.want {
				if gotKeys[i] != tc.want[i] {
					t.Errorf("ListKV(%q)[%d] = %q, want %q", tc.prefix, i, gotKeys[i], tc.want[i])
				}
			}
		})
	}
}

func TestKVRejectsInvalidArguments(t *testing.T) {
	s := openMigrated(t)
	ctx := testCtx()

	tests := []struct {
		name  string
		key   string
		value []byte
	}{
		{name: "empty key", key: "", value: []byte("v")},
		{name: "nil value", key: "k", value: nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := s.PutKV(ctx, tc.key, tc.value); !errors.Is(err, ErrInvalid) {
				t.Errorf("PutKV(%q, %v) error = %v, want ErrInvalid", tc.key, tc.value, err)
			}
		})
	}
}

func TestKVConcurrentWriters(t *testing.T) {
	s := openMigrated(t)
	ctx := testCtx()

	const workers, perWorker = 10, 20
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				key := fmt.Sprintf("w/%02d/%03d", w, i)
				if err := s.PutKV(ctx, key, []byte(key)); err != nil {
					errs <- fmt.Errorf("PutKV(%q): %w", key, err)
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	got, err := s.ListKV(ctx, "w/")
	if err != nil {
		t.Fatalf("ListKV: %v", err)
	}
	if len(got) != workers*perWorker {
		t.Fatalf("ListKV returned %d keys, want %d", len(got), workers*perWorker)
	}
	for k, v := range got {
		if string(v) != k {
			t.Errorf("value for %q = %q, want %q", k, v, k)
		}
	}
}

func TestStoreMethodsRespectCancelledContext(t *testing.T) {
	s := openMigrated(t)
	ctx, cancel := context.WithCancel(testCtx())
	cancel()

	if err := s.Ping(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Ping with cancelled ctx error = %v, want context.Canceled", err)
	}
	if err := s.PutKV(ctx, "k", []byte("v")); !errors.Is(err, context.Canceled) {
		t.Errorf("PutKV with cancelled ctx error = %v, want context.Canceled", err)
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestOpenRefusesNewerSchema(t *testing.T) {
	ctx := testCtx()
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB().ExecContext(ctx, "CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL); INSERT INTO schema_migrations VALUES (999, 'now')"); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if _, err := Open(ctx, path); !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("Open newer schema = %v, want ErrSchemaTooNew", err)
	}
}
