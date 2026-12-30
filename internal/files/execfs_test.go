package files

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func localExecCall(ctx context.Context, script string, args []string, stdin []byte) ([]byte, []byte, int, error) {
	argv := append([]string{"-c", script, "mssh"}, args...)
	cmd := exec.CommandContext(ctx, "sh", argv...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if err == nil {
		return out.Bytes(), errOut.Bytes(), 0, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out.Bytes(), errOut.Bytes(), ee.ExitCode(), nil
	}
	return out.Bytes(), errOut.Bytes(), -1, err
}

func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestExecFSFileLifecycle(t *testing.T) {
	ctx := context.Background()
	root := realTempDir(t)
	fsys := NewExec(localExecCall, []string{root}, nil)
	if fsys == nil {
		t.Fatal("NewExec returned nil")
	}

	dir := filepath.Join(root, "dir")
	if err := fsys.Mkdir(ctx, dir, true, 0o750); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	file := filepath.Join(dir, "a.txt")
	n, err := fsys.Write(ctx, file, strings.NewReader("hello"), WriteOptions{Mode: 0o640})
	if err != nil || n != 5 {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if _, err := fsys.Write(ctx, file, strings.NewReader(" world"), WriteOptions{Append: true}); err != nil {
		t.Fatalf("append: %v", err)
	}
	rc, err := fsys.OpenRead(ctx, file)
	if err != nil {
		t.Fatalf("OpenRead: %v", err)
	}
	got := make([]byte, 16)
	nr, _ := rc.Read(got)
	_ = rc.Close()
	if string(got[:nr]) != "hello world" {
		t.Fatalf("read = %q", got[:nr])
	}
	st, err := fsys.Stat(ctx, file, true)
	if err != nil || st.Kind != KindFile || st.Size != 11 {
		t.Fatalf("Stat = %+v, %v", st, err)
	}
	link := filepath.Join(dir, "link")
	if err := fsys.Symlink(ctx, "a.txt", link); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	lst, err := fsys.Stat(ctx, link, false)
	if err != nil || lst.Kind != KindSymlink || lst.LinkTarget != "a.txt" {
		t.Fatalf("lstat = %+v, %v", lst, err)
	}
	if target, err := fsys.Readlink(ctx, link); err != nil || target != "a.txt" {
		t.Fatalf("Readlink = %q, %v", target, err)
	}
	if real, err := fsys.RealPath(ctx, link); err != nil || real != file {
		t.Fatalf("RealPath = %q, %v", real, err)
	}
	entries, err := fsys.ReadDir(ctx, dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("ReadDir = %+v, %v", entries, err)
	}
	if entries[0].Name != "a.txt" || entries[1].Name != "link" {
		t.Fatalf("entries = %+v", entries)
	}
	if err := fsys.Chmod(ctx, file, 0o600); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	if st, _ := fsys.Stat(ctx, file, true); st.Mode != "0600" {
		t.Fatalf("mode after chmod = %s", st.Mode)
	}
	when := time.Unix(1700000000, 0)
	if err := fsys.Chtimes(ctx, file, when, when); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	if st, _ := fsys.Stat(ctx, file, true); !st.ModTime.Equal(when) {
		t.Fatalf("mtime = %v, want %v", st.ModTime, when)
	}
	moved := filepath.Join(dir, "b.txt")
	if err := fsys.Rename(ctx, file, moved); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if _, err := fsys.Stat(ctx, file, true); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old path stat err = %v", err)
	}
	if free, err := fsys.Free(ctx, moved); err != nil || (free != -1 && free < 0) {
		t.Fatalf("Free = %d, %v", free, err)
	}
	if err := fsys.Remove(ctx, dir, true); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := fsys.Stat(ctx, dir, false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed dir stat err = %v", err)
	}
}

func TestExecFSRejectsEscapesAndReadOnlyWrites(t *testing.T) {
	ctx := context.Background()
	root := realTempDir(t)
	fsys := NewExec(localExecCall, []string{root}, nil)
	if _, err := fsys.Stat(ctx, "relative", true); !errors.Is(err, ErrNotAbsolute) {
		t.Fatalf("relative err = %v", err)
	}
	outside := filepath.Join(filepath.Dir(root), "mssh-outside-"+filepath.Base(root))
	if _, err := fsys.Stat(ctx, outside, true); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("outside err = %v", err)
	}
	if err := fsys.Symlink(ctx, "/etc", filepath.Join(root, "escape")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	if _, err := fsys.Stat(ctx, filepath.Join(root, "escape"), true); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("symlink escape err = %v", err)
	}

	ro := NewExec(localExecCall, []string{root}, func(_ context.Context, real string) (bool, string, error) {
		if strings.HasPrefix(real, filepath.Join(root, "ro")) {
			return true, "mounted read-only", nil
		}
		return false, "", nil
	})
	if _, err := ro.Write(ctx, filepath.Join(root, "ro.txt"), strings.NewReader("x"), WriteOptions{}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("write on read-only mount err = %v", err)
	}
	if err := ro.Mkdir(ctx, filepath.Join(root, "ro-dir"), false, 0o755); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("mkdir on read-only mount err = %v", err)
	}
}

