package files

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/errcode"
)

func TestLocalFSLifecycle(t *testing.T) {
	fs, root := newLocal(t)
	ctx := context.Background()
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	roots := fs.Roots()
	if len(roots) != 1 || roots[0] != realRoot {
		t.Fatalf("Roots = %v, want %s", roots, realRoot)
	}
	roots[0] = "/mutated"
	if fs.Roots()[0] != realRoot {
		t.Fatal("Roots exposed its backing slice")
	}

	dir := filepath.Join(root, "dir")
	if err := fs.Mkdir(ctx, filepath.Join(dir, "sub"), true, 0o750); err != nil {
		t.Fatalf("Mkdir all: %v", err)
	}
	if err := fs.Mkdir(ctx, filepath.Join(root, "single"), false, 0); err != nil {
		t.Fatalf("Mkdir single: %v", err)
	}
	if err := fs.Mkdir(ctx, filepath.Join(root, "single"), false, 0o755); err == nil {
		t.Fatal("Mkdir existing must fail")
	}

	file := filepath.Join(dir, "a.txt")
	n, err := fs.Write(ctx, file, strings.NewReader("hello"), WriteOptions{Mode: 0o640, Sync: true})
	if err != nil || n != 5 {
		t.Fatalf("Write = %d, %v", n, err)
	}
	n, err = fs.Write(ctx, file, strings.NewReader(" world"), WriteOptions{Append: true})
	if err != nil || n != 6 {
		t.Fatalf("Write append = %d, %v", n, err)
	}
	if _, err := fs.Write(ctx, filepath.Join(root, "missing", "x"), strings.NewReader("x"), WriteOptions{}); err == nil {
		t.Fatal("Write missing parent must fail")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := fs.Write(cancelled, file, strings.NewReader("x"), WriteOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Write canceled err = %v", err)
	}
	if err := fs.Mkdir(cancelled, filepath.Join(root, "cdir"), false, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("Mkdir canceled err = %v", err)
	}

	rc, err := fs.OpenRead(ctx, file)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(rc)
	if string(data) != "hello world" {
		t.Fatalf("content = %q", data)
	}
	_ = rc.Close()
	if _, err := fs.OpenRead(ctx, dir); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("OpenRead dir err = %v", err)
	}
	if _, err := fs.OpenRead(ctx, filepath.Join(root, "nope")); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("OpenRead missing err = %v", err)
	}

	st, err := fs.Stat(ctx, file, true)
	if err != nil || st.Kind != KindFile || st.Size != 11 || st.Name != "a.txt" || st.ModeBits.Perm() != 0o640 {
		t.Fatalf("Stat file = %+v, %v", st, err)
	}
	if _, err := fs.Stat(ctx, file, false); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(ctx, filepath.Join(root, "nope"), true); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("Stat missing = %v", err)
	}

	link := filepath.Join(root, "link")
	if err := fs.Symlink(ctx, "dir/a.txt", link); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	lst, err := fs.Stat(ctx, link, false)
	if err != nil || lst.Kind != KindSymlink || lst.LinkTarget != "dir/a.txt" || lst.Size != 0 {
		t.Fatalf("Stat link = %+v, %v", lst, err)
	}
	fst, err := fs.Stat(ctx, link, true)
	if err != nil || fst.Kind != KindFile {
		t.Fatalf("Stat follow link = %+v, %v", fst, err)
	}
	target, err := fs.Readlink(ctx, link)
	if err != nil || target != "dir/a.txt" {
		t.Fatalf("Readlink = %q, %v", target, err)
	}
	if _, err := fs.Readlink(ctx, file); err == nil {
		t.Fatal("Readlink regular file must fail")
	}
	entries, err := fs.ReadDir(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]Entry{}
	for _, e := range entries {
		names[e.Name] = e
	}
	if names["link"].Kind != KindSymlink || names["link"].LinkTarget != "dir/a.txt" || names["link"].Size != 0 || names["dir"].Kind != KindDir {
		t.Fatalf("ReadDir entries = %+v", entries)
	}
	if _, err := fs.ReadDir(ctx, file); err == nil {
		t.Fatal("ReadDir regular file must fail")
	}

	at := time.Date(2024, 5, 6, 7, 8, 9, 0, time.UTC)
	if err := fs.Chmod(ctx, file, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fs.Chtimes(ctx, file, at, at); err != nil {
		t.Fatal(err)
	}
	st, _ = fs.Stat(ctx, file, true)
	if st.ModeBits.Perm() != 0o600 || !st.ModTime.Equal(at) {
		t.Fatalf("after Chmod/Chtimes = %+v", st)
	}
	rp, err := fs.RealPath(ctx, link)
	if err != nil || rp != filepath.Join(realRoot, "dir", "a.txt") {
		t.Fatalf("RealPath = %q, %v", rp, err)
	}

	moved := filepath.Join(root, "moved.txt")
	if err := fs.Rename(ctx, file, moved); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("Rename left source behind")
	}
	if err := fs.Chmod(ctx, filepath.Join(root, "nope"), 0o600); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("Chmod missing err = %v", err)
	}
	if err := fs.Chtimes(ctx, filepath.Join(root, "nope"), at, at); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("Chtimes missing err = %v", err)
	}
	if err := fs.Rename(ctx, moved, filepath.Join(root, "nodir", "x")); err == nil {
		t.Fatal("Rename into missing dir must fail")
	}
	if err := fs.Remove(ctx, moved, false); err != nil {
		t.Fatal(err)
	}
	if err := fs.Remove(ctx, dir, true); err != nil {
		t.Fatal(err)
	}

	// Removing a symlink to an external directory recursively must delete
	// only the link, never traverse into the target.
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	escape := filepath.Join(root, "escape")
	if err := fs.Symlink(ctx, outside, escape); err != nil {
		t.Fatal(err)
	}
	if err := fs.Remove(ctx, escape, true); err != nil {
		t.Fatalf("Remove symlink: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("recursive remove followed symlink: %v", err)
	}

	if free, err := fs.Free(ctx, root); err != nil || free < -1 {
		t.Fatalf("Free = %d, %v", free, err)
	}
	if free, err := fs.Free(ctx, filepath.Join(root, "absent")); err != nil || free < -1 {
		t.Fatalf("Free absent = %d, %v", free, err)
	}
	if err := fs.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestLocalFSConfinementAndHelpers(t *testing.T) {
	fs, root := newLocal(t)
	ctx := context.Background()
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fs.Symlink(ctx, outside, filepath.Join(root, "out")); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(ctx, filepath.Join(root, "out", "secret"), true); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("Stat through escaping symlink err = %v", err)
	}
	if _, err := fs.RealPath(ctx, filepath.Join(root, "out")); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("RealPath escaping symlink err = %v", err)
	}
	if _, err := fs.Write(ctx, filepath.Join(root, "out", "new"), strings.NewReader("x"), WriteOptions{}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("Write through escaping symlink err = %v", err)
	}
	if _, err := fs.OpenRead(ctx, relativePath()); !errors.Is(err, ErrNotAbsolute) {
		t.Fatalf("relative path err = %v", err)
	}
	if _, err := fs.RealPath(ctx, relativePath()); !errors.Is(err, ErrNotAbsolute) {
		t.Fatalf("relative RealPath err = %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := fs.Stat(cancelled, root, true); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Stat err = %v", err)
	}
	if _, err := fs.ReadDir(cancelled, root); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ReadDir err = %v", err)
	}
	if _, err := fs.OpenRead(cancelled, root); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled OpenRead err = %v", err)
	}
	if _, err := fs.RealPath(cancelled, root); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled RealPath err = %v", err)
	}
	if _, err := fs.ReadDir(ctx, filepath.Join(root, "missing")); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("ReadDir missing err = %v", err)
	}
	if err := fs.Remove(ctx, "/", false); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("Remove / err = %v", err)
	}
	if err := fs.Symlink(ctx, outside, filepath.Join(outside, "x")); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("Symlink outside err = %v", err)
	}
	if err := fs.Mkdir(ctx, "/outside-root", false, 0); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("Mkdir outside err = %v", err)
	}

	// Relative root resolves against the supplied home.
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, "relroot"), 0o700); err != nil {
		t.Fatal(err)
	}
	relFS, err := NewLocal([]string{"relroot"}, home)
	if err != nil {
		t.Fatal(err)
	}
	homeReal, _ := filepath.EvalSymlinks(home)
	if got := relFS.Roots(); len(got) != 1 || got[0] != filepath.Join(homeReal, "relroot") {
		t.Fatalf("relative root = %v", got)
	}
	allFS, err := NewLocal(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := allFS.Roots(); len(got) != 1 || got[0] != "/" {
		t.Fatalf("default root = %v", got)
	}
	if !withinRoots(realRoot, []string{"/"}) || !withinRoots("/abc", []string{"/"}) || withinRoots("/", []string{"/abc"}) {
		t.Fatal("withinRoots root edge cases")
	}
	if !pathHasRoot("/a", "/a") || !pathHasRoot("/a/b", "/a") || pathHasRoot("/ab", "/a") || pathHasRoot("/a", "/a/") {
		t.Fatal("pathHasRoot edge cases")
	}
	if kindOf(os.ModeDevice) != KindOther || kindOf(os.ModeDir|0o755) != KindDir || kindOf(os.ModeSymlink|0o777) != KindSymlink {
		t.Fatal("kindOf edge cases")
	}
	if err := mapOSError(nil); err != nil {
		t.Fatalf("mapOSError(nil) = %v", err)
	}
	if errcode.Code(mapOSError(os.ErrPermission)) != errcode.CodePermissionDenied {
		t.Fatal("mapOSError permission code")
	}
	if got, err := mapOSError2("ok", nil); err != nil || got != "ok" {
		t.Fatalf("mapOSError2 success = %q, %v", got, err)
	}
	if _, err := mapOSError2("", os.ErrPermission); err == nil {
		t.Fatal("mapOSError2 failure must return error")
	}
	// entryFromFileInfo on a symlink preserves kind and target-independent metadata.
	if err := os.Symlink("target", filepath.Join(root, "sl")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(filepath.Join(root, "sl"))
	if err != nil {
		t.Fatal(err)
	}
	e := entryFromFileInfo("sl", filepath.Join(root, "sl"), info)
	if e.Kind != KindSymlink || e.Name != "sl" || e.Mode == "" {
		t.Fatalf("entryFromFileInfo = %+v", e)
	}
}

func relativePath() string { return "relative/path" }
