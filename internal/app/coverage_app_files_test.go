package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/app"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

func covLocalFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCoverageFilesFacadeLocalRead(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, "")
	a := openApp(t, f)
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	dir := t.TempDir()
	covLocalFile(t, dir, "a.txt", "hello TOKEN=ops-secret\nsecond line\n")
	covLocalFile(t, dir, "sub/b.txt", "nested secret line\n")
	fs := a.Files()

	list, err := fs.List(ctx, f.human, app.FileListRequest{Target: app.Target{Path: dir}, Recursive: true, IncludeHidden: true})
	if err != nil || list == nil || len(list.Entries) < 2 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if _, err := fs.List(ctx, f.human, app.FileListRequest{Target: app.Target{Path: ""}}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("list empty path = %v", err)
	}
	// A context client is used when the explicit client name is empty.
	ctxClient := app.WithClient(ctx, f.human)
	if _, err := fs.List(ctxClient, policy.ClientInfo{}, app.FileListRequest{Target: app.Target{Path: dir}}); err != nil {
		t.Fatalf("list with context client = %v", err)
	}
	// A remote host that does not exist is reported as host-not-found.
	if _, err := fs.List(ctx, f.human, app.FileListRequest{Target: app.Target{Host: "ghost", Path: "/"}}); errcode.Code(err) != errcode.CodeHostNotFound {
		t.Fatalf("list unknown host = %v", err)
	}

	entry, err := fs.Stat(ctx, f.human, app.FileHistoryRequest{Target: app.Target{Path: filepath.Join(dir, "a.txt")}})
	if err != nil || entry == nil || entry.Size == 0 {
		t.Fatalf("stat = %+v, %v", entry, err)
	}
	if _, err := fs.Stat(ctx, f.human, app.FileHistoryRequest{Target: app.Target{Path: filepath.Join(dir, "absent")}}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("stat missing = %v", err)
	}

	preview, err := fs.Preview(ctx, f.human, app.FilePreviewRequest{Target: app.Target{Path: filepath.Join(dir, "a.txt")}, Mode: "head", Lines: 1, MaxBytes: 1024})
	if err != nil || preview == nil || !strings.Contains(preview.Content, "hello") || strings.Contains(preview.Content, "ops-secret") {
		t.Fatalf("preview = %+v, %v", preview, err)
	}
	if _, err := fs.Preview(ctx, f.human, app.FilePreviewRequest{Target: app.Target{Path: filepath.Join(dir, "absent")}}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("preview missing = %v", err)
	}

	search, err := fs.Search(ctx, f.human, app.FileSearchRequest{Target: app.Target{Path: dir}, Pattern: "secret", IgnoreCase: true, Include: []string{"*.txt"}})
	if err != nil || search == nil || len(search.Matches) != 2 {
		t.Fatalf("search = %+v, %v", search, err)
	}
	for _, m := range search.Matches {
		if strings.Contains(m.Text, "ops-secret") {
			t.Fatalf("search leaked secret: %q", m.Text)
		}
	}
	if _, err := fs.Search(ctx, f.human, app.FileSearchRequest{Target: app.Target{Path: dir}, Pattern: "(", Regex: true}); err == nil {
		t.Fatal("search with invalid regex succeeded")
	}
	if _, err := fs.Search(ctx, f.human, app.FileSearchRequest{Target: app.Target{Path: dir}, Pattern: ""}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("search empty pattern = %v", err)
	}

	if got := fs.Diff(ctx, "a\nb\n", "a\nc\n", 1); !strings.Contains(got, "+c") {
		t.Fatalf("diff = %q", got)
	}
}

