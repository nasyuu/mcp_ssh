package migrate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/backup"
	"mssh/internal/storage"
)

func seed(t *testing.T, configYAML string, dbVersion int) string {
	t.Helper()
	dir := t.TempDir()
	if configYAML != "" {
		if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(configYAML), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Create a raw SQLite database at the requested schema version.
	if err := os.WriteFile(filepath.Join(dir, "state.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, err := storage.Open(ctx, filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	if dbVersion > 0 {
		// Apply the embedded migrations up to the requested version by using
		// Migrate for the full latest version, then rewinding the bookkeeping
		// for versions above dbVersion (only safe for tests on an empty DB).
		if err := st.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		if dbVersion < storage.LatestSchemaVersion() {
			if _, err := st.DB().ExecContext(ctx, "DELETE FROM schema_migrations WHERE version > ?", dbVersion); err != nil {
				t.Fatal(err)
			}
		}
	}
	_ = st.Close()
	return dir
}

func TestPreviewAndApplyFreshDatabase(t *testing.T) {
	dir := seed(t, "version: 1\nlanguage: zh-CN\n", 0)
	plan, err := Preview(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.NeedsMigration || !plan.MajorChange || len(plan.Pending) != storage.LatestSchemaVersion() || plan.DBTarget != storage.LatestSchemaVersion() {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if _, err := Apply(context.Background(), Options{DataDir: dir}); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("apply without confirmation: %v", err)
	}
	res, err := Apply(context.Background(), Options{DataDir: dir, Confirm: true, Version: "1.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Applied || res.Backup == "" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if _, err := backup.Verify(context.Background(), res.Backup); err != nil {
		t.Fatalf("backup invalid: %v", err)
	}
	plan, err = Preview(dir)
	if err != nil {
		t.Fatal(err)
	}
	if plan.NeedsMigration || len(plan.Pending) != 0 {
		t.Fatalf("migration not complete: %+v", plan)
	}
	// Applying again is a no-op.
	res, err = Apply(context.Background(), Options{DataDir: dir, Confirm: true})
	if err != nil || res.Applied {
		t.Fatalf("second apply = %+v, %v", res, err)
	}
}

func TestFailureRestoresBackup(t *testing.T) {
	dir := seed(t, "version: 1\n", 0)
	afterDBHook = func() error { return errors.New("injected failure") }
	defer func() { afterDBHook = nil }()
	backups := filepath.Join(dir, "backups")
	res, err := Apply(context.Background(), Options{DataDir: dir, BackupDir: backups, Confirm: true, Version: "1.0.0"})
	if err == nil {
		t.Fatal("expected failure")
	}
	if !res.Restored {
		t.Fatalf("backup not restored: %+v err=%v", res, err)
	}
	if !strings.Contains(err.Error(), "restored pre-migration backup") {
		t.Fatalf("unexpected error: %v", err)
	}
	plan, err := Preview(dir)
	if err != nil {
		t.Fatal(err)
	}
	if plan.DBSchemaVersion != 0 || len(plan.Pending) != storage.LatestSchemaVersion() {
		t.Fatalf("state not rolled back: %+v", plan)
	}
}

func TestRefusesNewerDatabase(t *testing.T) {
	dir := seed(t, "version: 1\n", 0)
	if err := os.WriteFile(filepath.Join(dir, "state.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, err := storage.Open(ctx, filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, "CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL); INSERT INTO schema_migrations VALUES (999, 'now')"); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	if _, err := Preview(dir); err == nil {
		t.Fatal("preview accepted a newer database")
	}
	if _, err := storage.Open(ctx, filepath.Join(dir, "state.db")); !errors.Is(err, storage.ErrSchemaTooNew) {
		t.Fatalf("storage.Open = %v, want ErrSchemaTooNew", err)
	}
	if _, err := Apply(ctx, Options{DataDir: dir, Confirm: true}); err == nil {
		t.Fatal("apply accepted a newer database")
	}
}

func TestRefusesNewerConfig(t *testing.T) {
	dir := seed(t, "version: 99\n", 0)
	if _, err := Preview(dir); err == nil {
		t.Fatal("preview accepted a newer config")
	}
}

func TestConfigOnlyMigrationBumpsVersion(t *testing.T) {
	dir := seed(t, "version: 1\nlanguage: zh-CN\n", storage.LatestSchemaVersion())
	// Simulate an older version by rewriting version to 0? Version 0 means current;
	// use the internal bump helper directly plus a plan with ConfigPending.
	if err := bumpConfigVersion(filepath.Join(dir, "config.yaml"), 2); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if !strings.Contains(string(data), "version: 2") || !strings.Contains(string(data), "language: zh-CN") {
		t.Fatalf("bump damaged config:\n%s", data)
	}
}
