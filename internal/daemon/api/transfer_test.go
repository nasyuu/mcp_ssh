package api_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mssh/internal/mirror"
	"mssh/internal/transfer"
	"mssh/internal/wire"
)

func TestTransferRemoteToLocalOverSFTP(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	// The fixture SSH server exposes each user's home as the SFTP root.
	remoteHome := filepath.Join(h.root, "home", "ops")
	if err := os.MkdirAll(remoteHome, 0o700); err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("remote-sftp-"), 64)
	if err := os.WriteFile(filepath.Join(remoteHome, "remote.txt"), payload, 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "remote-copy.txt")
	var res wire.TransferResult
	mustCall(t, h.cli, ctx, "transfer.copy", map[string]any{
		"source":      map[string]any{"host": "node", "path": "/remote.txt"},
		"destination": map[string]any{"path": dst},
	}, &res)
	if res.Result.Bytes != int64(len(payload)) {
		t.Fatalf("bytes = %d, want %d", res.Result.Bytes, len(payload))
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("remote copy mismatch: %v", err)
	}
}

func TestTransferAndSyncRoutes(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	root := t.TempDir()
	src := filepath.Join(root, "src.txt")
	payload := bytes.Repeat([]byte("daemon-transfer-"), 128)
	if err := os.WriteFile(src, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(root, "dst.txt")

	var res wire.TransferResult
	mustCall(t, h.cli, ctx, "transfer.copy", map[string]any{
		"source":      map[string]any{"path": src},
		"destination": map[string]any{"path": dst},
	}, &res)
	if res.Result.Bytes != int64(len(payload)) || res.Result.SHA256 == "" {
		t.Fatalf("unexpected copy result: %+v", res)
	}
	if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("destination mismatch: %v", err)
	}

	// Async copy creates a job that can be inspected and replayed.
	asyncDst := filepath.Join(root, "async.txt")
	res = wire.TransferResult{}
	mustCall(t, h.cli, ctx, "transfer.copy", map[string]any{
		"source":      map[string]any{"path": src},
		"destination": map[string]any{"path": asyncDst},
		"async":       true,
		"label":       "api async",
	}, &res)
	if res.Job == nil || res.Job.ID == "" {
		t.Fatalf("async copy returned no job: %+v", res)
	}
	var job transfer.Job
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mustCall(t, h.cli, ctx, "transfer.job.get", map[string]any{"id": res.Job.ID}, &job)
		if job.Status != transfer.StatusPending && job.Status != transfer.StatusRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if job.Status != transfer.StatusCompleted {
		t.Fatalf("async job status = %s, err = %s", job.Status, job.Error)
	}
	var jobs []transfer.Job
	mustCall(t, h.cli, ctx, "transfer.jobs", map[string]any{"status": "completed"}, &jobs)
	if len(jobs) == 0 {
		t.Fatalf("expected a completed job")
	}
	// Unknown job id maps to NOT_FOUND.
	err := call(t, h.cli, ctx, "transfer.job.get", map[string]any{"id": "job-missing"}, &job)
	wantCode(t, err, "NOT_FOUND")

	// Sync preview does not write; execute applies the previewed plan.
	srcDir := filepath.Join(root, "sync-src")
	dstDir := filepath.Join(root, "sync-dst")
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.MkdirAll(dstDir, 0o755)
	_ = os.WriteFile(filepath.Join(srcDir, "one.txt"), []byte("one"), 0o644)
	_ = os.WriteFile(filepath.Join(dstDir, "stale.txt"), []byte("outdated"), 0o644)

	req := wire.SyncRequest{
		Source:      wire.FileTarget{Path: srcDir},
		Destination: wire.FileTarget{Path: dstDir},
		Recursive:   true, Delete: true,
	}
	var plan wire.SyncPlan
	mustCall(t, h.cli, ctx, "sync.preview", req, &plan)
	if len(plan.Changes) == 0 {
		t.Fatalf("expected preview changes")
	}
	if _, err := os.Stat(filepath.Join(dstDir, "one.txt")); !os.IsNotExist(err) {
		t.Fatalf("preview must not write destination")
	}
	var sum mirror.Summary
	mustCall(t, h.cli, ctx, "sync.execute", map[string]any{"plan": plan}, &sum)
	if sum.Copied != 1 || sum.Deleted != 1 {
		t.Fatalf("unexpected sync summary: %+v", sum)
	}
	if got, err := os.ReadFile(filepath.Join(dstDir, "one.txt")); err != nil || string(got) != "one" {
		t.Fatalf("sync copy mismatch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "stale.txt")); !os.IsNotExist(err) {
		t.Fatalf("mirror sync should delete stale file")
	}

	// Pack and extract over the daemon API.
	archive := filepath.Join(root, "bundle.tar.gz")
	var packed wire.TransferResult
	mustCall(t, h.cli, ctx, "transfer.pack", map[string]any{
		"sources": []map[string]any{{"path": srcDir}},
		"archive": map[string]any{"path": archive},
		"format":  "tar.gz",
	}, &packed)
	if packed.Result.Bytes == 0 {
		t.Fatalf("pack produced empty archive")
	}
	extractDir := filepath.Join(root, "extract")
	var extracted wire.TransferResult
	mustCall(t, h.cli, ctx, "transfer.extract", map[string]any{
		"archive":     map[string]any{"path": archive},
		"destination": map[string]any{"path": extractDir},
	}, &extracted)
	if got, err := os.ReadFile(filepath.Join(extractDir, "sync-src", "one.txt")); err != nil || string(got) != "one" {
		t.Fatalf("extract mismatch: %v", err)
	}
}
