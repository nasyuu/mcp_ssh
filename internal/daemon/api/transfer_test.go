package api_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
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
	var other []transfer.Job
	mustCall(t, h.mcp, ctx, "transfer.jobs", nil, &other)
	if len(other) != 0 {
		t.Fatal("another client saw transfer metadata")
	}
	for _, op := range []string{"get", "pause", "resume", "cancel"} {
		wantCode(t, call(t, h.mcp, ctx, "transfer.job."+op, map[string]any{"id": res.Job.ID}, nil), "NOT_FOUND")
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

func TestTransferBatchRoutes(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	root := t.TempDir()
	src := filepath.Join(root, "one.txt")
	if err := os.WriteFile(src, []byte("batch"), 0o644); err != nil {
		t.Fatal(err)
	}
	d1 := filepath.Join(root, "a", "one.txt")
	d2 := filepath.Join(root, "b", "one.txt")
	var out wire.TransferBatchResult
	mustCall(t, h.cli, ctx, "transfer.copy_batch", map[string]any{
		"sources":      []map[string]any{{"path": src}},
		"destinations": []map[string]any{{"path": d1}, {"path": d2}},
	}, &out)
	if len(out.Items) != 2 {
		t.Fatalf("fan-out items = %d, want 2", len(out.Items))
	}
	for _, dst := range []string{d1, d2} {
		if got, err := os.ReadFile(dst); err != nil || string(got) != "batch" {
			t.Fatalf("fan-out %s = %q, %v", dst, got, err)
		}
	}
	mergeDir := filepath.Join(root, "merged")
	if err := os.MkdirAll(mergeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	src2 := filepath.Join(root, "two.txt")
	if err := os.WriteFile(src2, []byte("second"), 0o644); err != nil {
		t.Fatal(err)
	}
	out = wire.TransferBatchResult{}
	mustCall(t, h.cli, ctx, "transfer.copy_batch", map[string]any{
		"sources":      []map[string]any{{"path": src}, {"path": src2}},
		"destinations": []map[string]any{{"path": mergeDir}},
	}, &out)
	if len(out.Items) != 2 || out.Items[0].Destination.Path != filepath.Join(mergeDir, "one.txt") || out.Items[1].Destination.Path != filepath.Join(mergeDir, "two.txt") {
		t.Fatalf("fan-in result = %+v", out.Items)
	}
	err := call(t, h.cli, ctx, "transfer.copy_batch", map[string]any{
		"sources":      []map[string]any{{"path": src}, {"path": d1}},
		"destinations": []map[string]any{{"path": mergeDir}, {"path": d2}},
	}, &out)
	wantCode(t, err, "INVALID_ARGUMENT")
}

func TestSyncProtocolRsyncThroughDaemonAPI(t *testing.T) {
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("rsync binary not available in this environment")
	}
	h := startHarness(t)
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
	req := wire.SyncRequest{
		Source:      wire.FileTarget{Path: src},
		Destination: wire.FileTarget{Path: dst},
		Recursive:   true, PreserveTime: true, Protocol: "rsync",
	}
	var plan wire.SyncPlan
	mustCall(t, h.cli, ctx, "sync.preview", req, &plan)
	if plan.Protocol != "rsync" || len(plan.Changes) == 0 {
		t.Fatalf("plan = %+v", plan)
	}
	if _, err := os.Stat(filepath.Join(dst, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("rsync preview wrote files")
	}
	var sum mirror.Summary
	mustCall(t, h.cli, ctx, "sync.execute", map[string]any{"plan": plan}, &sum)
	if sum.Copied != 1 {
		t.Fatalf("summary = %+v", sum)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "a.txt")); err != nil || string(got) != "alpha" {
		t.Fatalf("rsync copy mismatch: %v %q", err, got)
	}
	// A plan without protocol stays on the built-in mirror engine.
	var nativePlan wire.SyncPlan
	mustCall(t, h.cli, ctx, "sync.preview", wire.SyncRequest{
		Source: wire.FileTarget{Path: src}, Destination: wire.FileTarget{Path: dst}, Recursive: true,
	}, &nativePlan)
	if nativePlan.Protocol != "" {
		t.Fatalf("native plan protocol = %q", nativePlan.Protocol)
	}
	var sum2 mirror.Summary
	var bad mirror.Summary
	err := call(t, h.cli, ctx, "sync.apply", wire.SyncRequest{
		Source: wire.FileTarget{Path: src}, Destination: wire.FileTarget{Path: dst}, Protocol: "bogus",
	}, &bad)
	wantCode(t, err, "INVALID_ARGUMENT")
	mustCall(t, h.cli, ctx, "sync.apply", wire.SyncRequest{
		Source: wire.FileTarget{Path: src}, Destination: wire.FileTarget{Path: dst}, Recursive: true, Delete: true,
	}, &sum2)
	if sum2.Copied != 0 || sum2.Deleted != 0 {
		t.Fatalf("native no-change summary = %+v", sum2)
	}
}
