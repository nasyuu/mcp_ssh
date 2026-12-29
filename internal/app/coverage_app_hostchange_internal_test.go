package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCoverageHostChangeFileHelpers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "managed-hosts.yaml")
	if data, exists, err := readManagedFile(path); err != nil || exists || data != nil {
		t.Fatalf("missing read = %q, %v, %v", data, exists, err)
	}
	if err := writeFileAtomic(path, []byte("hosts: []\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if data, exists, err := readManagedFile(path); err != nil || !exists || string(data) != "hosts: []\n" {
		t.Fatalf("read = %q, %v, %v", data, exists, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("mode = %o, want 600", mode)
	}

	// Reading a directory is an I/O error, not a missing file.
	if _, exists, err := readManagedFile(dir); err == nil || exists {
		t.Fatalf("directory read = exists:%v err:%v, want error", exists, err)
	}

	// A directory target makes the final rename fail and must clean the temp.
	target := filepath.Join(dir, "as-dir")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(target, []byte("x"), 0o600); err == nil {
		t.Fatal("write over directory succeeded")
	}
	if err := writeFileAtomic(filepath.Join(dir, "missing", "file"), []byte("x"), 0o600); err == nil {
		t.Fatal("write into missing directory succeeded")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != "managed-hosts.yaml" && entry.Name() != "as-dir" {
			t.Fatalf("temporary file leaked: %s", entry.Name())
		}
	}
}
