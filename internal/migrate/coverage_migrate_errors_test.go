package migrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCovMid2MigratePreviewErrors(t *testing.T) {
	if _, err := Preview(""); err == nil {
		t.Fatal("expected error for empty data dir")
	}

	// Invalid YAML config.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("version: [unterminated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Preview(dir); err == nil || !strings.Contains(err.Error(), "config.yaml") {
		t.Fatalf("invalid yaml err = %v", err)
	}

	// Missing version defaults to current and is not pending.
	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("language: zh-CN\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Preview(dir)
	if err != nil {
		t.Fatalf("preview default version: %v", err)
	}
	if p.ConfigVersion == 0 || p.ConfigPending {
		t.Fatalf("plan = %+v", p)
	}

	// config.yaml / state.db as directories produce non-NotExist stat errors or open errors.
	dir = t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "config.yaml"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Preview(dir); err == nil {
		t.Fatal("expected config read error")
	}

	dir = t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "state.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Preview(dir); err == nil {
		t.Fatal("expected state.db open error")
	}

	// A file whose name is dataDir makes both stats fail with ENOTDIR.
	base := t.TempDir()
	file := filepath.Join(base, "notadir")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Preview(file); err == nil {
		t.Fatal("expected stat errors for file data dir")
	}
}

func TestCovMid2MigrateBumpConfigVersion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	// Unreadable path.
	if err := bumpConfigVersion(path, 2); err == nil {
		t.Fatal("expected read error for missing file")
	}

	// Invalid YAML.
	if err := os.WriteFile(path, []byte("version: [unterminated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := bumpConfigVersion(path, 2); err == nil {
		t.Fatal("expected parse error")
	}

	// Not a mapping.
	if err := os.WriteFile(path, []byte("- a\n- b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := bumpConfigVersion(path, 2); err == nil {
		t.Fatal("expected non-mapping error")
	}

	// Mapping without version gets one prepended.
	if err := os.WriteFile(path, []byte("language: zh-CN\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := bumpConfigVersion(path, 2); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "version: 2") || !strings.Contains(string(data), "language: zh-CN") {
		t.Fatalf("bumped config = %s", data)
	}

	// Zero target formatting.
	if err := bumpConfigVersion(path, 0); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	if !strings.Contains(string(data), "version: 0") {
		t.Fatalf("zero version config = %s", data)
	}
}
