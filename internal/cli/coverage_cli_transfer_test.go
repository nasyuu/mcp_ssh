package cli

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"mssh/internal/errcode"
	"mssh/internal/transfer"
	"mssh/internal/wire"
)

type transferCoverageBackend struct {
	wire.Backend
	err     error
	async   bool
	job     *transfer.Job
	copyReq wire.TransferCopyRequest
	batch   wire.TransferBatchRequest
	op      string
	status  string
}

func (b *transferCoverageBackend) jobResult(j *transfer.Job) *transfer.Job {
	return j
}

func (b *transferCoverageBackend) TransferCopy(_ context.Context, req wire.TransferCopyRequest) (*wire.TransferResult, error) {
	b.copyReq = req
	if b.err != nil {
		return nil, b.err
	}
	if b.async {
		return &wire.TransferResult{Job: b.jobResult(b.job)}, nil
	}
	return &wire.TransferResult{Result: transfer.Result{SourcePath: req.Source.Path, DestPath: req.Destination.Path, Bytes: 12, SHA256: "abc", Overwritten: true}}, nil
}

func (b *transferCoverageBackend) TransferBatch(_ context.Context, req wire.TransferBatchRequest) (*wire.TransferBatchResult, error) {
	b.batch = req
	if b.err != nil {
		return nil, b.err
	}
	if b.async {
		return &wire.TransferBatchResult{Job: b.jobResult(b.job)}, nil
	}
	return &wire.TransferBatchResult{Items: []wire.TransferBatchItem{{
		Source:      req.Sources[0],
		Destination: req.Destinations[0],
		Result:      transfer.Result{Bytes: 5, SHA256: "def", Overwritten: true},
	}}}, nil
}

func (b *transferCoverageBackend) TransferJobs(_ context.Context, status string) ([]transfer.Job, error) {
	b.status = status
	if b.err != nil {
		return nil, b.err
	}
	return []transfer.Job{{ID: "job-1", Kind: "copy", Status: "done", Bytes: 3, Total: 3}}, nil
}

func (b *transferCoverageBackend) TransferJob(_ context.Context, _ string) (*transfer.Job, error) {
	b.op = "show"
	if b.err != nil {
		return nil, b.err
	}
	return b.jobResult(b.job), nil
}

func (b *transferCoverageBackend) TransferJobPause(_ context.Context, _ string) (*transfer.Job, error) {
	b.op = "pause"
	if b.err != nil {
		return nil, b.err
	}
	return b.jobResult(b.job), nil
}

func (b *transferCoverageBackend) TransferJobResume(_ context.Context, _ string) (*transfer.Job, error) {
	b.op = "resume"
	if b.err != nil {
		return nil, b.err
	}
	return b.jobResult(b.job), nil
}

func (b *transferCoverageBackend) TransferJobCancel(_ context.Context, _ string) (*transfer.Job, error) {
	b.op = "cancel"
	if b.err != nil {
		return nil, b.err
	}
	return b.jobResult(b.job), nil
}

func runTransferCmd(t *testing.T, format string, backend wire.Backend, build func(*env) *cobra.Command, args ...string) (string, error) {
	t.Helper()
	var out, errOut strings.Builder
	e := newEnv(&globalFlags{output: format}, strings.NewReader(""), &out, &errOut, backend)
	cmd := build(e)
	cmd.SetArgs(args)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := cmd.Execute()
	return out.String(), err
}

