package app_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"mssh/internal/app"
	"mssh/internal/errcode"
)

func TestCoverageFileListMkdirMoveErrors(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	ctx := context.Background()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	dir := t.TempDir()
	local := app.Target{Path: dir}
	if _, err := a.Files().List(ctx, f.human, app.FileListRequest{Target: app.Target{Path: filepath.Join(dir, "missing")}}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("list missing = %v, want NOT_FOUND", err)
	}
	if err := a.Files().Mkdir(ctx, f.human, app.FileMkdirRequest{Target: local}); errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("mkdir existing = %v, want FILE_CONFLICT", err)
	}
	if err := a.Files().Mkdir(ctx, f.human, app.FileMkdirRequest{Target: local, All: true}); err != nil {
		t.Fatalf("mkdir existing with all: %v", err)
	}

	src := filepath.Join(dir, "src.txt")
	dst := filepath.Join(dir, "dst.txt")
	if err := os.WriteFile(src, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("two"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.Files().Move(ctx, f.human, app.FileMoveRequest{From: app.Target{Path: src}, To: app.Target{Path: dst}}); errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("move onto existing = %v, want FILE_CONFLICT", err)
	}
	if err := a.Files().Move(ctx, f.human, app.FileMoveRequest{From: app.Target{Path: filepath.Join(dir, "missing.txt")}, To: app.Target{Path: filepath.Join(dir, "new.txt")}}); err == nil {
		t.Fatal("move missing source succeeded")
	}
	if err := a.Files().Move(ctx, f.human, app.FileMoveRequest{From: app.Target{Path: src}, To: app.Target{Path: filepath.Join(dir, "missing-parent", "new.txt")}}); err == nil {
		t.Fatal("move to missing parent succeeded")
	}
	if err := a.Files().Move(ctx, f.human, app.FileMoveRequest{From: app.Target{Path: src}, To: app.Target{Host: "node", Path: "/tmp/new.txt"}}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("cross-filesystem move = %v, want INVALID_ARGUMENT", err)
	}
	// Overwrite moves over the destination.
	if err := a.Files().Move(ctx, f.human, app.FileMoveRequest{From: app.Target{Path: src}, To: app.Target{Path: dst}, Overwrite: true}); err != nil {
		t.Fatalf("overwrite move: %v", err)
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "one" {
		t.Fatalf("moved content = %q, %v", data, err)
	}
}
