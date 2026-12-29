package mirror

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mssh/internal/files"
)

func testFS(t *testing.T, root string) *files.LocalFS {
	t.Helper()
	fs, err := files.NewLocal([]string{root}, "")
	if err != nil {
		t.Fatalf("new local fs: %v", err)
	}
	return fs
}

func writeFile(t *testing.T, root, rel, content string, mtime time.Time) {
	t.Helper()
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if !mtime.IsZero() {
		_ = os.Chtimes(full, mtime, mtime)
	}
}

func TestDryRunDoesNotWriteAndDefaultDoesNotDelete(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeFile(t, src, "a.txt", "alpha", time.Unix(100, 0))
	writeFile(t, src, "sub/b.txt", "beta", time.Unix(100, 0))
	writeFile(t, dst, "extra.txt", "keep", time.Unix(100, 0))
	fs := testFS(t, "/")
	ctx := context.Background()

	plan, err := Preview(ctx, fs, src, fs, dst, Options{Recursive: true})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	adds := 0
	for _, ch := range plan.Changes {
		if ch.Kind == KindAdd {
			adds++
		}
	}
	if adds != 2 {
		t.Fatalf("preview changes = %+v, want 2 adds", plan.Changes)
	}
	if _, err := os.Stat(filepath.Join(dst, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("preview wrote a file")
	}

	sum, err := Apply(ctx, fs, src, fs, dst, Options{Recursive: true, DryRun: true})
	if err != nil {
		t.Fatalf("dry-run apply: %v", err)
	}
	if !sum.DryRun || sum.Copied != 0 {
		t.Fatalf("unexpected dry-run summary: %+v", sum)
	}
	if _, err := os.Stat(filepath.Join(dst, "sub", "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("dry-run created a file")
	}

	// Execute the previewed plan.
	sum, err = Execute(ctx, plan, fs, src, fs, dst)
	if err != nil {
		t.Fatalf("execute plan: %v", err)
	}
	if sum.Copied != 2 {
		t.Fatalf("copied = %d, want 2", sum.Copied)
	}
	got, _ := os.ReadFile(filepath.Join(dst, "sub", "b.txt"))
	if string(got) != "beta" {
		t.Fatalf("synced content = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dst, "extra.txt")); err != nil {
		t.Fatalf("default sync deleted extra file: %v", err)
	}
}

func TestMirrorDeleteAndUpdate(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeFile(t, src, "same.txt", "same", time.Unix(100, 0))
	writeFile(t, src, "change.txt", "new-content", time.Unix(200, 0))
	writeFile(t, src, "dir/nested.txt", "nested", time.Unix(100, 0))
	writeFile(t, dst, "same.txt", "same", time.Unix(100, 0))
	writeFile(t, dst, "change.txt", "old", time.Unix(100, 0))
	writeFile(t, dst, "obsolete/old.txt", "old", time.Unix(100, 0))
	fs := testFS(t, "/")
	ctx := context.Background()
	sum, err := Apply(ctx, fs, src, fs, dst, Options{Recursive: true, Delete: true})
	if err != nil {
		t.Fatalf("mirror apply: %v", err)
	}
	if sum.Copied != 2 || sum.Deleted < 2 {
		t.Fatalf("unexpected summary: %+v", sum)
	}
	got, _ := os.ReadFile(filepath.Join(dst, "change.txt"))
	if string(got) != "new-content" {
		t.Fatalf("updated content = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dst, "obsolete")); !os.IsNotExist(err) {
		t.Fatalf("obsolete directory still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "same.txt")); err != nil {
		t.Fatalf("same file missing: %v", err)
	}
}

func TestIncludeExcludeAndStalePlan(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeFile(t, src, "keep.txt", "1", time.Unix(100, 0))
	writeFile(t, src, "skip.log", "1", time.Unix(100, 0))
	writeFile(t, src, "nested/keep.txt", "1", time.Unix(100, 0))
	writeFile(t, src, "nested/debug.log", "1", time.Unix(100, 0))
	fs := testFS(t, "/")
	ctx := context.Background()
	opt := Options{Recursive: true, Exclude: []string{"*.log"}}
	plan, err := Preview(ctx, fs, src, fs, dst, opt)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	for _, ch := range plan.Changes {
		if ch.Path == "skip.log" || ch.Path == "nested/debug.log" {
			t.Fatalf("excluded file in plan: %+v", plan.Changes)
		}
	}
	// Change the source after preview: the plan must be rejected.
	writeFile(t, src, "new.txt", "changed", time.Unix(300, 0))
	if _, err := Execute(ctx, plan, fs, src, fs, dst); !errors.Is(err, ErrStalePlan) {
		t.Fatalf("expected ErrStalePlan, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "keep.txt")); !os.IsNotExist(err) {
		t.Fatalf("stale plan wrote files")
	}
}

func TestSymlinkPolicy(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeFile(t, src, "real.txt", "x", time.Unix(100, 0))
	if err := os.Symlink("real.txt", filepath.Join(src, "link.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	fs := testFS(t, "/")
	ctx := context.Background()
	if _, err := Apply(ctx, fs, src, fs, dst, Options{Recursive: true, Symlinks: "skip"}); err != nil {
		t.Fatalf("skip policy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "link.txt")); !os.IsNotExist(err) {
		t.Fatalf("skip policy copied a symlink")
	}
	if _, err := Compare(ctx, fs, src, fs, dst, Options{Recursive: true, Symlinks: "reject"}); err == nil {
		t.Fatalf("reject policy should fail on symlink")
	}
}

func TestCompareTenThousandFiles(t *testing.T) {
	if os.Getenv("MSSH_SCALE") != "1" {
		t.Skip("set MSSH_SCALE=1 for 10000 files")
	}
	src, dst := t.TempDir(), t.TempDir()
	expected := map[string]int64{}
	for i := 0; i < 10000; i++ {
		name := fmt.Sprintf("file-%05d", i)
		data := fmt.Sprint(i)
		writeFile(t, src, name, data, time.Time{})
		expected[name] = int64(len(data))
	}
	changes, err := Compare(t.Context(), testFS(t, src), src, testFS(t, dst), dst, Options{Recursive: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		size, ok := expected[c.Path]
		if !ok || c.Kind != KindAdd || size != c.Size {
			t.Fatalf("unexpected change: %+v", c)
		}
		delete(expected, c.Path)
	}
	if len(expected) != 0 {
		t.Fatalf("missing %d entries", len(expected))
	}
}
