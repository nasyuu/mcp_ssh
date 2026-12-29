package app_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"mssh/internal/app"
	"mssh/internal/errcode"
)

func TestCoverageRsyncValidationErrors(t *testing.T) {
	f, a := newRsyncFixture(t, "")
	ctx := context.Background()
	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "dst")
	if err := os.WriteFile(src, []byte("source"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	missingParent := filepath.Join(root, "absent", "child")
	cases := []struct {
		name string
		req  app.SyncRequest
		code string
	}{
		{"empty source", app.SyncRequest{Source: app.Target{Path: ""}, Destination: app.Target{Path: dst}, Protocol: "rsync"}, errcode.CodeInvalidArgument},
		{"empty destination", app.SyncRequest{Source: app.Target{Path: src}, Destination: app.Target{Path: ""}, Protocol: "rsync"}, errcode.CodeInvalidArgument},
		{"container target", app.SyncRequest{Source: app.Target{Path: src, Container: "web"}, Destination: app.Target{Path: dst}, Protocol: "rsync"}, errcode.CodeCapabilityUnavailable},
		{"pod target", app.SyncRequest{Source: app.Target{Path: src}, Destination: app.Target{Path: dst, Pod: "web-0"}, Protocol: "rsync"}, errcode.CodeCapabilityUnavailable},
		{"local source parent missing", app.SyncRequest{Source: app.Target{Path: missingParent}, Destination: app.Target{Path: dst}, Protocol: "rsync"}, errcode.CodeNotFound},
		{"local destination parent missing", app.SyncRequest{Source: app.Target{Path: src}, Destination: app.Target{Path: missingParent}, Protocol: "rsync"}, errcode.CodeNotFound},
		{"unknown source host", app.SyncRequest{Source: app.Target{Host: "ghost", Path: "/tmp/a"}, Destination: app.Target{Host: "node", Path: "/tmp/b"}, Protocol: "rsync"}, errcode.CodeHostNotFound},
		{"unknown destination host", app.SyncRequest{Source: app.Target{Host: "node", Path: "/tmp/a"}, Destination: app.Target{Host: "ghost", Path: "/tmp/b"}, Protocol: "rsync"}, errcode.CodeHostNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := a.Files().SyncApply(ctx, f.human, tc.req); errcode.Code(err) != tc.code {
				t.Fatalf("error = %v (%s), want %s", err, errcode.Code(err), tc.code)
			}
		})
	}
}

func TestCoverageRsyncReportsMissingLocalBinary(t *testing.T) {
	f, a := newRsyncFixture(t, "")
	ctx := context.Background()
	root := t.TempDir()
	src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()
	t.Setenv("PATH", empty)
	req := app.SyncRequest{Source: app.Target{Path: src}, Destination: app.Target{Path: dst}, Recursive: true, Protocol: "rsync"}
	if _, err := a.Files().SyncCompare(ctx, f.human, req); err == nil {
		t.Fatal("compare with missing rsync binary must fail")
	}
	if _, err := a.Files().SyncPreview(ctx, f.human, req); err == nil {
		t.Fatal("preview with missing rsync binary must fail")
	}
	if _, err := a.Files().SyncApply(ctx, f.human, req); err == nil {
		t.Fatal("apply with missing rsync binary must fail")
	}
	if _, err := os.Stat(filepath.Join(dst, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("failed rsync binary left a destination file: %v", err)
	}
}
