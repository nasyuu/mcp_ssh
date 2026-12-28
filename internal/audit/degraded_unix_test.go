//go:build !windows

package audit_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"mssh/internal/audit"
)

// makeUnwritable removes write permission from the directory and from every
// file it holds, as a full or read-only audit volume would behave.
func makeUnwritable(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := os.Chmod(filepath.Join(dir, e.Name()), 0o400); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
}

func makeWritable(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := os.Chmod(filepath.Join(dir, e.Name()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLogDegradesWhenStoreBecomesUnwritable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("permission bits are not enforced for root")
	}
	opts := newOptions(t)
	l := openLogger(t, opts)
	logRecord(t, l, rec("task.exec"))
	healthy := l.Health()
	if !healthy.Healthy || healthy.LastWriteAt.IsZero() {
		t.Fatalf("health before the failure = %+v", healthy)
	}
	t.Cleanup(func() { makeWritable(t, opts.Dir) })
	makeUnwritable(t, opts.Dir)

	for i := 1; i <= 2; i++ {
		err := l.Log(context.Background(), rec("task.exec"))
		if !errors.Is(err, audit.ErrDegraded) {
			t.Fatalf("Log %d on a read-only store = %v, want ErrDegraded", i, err)
		}
		h := l.Health()
		if h.Healthy || h.ConsecutiveFailures != i || h.LastError == "" || h.DegradedSince.IsZero() {
			t.Errorf("health after failure %d = %+v", i, h)
		}
		if !h.LastWriteAt.Equal(healthy.LastWriteAt) {
			t.Errorf("LastWriteAt moved during a failed write: %v", h.LastWriteAt)
		}
	}
	if n, err := l.Verify(context.Background(), audit.ClassOps); err != nil || n != 1 {
		t.Errorf("Verify while degraded = %d, %v; want 1, nil", n, err)
	}

	makeWritable(t, opts.Dir)
	logRecord(t, l, rec("task.exec"))
	h := l.Health()
	if !h.Healthy || h.ConsecutiveFailures != 0 || !h.DegradedSince.IsZero() || h.LastError == "" {
		t.Errorf("health after recovery = %+v", h)
	}
	if !h.LastWriteAt.After(healthy.LastWriteAt) {
		t.Errorf("LastWriteAt did not advance after recovery: %v", h.LastWriteAt)
	}
	if n, err := l.Verify(context.Background(), audit.ClassOps); err != nil || n != 2 {
		t.Errorf("Verify after recovery = %d, %v; want 2, nil", n, err)
	}
}

func TestOpenFailsWhenDirectoryCannotBeCreated(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("permission bits are not enforced for root")
	}
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
	opts := newOptions(t)
	opts.Dir = filepath.Join(parent, "audit")
	if _, err := audit.Open(opts); err == nil {
		t.Fatal("Open succeeded although the directory could not be created")
	}
	if _, err := os.Stat(opts.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("directory state after failed Open: %v", err)
	}
}