func TestCoverageFilesFacadeLocalWrite(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, "")
	a := openApp(t, f)
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	fs := a.Files()
	dir := t.TempDir()
	jsonPath := covLocalFile(t, dir, "config.json", `{"server":{"port":8080}}`)

	// Guarded overwrite validates the file syntax before writing.
	if _, err := fs.Edit(ctx, f.human, app.FileEditRequest{Target: app.Target{Path: jsonPath}, Overwrite: true, Content: []byte(`{"server":`)}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("invalid structured overwrite = %v", err)
	}
	ed, err := fs.Edit(ctx, f.human, app.FileEditRequest{Target: app.Target{Path: jsonPath}, Overwrite: true, Backup: true, Content: []byte(`{"server":{"port":8081}}`)})
	if err != nil || ed == nil || ed.Bytes == 0 {
		t.Fatalf("overwrite edit = %+v, %v", ed, err)
	}
	// Sending an outdated hash is rejected as a conflict.
	ed2, err := fs.Edit(ctx, f.human, app.FileEditRequest{Target: app.Target{Path: jsonPath}, Overwrite: true, ExpectedSHA256: ed.BeforeSHA256, Content: []byte(`{"server":{"port":8082}}`)})
	if err == nil {
		t.Fatalf("stale hash edit = %+v", ed2)
	}
	// Create a new file.
	created := filepath.Join(dir, "created.json")
	if res, err := fs.Edit(ctx, f.human, app.FileEditRequest{Target: app.Target{Path: created}, Overwrite: true, Content: []byte(`{"a":1}`)}); err != nil || res == nil {
		t.Fatalf("create edit = %+v, %v", res, err)
	}

	se, err := fs.StructuredEdit(ctx, f.human, app.FileStructuredEditRequest{Target: app.Target{Path: jsonPath}, KeyPath: "server.port", Value: 9090, Format: "json", Backup: true})
	if err != nil || se == nil {
		t.Fatalf("structured edit = %+v, %v", se, err)
	}
	body, _ := os.ReadFile(jsonPath)
	if !strings.Contains(string(body), "9090") {
		t.Fatalf("structured edit body = %s", body)
	}
	if _, err := fs.StructuredEdit(ctx, f.human, app.FileStructuredEditRequest{Target: app.Target{Path: jsonPath}, KeyPath: "server.port", Delete: true, Format: "json"}); err != nil {
		t.Fatalf("structured delete = %v", err)
	}
	if _, err := fs.StructuredEdit(ctx, f.human, app.FileStructuredEditRequest{Target: app.Target{Path: jsonPath}, KeyPath: "server.port", Value: 1, Format: "bogus"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("structured bad format = %v", err)
	}

	versions, err := fs.History(ctx, f.human, app.FileHistoryRequest{Target: app.Target{Path: jsonPath}})
	if err != nil || len(versions) == 0 {
		t.Fatalf("history = %+v, %v", versions, err)
	}
	restored, err := fs.Restore(ctx, f.human, app.FileRestoreRequest{Target: app.Target{Path: jsonPath}, Version: versions[len(versions)-1].ID})
	if err != nil || restored == nil || restored.Bytes == 0 {
		t.Fatalf("restore = %+v, %v", restored, err)
	}
	if _, err := fs.Restore(ctx, f.human, app.FileRestoreRequest{Target: app.Target{Path: jsonPath}, Version: "no-such-version"}); err == nil {
		t.Fatal("restore unknown version succeeded")
	}
	// History is local data keyed by path; a host field does not route it.
	if other, err := fs.History(ctx, f.human, app.FileHistoryRequest{Target: app.Target{Host: "ghost", Path: filepath.Join(dir, "no-history.txt")}}); err != nil || len(other) != 0 {
		t.Fatalf("history of an unversioned path = %+v, %v", other, err)
	}

	// Mkdir validates the optional mode and reports an existing directory.
	if err := fs.Mkdir(ctx, f.human, app.FileMkdirRequest{Target: app.Target{Path: filepath.Join(dir, "m")}, Mode: "not-a-mode"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("mkdir bad mode = %v", err)
	}
	if err := fs.Mkdir(ctx, f.human, app.FileMkdirRequest{Target: app.Target{Path: filepath.Join(dir, "m")}, Mode: "0o750"}); err != nil {
		t.Fatalf("mkdir = %v", err)
	}
	if err := fs.Mkdir(ctx, f.human, app.FileMkdirRequest{Target: app.Target{Path: filepath.Join(dir, "m")}}); errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("duplicate mkdir = %v", err)
	}
	if err := fs.Mkdir(ctx, f.human, app.FileMkdirRequest{Target: app.Target{Path: filepath.Join(dir, "m")}, All: true}); err != nil {
		t.Fatalf("mkdir all existing = %v", err)
	}
	if err := fs.Mkdir(ctx, f.human, app.FileMkdirRequest{Target: app.Target{Path: filepath.Join(dir, "deep", "er")}, All: true}); err != nil {
		t.Fatalf("mkdir nested all = %v", err)
	}

	// Move rules.
	src := covLocalFile(t, dir, "src.txt", "src\n")
	dst := filepath.Join(dir, "dst.txt")
	if err := fs.Move(ctx, f.human, app.FileMoveRequest{From: app.Target{Path: src}, To: app.Target{Path: filepath.Join(dir, "dir", "dst.txt")}}); errcode.Code(err) != errcode.CodeInvalidArgument && errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("move missing parent = %v", err)
	}
	if err := fs.Move(ctx, f.human, app.FileMoveRequest{From: app.Target{Path: src}, To: app.Target{Path: dst}}); err != nil {
		t.Fatalf("move = %v", err)
	}
	if err := fs.Move(ctx, f.human, app.FileMoveRequest{From: app.Target{Host: "node", Path: "/x"}, To: app.Target{Path: dst}}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("cross target move = %v", err)
	}
	if err := fs.Move(ctx, f.human, app.FileMoveRequest{From: app.Target{Path: dst}, To: app.Target{Host: "node", Path: "/x"}}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("cross target move 2 = %v", err)
	}
	existing := covLocalFile(t, dir, "existing.txt", "old\n")
	if err := fs.Move(ctx, f.human, app.FileMoveRequest{From: app.Target{Path: dst}, To: app.Target{Path: existing}}); errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("move onto existing = %v", err)
	}
	if err := fs.Move(ctx, f.human, app.FileMoveRequest{From: app.Target{Path: dst}, To: app.Target{Path: existing}, Overwrite: true}); err != nil {
		t.Fatalf("move overwrite = %v", err)
	}
	if err := fs.Move(ctx, f.human, app.FileMoveRequest{From: app.Target{Path: existing}, To: app.Target{Host: "node", Session: "s-1", Path: "/x"}}); errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("move session destination = %v", err)
	}
}

