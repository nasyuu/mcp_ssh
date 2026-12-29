package app_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"mssh/internal/app"
	"mssh/internal/errcode"
)

func requireLocalRsync(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("rsync binary not available in this environment")
	}
}

func newRsyncFixture(t *testing.T, extra string) (*fixture, *app.App) {
	t.Helper()
	f := newFixture(t, extra)
	a := openApp(t, f)
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	return f, a
}

func writeSyncTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSyncRsyncLocalIncludeExcludeNoChangeAndDelete(t *testing.T) {
	requireLocalRsync(t)
	f, a := newRsyncFixture(t, "")
	ctx := context.Background()
	root := t.TempDir()
	src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
	writeSyncTree(t, src, map[string]string{
		"a.txt": "alpha", "b.log": "beta", "sub/c.txt": "gamma", "sub/d.log": "delta",
	})
	writeSyncTree(t, dst, map[string]string{"extra.txt": "keep"})
	req := app.SyncRequest{
		Source: app.Target{Path: src}, Destination: app.Target{Path: dst},
		Recursive: true, PreserveTime: true, Include: []string{"*.txt"}, Protocol: "rsync",
	}
	changes, err := a.Files().SyncCompare(ctx, f.human, req)
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	seen := map[string]bool{}
	for _, ch := range changes {
		seen[ch.Path] = true
	}
	if !seen["a.txt"] || !seen["sub/c.txt"] || seen["b.log"] || seen["sub/d.log"] {
		t.Fatalf("include/exclude changes = %+v", changes)
	}
	sum, err := a.Files().SyncApply(ctx, f.human, req)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if sum.Copied == 0 {
		t.Fatalf("rsync apply copied nothing: %+v", sum)
	}
	for name, want := range map[string]string{"a.txt": "alpha", "sub/c.txt": "gamma"} {
		got, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q (%v), want %q", name, got, err, want)
		}
	}
	for _, name := range []string{"b.log", "sub/d.log"} {
		if _, err := os.Stat(filepath.Join(dst, name)); !os.IsNotExist(err) {
			t.Fatalf("excluded %s was copied", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dst, "extra.txt")); err != nil {
		t.Fatalf("default sync deleted destination-only file: %v", err)
	}
	changes, err = a.Files().SyncCompare(ctx, f.human, req)
	if err != nil {
		t.Fatalf("re-compare: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("expected no changes after sync, got %+v", changes)
	}
	del := req
	del.Include = nil
	del.Delete = true
	if _, err := a.Files().SyncApply(ctx, f.human, del); err != nil {
		t.Fatalf("mirror apply: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "extra.txt")); !os.IsNotExist(err) {
		t.Fatalf("mirror apply kept destination-only file")
	}
	writeSyncTree(t, src, map[string]string{"a.txt": "alpha-changed"})
	changes, err = a.Files().SyncCompare(ctx, f.human, req)
	if err != nil {
		t.Fatalf("update compare: %v", err)
	}
	updated := false
	for _, ch := range changes {
		if ch.Path == "a.txt" && ch.Kind == "update" {
			updated = true
		}
	}
	if !updated {
		t.Fatalf("changed file not reported as update: %+v", changes)
	}
}

func TestSyncRsyncRemoteSameHostPreviewExecute(t *testing.T) {
	requireLocalRsync(t)
	f, a := newRsyncFixture(t, "")
	ctx := context.Background()
	remoteDir := filepath.Join(f.env.Root(), "home", "ops", "rsync-tree")
	src, dst := filepath.Join(remoteDir, "src"), filepath.Join(remoteDir, "dst")
	writeSyncTree(t, src, map[string]string{"a.txt": "alpha", "keep.txt": "keep", "sub/b.txt": "beta"})
	writeSyncTree(t, dst, map[string]string{"extra.txt": "keep"})
	req := app.SyncRequest{
		Source: app.Target{Host: "node", Path: src}, Destination: app.Target{Host: "node", Path: dst},
		Recursive: true, PreserveTime: true, Protocol: "rsync",
	}
	plan, err := a.Files().SyncPreview(ctx, f.human, req)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if plan.Protocol != "rsync" || len(plan.Changes) == 0 {
		t.Fatalf("plan = %+v", plan)
	}
	if _, err := os.Stat(filepath.Join(dst, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("preview wrote files")
	}
	// The trees change after the preview: execution must refuse.
	writeSyncTree(t, src, map[string]string{"late.txt": "late"})
	_, err = a.Files().SyncExecute(ctx, f.human, plan, "")
	if errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("stale execute error = %v (%s), want FILE_CONFLICT", err, errcode.Code(err))
	}
	if _, err := os.Stat(filepath.Join(dst, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("stale execute wrote files")
	}
	plan, err = a.Files().SyncPreview(ctx, f.human, req)
	if err != nil {
		t.Fatalf("re-preview: %v", err)
	}
	sum, err := a.Files().SyncExecute(ctx, f.human, plan, "")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if sum.Copied != 4 {
		t.Fatalf("summary = %+v", sum)
	}
	for name, want := range map[string]string{"a.txt": "alpha", "keep.txt": "keep", "sub/b.txt": "beta", "late.txt": "late"} {
		got, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q (%v), want %q", name, got, err, want)
		}
	}
	changes, err := a.Files().SyncCompare(ctx, f.human, req)
	if err != nil {
		t.Fatalf("re-compare: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("expected no changes after apply, got %+v", changes)
	}
}

func TestSyncRsyncRemoteRespectsRootsAndRequiresAbsolutePath(t *testing.T) {
	requireLocalRsync(t)
	f, a := newRsyncFixture(t, "files:\n  remote_roots:\n    - /rsync-allowed\n")
	ctx := context.Background()
	remoteDir := filepath.Join(f.env.Root(), "home", "ops", "outside")
	writeSyncTree(t, remoteDir, map[string]string{"a.txt": "a"})
	req := app.SyncRequest{
		Source:      app.Target{Host: "node", Path: filepath.Join(remoteDir, "a.txt")},
		Destination: app.Target{Host: "node", Path: filepath.Join(remoteDir, "b.txt")},
		Protocol:    "rsync",
	}
	if _, err := a.Files().SyncApply(ctx, f.human, req); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("outside roots error = %v (%s), want PERMISSION_DENIED", err, errcode.Code(err))
	}
	if _, err := os.Stat(filepath.Join(remoteDir, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("outside-roots transfer wrote a file")
	}
	rel := app.SyncRequest{Source: app.Target{Host: "node", Path: "relative/a"}, Destination: app.Target{Host: "node", Path: "relative/b"}, Protocol: "rsync"}
	if _, err := a.Files().SyncApply(ctx, f.human, rel); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("relative path error = %v (%s), want INVALID_ARGUMENT", err, errcode.Code(err))
	}
}

func TestSyncRsyncRejectsUnsupportedRequests(t *testing.T) {
	f, a := newRsyncFixture(t, "")
	ctx := context.Background()
	root := t.TempDir()
	writeSyncTree(t, root, map[string]string{"a.txt": "a"})
	cases := []struct {
		name string
		req  app.SyncRequest
		code string
	}{
		{"cross host", app.SyncRequest{Source: app.Target{Path: filepath.Join(root, "a.txt")}, Destination: app.Target{Host: "node", Path: "/tmp/b.txt"}, Protocol: "rsync"}, errcode.CodeCapabilityUnavailable},
		{"max bytes", app.SyncRequest{Source: app.Target{Path: root}, Destination: app.Target{Path: t.TempDir()}, MaxBytes: 5, Protocol: "rsync"}, errcode.CodeCapabilityUnavailable},
		{"reject symlinks", app.SyncRequest{Source: app.Target{Path: root}, Destination: app.Target{Path: t.TempDir()}, Symlinks: "reject", Protocol: "rsync"}, errcode.CodeCapabilityUnavailable},
		{"session target", app.SyncRequest{Source: app.Target{Path: root, Session: "s-1"}, Destination: app.Target{Path: t.TempDir()}, Protocol: "rsync"}, errcode.CodeCapabilityUnavailable},
		{"unknown protocol", app.SyncRequest{Source: app.Target{Path: root}, Destination: app.Target{Path: t.TempDir()}, Protocol: "bogus"}, errcode.CodeInvalidArgument},
		{"unknown symlinks", app.SyncRequest{Source: app.Target{Path: root}, Destination: app.Target{Path: t.TempDir()}, Symlinks: "follow-all", Protocol: "rsync"}, errcode.CodeInvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := a.Files().SyncApply(ctx, f.human, tc.req); errcode.Code(err) != tc.code {
				t.Fatalf("error = %v (%s), want %s", err, errcode.Code(err), tc.code)
			}
		})
	}
	// The default channel is unchanged: auto/native still use the built-in
	// mirror engine and reject unknown protocol names.
	native := app.SyncRequest{Source: app.Target{Path: root}, Destination: app.Target{Path: t.TempDir()}, Recursive: true, Protocol: "native"}
	if _, err := a.Files().SyncApply(ctx, f.human, native); err != nil {
		t.Fatalf("native sync regressed: %v", err)
	}
}
