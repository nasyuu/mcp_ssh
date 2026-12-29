package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/files"
	"mssh/internal/mirror"
	"mssh/internal/transfer"
	"mssh/internal/wire"
)

type covCli2TransferBackend struct {
	wire.Backend
	copies   []wire.TransferCopyRequest
	batches  []wire.TransferBatchRequest
	packs    []wire.TransferPackRequest
	extracts []wire.TransferExtractRequest
	syncs    []wire.SyncRequest
	plans    []wire.SyncPlan
	jobCalls []string
	reads    []wire.FilePreviewRequest
	copyRes  *wire.TransferResult
	batchRes *wire.TransferBatchResult
	syncOut  []mirror.Change
	applyOut *mirror.Summary
	preview  *wire.SyncPlan
	job      *transfer.Job
	err      error
}

func (b *covCli2TransferBackend) TransferCopy(_ context.Context, req wire.TransferCopyRequest) (*wire.TransferResult, error) {
	b.copies = append(b.copies, req)
	if b.err != nil {
		return nil, b.err
	}
	if b.copyRes != nil {
		return b.copyRes, nil
	}
	return &wire.TransferResult{Result: transfer.Result{SourcePath: "src", DestPath: "dst", Bytes: 3, SHA256: "abc"}}, nil
}

func (b *covCli2TransferBackend) TransferBatch(_ context.Context, req wire.TransferBatchRequest) (*wire.TransferBatchResult, error) {
	b.batches = append(b.batches, req)
	if b.err != nil {
		return nil, b.err
	}
	if b.batchRes != nil {
		return b.batchRes, nil
	}
	return &wire.TransferBatchResult{Items: []wire.TransferBatchItem{{
		Source:      req.Sources[0],
		Destination: req.Destinations[0],
		Result:      transfer.Result{SourcePath: "s1", DestPath: "d1", Bytes: 5, SHA256: "h"},
	}}}, nil
}

func (b *covCli2TransferBackend) TransferPack(_ context.Context, req wire.TransferPackRequest) (*wire.TransferResult, error) {
	b.packs = append(b.packs, req)
	if b.err != nil {
		return nil, b.err
	}
	return &wire.TransferResult{Result: transfer.Result{SourcePath: "pack", DestPath: "out.tar", Bytes: 7}}, nil
}

func (b *covCli2TransferBackend) TransferExtract(_ context.Context, req wire.TransferExtractRequest) (*wire.TransferResult, error) {
	b.extracts = append(b.extracts, req)
	if b.err != nil {
		return nil, b.err
	}
	return &wire.TransferResult{Result: transfer.Result{SourcePath: "out.tar", DestPath: "out", Bytes: 7}}, nil
}

func (b *covCli2TransferBackend) TransferJobs(_ context.Context, status string) ([]transfer.Job, error) {
	b.jobCalls = append(b.jobCalls, "jobs:"+status)
	if b.err != nil {
		return nil, b.err
	}
	return []transfer.Job{{ID: "j1", Kind: "copy", Status: "done", Bytes: 3, Total: 3}}, nil
}

func (b *covCli2TransferBackend) TransferJob(_ context.Context, id string) (*transfer.Job, error) {
	b.jobCalls = append(b.jobCalls, "show:"+id)
	if b.err != nil {
		return nil, b.err
	}
	return b.jobOr(), nil
}

func (b *covCli2TransferBackend) TransferJobPause(_ context.Context, id string) (*transfer.Job, error) {
	b.jobCalls = append(b.jobCalls, "pause:"+id)
	if b.err != nil {
		return nil, b.err
	}
	return b.jobOr(), nil
}

func (b *covCli2TransferBackend) TransferJobResume(_ context.Context, id string) (*transfer.Job, error) {
	b.jobCalls = append(b.jobCalls, "resume:"+id)
	if b.err != nil {
		return nil, b.err
	}
	return b.jobOr(), nil
}

func (b *covCli2TransferBackend) TransferJobCancel(_ context.Context, id string) (*transfer.Job, error) {
	b.jobCalls = append(b.jobCalls, "cancel:"+id)
	if b.err != nil {
		return nil, b.err
	}
	return b.jobOr(), nil
}

