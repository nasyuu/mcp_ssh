package cli_test

import (
	"context"
	"io"
	"strings"
	"testing"

	"mssh/internal/cli"
	"mssh/internal/files"
	"mssh/internal/wire"
)

type sessionEditBackend struct {
	wire.Backend
	edit  wire.FileEditRequest
	sedit wire.FileStructuredEditRequest
}

func (b *sessionEditBackend) FileEdit(_ context.Context, r wire.FileEditRequest) (*files.EditResult, error) {
	b.edit = r
	return &files.EditResult{}, nil
}

func (b *sessionEditBackend) FileStructuredEdit(_ context.Context, r wire.FileStructuredEditRequest) (*files.EditResult, error) {
	b.sedit = r
	return &files.EditResult{}, nil
}

func TestSessionFileEditCommands(t *testing.T) {
	b := &sessionEditBackend{}
	run := func(args ...string) error {
		root := cli.NewRootWithBackend(strings.NewReader(""), io.Discard, io.Discard, b)
		root.SetArgs(args)
		return root.Execute()
	}
	if err := run("file", "edit", "node:/home/appuser/a", "--session", "s1", "--user", "appuser", "--overwrite", "--content", "new", "--approval", "id"); err != nil {
		t.Fatal(err)
	}
	if b.edit.Target.Session != "s1" || b.edit.Target.User != "appuser" || b.edit.Target.Path != "/home/appuser/a" || b.edit.ApprovalID != "id" || string(b.edit.Content) != "new" {
		t.Fatalf("edit: %+v", b.edit)
	}
	if err := run("file", "structured-edit", "node:/home/appuser/c.json", "name", "--session", "s1", "--user", "appuser", "--value", "\"v\"", "--approval", "id"); err != nil {
		t.Fatal(err)
	}
	if b.sedit.Target.Session != "s1" || b.sedit.Target.User != "appuser" || b.sedit.Target.Path != "/home/appuser/c.json" || b.sedit.Path != "name" || b.sedit.ApprovalID != "id" {
		t.Fatalf("structured edit: %+v", b.sedit)
	}
	for _, args := range [][]string{
		{"file", "list", "node:/a", "--session", "s1", "--user", "appuser"},
		{"file", "stat", "node:/a", "--session", "s1", "--user", "appuser"},
		{"file", "search", "node:/a", "x", "--session", "s1", "--user", "appuser"},
		{"file", "edit", "/a", "--session", "s1", "--user", "appuser", "--overwrite", "--content", "x"},
		{"file", "edit", "node:/a", "--session", "s1", "--user", "appuser", "--port", "22", "--overwrite", "--content", "x"},
	} {
		if run(args...) == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}