func TestCoverageFilesFacadeDeleteRequiresConfirmation(t *testing.T) {
	ctx := context.Background()
	f := newFixtureWith(t, "", "debug")
	a := openApp(t, f)
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	confirmed := 0
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) {
		confirmed++
		return true, nil
	})
	dir := t.TempDir()
	target := covLocalFile(t, dir, "gone.txt", "x\n")
	if err := a.Files().Delete(ctx, f.human, app.FileDeleteRequest{Target: app.Target{Path: target}}); err != nil {
		t.Fatalf("delete = %v", err)
	}
	if confirmed == 0 {
		t.Fatal("delete did not ask for confirmation")
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("file still exists: %v", err)
	}
	if err := a.Files().Delete(ctx, f.human, app.FileDeleteRequest{Target: app.Target{Path: target}}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("delete missing = %v", err)
	}
	// A non-recursive delete of a non-empty directory is refused.
	sub := filepath.Join(dir, "tree")
	covLocalFile(t, sub, "child.txt", "x\n")
	if err := a.Files().Delete(ctx, f.human, app.FileDeleteRequest{Target: app.Target{Path: sub}}); err == nil {
		t.Fatal("non-recursive directory delete succeeded")
	}
	if err := a.Files().Delete(ctx, f.human, app.FileDeleteRequest{Target: app.Target{Path: sub}, Recursive: true}); err != nil {
		t.Fatalf("recursive delete = %v", err)
	}
	// Without a confirmation hook the human request is refused.
	a.SetConfirmHuman(nil)
	other := covLocalFile(t, dir, "keep.txt", "x\n")
	if err := a.Files().Delete(ctx, f.human, app.FileDeleteRequest{Target: app.Target{Path: other}}); errcode.Code(err) != errcode.CodeApprovalRequired {
		t.Fatalf("delete without confirm = %v", err)
	}
}

func TestCoverageFilesMkdirDefaultModeIsUsable(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, "")
	a := openApp(t, f)
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	dir := t.TempDir()
	// Omitting Mode must produce a directory that the owner can traverse.
	target := filepath.Join(dir, "default-mode")
	if err := a.Files().Mkdir(ctx, f.human, app.FileMkdirRequest{Target: app.Target{Path: target}}); err != nil {
		t.Fatalf("mkdir = %v", err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("default mkdir mode %v is not traversable by the owner", info.Mode().Perm())
	}
	if err := os.WriteFile(filepath.Join(target, "child"), []byte("x"), 0o600); err != nil {
		t.Fatalf("child in default-mode directory: %v", err)
	}
	// Creating several levels at once must also work without an explicit mode.
	nested := filepath.Join(dir, "one", "two", "three")
	if err := a.Files().Mkdir(ctx, f.human, app.FileMkdirRequest{Target: app.Target{Path: nested}, All: true}); err != nil {
		t.Fatalf("mkdir -p = %v", err)
	}
	if err := os.WriteFile(filepath.Join(nested, "file"), []byte("x"), 0o600); err != nil {
		t.Fatalf("file in nested directory: %v", err)
	}
}