func (b *covCli2TransferBackend) jobOr() *transfer.Job {
	if b.job != nil {
		return b.job
	}
	return &transfer.Job{ID: "j1", Kind: "copy", Status: "running", Bytes: 1, Total: 4}
}

func (b *covCli2TransferBackend) SyncCompare(_ context.Context, req wire.SyncRequest) ([]mirror.Change, error) {
	b.syncs = append(b.syncs, req)
	if b.err != nil {
		return nil, b.err
	}
	return b.syncOut, nil
}

func (b *covCli2TransferBackend) SyncApply(_ context.Context, req wire.SyncRequest) (*mirror.Summary, error) {
	b.syncs = append(b.syncs, req)
	if b.err != nil {
		return nil, b.err
	}
	return b.applyOut, nil
}

func (b *covCli2TransferBackend) SyncPreview(_ context.Context, req wire.SyncRequest) (*wire.SyncPlan, error) {
	b.syncs = append(b.syncs, req)
	if b.err != nil {
		return nil, b.err
	}
	if b.preview != nil {
		return b.preview, nil
	}
	return &wire.SyncPlan{Source: req.Source, Destination: req.Destination, Changes: b.syncOut}, nil
}

func (b *covCli2TransferBackend) SyncExecute(_ context.Context, plan wire.SyncPlan) (*mirror.Summary, error) {
	b.plans = append(b.plans, plan)
	if b.err != nil {
		return nil, b.err
	}
	return b.applyOut, nil
}

func (b *covCli2TransferBackend) FileRead(_ context.Context, req wire.FilePreviewRequest) (*files.Preview, error) {
	b.reads = append(b.reads, req)
	if b.err != nil {
		return nil, b.err
	}
	content := "same\n"
	switch req.Target.Path {
	case "old.txt":
		content = "a\nb\nc\n"
	case "new.txt":
		content = "a\nB\nc\n"
	}
	return &files.Preview{Path: req.Target.Path, Content: content}, nil
}

func covCli2TransferCLI(t *testing.T, be *covCli2TransferBackend, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	root := NewRootWithBackend(strings.NewReader(""), &out, &errOut, be)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errOut.String(), err
}

