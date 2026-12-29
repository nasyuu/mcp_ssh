package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/transfer"
)

func covWaitJob(t *testing.T, a *App, id string) transfer.Job {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	job, err := a.WaitTransferJob(ctx, id)
	if err != nil {
		t.Fatalf("wait job %s: %v", id, err)
	}
	if job.Status != transfer.StatusCompleted {
		t.Fatalf("job %s status = %s (%s)", id, job.Status, job.Error)
	}
	return job
}

func TestCoverageTransferFacadeAsyncPackExtractAndJobs(t *testing.T) {
	a := localApp(t)
	ctx := context.Background()
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	root := t.TempDir()
	src := filepath.Join(root, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("alpha"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "b.txt"), []byte("beta"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Unknown jobs classify as not found.
	if _, err := a.TransferJob("missing"); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("unknown job = %v", err)
	}
	if _, err := a.PauseTransferJob("missing"); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("pause unknown job = %v", err)
	}
	if _, err := a.ResumeTransferJob("missing"); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("resume unknown job = %v", err)
	}
	if _, err := a.CancelTransferJob("missing"); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("cancel unknown job = %v", err)
	}
	if _, err := a.WaitTransferJob(ctx, "missing"); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("wait unknown job = %v", err)
	}

	if _, err := a.Files().TransferPack(ctx, who, TransferPackRequest{Archive: Target{Path: filepath.Join(root, "x.tar")}}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("pack without sources = %v", err)
	}

	// Async pack of two sources exercises the nested source chain.
	archive := filepath.Join(root, "bundle.tar")
	pack, err := a.Files().TransferPack(ctx, who, TransferPackRequest{
		Sources: []Target{{Path: src}, {Path: filepath.Join(root, "b.txt")}},
		Archive: Target{Path: archive}, Format: transfer.FormatTar, Async: true, Label: "coverage pack",
	})
	if err != nil || pack.Job == nil {
		t.Fatalf("async pack = %+v, %v", pack, err)
	}
	covWaitJob(t, a, pack.Job.ID)

	// Async extract of the produced archive.
	dest := filepath.Join(root, "out")
	extract, err := a.Files().TransferExtract(ctx, who, TransferExtractRequest{
		Archive: Target{Path: archive}, Destination: Target{Path: dest}, Async: true, Label: "coverage extract", Overwrite: true,
	})
	if err != nil || extract.Job == nil {
		t.Fatalf("async extract = %+v, %v", extract, err)
	}
	covWaitJob(t, a, extract.Job.ID)
	if got, err := os.ReadFile(filepath.Join(dest, "b.txt")); err != nil || string(got) != "beta" {
		t.Fatalf("extracted file = %q, %v", got, err)
	}

	// A synchronous extract failure is classified as not found.
	if _, err := a.Files().TransferExtract(ctx, who, TransferExtractRequest{
		Archive: Target{Path: filepath.Join(root, "missing.tar")}, Destination: Target{Path: filepath.Join(root, "out2")},
	}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("extract missing archive = %v", err)
	}
	// An extract into an existing destination without overwrite conflicts.
	if _, err := a.Files().TransferExtract(ctx, who, TransferExtractRequest{
		Archive: Target{Path: archive}, Destination: Target{Path: dest},
	}); errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("extract onto existing = %v", err)
	}

	// A context deadline while waiting is preserved verbatim.
	blocked, err := a.jobs.Submit(transfer.JobSpec{
		Owner: "tester", Kind: "test", Label: "blocked",
		Run: func(jctx context.Context, _ func(int64, int64)) (transfer.Result, error) {
			<-jctx.Done()
			return transfer.Result{}, jctx.Err()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if _, err := a.WaitTransferJob(waitCtx, blocked.ID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait timeout = %v", err)
	}
	if _, err := a.CancelTransferJob(blocked.ID); err != nil {
		t.Fatalf("cancel blocked job = %v", err)
	}

	if jobs := a.TransferJobs(""); len(jobs) == 0 {
		t.Fatal("expected jobs to be listed")
	}
}

func TestCoverageTransferFacadeValidation(t *testing.T) {
	a := localApp(t)
	ctx := context.Background()
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	root := t.TempDir()
	src := filepath.Join(root, "src.txt")
	dst := filepath.Join(root, "dst.txt")
	if err := os.WriteFile(src, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := a.Files().TransferCopy(ctx, who, TransferCopyRequest{
		Source: Target{Path: src}, Destination: Target{Path: dst}, Protocol: "direct",
	}); errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("direct with local endpoint = %v", err)
	}
	if _, err := a.Files().TransferCopy(ctx, who, TransferCopyRequest{
		Source: Target{Session: "s-1", Path: "/x"}, Destination: Target{Path: dst}, Resume: true,
	}); errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("session resume = %v", err)
	}
	if _, err := a.Files().TransferCopy(ctx, who, TransferCopyRequest{
		Source: Target{Path: src}, Destination: Target{Path: dst}, Protocol: "bogus",
	}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unknown copy protocol = %v", err)
	}
	if _, err := a.Files().TransferCopy(ctx, who, TransferCopyRequest{
		Source: Target{Path: src}, Destination: Target{Path: filepath.Join(root, "missing", "dst.txt")},
	}); err != nil {
		// Local copy creates missing destination directories.
		t.Fatalf("copy into new directory = %v", err)
	}

	// Sync entry points reject unknown protocols before opening anything.
	bad := SyncRequest{Source: Target{Path: src}, Destination: Target{Path: dst}, Protocol: "bogus"}
	if _, err := a.Files().SyncCompare(ctx, who, bad); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("compare unknown protocol = %v", err)
	}
	if _, err := a.Files().SyncPreview(ctx, who, bad); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("preview unknown protocol = %v", err)
	}
	if _, err := a.Files().SyncApply(ctx, who, bad); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("apply unknown protocol = %v", err)
	}
	if _, err := a.Files().SyncExecute(ctx, who, SyncPlan{Source: bad.Source, Destination: bad.Destination, Protocol: bad.Protocol}, ""); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("execute unknown protocol = %v", err)
	}
	empty := SyncRequest{Source: Target{Path: ""}, Destination: Target{Path: dst}}
	for name, call := range map[string]func() error{
		"compare": func() error { _, err := a.Files().SyncCompare(ctx, who, empty); return err },
		"preview": func() error { _, err := a.Files().SyncPreview(ctx, who, empty); return err },
		"apply":   func() error { _, err := a.Files().SyncApply(ctx, who, empty); return err },
		"execute": func() error {
			_, err := a.Files().SyncExecute(ctx, who, SyncPlan{Source: empty.Source, Destination: empty.Destination}, "")
			return err
		},
	} {
		if err := call(); errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Errorf("%s with empty source = %v", name, err)
		}
	}
	// Execute against a changed tree reports a stale plan as a file conflict.
	tree := filepath.Join(root, "tree")
	if err := os.MkdirAll(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	treeFile := filepath.Join(tree, "a.txt")
	if err := os.WriteFile(treeFile, []byte("before-preview"), 0o600); err != nil {
		t.Fatal(err)
	}
	treeDst := filepath.Join(root, "tree-dst")
	plan, err := a.Files().SyncPreview(ctx, who, SyncRequest{Source: Target{Path: tree}, Destination: Target{Path: treeDst}})
	if err != nil {
		t.Fatalf("preview = %v", err)
	}
	if err := os.WriteFile(treeFile, []byte("changed-after-preview"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Files().SyncExecute(ctx, who, plan, ""); errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("stale plan execute = %v", err)
	}
}

func TestCoverageBoundedBufferAndJobErrorClassification(t *testing.T) {
	var b boundedBuffer
	chunk := bytes.Repeat([]byte("x"), directStderrLimit+100)
	n, err := b.Write(chunk)
	if err != nil || n != len(chunk) {
		t.Fatalf("write = %d, %v", n, err)
	}
	if got := b.String(); len(got) != directStderrLimit {
		t.Fatalf("bounded length = %d, want %d", len(got), directStderrLimit)
	}
	// A second write after the limit is dropped but still reports success.
	if n, err := b.Write([]byte("more")); err != nil || n != 4 {
		t.Fatalf("write after limit = %d, %v", n, err)
	}
	if strings.Count(b.String(), "m") != 0 {
		t.Fatal("write after limit was kept")
	}
	if n, err := (discardWriter{}).Write([]byte("abc")); err != nil || n != 3 {
		t.Fatalf("discard write = %d, %v", n, err)
	}

	if errcode.Code(classifyJobError(transfer.ErrJobNotFound)) != errcode.CodeNotFound {
		t.Fatal("job not found mapping")
	}
	coded := errcode.New(errcode.CodeCapabilityUnavailable, "coded")
	if classifyJobError(coded) != coded {
		t.Fatal("coded error must pass through")
	}
	if errcode.Code(classifyJobError(errors.New("plain"))) != errcode.CodeInvalidArgument {
		t.Fatal("plain job error mapping")
	}
	if got := describeTarget(Target{Path: "/x"}); got != "local:/x" {
		t.Fatalf("describe local = %q", got)
	}
	if got := describeTarget(Target{Host: "node", Path: "/y"}); got != "node:/y" {
		t.Fatalf("describe remote = %q", got)
	}
}
