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

type sessionFileBackend struct {
	wire.Backend
	read   wire.FilePreviewRequest
	copied wire.TransferCopyRequest
}

func (b *sessionFileBackend) FileRead(_ context.Context, r wire.FilePreviewRequest) (*files.Preview, error) {
	b.read = r
	return &files.Preview{}, nil
}
func (b *sessionFileBackend) TransferCopy(_ context.Context, r wire.TransferCopyRequest) (*wire.TransferResult, error) {
	b.copied = r
	return &wire.TransferResult{}, nil
}
func TestSessionFileCommands(t *testing.T) {
	b := &sessionFileBackend{}
	run := func(args ...string) error {
		root := cli.NewRootWithBackend(strings.NewReader(""), io.Discard, io.Discard, b)
		root.SetArgs(args)
		return root.Execute()
	}
	if err := run("file", "read", "node:/log", "--session", "s1", "--user", "app", "--approval", "id"); err != nil {
		t.Fatal(err)
	}
	if b.read.Target.Session != "s1" || b.read.Target.User != "app" || b.read.ApprovalID != "id" {
		t.Fatalf("read: %+v", b.read)
	}
	if err := run("transfer", "copy", "node:/a", "sink:/b", "--source-session", "s1", "--destination-session", "s2", "--async"); err != nil {
		t.Fatal(err)
	}
	if b.copied.Source.Session != "s1" || b.copied.Destination.Session != "s2" || !b.copied.Async {
		t.Fatalf("copy: %+v", b.copied)
	}
	if err := run("upload", "/a", "sink:/b", "--session", "s2"); err != nil || b.copied.Destination.Session != "s2" || b.copied.Source.Session != "" {
		t.Fatalf("upload: %v", err)
	}
	if err := run("download", "node:/a", "/b", "--session", "s1"); err != nil || b.copied.Source.Session != "s1" || b.copied.Destination.Session != "" {
		t.Fatalf("download: %v", err)
	}
	for _, args := range [][]string{{"file", "read", "node:/a", "--session="}, {"file", "read", "/a", "--session", "s"}, {"upload", "/a", "sink:/b", "--session", " "}, {"transfer", "copy", "/a", "sink:/b", "--source-session", "s"}} {
		if run(args...) == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}