func TestCovCli2TransferCopyUploadDownload(t *testing.T) {
	be := &covCli2TransferBackend{}
	out, _, err := covCli2TransferCLI(t, be,
		"--output", "json", "transfer", "copy",
		"--user", "u", "--port", "2222", "--overwrite", "--preserve-mode", "--preserve-time",
		"--protocol", "direct", "--max-bytes", "100", "--rate-limit", "10", "--resume", "--retry", "2",
		"--async", "--label", "lbl", "--approval", "ap1",
		"remoteA:/a", "remoteB:/b")
	if err != nil {
		t.Fatalf("transfer copy: %v", err)
	}
	if !strings.Contains(out, `"source_path": "src"`) {
		t.Fatalf("copy output = %q", out)
	}
	req := be.copies[0]
	if req.Source.Host != "remoteA" || req.Source.Path != "/a" || req.Source.User != "u" || req.Source.Port != 2222 ||
		req.Destination.Host != "remoteB" ||
		!req.Overwrite || !req.PreserveMode || !req.PreserveTime || req.Protocol != "direct" ||
		req.MaxBytes != 100 || req.RateLimit != 10 || !req.Resume || req.Retry != 2 || !req.Async ||
		req.Label != "lbl" || req.ApprovalID != "ap1" {
		t.Fatalf("copy request = %+v", req)
	}

	// Session validation: a session target must name a registered remote host and no overrides.
	if _, _, err := covCli2TransferCLI(t, be, "upload", "--session", "s1", "/local", "/remote"); err == nil || !strings.Contains(err.Error(), "session requires") {
		t.Fatalf("upload invalid session error = %v", err)
	}
	if _, _, err := covCli2TransferCLI(t, be, "transfer", "copy", "--destination-session", "s2", "host:/a", "local:/b"); err == nil || !strings.Contains(err.Error(), "session requires") {
		t.Fatalf("copy invalid destination session error = %v", err)
	}
	if _, _, err := covCli2TransferCLI(t, be, "transfer", "copy", "--port", "22", "--destination-session", "s2", "host:/a", "host:/b"); err == nil || !strings.Contains(err.Error(), "session requires") {
		t.Fatalf("copy session with port error = %v", err)
	}
	// Valid session binding (no port override).
	if _, _, err := covCli2TransferCLI(t, be, "--output", "json", "transfer", "copy", "--source-session", "s1", "--destination-session", "s2", "--user", "u", "host:/a", "other:/b"); err != nil {
		t.Fatalf("copy valid session: %v", err)
	}
	last := be.copies[len(be.copies)-1]
	if last.Source.Session != "s1" || last.Destination.Session != "s2" {
		t.Fatalf("sessions = %q / %q", last.Source.Session, last.Destination.Session)
	}

	// Upload prefixes local source, accepts --session for the remote destination.
	if _, _, err := covCli2TransferCLI(t, be, "--output", "json", "upload", "--session", "s1", "--user", "u", "/tmp/local.bin", "host:/remote.bin"); err != nil {
		t.Fatalf("upload: %v", err)
	}
	req = be.copies[len(be.copies)-1]
	if req.Source.Host != "local" || req.Source.Path != "/tmp/local.bin" || req.Destination.Host != "host" || req.Destination.Session != "s1" {
		t.Fatalf("upload request = %+v", req)
	}
	// Download prefixes local destination, accepts --session for the remote source.
	if _, _, err := covCli2TransferCLI(t, be, "--output", "json", "download", "--session", "s2", "host:/remote.bin", "/tmp/local.bin"); err != nil {
		t.Fatalf("download: %v", err)
	}
	req = be.copies[len(be.copies)-1]
	if req.Source.Host != "host" || req.Source.Session != "s2" || req.Destination.Host != "local" || req.Destination.Path != "/tmp/local.bin" {
		t.Fatalf("download request = %+v", req)
	}
	// local: prefix is preserved rather than doubled.
	if _, _, err := covCli2TransferCLI(t, be, "--output", "json", "download", "host:/r", "local:/l"); err != nil {
		t.Fatalf("download local prefix: %v", err)
	}
	if got := be.copies[len(be.copies)-1].Destination.Path; got != "/l" {
		t.Fatalf("download local path = %q", got)
	}

	// Argument validation.
	for _, args := range [][]string{{"upload", "/only"}, {"download", "/only"}, {"transfer", "copy", "/only"}} {
		if _, _, err := covCli2TransferCLI(t, be, args...); err == nil || !strings.Contains(err.Error(), "accepts 2 arg") {
			t.Fatalf("%v error = %v", args, err)
		}
	}

	// Backend errors propagate.
	be.err = errors.New("copy failed")
	if _, _, err := covCli2TransferCLI(t, be, "upload", "/l", "host:/r"); err == nil || !strings.Contains(err.Error(), "copy failed") {
		t.Fatalf("upload backend error = %v", err)
	}
	be.err = nil
}

