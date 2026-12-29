package app_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"mssh/internal/app"
	"mssh/internal/policy"
)

// Q85: SFTP unavailable -> the remote file store selects the SSH exec stream
// and keeps the same absolute-path, authorization and read/write behaviour.
func TestFilesRemoteExecStreamFallbackWhenSFTPUnavailable(t *testing.T) {
	f := newFixtureWithSFTP(t, "", "operations", true)
	a := openApp(t, f)
	ctx := context.Background()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	remotePath := filepath.Join(f.env.Root(), "home", "ops", "exec-fallback.txt")
	if err := os.WriteFile(remotePath, []byte("remote exec stream\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := app.Target{Host: "node", Path: remotePath}
	preview, err := a.Files().Preview(ctx, who, app.FilePreviewRequest{Target: target, Mode: "head", Lines: 5})
	if err != nil {
		t.Fatalf("preview over exec stream: %v", err)
	}
	if preview.Content == "" {
		t.Fatalf("empty preview: %+v", preview)
	}
	if _, err := a.Files().Edit(ctx, who, app.FileEditRequest{Target: target, Overwrite: true, Content: []byte("written via exec\n")}); err != nil {
		t.Fatalf("edit over exec stream: %v", err)
	}
	got, err := os.ReadFile(remotePath)
	if err != nil || string(got) != "written via exec\n" {
		t.Fatalf("remote file = %q, %v", got, err)
	}
}
