package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/transfer"
)

func TestTransferBatchFanOutAndFanIn(t *testing.T) {
	a := localApp(t)
	ctx := context.Background()
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	root := t.TempDir()
	srcDir := filepath.Join(root, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	aPath := filepath.Join(srcDir, "a.txt")
	bPath := filepath.Join(srcDir, "b.txt")
	if err := os.WriteFile(aPath, []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bPath, []byte("bravo"), 0o644); err != nil {
		t.Fatal(err)
	}
	d1 := filepath.Join(root, "one", "copy-a.txt")
	d2 := filepath.Join(root, "two", "copy-a.txt")

	res, err := a.Files().TransferBatch(ctx, who, TransferBatchRequest{
		Sources:      []Target{{Path: aPath}},
		Destinations: []Target{{Path: d1}, {Path: d2}},
	})
	if err != nil {
		t.Fatalf("fan-out: %v", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("fan-out items = %d, want 2", len(res.Items))
	}
	for _, dst := range []string{d1, d2} {
		if got, err := os.ReadFile(dst); err != nil || string(got) != "alpha" {
			t.Fatalf("fan-out dest %s = %q, %v", dst, got, err)
		}
	}

	mergeDir := filepath.Join(root, "merged")
	if err := os.MkdirAll(mergeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	res, err = a.Files().TransferBatch(ctx, who, TransferBatchRequest{
		Sources:      []Target{{Path: aPath}, {Path: bPath}},
		Destinations: []Target{{Path: mergeDir}},
	})
	if err != nil {
		t.Fatalf("fan-in: %v", err)
	}
	if len(res.Items) != 2 || res.Items[0].Destination.Path != filepath.Join(mergeDir, "a.txt") || res.Items[1].Destination.Path != filepath.Join(mergeDir, "b.txt") {
		t.Fatalf("fan-in items = %+v", res.Items)
	}
	for name, want := range map[string]string{"a.txt": "alpha", "b.txt": "bravo"} {
		if got, err := os.ReadFile(filepath.Join(mergeDir, name)); err != nil || string(got) != want {
			t.Fatalf("fan-in %s = %q, %v", name, got, err)
		}
	}
}

func TestTransferBatchValidationAndAsync(t *testing.T) {
	a := localApp(t)
	ctx := context.Background()
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	root := t.TempDir()
	src := filepath.Join(root, "one.txt")
	other := filepath.Join(root, "other.txt")
	for _, p := range []string{src, other} {
		if err := os.WriteFile(p, []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	destDir := filepath.Join(root, "out")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "otherdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	sameName := filepath.Join(root, "otherdir", "one.txt")
	if err := os.WriteFile(sameName, []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Empty sets, multiple on both sides, duplicate basenames, duplicate destinations.
	bad := []TransferBatchRequest{
		{},
		{Sources: []Target{{Path: src}, {Path: other}}, Destinations: []Target{{Path: destDir}, {Path: destDir}}},
		{Sources: []Target{{Path: src}, {Path: sameName}}, Destinations: []Target{{Path: destDir}}},
		{Sources: []Target{{Path: src}, {Path: src}}, Destinations: []Target{{Path: destDir}}},
		{Sources: []Target{{Path: src}}, Destinations: []Target{{Path: src}, {Path: src}}},
	}
	for i, req := range bad {
		_, err := a.Files().TransferBatch(ctx, who, req)
		if errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("bad request %d error = %v (code %s), want invalid_argument", i, err, errcode.Code(err))
		}
	}
	// A non-directory many-to-one destination is rejected.
	notDir := filepath.Join(root, "notdir")
	if err := os.WriteFile(notDir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Files().TransferBatch(ctx, who, TransferBatchRequest{
		Sources: []Target{{Path: src}, {Path: other}}, Destinations: []Target{{Path: notDir}},
	}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("non-directory destination error = %v", err)
	}
	// A directory source is rejected rather than silently packing it.
	if _, err := a.Files().TransferBatch(ctx, who, TransferBatchRequest{
		Sources: []Target{{Path: destDir}}, Destinations: []Target{{Path: filepath.Join(root, "copy")}},
	}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("directory source error = %v", err)
	}
	// Async fan-out returns a job and completes both copies.
	jobRes, err := a.Files().TransferBatch(ctx, who, TransferBatchRequest{
		Sources: []Target{{Path: src}}, Destinations: []Target{{Path: filepath.Join(root, "a", "x.txt")}, {Path: filepath.Join(root, "b", "x.txt")}},
		Async: true, Label: "batch async",
	})
	if err != nil || jobRes.Job == nil {
		t.Fatalf("async batch: %+v %v", jobRes, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var job transfer.Job
	for time.Now().Before(deadline) {
		job, err = a.TransferJob(jobRes.Job.ID)
		if err != nil {
			t.Fatal(err)
		}
		if job.Status != transfer.StatusPending && job.Status != transfer.StatusRunning {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if job.Status != transfer.StatusCompleted {
		t.Fatalf("async batch job = %+v", job)
	}
	for _, p := range []string{filepath.Join(root, "a", "x.txt"), filepath.Join(root, "b", "x.txt")} {
		if got, err := os.ReadFile(p); err != nil || string(got) != "data" {
			t.Fatalf("async dest %s = %q, %v", p, got, err)
		}
	}
}