func TestCovCli2TransferAsyncAndJobs(t *testing.T) {
	be := &covCli2TransferBackend{job: &transfer.Job{ID: "j9", Kind: "copy", Label: "lbl", Status: "running", Bytes: 2, Total: 5}}
	be.copyRes = &wire.TransferResult{Job: be.job}
	// Text async result prints id/status/bytes.
	out, _, err := covCli2TransferCLI(t, be, "--output", "text", "upload", "--async", "/l", "host:/r")
	if err != nil || !strings.Contains(out, "j9\trunning\t2/5") {
		t.Fatalf("async text = %q, %v", out, err)
	}
	// Table async result renders selected columns.
	out, _, err = covCli2TransferCLI(t, be, "--output", "table", "upload", "--async", "/l", "host:/r")
	if err != nil || !strings.Contains(out, "j9") {
		t.Fatalf("async table = %q, %v", out, err)
	}
	// JSON renders the compact job object.
	be.copyRes = nil
	be.batchRes = &wire.TransferBatchResult{Items: []wire.TransferBatchItem{{
		Source: wire.FileTarget{Path: "s"}, Destination: wire.FileTarget{Path: "d"},
		Result: transfer.Result{Bytes: 1, SHA256: "x"},
	}}}
	be.copyRes = &wire.TransferResult{Job: be.job}
	out, _, err = covCli2TransferCLI(t, be, "--output", "json", "upload", "--async", "/l", "host:/r")
	if err != nil || !strings.Contains(out, `"id": "j9"`) || !strings.Contains(out, `"eta_seconds"`) {
		t.Fatalf("async json = %q, %v", out, err)
	}
	be.copyRes = nil

	if _, _, err := covCli2TransferCLI(t, be, "--output", "json", "transfer", "jobs", "--status", "done"); err != nil {
		t.Fatalf("jobs: %v", err)
	}
	if got := be.jobCalls[len(be.jobCalls)-1]; got != "jobs:done" {
		t.Fatalf("jobs call = %q", got)
	}
	for _, action := range []string{"show", "pause", "resume", "cancel"} {
		if _, _, err := covCli2TransferCLI(t, be, "--output", "json", "transfer", action, "j9"); err != nil {
			t.Fatalf("transfer %s: %v", action, err)
		}
		if got := be.jobCalls[len(be.jobCalls)-1]; got != action+":j9" {
			t.Fatalf("%s call = %q", action, got)
		}
	}
	// Job text and table rendering for show.
	out, _, err = covCli2TransferCLI(t, be, "--output", "text", "transfer", "show", "j9")
	if err != nil || !strings.Contains(out, "j9\trunning\t2/5") {
		t.Fatalf("show text = %q, %v", out, err)
	}
	out, _, err = covCli2TransferCLI(t, be, "--output", "table", "transfer", "show", "j9")
	if err != nil || !strings.Contains(out, "j9") {
		t.Fatalf("show table = %q, %v", out, err)
	}
	be.err = errors.New("job backend down")
	for _, args := range [][]string{{"transfer", "jobs"}, {"transfer", "show", "j9"}, {"transfer", "pause", "j9"}, {"transfer", "resume", "j9"}, {"transfer", "cancel", "j9"}} {
		if _, _, err := covCli2TransferCLI(t, be, args...); err == nil || !strings.Contains(err.Error(), "job backend down") {
			t.Fatalf("%v error = %v", args, err)
		}
	}
	be.err = nil
	if _, _, err := covCli2TransferCLI(t, be, "transfer", "show"); err == nil || !strings.Contains(err.Error(), "accepts 1 arg") {
		t.Fatalf("show arg error = %v", err)
	}
}

func TestCovCli2TransferBatch(t *testing.T) {
	be := &covCli2TransferBackend{}
	if _, _, err := covCli2TransferCLI(t, be, "transfer", "batch"); err == nil || !strings.Contains(err.Error(), "batch requires at least one --source and one --destination") {
		t.Fatalf("batch missing args error = %v", err)
	}
	out, _, err := covCli2TransferCLI(t, be, "--output", "json", "transfer", "batch",
		"--source", "host:/a", "--source", "host:/b", "--destination", "host:/dst",
		"--overwrite", "--preserve-mode", "--preserve-time", "--max-bytes", "50", "--rate-limit", "5",
		"--resume", "--retry", "1", "--async", "--label", "bl", "--approval", "ap",
		"--user", "u", "--port", "2200")
	if err != nil {
		t.Fatalf("batch: %v", err)
	}
	if !strings.Contains(out, `"source_path": "/a"`) || !strings.Contains(out, `"dest_path": "/dst"`) || !strings.Contains(out, `"sha256": "h"`) {
		t.Fatalf("batch output = %q", out)
	}
	req := be.batches[0]
	if len(req.Sources) != 2 || req.Sources[0].Path != "/a" || req.Sources[0].User != "u" || req.Sources[0].Port != 2200 ||
		len(req.Destinations) != 1 || req.Destinations[0].Path != "/dst" ||
		!req.Overwrite || !req.PreserveMode || !req.PreserveTime || req.MaxBytes != 50 || req.RateLimit != 5 ||
		!req.Resume || req.Retry != 1 || !req.Async || req.Label != "bl" || req.ApprovalID != "ap" {
		t.Fatalf("batch request = %+v", req)
	}
	be.batchRes = &wire.TransferBatchResult{Job: &transfer.Job{ID: "bj", Kind: "copy", Status: "queued"}}
	out, _, err = covCli2TransferCLI(t, be, "--output", "text", "transfer", "batch", "--source", "host:/a", "--destination", "host:/b")
	if err != nil || !strings.Contains(out, "bj\tqueued") {
		t.Fatalf("batch job text = %q, %v", out, err)
	}
	be.batchRes = nil
	be.err = errors.New("batch failed")
	if _, _, err := covCli2TransferCLI(t, be, "transfer", "batch", "--source", "host:/a", "--destination", "host:/b"); err == nil || !strings.Contains(err.Error(), "batch failed") {
		t.Fatalf("batch backend error = %v", err)
	}
	be.err = nil
}

