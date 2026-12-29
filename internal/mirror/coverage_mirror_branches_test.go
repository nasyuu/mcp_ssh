package mirror

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mssh/internal/files"
)

func TestCovMid2MirrorCompareErrors(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeFile(t, src, "a.txt", "a", time.Unix(100, 0))
	fs := testFS(t, "/")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Compare(ctx, fs, src, fs, dst, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled compare = %v", err)
	}
	if _, err := Compare(context.Background(), fs, src, fs, dst, Options{Symlinks: "bogus"}); err == nil {
		t.Fatal("expected unknown symlink policy error")
	}
	// A file as source root is not a directory.
	if _, err := Compare(context.Background(), fs, filepath.Join(src, "a.txt"), fs, dst, Options{}); err == nil {
		t.Fatal("expected not-a-directory error")
	}

	// Missing destination root is treated as empty, not an error.
	missing := filepath.Join(dst, "does-not-exist")
	changes, err := Compare(context.Background(), fs, src, fs, missing, Options{})
	if err != nil || len(changes) != 1 || changes[0].Kind != KindAdd {
		t.Fatalf("missing dst = %+v err=%v", changes, err)
	}

	// Apply/Preview/Execute propagate Compare errors through their wrappers.
	if _, err := Apply(context.Background(), fs, filepath.Join(src, "a.txt"), fs, dst, Options{}); err == nil {
		t.Fatal("expected Apply error")
	}
	if _, err := Preview(context.Background(), fs, filepath.Join(src, "a.txt"), fs, dst, Options{}); err == nil {
		t.Fatal("expected Preview error")
	}
	if _, err := Execute(context.Background(), Plan{}, fs, filepath.Join(src, "a.txt"), fs, dst); err == nil {
		t.Fatal("expected Execute error")
	}
}

func TestCovMid2MirrorHelpers(t *testing.T) {
	// matchAny: full path match, base-name match, and no match.
	if !matchAny("/x.log", []string{"/*.log"}) {
		t.Fatal("full path match failed")
	}
	if !matchAny("/deep/dir/x.log", []string{"*.log"}) {
		t.Fatal("base name match failed")
	}
	if matchAny("/deep/dir/x.txt", []string{"*.log"}) {
		t.Fatal("unexpected match")
	}
	if included("x.log", Options{Exclude: []string{"*.log"}}) {
		t.Fatal("excluded file should not be included")
	}
	if !included("x.txt", Options{Include: []string{"*.txt"}}) {
		t.Fatal("included file should be included")
	}

	now := time.Unix(200, 0)
	old := time.Unix(100, 0)
	// Size differs.
	if !needsUpdate(files.Entry{Size: 2}, files.Entry{Size: 1}, Options{}) {
		t.Fatal("size difference should need update")
	}
	// Source newer.
	if !needsUpdate(files.Entry{Size: 1, ModTime: now}, files.Entry{Size: 1, ModTime: old}, Options{}) {
		t.Fatal("newer source should need update")
	}
	// Different mtime where source is older.
	if !needsUpdate(files.Entry{Size: 1, ModTime: old}, files.Entry{Size: 1, ModTime: now}, Options{}) {
		t.Fatal("different mtime should need update")
	}
	// Mode difference only matters with PreserveMode.
	if needsUpdate(files.Entry{Size: 1, ModeBits: 0o644}, files.Entry{Size: 1, ModeBits: 0o600}, Options{}) {
		t.Fatal("mode difference without PreserveMode")
	}
	if !needsUpdate(files.Entry{Size: 1, ModeBits: 0o644}, files.Entry{Size: 1, ModeBits: 0o600}, Options{PreserveMode: true}) {
		t.Fatal("mode difference with PreserveMode")
	}
	if needsUpdate(files.Entry{Size: 1}, files.Entry{Size: 1}, Options{}) {
		t.Fatal("identical entries should not need update")
	}

	// updateReason composition.
	if got := updateReason(files.Entry{Size: 1, ModeBits: 0o644}, files.Entry{Size: 1, ModeBits: 0o600}, Options{PreserveMode: true}); got != "mode" {
		t.Fatalf("mode reason = %q", got)
	}
	if got := updateReason(files.Entry{Size: 1, ModTime: now}, files.Entry{Size: 1, ModTime: old}, Options{}); got != "mtime" {
		t.Fatalf("mtime reason = %q", got)
	}
	if got := updateReason(files.Entry{Size: 1}, files.Entry{Size: 1}, Options{}); got != "changed" {
		t.Fatalf("default reason = %q", got)
	}

	if sameChanges([]Change{{Path: "a"}}, nil) {
		t.Fatal("length mismatch should not be equal")
	}
}

func TestCovMid2MirrorSymlinkFollow(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	writeFile(t, src, "real.txt", "content", time.Unix(100, 0))
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.txt", filepath.Join(src, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("sub", filepath.Join(src, "dirlink")); err != nil {
		t.Fatal(err)
	}
	fs := testFS(t, "/")
	ctx := context.Background()
	// follow copies file symlink content but skips directory symlinks (cycles).
	sum, err := Apply(ctx, fs, src, fs, dst, Options{Recursive: true, Symlinks: "follow"})
	if err != nil {
		t.Fatalf("follow apply: %v", err)
	}
	if sum.Copied != 2 {
		t.Fatalf("follow copied = %+v", sum)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "link.txt")); err != nil || string(b) != "content" {
		t.Fatalf("followed symlink content = %q err=%v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "dirlink")); !os.IsNotExist(err) {
		t.Fatalf("directory symlink should be skipped")
	}
	// A dangling symlink in follow mode reports a stat error.
	danglingSrc := t.TempDir()
	if err := os.Symlink("missing-target", filepath.Join(danglingSrc, "broken")); err != nil {
		t.Fatal(err)
	}
	if _, err := Compare(ctx, fs, danglingSrc, fs, t.TempDir(), Options{Recursive: true, Symlinks: "follow"}); err == nil {
		t.Fatal("expected dangling symlink error")
	}
}