func TestExecFSReportsMissingUtilities(t *testing.T) {
	ctx := context.Background()
	root := realTempDir(t)
	missing := NewExec(func(ctx context.Context, script string, args []string, stdin []byte) ([]byte, []byte, int, error) {
		if strings.Contains(script, "%s|%a|%u|%g|%Y") {
			return nil, []byte("MSSH_E_TOOL:stat"), 43, nil
		}
		return localExecCall(ctx, script, args, stdin)
	}, []string{root}, nil)
	_, err := missing.Stat(ctx, filepath.Join(root, "x"), true)
	if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "MSSH_E_TOOL:stat") {
		t.Fatalf("missing stat err = %v", err)
	}
}

func TestExecFSMkdirExistingNonRecursive(t *testing.T) {
	ctx := context.Background()
	root := realTempDir(t)
	fsys := NewExec(localExecCall, []string{root}, nil)
	dir := filepath.Join(root, "d")
	if err := fsys.Mkdir(ctx, dir, false, fs.ModePerm); err != nil {
		t.Fatalf("first mkdir: %v", err)
	}
	if err := fsys.Mkdir(ctx, dir, false, fs.ModePerm); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second mkdir err = %v", err)
	}
	if err := fsys.Mkdir(ctx, dir, true, fs.ModePerm); err != nil {
		t.Fatalf("mkdir all existing: %v", err)
	}
}

func TestExecFSWriteRejectsTrailingSymlinkEscape(t *testing.T) {
	ctx := context.Background()
	root := realTempDir(t)
	outside := realTempDir(t)
	fsys := NewExec(localExecCall, []string{root}, nil)
	outsideFile := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "escape-write")
	if err := os.Symlink(outsideFile, link); err != nil {
		t.Fatal(err)
	}
	if _, err := fsys.Write(ctx, link, strings.NewReader("pwn"), WriteOptions{}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("ExecFS.Write through symlink = %v, want ErrNotAuthorized", err)
	}
	if b, _ := os.ReadFile(outsideFile); string(b) != "keep" {
		t.Fatalf("outside file modified: %q", b)
	}
	dangling := filepath.Join(outside, "created.txt")
	dlink := filepath.Join(root, "escape-dangling")
	if err := os.Symlink(dangling, dlink); err != nil {
		t.Fatal(err)
	}
	if _, err := fsys.Write(ctx, dlink, strings.NewReader("pwn"), WriteOptions{}); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("ExecFS.Write through dangling symlink = %v, want ErrNotAuthorized", err)
	}
	if _, err := os.Stat(dangling); !os.IsNotExist(err) {
		t.Fatalf("outside dangling target created: %v", err)
	}
}