func TestCovCli2TransferPackExtractArchive(t *testing.T) {
	be := &covCli2TransferBackend{}
	out, _, err := covCli2TransferCLI(t, be, "--output", "json", "transfer", "pack",
		"--format", "zip", "--overwrite", "--async", "--label", "pk", "--approval", "ap",
		"--user", "u", "--port", "2222", "host:/out.zip", "host:/a", "host:/b")
	if err != nil || !strings.Contains(out, `"dest_path": "out.tar"`) {
		t.Fatalf("pack: %q, %v", out, err)
	}
	req := be.packs[0]
	if req.Format != "zip" || !req.Overwrite || !req.Async || req.Label != "pk" || req.ApprovalID != "ap" ||
		req.Archive.Host != "host" || req.Archive.Path != "/out.zip" || req.Archive.User != "u" || req.Archive.Port != 2222 ||
		len(req.Sources) != 2 || req.Sources[1].Path != "/b" {
		t.Fatalf("pack request = %+v", req)
	}
	if _, _, err := covCli2TransferCLI(t, be, "transfer", "pack", "host:/out.zip"); err == nil || !strings.Contains(err.Error(), "at least 2 arg") {
		t.Fatalf("pack arg error = %v", err)
	}

	if _, _, err := covCli2TransferCLI(t, be, "--output", "json", "transfer", "extract",
		"--strip", "2", "--overwrite", "--max-bytes", "500", "--async", "--label", "ex", "--approval", "ap2",
		"--user", "u", "--port", "2200", "host:/in.tar", "local:/dst"); err != nil {
		t.Fatalf("extract: %v", err)
	}
	req2 := be.extracts[0]
	if req2.Strip != 2 || !req2.Overwrite || req2.MaxBytes != 500 || !req2.Async || req2.Label != "ex" || req2.ApprovalID != "ap2" ||
		req2.Archive.Host != "host" || req2.Archive.Path != "/in.tar" || req2.Destination.Host != "local" || req2.Destination.Path != "/dst" {
		t.Fatalf("extract request = %+v", req2)
	}
	if _, _, err := covCli2TransferCLI(t, be, "transfer", "extract", "only-one"); err == nil || !strings.Contains(err.Error(), "accepts 2 arg") {
		t.Fatalf("extract arg error = %v", err)
	}

	// Top-level archive aliases.
	if _, _, err := covCli2TransferCLI(t, be, "--output", "json", "archive", "pack", "/local/out.tar", "/local/a"); err != nil {
		t.Fatalf("archive pack: %v", err)
	}
	if _, _, err := covCli2TransferCLI(t, be, "--output", "json", "archive", "extract", "/local/out.tar", "/local/dst"); err != nil {
		t.Fatalf("archive extract: %v", err)
	}
	// Async job results render.
	be.copyRes = &wire.TransferResult{Job: &transfer.Job{ID: "pkj", Kind: "pack", Status: "done"}}
	be.packs = nil
	if _, _, err := covCli2TransferCLI(t, be, "--output", "json", "archive", "pack", "/local/o.zip", "/local/a"); err != nil {
		t.Fatalf("async pack: %v", err)
	}
	be.copyRes = nil
	be.err = errors.New("pack failed")
	if _, _, err := covCli2TransferCLI(t, be, "transfer", "pack", "/o", "/a"); err == nil || !strings.Contains(err.Error(), "pack failed") {
		t.Fatalf("pack error = %v", err)
	}
	if _, _, err := covCli2TransferCLI(t, be, "transfer", "extract", "/a", "/b"); err == nil || !strings.Contains(err.Error(), "pack failed") {
		t.Fatalf("extract error = %v", err)
	}
	be.err = nil
}

