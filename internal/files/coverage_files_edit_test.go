package files

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// editFaultFS injects failures at specific filesystem calls to exercise the
// error branches of EditFile without touching real hosts.
type editFaultFS struct {
	FS
	statCalls      int
	failStatAt     int
	failTmpWrite   bool
	failRename     bool
	opens          int
	failOpenReadAt map[int]bool
	afterTmpWrite  func()
}

func (f *editFaultFS) Stat(ctx context.Context, p string, follow bool) (Entry, error) {
	f.statCalls++
	if f.failStatAt > 0 && f.statCalls == f.failStatAt {
		return Entry{}, errors.New("injected stat failure")
	}
	return f.FS.Stat(ctx, p, follow)
}

func (f *editFaultFS) Write(ctx context.Context, p string, r io.Reader, opt WriteOptions) (int64, error) {
	if f.failTmpWrite && strings.Contains(p, "/.mssh-tmp-") {
		return 0, errors.New("injected write failure")
	}
	n, err := f.FS.Write(ctx, p, r, opt)
	if err == nil && f.afterTmpWrite != nil && strings.Contains(p, "/.mssh-tmp-") {
		f.afterTmpWrite()
	}
	return n, err
}

func (f *editFaultFS) OpenRead(ctx context.Context, p string) (io.ReadCloser, error) {
	f.opens++
	if f.failOpenReadAt[f.opens] {
		return nil, errors.New("injected read failure")
	}
	return f.FS.OpenRead(ctx, p)
}

func (f *editFaultFS) Rename(ctx context.Context, oldPath, newPath string) error {
	if f.failRename {
		return errors.New("injected rename failure")
	}
	return f.FS.Rename(ctx, oldPath, newPath)
}

