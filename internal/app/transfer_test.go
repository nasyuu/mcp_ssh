package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mssh/internal/config"
	"mssh/internal/mirror"
	"mssh/internal/policy"
	"mssh/internal/transfer"
)

func localApp(t *testing.T) *App {
	t.Helper()
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, "config.yaml"), []byte("version: 1\nmode: operations\ncredential_store:\n  backend: file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := config.NewLoader(config.LoaderOptions{DataDir: dataDir})
	cfg, err := config.NewManager(config.ManagerOptions{Loader: loader})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	a, err := Open(context.Background(), Options{DataDir: dataDir, Config: cfg})
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func TestTransferCopyPackExtractLocal(t *testing.T) {
	a := localApp(t)
	ctx := context.Background()
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	root := t.TempDir()
	srcDir := filepath.Join(root, "src")
	if err := os.MkdirAll(filepath.Join(srcDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("transfer-payload-"), 256)
	if err := os.WriteFile(filepath.Join(srcDir, "a.bin"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "sub", "b.txt"), []byte("beta"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(root, "dst", "a.bin")

	res, err := a.Files().TransferCopy(ctx, who, TransferCopyRequest{
		Source: Target{Path: filepath.Join(srcDir, "a.bin")}, Destination: Target{Path: dst},
	})
	if err != nil {
		t.Fatalf("copy: %v", err)
	}
	if res.Result.Bytes != int64(len(payload)) || res.Result.SHA256 == "" {
		t.Fatalf("unexpected copy result: %+v", res)
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("copied file mismatch: %v", err)
	}
	// Copy without overwrite must conflict.
	if _, err := a.Files().TransferCopy(ctx, who, TransferCopyRequest{
		Source: Target{Path: filepath.Join(srcDir, "a.bin")}, Destination: Target{Path: dst},
	}); err == nil {
		t.Fatalf("expected conflict on existing destination")
	}
	// Async copy.
	jobRes, err := a.Files().TransferCopy(ctx, who, TransferCopyRequest{
		Source: Target{Path: filepath.Join(srcDir, "a.bin")}, Destination: Target{Path: filepath.Join(root, "dst", "async.bin")},
		Async: true, Label: "async copy",
	})
	if err != nil || jobRes.Job == nil {
		t.Fatalf("async copy: %+v %v", jobRes, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var job transfer.Job
	for time.Now().Before(deadline) {
		job, err = a.TransferJob(jobRes.Job.ID)
		if err != nil {
			t.Fatalf("job get: %v", err)
		}
		if job.Status != transfer.StatusPending && job.Status != transfer.StatusRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if job.Status != transfer.StatusCompleted || job.SHA256 == "" {
		t.Fatalf("async job did not complete: %+v", job)
	}
	if jobs := a.TransferJobs("completed"); len(jobs) < 1 {
		t.Fatalf("expected completed job in list")
	}
	// Pack and extract.
	archive := filepath.Join(root, "bundle.tar.gz")
	packRes, err := a.Files().TransferPack(ctx, who, TransferPackRequest{
		Sources: []Target{{Path: srcDir}}, Archive: Target{Path: archive}, Format: transfer.FormatTarGz,
	})
	if err != nil || packRes.Result.Bytes == 0 {
		t.Fatalf("pack: %+v %v", packRes, err)
	}
	extractDir := filepath.Join(root, "extracted")
	if _, err := a.Files().TransferExtract(ctx, who, TransferExtractRequest{
		Archive: Target{Path: archive}, Destination: Target{Path: extractDir},
	}); err != nil {
		t.Fatalf("extract: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(extractDir, "src", "sub", "b.txt")); err != nil || string(got) != "beta" {
		t.Fatalf("extracted content mismatch: %q %v", got, err)
	}
}

func TestSyncPreviewApplyExecuteLocal(t *testing.T) {
	a := localApp(t)
	ctx := context.Background()
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	root := t.TempDir()
	src, dst := filepath.Join(root, "src"), filepath.Join(root, "dst")
	_ = os.MkdirAll(filepath.Join(src, "d"), 0o755)
	_ = os.MkdirAll(dst, 0o755)
	_ = os.WriteFile(filepath.Join(src, "a.txt"), []byte("alpha"), 0o644)
	_ = os.WriteFile(filepath.Join(src, "d", "b.txt"), []byte("beta"), 0o644)
	_ = os.WriteFile(filepath.Join(dst, "extra.txt"), []byte("keep"), 0o644)

	req := SyncRequest{Source: Target{Path: src}, Destination: Target{Path: dst}, Recursive: true}
	plan, err := a.Files().SyncPreview(ctx, who, req)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(plan.Changes) == 0 {
		t.Fatalf("preview expected changes")
	}
	if _, err := os.Stat(filepath.Join(dst, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("preview wrote files")
	}
	// Execution succeeds while the trees are unchanged.
	sum, err := a.Files().SyncExecute(ctx, who, plan, "")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if sum.Copied != 2 {
		t.Fatalf("copied = %d, want 2", sum.Copied)
	}
	if _, err := os.Stat(filepath.Join(dst, "extra.txt")); err != nil {
		t.Fatalf("default sync deleted destination-only file")
	}
	// Mirror mode removes extra files.
	mirReq := req
	mirReq.Delete = true
	msum, err := a.Files().SyncApply(ctx, who, mirReq)
	if err != nil {
		t.Fatalf("mirror apply: %v", err)
	}
	if msum.Deleted == 0 {
		t.Fatalf("mirror mode should delete extra files: %+v", msum)
	}
	if _, err := os.Stat(filepath.Join(dst, "extra.txt")); !os.IsNotExist(err) {
		t.Fatalf("mirror mode did not delete extra file")
	}
	// Stale plan must be rejected after the source changes.
	plan2, err := a.Files().SyncPreview(ctx, who, req)
	if err != nil {
		t.Fatalf("preview 2: %v", err)
	}
	_ = os.WriteFile(filepath.Join(src, "new.txt"), []byte("new"), 0o644)
	if _, err := a.Files().SyncExecute(ctx, who, plan2, ""); err == nil {
		t.Fatalf("expected stale plan error")
	}
}

var _ = mirror.Change{}