func TestCovCli2SyncCommands(t *testing.T) {
	be := &covCli2TransferBackend{
		syncOut: []mirror.Change{{Path: "a/b", Kind: "add", Reason: "missing", Size: 9}},
		applyOut: &mirror.Summary{
			Changes: []mirror.Change{{Path: "a/b", Kind: "add"}}, Copied: 1, Deleted: 2, Mkdirs: 3, Bytes: 9, DryRun: true,
		},
		preview: &wire.SyncPlan{
			Source: wire.FileTarget{Path: "/s"}, Destination: wire.FileTarget{Path: "/d"},
			Changes: []mirror.Change{{Path: "x", Kind: "update", Reason: "size"}},
		},
	}
	flags := []string{"--include", "*.go", "--exclude", "*.tmp", "--recursive=false", "--delete", "--dry-run",
		"--preserve-mode", "--preserve-time", "--max-bytes", "900", "--symlinks", "skip", "--protocol", "rsync",
		"--user", "u", "--port", "2200", "--approval", "ap"}
	out, _, err := covCli2TransferCLI(t, be, append([]string{"--output", "json", "sync", "compare", "host:/s", "host:/d"}, flags...)...)
	if err != nil || !strings.Contains(out, `"path": "a/b"`) || !strings.Contains(out, `"kind": "add"`) {
		t.Fatalf("sync compare: %q, %v", out, err)
	}
	req := be.syncs[0]
	if req.Source.Path != "/s" || req.Destination.Path != "/d" || len(req.Include) != 1 || req.Include[0] != "*.go" ||
		len(req.Exclude) != 1 || req.Exclude[0] != "*.tmp" || req.Recursive || !req.Delete || !req.DryRun ||
		!req.PreserveMode || !req.PreserveTime || req.MaxBytes != 900 || req.Symlinks != "skip" || req.Protocol != "rsync" ||
		req.Source.User != "u" || req.Source.Port != 2200 || req.ApprovalID != "ap" {
		t.Fatalf("sync compare request = %+v", req)
	}
	out, _, err = covCli2TransferCLI(t, be, "--output", "json", "sync", "apply", "host:/s", "host:/d")
	if err != nil || !strings.Contains(out, `"copied": 1`) || !strings.Contains(out, `"deleted": 2`) || !strings.Contains(out, `"mkdirs": 3`) || !strings.Contains(out, `"dry_run": true`) {
		t.Fatalf("sync apply: %q, %v", out, err)
	}
	// nil summary maps to a zero summary.
	be.applyOut = nil
	out, _, err = covCli2TransferCLI(t, be, "--output", "json", "sync", "apply", "host:/s", "host:/d")
	if err != nil || !strings.Contains(out, `"copied": 0`) {
		t.Fatalf("sync apply nil summary: %q, %v", out, err)
	}
	// Preview in json mode renders the plan; in text/table mode renders the changes.
	out, _, err = covCli2TransferCLI(t, be, "--output", "json", "sync", "preview", "host:/s", "host:/d")
	if err != nil || !strings.Contains(out, `"source"`) || !strings.Contains(out, `"changes"`) {
		t.Fatalf("sync preview json: %q, %v", out, err)
	}
	out, _, err = covCli2TransferCLI(t, be, "sync", "preview", "host:/s", "host:/d")
	if err != nil || !strings.Contains(out, "x") || strings.Contains(out, `"protocol"`) {
		t.Fatalf("sync preview text: %q, %v", out, err)
	}
	be.preview = nil
	if _, _, err := covCli2TransferCLI(t, be, "sync", "preview", "host:/s", "host:/d"); err != nil {
		t.Fatalf("sync preview nil changes: %v", err)
	}

	// Execute requires --plan.
	if _, _, err := covCli2TransferCLI(t, be, "sync", "execute"); err == nil || !strings.Contains(err.Error(), "--plan is required") {
		t.Fatalf("sync execute missing plan error = %v", err)
	}
	if _, _, err := covCli2TransferCLI(t, be, "sync", "execute", "--plan", "{not-json"); err == nil || !strings.Contains(err.Error(), "invalid JSON") {
		t.Fatalf("sync execute bad plan error = %v", err)
	}
	if _, _, err := covCli2TransferCLI(t, be, "sync", "execute", "--plan", "@"+filepath.Join(t.TempDir(), "missing.json")); err == nil || !strings.Contains(err.Error(), "cannot read") {
		t.Fatalf("sync execute missing plan file error = %v", err)
	}
	planPath := filepath.Join(t.TempDir(), "plan.json")
	planJSON, _ := json.Marshal(wire.SyncPlan{Source: wire.FileTarget{Path: "/from-file"}, Destination: wire.FileTarget{Path: "/to-file"}})
	if err := os.WriteFile(planPath, planJSON, 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err = covCli2TransferCLI(t, be, "--output", "json", "sync", "execute", "--plan", "@"+planPath)
	if err != nil || !strings.Contains(out, `"copied": 0`) {
		t.Fatalf("sync execute file plan: %q, %v", out, err)
	}
	if len(be.plans) != 1 || be.plans[0].Source.Path != "/from-file" || be.plans[0].Destination.Path != "/to-file" {
		t.Fatalf("executed plan = %+v", be.plans)
	}
	if _, _, err := covCli2TransferCLI(t, be, "sync", "execute", "--plan", `{"source":{"path":"/inline"}}`); err != nil {
		t.Fatalf("sync execute inline plan: %v", err)
	}

	// Argument validation and backend errors.
	for _, sub := range []string{"compare", "apply", "preview"} {
		if _, _, err := covCli2TransferCLI(t, be, "sync", sub, "only-one"); err == nil || !strings.Contains(err.Error(), "accepts 2 arg") {
			t.Fatalf("sync %s arg error = %v", sub, err)
		}
	}
	be.err = errors.New("sync failed")
	for _, sub := range []string{"compare", "apply", "preview"} {
		if _, _, err := covCli2TransferCLI(t, be, "sync", sub, "host:/s", "host:/d"); err == nil || !strings.Contains(err.Error(), "sync failed") {
			t.Fatalf("sync %s error = %v", sub, err)
		}
	}
	if _, _, err := covCli2TransferCLI(t, be, "sync", "execute", "--plan", `{"source":{"path":"/x"}}`); err == nil || !strings.Contains(err.Error(), "sync failed") {
		t.Fatalf("sync execute error = %v", err)
	}
	be.err = nil
}

func TestCovCli2DiffCommands(t *testing.T) {
	be := &covCli2TransferBackend{}
	out, _, err := covCli2TransferCLI(t, be, "diff", "--context", "1", "old.txt", "new.txt")
	if err != nil {
		t.Fatalf("diff: %v", err)
	}
	if !strings.Contains(out, "-b") || !strings.Contains(out, "+B") {
		t.Fatalf("diff output = %q", out)
	}
	if len(be.reads) != 2 || be.reads[0].Mode != "bytes" || be.reads[0].Length <= 0 || be.reads[0].Target.Path != "old.txt" {
		t.Fatalf("diff reads = %+v", be.reads)
	}
	// Equal files yield no diff output.
	out, _, err = covCli2TransferCLI(t, be, "diff", "same.txt", "same.txt")
	if err != nil || out != "" {
		t.Fatalf("equal diff = %q, %v", out, err)
	}
	// User/port overrides are copied into the file targets.
	be.reads = nil
	if _, _, err := covCli2TransferCLI(t, be, "--output", "quiet", "file", "diff", "--user", "bob", "--port", "2222", "host:/a", "host:/b"); err != nil {
		t.Fatalf("file diff: %v", err)
	}
	if be.reads[0].Target.User != "bob" || be.reads[0].Target.Port != 2222 || be.reads[0].Target.Host != "host" {
		t.Fatalf("file diff target = %+v", be.reads[0].Target)
	}
	// Wrong arity and backend errors for first/second read.
	if _, _, err := covCli2TransferCLI(t, be, "diff", "only"); err == nil || !strings.Contains(err.Error(), "accepts 2 arg") {
		t.Fatalf("diff arg error = %v", err)
	}
	be.err = errors.New("read failed")
	if _, _, err := covCli2TransferCLI(t, be, "diff", "a", "b"); err == nil || !strings.Contains(err.Error(), "read failed") {
		t.Fatalf("diff read error = %v", err)
	}
	be.err = nil
}