func TestCoverageCLITransferCopyAndBatch(t *testing.T) {
	job := &transfer.Job{ID: "job-9", Kind: "copy", Status: "queued", Bytes: 1, Total: 2}
	for _, format := range []string{"text", "json"} {
		b := &transferCoverageBackend{job: job}
		out, err := runTransferCmd(t, format, b, func(e *env) *cobra.Command { return e.newTransferCmds() }, "copy", "host:/a", "local:/b", "--overwrite", "--preserve-mode", "--preserve-time", "--max-bytes", "100", "--rate-limit", "10", "--resume", "--retry", "2", "--label", "lbl")
		if err != nil {
			t.Fatalf("copy %s: %v", format, err)
		}
		if !strings.Contains(out, "/a") || !strings.Contains(out, "/b") {
			t.Fatalf("copy %s output = %q", format, out)
		}
		if b.copyReq.Source.Host != "host" || !b.copyReq.Overwrite || b.copyReq.MaxBytes != 100 || b.copyReq.RateLimit != 10 || b.copyReq.Retry != 2 || b.copyReq.Label != "lbl" {
			t.Fatalf("copy request = %+v", b.copyReq)
		}
	}
	// Async copy prints the compact job line.
	b := &transferCoverageBackend{job: job, async: true}
	out, err := runTransferCmd(t, "text", b, func(e *env) *cobra.Command { return e.newTransferCmds() }, "copy", "host:/a", "local:/b", "--async")
	if err != nil || out != "job-9\tqueued\t1/2\n" {
		t.Fatalf("async copy out=%q err=%v", out, err)
	}
	// Async copy in JSON prints the job object.
	out, err = runTransferCmd(t, "json", &transferCoverageBackend{job: job, async: true}, func(e *env) *cobra.Command { return e.newTransferCmds() }, "copy", "host:/a", "local:/b", "--async")
	if err != nil || !strings.Contains(out, `"id": "job-9"`) {
		t.Fatalf("async copy json out=%q err=%v", out, err)
	}
	// Backend errors propagate.
	boom := errors.New("boom")
	if _, err := runTransferCmd(t, "text", &transferCoverageBackend{err: boom}, func(e *env) *cobra.Command { return e.newTransferCmds() }, "copy", "host:/a", "local:/b"); !errors.Is(err, boom) {
		t.Fatalf("copy error = %v", err)
	}

	// Batch validation and synchronous rendering.
	if _, err := runTransferCmd(t, "text", &transferCoverageBackend{}, func(e *env) *cobra.Command { return e.newTransferCmds() }, "batch"); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("batch without flags error = %v", err)
	}
	if _, err := runTransferCmd(t, "text", &transferCoverageBackend{}, func(e *env) *cobra.Command { return e.newTransferCmds() }, "batch", "--source", "host:/a"); err == nil {
		t.Fatal("batch without destinations should fail")
	}
	for _, format := range []string{"text", "json"} {
		b := &transferCoverageBackend{}
		out, err := runTransferCmd(t, format, b, func(e *env) *cobra.Command { return e.newTransferCmds() }, "batch", "--source", "host:/a", "--source", "host:/c", "--destination", "local:/d", "--overwrite", "--max-bytes", "50", "--rate-limit", "5", "--retry", "1", "--resume", "--label", "b")
		if err != nil {
			t.Fatalf("batch %s: %v", format, err)
		}
		if len(b.batch.Sources) != 2 || len(b.batch.Destinations) != 1 || !b.batch.Overwrite || b.batch.MaxBytes != 50 || b.batch.RateLimit != 5 || b.batch.Retry != 1 || !b.batch.Resume || b.batch.Label != "b" {
			t.Fatalf("batch request = %+v", b.batch)
		}
		if !strings.Contains(out, "/d") {
			t.Fatalf("batch %s output = %q", format, out)
		}
	}
	// Async batch prints the job.
	b = &transferCoverageBackend{job: job, async: true}
	out, err = runTransferCmd(t, "text", b, func(e *env) *cobra.Command { return e.newTransferCmds() }, "batch", "--source", "host:/a", "--destination", "local:/d", "--async")
	if err != nil || out != "job-9\tqueued\t1/2\n" {
		t.Fatalf("async batch out=%q err=%v", out, err)
	}
	if _, err := runTransferCmd(t, "text", &transferCoverageBackend{err: boom}, func(e *env) *cobra.Command { return e.newTransferCmds() }, "batch", "--source", "host:/a", "--destination", "local:/d"); !errors.Is(err, boom) {
		t.Fatalf("batch error = %v", err)
	}
}

func TestCoverageCLITransferJobs(t *testing.T) {
	job := &transfer.Job{ID: "job-7", Kind: "batch", Status: "paused", Bytes: 3, Total: 9, Error: ""}
	b := &transferCoverageBackend{job: job}
	out, err := runTransferCmd(t, "text", b, func(e *env) *cobra.Command { return e.newTransferCmds() }, "jobs", "--status", "running")
	if err != nil || !strings.Contains(out, "job-1") || b.status != "running" {
		t.Fatalf("jobs out=%q err=%v status=%q", out, err, b.status)
	}
	out, err = runTransferCmd(t, "json", &transferCoverageBackend{}, func(e *env) *cobra.Command { return e.newTransferCmds() }, "jobs")
	if err != nil || !strings.Contains(out, `"id": "job-1"`) {
		t.Fatalf("jobs json out=%q err=%v", out, err)
	}
	if _, err := runTransferCmd(t, "text", &transferCoverageBackend{err: errors.New("boom")}, func(e *env) *cobra.Command { return e.newTransferCmds() }, "jobs"); err == nil {
		t.Fatal("jobs backend error should propagate")
	}

	// show/pause/resume/cancel success in text and json.
	for _, format := range []string{"text", "json"} {
		for _, verb := range []string{"show", "pause", "resume", "cancel"} {
			b := &transferCoverageBackend{job: job}
			out, err := runTransferCmd(t, format, b, func(e *env) *cobra.Command { return e.newTransferCmds() }, verb, "job-7")
			if err != nil {
				t.Fatalf("%s %s: %v", verb, format, err)
			}
			if !strings.Contains(out, "job-7") {
				t.Fatalf("%s %s output = %q", verb, format, out)
			}
			if b.op != verb {
				t.Fatalf("%s op = %q", verb, b.op)
			}
		}
	}
	// Backend errors propagate for each action.
	for _, verb := range []string{"show", "pause", "resume", "cancel"} {
		if _, err := runTransferCmd(t, "text", &transferCoverageBackend{err: errors.New("boom")}, func(e *env) *cobra.Command { return e.newTransferCmds() }, verb, "job-7"); err == nil {
			t.Fatalf("%s backend error should propagate", verb)
		}
	}
}