func TestCoverageApplyEditsValidation(t *testing.T) {
	cases := []struct {
		name    string
		content string
		op      EditOperation
		want    string
		wantErr bool
	}{
		{name: "replace requires find", content: "a\n", op: EditOperation{Type: "replace"}, wantErr: true},
		{name: "replace no match", content: "a\n", op: EditOperation{Type: "replace", Find: "z", Replace: "b"}, wantErr: true},
		{name: "replace multiple without all", content: "a\na\n", op: EditOperation{Type: "replace", Find: "a", Replace: "b"}, wantErr: true},
		{name: "replace expected mismatch", content: "a\na\n", op: EditOperation{Type: "replace", Find: "a", Replace: "b", ExpectedMatches: 1}, wantErr: true},
		{name: "replace expected match", content: "a\n", op: EditOperation{Type: "replace", Find: "a", Replace: "b", ExpectedMatches: 1}, want: "b\n"},
		{name: "replace all no match", content: "a\n", op: EditOperation{Type: "replace", Find: "z", Replace: "b", All: true}, wantErr: true},
		{name: "replace all match", content: "a a\n", op: EditOperation{Type: "replace", Find: "a", Replace: "b", All: true}, want: "b b\n"},
		{name: "regex requires pattern", content: "a\n", op: EditOperation{Type: "regex", Replace: "x"}, wantErr: true},
		{name: "regex invalid", content: "a\n", op: EditOperation{Type: "regex", Regex: "(", Replace: "x"}, wantErr: true},
		{name: "regex find fallback all", content: "aa a\n", op: EditOperation{Type: "regex", Find: "a+", Replace: "x", All: true}, want: "x x\n"},
		{name: "regex capture single", content: "ab\n", op: EditOperation{Type: "regex", Regex: "(a)(b)", Replace: "$2$1"}, want: "ba\n"},
		{name: "regex digits all", content: "a1 b2\n", op: EditOperation{Type: "regex", Regex: `\d`, Replace: "#", All: true}, want: "a# b#\n"},
		{name: "insert negative line", content: "a\n", op: EditOperation{Type: "insert", Line: -1, Text: "x"}, wantErr: true},
		{name: "insert beyond file", content: "a\nb\n", op: EditOperation{Type: "insert", Line: 4, Text: "x"}, wantErr: true},
		{name: "insert line zero appends", content: "a\nb\n", op: EditOperation{Type: "insert", Line: 0, Text: "c"}, want: "a\nb\nc\n"},
		{name: "insert line len+1 appends", content: "a\nb\n", op: EditOperation{Type: "insert", Line: 3, Text: "c"}, want: "a\nb\nc\n"},
		{name: "insert with multi-line text", content: "a\nb\n", op: EditOperation{Type: "insert", Line: 2, Text: "x\ny"}, want: "a\nx\ny\nb\n"},
		{name: "append without trailing newline", content: "a", op: EditOperation{Type: "append", Text: "b"}, want: "a\nb"},
		{name: "append with trailing newline", content: "a\n", op: EditOperation{Type: "append", Text: "b"}, want: "a\nb"},
		{name: "delete_lines start zero", content: "a\n", op: EditOperation{Type: "delete_lines", Line: 0}, wantErr: true},
		{name: "delete_lines start beyond", content: "a\nb\n", op: EditOperation{Type: "delete_lines", Line: 5}, wantErr: true},
		{name: "delete_lines end beyond", content: "a\nb\n", op: EditOperation{Type: "delete_lines", Line: 2, Count: 5}, wantErr: true},
		{name: "delete_lines default count", content: "a\nb\nc\n", op: EditOperation{Type: "delete_lines", Line: 2}, want: "a\nc\n"},
		{name: "delete_lines count two", content: "a\nb\nc\nd\n", op: EditOperation{Type: "delete_lines", Line: 2, Count: 2}, want: "a\nd\n"},
		{name: "delete_lines all", content: "a\nb\n", op: EditOperation{Type: "delete_lines", Line: 1, Count: 2}, want: ""},
		{name: "patch requires text", content: "a\n", op: EditOperation{Type: "patch"}, wantErr: true},
		{name: "unknown type", content: "a\n", op: EditOperation{Type: "bogus"}, wantErr: true},
		{name: "overwrite", content: "a\n", op: EditOperation{Type: "overwrite", Content: "x\ny\n"}, want: "x\ny\n"},
		{name: "replace keeps CRLF", content: "a\r\nb\r\n", op: EditOperation{Type: "replace", Find: "a", Replace: "x"}, want: "x\r\nb\r\n"},
		{name: "replace keeps CR", content: "a\rb\r", op: EditOperation{Type: "replace", Find: "b", Replace: "y"}, want: "a\ry\r"},
		{name: "overwrite keeps CR", content: "a\rb\r", op: EditOperation{Type: "overwrite", Content: "x\ny\n"}, want: "x\ry\r"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ApplyEdits([]byte(tc.content), []EditOperation{tc.op})
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				if !errors.Is(err, ErrValidation) {
					t.Fatalf("expected ErrValidation, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCoverageEditApplyEditsEmptyOps(t *testing.T) {
	got, err := ApplyEdits([]byte("keep\n"), nil)
	if err != nil || string(got) != "keep\n" {
		t.Fatalf("ApplyEdits(nil ops) = %q, %v", got, err)
	}
}

func TestCoverageApplyUnifiedPatchErrors(t *testing.T) {
	cases := []struct {
		name  string
		text  string
		patch string
		want  string
	}{
		{name: "malformed header fields", text: "a\n", patch: "@@ -1"},
		{name: "malformed header start", text: "a\n", patch: "@@ -x,1 +1,1 @@\n-a"},
		{name: "out of range", text: "a\n", patch: "@@ -9,1 +9,1 @@\n-a"},
		{name: "overlapping hunks", text: "a\nb\nc\n", patch: "@@ -2,1 +2,1 @@\n-b\n+B\n@@ -1,1 +1,1 @@\n-a\n+A"},
		{name: "context mismatch", text: "a\n", patch: "@@ -1,1 +1,1 @@\n x"},
		{name: "removal mismatch", text: "a\n", patch: "@@ -1,1 +1,1 @@\n-x"},
		{name: "malformed hunk line", text: "a\n", patch: "@@ -1,1 +1,1 @@\n?a"},
		{name: "bad old count falls through", text: "a\n", patch: "@@ -1,zz +1,1 @@\n-a\n+b"},
		{name: "no newline marker ignored", text: "a\n", patch: "@@ -1,1 +1,1 @@\n-a\n+b\n\\ No newline at end of file", want: "b\n"},
		{name: "empty hunk lines skipped", text: "a\n", patch: "@@ -1,1 +1,1 @@\n-a\n\n+b", want: "b\n"},
		{name: "pure insertion at top", text: "a\nb\n", patch: "@@ -0,0 +1,1 @@\n+top", want: "top\na\nb\n"},
		{name: "pure insertion at end", text: "a\nb\n", patch: "@@ -2,0 +3,1 @@\n+end", want: "a\nb\nend\n"},
		{name: "multiple hunks", text: "a\nb\nc\n", patch: "@@ -1,1 +1,1 @@\n-a\n+A\n@@ -3,1 +3,1 @@\n-c\n+C", want: "A\nb\nC\n"},
		{name: "no trailing newline preserved", text: "a", patch: "@@ -1,1 +1,1 @@\n-a\n+b", want: "b"},
		{name: "patch without hunks keeps text", text: "a\n", patch: "not a hunk\n", want: "a\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := applyUnifiedPatch(tc.text, tc.patch)
			if tc.want == "" {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCoverageEditFileConflictsAndValidation(t *testing.T) {
	ctx := context.Background()
	fsys, root := newLocal(t)

	p := writeFixture(t, root, "app.txt", []byte("one\n"))
	if _, err := EditFile(ctx, fsys, p, EditRequest{
		ExpectedSHA256: "deadbeef",
		Overwrite:      true,
		Content:        []byte("two\n"),
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale sha: err = %v, want ErrConflict", err)
	}
	if got := readFile(t, p); got != "one\n" {
		t.Fatalf("stale sha modified file: %q", got)
	}

	missing := filepath.Join(root, "missing.txt")
	if _, err := EditFile(ctx, fsys, missing, EditRequest{
		ExpectedSHA256: "abc",
		Overwrite:      true,
		Content:        []byte("x\n"),
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("missing with expected sha: err = %v, want ErrConflict", err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("missing file was created: %v", err)
	}

	if _, err := EditFile(ctx, fsys, p, EditRequest{}); !errors.Is(err, ErrValidation) ||
		!strings.Contains(err.Error(), "no edit operations") {
		t.Fatalf("empty edit: err = %v, want validation", err)
	}

	if _, err := EditFile(ctx, fsys, p, EditRequest{
		Overwrite: true,
		Content:   []byte("x\n"),
		Validate:  func([]byte) error { return errors.New("reject") },
	}); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "business validation failed: reject") {
		t.Fatalf("validator: err = %v, want business validation error", err)
	}
	if got := readFile(t, p); got != "one\n" {
		t.Fatalf("failed validation modified file: %q", got)
	}

	jsonPath := writeFixture(t, root, "bad.json", []byte("{}"))
	if _, err := EditFile(ctx, fsys, jsonPath, EditRequest{
		Overwrite: true,
		Content:   []byte("{bad"),
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("syntax validation: err = %v, want ErrValidation", err)
	}

	if _, err := EditFile(ctx, fsys, p, EditRequest{
		Overwrite:  true,
		Content:    []byte("a\n"),
		Operations: []EditOperation{{Type: "bogus"}},
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("overwrite+ops: err = %v, want ErrValidation", err)
	}
	if _, err := EditFile(ctx, fsys, p, EditRequest{
		Operations: []EditOperation{{Type: "bogus"}},
	}); !errors.Is(err, ErrValidation) {
		t.Fatalf("ops error: err = %v, want ErrValidation", err)
	}

	notDir := filepath.Join(p, "child.json")
	if _, err := EditFile(ctx, fsys, notDir, EditRequest{
		Overwrite: true,
		Content:   []byte("{}\n"),
	}); err == nil {
		t.Fatal("expected readCurrent error for path under a regular file")
	}
}

func TestCoverageEditFileModesAndCreation(t *testing.T) {
	ctx := context.Background()
	fsys, root := newLocal(t)

	created := filepath.Join(root, "created.txt")
	res, err := EditFile(ctx, fsys, created, EditRequest{Content: []byte("hello")})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !res.Created || res.BeforeSHA256 != "" || res.Bytes != 5 || res.AfterSHA256 != sha256Hex([]byte("hello")) {
		t.Fatalf("unexpected create result: %+v", res)
	}
	if got := readFile(t, created); got != "hello" {
		t.Fatalf("created content = %q", got)
	}
	if st, err := os.Stat(created); err != nil || st.Mode().Perm() != 0o644 {
		t.Fatalf("default mode = %v, err %v", st.Mode(), err)
	}

	private := filepath.Join(root, "private.txt")
	if _, err := EditFile(ctx, fsys, private, EditRequest{Content: []byte("secret"), Mode: 0o600}); err != nil {
		t.Fatalf("create private: %v", err)
	}
	if st, err := os.Stat(private); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("private mode = %v, err %v", st.Mode(), err)
	}

	existing := writeFixture(t, root, "existing.txt", []byte("old\n"))
	if err := os.Chmod(existing, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = EditFile(ctx, fsys, existing, EditRequest{Overwrite: true, Content: []byte("new\n")})
	if err != nil {
		t.Fatalf("edit existing: %v", err)
	}
	if res.Created || res.BeforeSHA256 != sha256Hex([]byte("old\n")) {
		t.Fatalf("unexpected edit result: %+v", res)
	}
	if st, err := os.Stat(existing); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("existing mode not preserved: %v, err %v", st.Mode(), err)
	}

	overridden := writeFixture(t, root, "overridden.txt", []byte("old\n"))
	if _, err := EditFile(ctx, fsys, overridden, EditRequest{
		Overwrite: true,
		Content:   []byte("new\n"),
		Mode:      0o755,
	}); err != nil {
		t.Fatalf("edit with explicit mode: %v", err)
	}
	if st, err := os.Stat(overridden); err != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("explicit mode = %v, err %v", st.Mode(), err)
	}

	if got := pathDir("/x"); got != "/" {
		t.Fatalf("pathDir(/x) = %q", got)
	}
	if got := pathDir("x"); got != "/" {
		t.Fatalf("pathDir(x) = %q", got)
	}
	if got := pathDir("/a/b"); got != "/a" {
		t.Fatalf("pathDir(/a/b) = %q", got)
	}
	if isNotFound(nil) {
		t.Fatal("isNotFound(nil) must be false")
	}
}

func TestCoverageEditFileFaultsAndBackup(t *testing.T) {
	ctx := context.Background()
	fsys, root := newLocal(t)

	// Stat failure inside the mode-preservation block is tolerated.
	p := writeFixture(t, root, "stat.txt", []byte("one\n"))
	fault := &editFaultFS{FS: fsys, failStatAt: 2}
	if _, err := EditFile(ctx, fault, p, EditRequest{Overwrite: true, Content: []byte("two\n")}); err != nil {
		t.Fatalf("edit with tolerated stat failure: %v", err)
	}
	if fault.statCalls < 3 {
		t.Fatalf("expected multiple Stat calls, got %d", fault.statCalls)
	}
	if got := readFile(t, p); got != "two\n" {
		t.Fatalf("content after tolerated stat failure = %q", got)
	}

	// Temporary write failure leaves the original intact.
	p = writeFixture(t, root, "write.txt", []byte("one\n"))
	fault = &editFaultFS{FS: fsys, failTmpWrite: true}
	if _, err := EditFile(ctx, fault, p, EditRequest{Overwrite: true, Content: []byte("two\n")}); err == nil ||
		!strings.Contains(err.Error(), "injected write failure") {
		t.Fatalf("write failure: err = %v", err)
	}
	if got := readFile(t, p); got != "one\n" {
		t.Fatalf("write failure modified original: %q", got)
	}
	assertNoTempFiles(t, root)

	// Re-read failure after writing the temp file is reported.
	p = writeFixture(t, root, "reread.txt", []byte("one\n"))
	fault = &editFaultFS{FS: fsys, failOpenReadAt: map[int]bool{2: true}}
	if _, err := EditFile(ctx, fault, p, EditRequest{Overwrite: true, Content: []byte("two\n")}); err == nil ||
		!strings.Contains(err.Error(), "injected read failure") {
		t.Fatalf("re-read failure: err = %v", err)
	}
	if got := readFile(t, p); got != "one\n" {
		t.Fatalf("re-read failure modified original: %q", got)
	}
	assertNoTempFiles(t, root)

	// Concurrent modification between read and rename is a conflict.
	p = writeFixture(t, root, "conflict.txt", []byte("one\n"))
	fault = &editFaultFS{FS: fsys}
	fault.afterTmpWrite = func() {
		if err := os.WriteFile(p, []byte("concurrent\n"), 0o644); err != nil {
			t.Errorf("concurrent write: %v", err)
		}
	}
	if _, err := EditFile(ctx, fault, p, EditRequest{Overwrite: true, Content: []byte("two\n")}); !errors.Is(err, ErrConflict) {
		t.Fatalf("concurrent modification: err = %v, want ErrConflict", err)
	}
	if got := readFile(t, p); got != "concurrent\n" {
		t.Fatalf("conflict lost concurrent content: %q", got)
	}
	assertNoTempFiles(t, root)

	// Rename failure leaves the original intact and cleans up the temp file.
	p = writeFixture(t, root, "rename.txt", []byte("one\n"))
	fault = &editFaultFS{FS: fsys, failRename: true}
	if _, err := EditFile(ctx, fault, p, EditRequest{Overwrite: true, Content: []byte("two\n")}); err == nil ||
		!strings.Contains(err.Error(), "injected rename failure") {
		t.Fatalf("rename failure: err = %v", err)
	}
	if got := readFile(t, p); got != "one\n" {
		t.Fatalf("rename failure modified original: %q", got)
	}
	assertNoTempFiles(t, root)

	// Backup failure aborts before writing.
	p = writeFixture(t, root, "backup.txt", []byte("one\n"))
	blocker := writeFixture(t, root, "blocker", []byte("x"))
	hist := NewHistory(blocker, 5)
	if _, err := EditFile(ctx, fsys, p, EditRequest{
		Overwrite: true,
		Content:   []byte("two\n"),
		Backup:    true,
		History:   hist,
	}); err == nil || !strings.Contains(err.Error(), "backup failed") {
		t.Fatalf("backup failure: err = %v", err)
	}
	if got := readFile(t, p); got != "one\n" {
		t.Fatalf("backup failure modified original: %q", got)
	}
	assertNoTempFiles(t, root)

	// Successful backup records a version and returns its id.
	p = writeFixture(t, root, "backup-ok.txt", []byte("one\n"))
	hist = NewHistory(filepath.Join(root, "history"), 5)
	res, err := EditFile(ctx, fsys, p, EditRequest{
		Overwrite:    true,
		Content:      []byte("two\n"),
		Backup:       true,
		History:      hist,
		HistoryLabel: "before edit",
	})
	if err != nil {
		t.Fatalf("backup success: %v", err)
	}
	if res.BackupID == "" {
		t.Fatalf("expected backup id, got %+v", res)
	}
}

func TestCoverageEditFileRedactionAndChanges(t *testing.T) {
	ctx := context.Background()
	fsys, root := newLocal(t)

	p := writeFixture(t, root, "app.json", []byte(`{"password":"old","host":"a","added":1}`+"\n"))
	res, err := EditFile(ctx, fsys, p, EditRequest{
		Overwrite: true,
		Content:   []byte(`{"password":"new","host":"b","removed":2}` + "\n"),
		Redact: func(diff string) string {
			return "REDACTED:" + strings.ReplaceAll(diff, "old", "***")
		},
	})
	if err != nil {
		t.Fatalf("redacted edit: %v", err)
	}
	if !strings.HasPrefix(res.Diff, "REDACTED:") || strings.Contains(res.Diff, "old") {
		t.Fatalf("diff was not redacted: %q", res.Diff)
	}
	if res.Format != "json" {
		t.Fatalf("format = %q, want json", res.Format)
	}
	byPath := map[string]StructuredChange{}
	for _, ch := range res.Changes {
		byPath[ch.Path] = ch
	}
	if got := byPath["password"]; got.Kind != "changed" || got.Before != "[redacted]" || got.After != "[redacted]" {
		t.Fatalf("password change = %+v", got)
	}
	if got := byPath["host"]; got.Kind != "changed" || got.Before != "a" || got.After != "b" {
		t.Fatalf("host change = %+v", got)
	}
	if got, ok := byPath["added"]; !ok || got.Kind != "removed" || got.After != nil {
		t.Fatalf("added change = %+v, present %v", got, ok)
	}
	if got, ok := byPath["removed"]; !ok || got.Kind != "added" || got.Before != nil {
		t.Fatalf("removed change = %+v, present %v", got, ok)
	}

	// IncludeChanges on a non-structured file requests changes, which are nil
	// for plain text, and the diff still reports the edit.
	plain := writeFixture(t, root, "plain.txt", []byte("x\n"))
	res, err = EditFile(ctx, fsys, plain, EditRequest{
		Overwrite:      true,
		Content:        []byte("y\n"),
		IncludeChanges: true,
	})
	if err != nil {
		t.Fatalf("plain edit: %v", err)
	}
	if res.Changes != nil {
		t.Fatalf("plain text changes = %+v, want nil", res.Changes)
	}
	if res.Diff == "" {
		t.Fatal("expected a non-empty diff for the plain edit")
	}
}

func assertNoTempFiles(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".mssh-tmp-") {
			t.Fatalf("temporary file left behind: %s", e.Name())
		}
	}
}
