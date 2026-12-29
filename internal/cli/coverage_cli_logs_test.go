package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"mssh/internal/audit"
	"mssh/internal/capture"
	"mssh/internal/diagnosis"
	"mssh/internal/errcode"
	"mssh/internal/logsource"
	"mssh/internal/wire"
)

type logCoverageBackend struct {
	wire.Backend
	err error

	queryReq *wire.LogQueryRequest
	watchReq *wire.LogWatchRequest
	capReq   *wire.CaptureRequest
	diagReq  *wire.DiagnoseRequest

	lockReasons   []string
	unlockReqs    []wire.UnlockRequest
	rawCalls      []string
	rawErr        error
	queryEvents   []logsource.Event
	queryTruncate bool
}

func (b *logCoverageBackend) LogQuery(_ context.Context, req wire.LogQueryRequest) (*wire.LogQueryResult, error) {
	b.queryReq = &req
	if b.err != nil {
		return nil, b.err
	}
	events := b.queryEvents
	if events == nil {
		events = []logsource.Event{{Raw: "raw-line"}, {Message: "message-line"}, {}}
	}
	return &wire.LogQueryResult{Host: req.Host, Events: events, Truncated: b.queryTruncate, HasMore: b.queryTruncate, NextCursor: 9}, nil
}

func (b *logCoverageBackend) LogWatch(_ context.Context, req wire.LogWatchRequest) (*wire.LogWatchResult, error) {
	b.watchReq = &req
	if b.err != nil {
		return nil, b.err
	}
	return &wire.LogWatchResult{Cursor: 3}, nil
}

func (b *logCoverageBackend) Capture(_ context.Context, req wire.CaptureRequest) (*wire.CaptureResult, error) {
	b.capReq = &req
	if b.err != nil {
		return nil, b.err
	}
	res := &wire.CaptureResult{}
	switch req.Action {
	case "list":
		res.Summaries = []capture.Summary{{ID: "cap-1", Name: "one", Status: "stopped", Events: 1, Bytes: 2}}
	case "start":
		res.Capture = &capture.Capture{ID: "cap-1", Name: req.Name, Purpose: req.Purpose, Status: "recording"}
	case "mark":
		res.Mark = &capture.Mark{ID: "mark-1", Name: req.Mark.Name, Detail: req.Mark.Detail}
	case "stop", "get":
		res.Summary = &capture.Summary{ID: req.CaptureID, Name: "one", Status: "stopped", Events: 1, Bytes: 2}
		res.Capture = &capture.Capture{ID: req.CaptureID, Name: "one", Purpose: "p", Status: "stopped"}
	case "export":
		res.Export = &capture.ExportResult{Path: "/tmp/cap-1.zip", Format: req.Format, Bytes: 10, SHA256: "abc"}
	case "compare":
		res.Compare = &diagnosis.CompareResult{}
	}
	return res, nil
}

func (b *logCoverageBackend) Diagnose(_ context.Context, req wire.DiagnoseRequest) (*wire.DiagnoseResult, error) {
	b.diagReq = &req
	if b.err != nil {
		return nil, b.err
	}
	return &wire.DiagnoseResult{
		Host: req.Host,
		Timeline: &diagnosis.Timeline{Events: []diagnosis.TimelineEvent{{
			Time: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Level: "error", Message: "boom",
		}}},
		Correlation: &diagnosis.Correlation{},
	}, nil
}

func (b *logCoverageBackend) Lock(_ context.Context, reason string) error {
	b.lockReasons = append(b.lockReasons, reason)
	return b.err
}

func (b *logCoverageBackend) Unlock(_ context.Context, req wire.UnlockRequest) error {
	b.unlockReqs = append(b.unlockReqs, req)
	return b.err
}

func (b *logCoverageBackend) Call(_ context.Context, method string, _, _ any) error {
	b.rawCalls = append(b.rawCalls, method)
	return b.rawErr
}

func runLogCmd(t *testing.T, g *globalFlags, be wire.Backend, build func(*env) *cobra.Command, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut strings.Builder
	e := newEnv(g, strings.NewReader(""), &out, &errOut, be)
	cmd := build(e)
	cmd.SetArgs(args)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

func TestCoverageCLILogQueryTextAndFilters(t *testing.T) {
	be := &logCoverageBackend{queryTruncate: true}
	out, errOut, err := runLogCmd(t, &globalFlags{output: "text"}, be, func(e *env) *cobra.Command { return e.newLogCmd() },
		"query", "extra.log", "--host", "node", "--source", "s2", "--profile", "app",
		"--format", "json", "--since", "5m", "--until", "2026-01-02T03:04:05Z", "--timezone", "UTC",
		"--level", "error", "--grep", "boom", "--regex", "b.*", "--exclude", "noise", "--last", "2", "--max", "10",
		"--source-kind", "command", "--command", "cat /var/log/app", "--mode", "line",
		"--context", "1", "--before", "2", "--after", "3", "--page-size", "20", "--cursor", "7", "--max-bytes", "4096")
	if err != nil {
		t.Fatalf("log query: %v", err)
	}
	if out != "raw-line\nmessage-line\n" {
		t.Fatalf("text output = %q", out)
	}
	if !strings.Contains(errOut, "log query truncated: has_more=true next_cursor=9") {
		t.Fatalf("stderr = %q", errOut)
	}
	req := be.queryReq
	if req == nil {
		t.Fatal("no query request")
	}
	if req.Host != "node" || req.Profile != "app" || req.MaxEvents != 10 || req.Mode != "line" || req.Context != 1 ||
		req.Before != 2 || req.After != 3 || req.PageSize != 20 || req.Cursor != 7 || req.MaxBytes != 4096 {
		t.Fatalf("query request = %+v", req)
	}
	if len(req.Sources) != 2 || req.Sources[0].Name != "extra.log" || req.Sources[1].Name != "s2" {
		t.Fatalf("sources = %+v", req.Sources)
	}
	for _, s := range req.Sources {
		if s.Kind != "command" || s.Command != "cat /var/log/app" || s.Format != "json" || s.Timezone != "UTC" {
			t.Fatalf("source = %+v", s)
		}
	}
	flt := req.Filter
	if flt.Relative != "5m" || flt.To == nil || flt.Last != 2 || len(flt.Levels) != 1 || len(flt.Keywords) != 1 ||
		len(flt.Regex) != 1 || len(flt.Exclude) != 1 {
		t.Fatalf("filter = %+v", flt)
	}

	// RFC3339 --since becomes an absolute From bound.
	be = &logCoverageBackend{}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newLogCmd() },
		"query", "--host", "node", "--since", "2026-01-02T03:04:05Z", "--source-kind", "file"); err != nil {
		t.Fatalf("log query absolute: %v", err)
	}
	if f := be.queryReq.Filter; f.Relative != "" || f.From == nil {
		t.Fatalf("absolute filter = %+v", f)
	}

	// JSON output renders the whole result struct.
	be = &logCoverageBackend{}
	out, _, err = runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newLogCmd() }, "query", "--host", "node")
	if err != nil || !strings.Contains(out, `"host": "node"`) {
		t.Fatalf("json output = %q, err = %v", out, err)
	}
}

func TestCoverageCLILogQueryValidationAndErrors(t *testing.T) {
	be := &logCoverageBackend{}
	cases := []struct {
		name string
		args []string
		code string
	}{
		{"missing host", []string{"query"}, errcode.CodeInvalidArgument},
		{"bad since", []string{"query", "--host", "n", "--since", "not-a-time"}, errcode.CodeInvalidArgument},
		{"bad until", []string{"query", "--host", "n", "--until", "not-a-time"}, errcode.CodeInvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newLogCmd() }, tc.args...)
			if err == nil || errcode.Code(err) != tc.code {
				t.Fatalf("%s error = %v", tc.name, err)
			}
		})
	}
	be = &logCoverageBackend{err: errors.New("query failed")}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newLogCmd() }, "query", "--host", "n"); err == nil {
		t.Fatal("query backend error not returned")
	}
	// A relative day duration (suffix d) is accepted by parseTime's caller.
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, &logCoverageBackend{}, func(e *env) *cobra.Command { return e.newLogCmd() }, "query", "--host", "n", "--since", "2d"); err != nil {
		t.Fatalf("day since: %v", err)
	}
}

func TestCoverageCLILogWatchActionsAndTriggers(t *testing.T) {
	be := &logCoverageBackend{}
	out, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newLogCmd() },
		"watch", "status", "watch-1", "--host", "node", "--profile", "app", "--interval", "5", "--max", "7",
		"--source", "a.log", "--trigger", "badenv=pattern")
	if err != nil {
		t.Fatalf("watch status: %v", err)
	}
	if !strings.Contains(out, `"cursor": 3`) {
		t.Fatalf("watch output = %q", out)
	}
	req := be.watchReq
	if req.Action != "stats" || req.Watch != "watch-1" || req.Host != "node" || req.Profile != "app" ||
		req.PollIntervalSeconds != 5 || req.MaxEvents != 7 || len(req.Sources) != 1 {
		t.Fatalf("watch request = %+v", req)
	}
	if len(req.Triggers) != 1 || req.Triggers[0].ID != "badenv" ||
		len(req.Triggers[0].Keywords) != 1 || req.Triggers[0].Keywords[0] != "pattern" {
		t.Fatalf("keyword trigger = %+v", req.Triggers)
	}
	if req.Trigger != "badenv" {
		t.Fatalf("trigger = %q", req.Trigger)
	}

	// A regex pattern keeps Regex and overrides the default level.
	be = &logCoverageBackend{}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newLogCmd() },
		"watch", "status", "--host", "node", "--trigger", "regex=err.*"); err != nil {
		t.Fatalf("watch regex trigger: %v", err)
	}
	if len(be.watchReq.Triggers) != 1 || be.watchReq.Triggers[0].ID != "regex" ||
		len(be.watchReq.Triggers[0].Regex) != 1 || be.watchReq.Triggers[0].Regex[0] != "err.*" ||
		len(be.watchReq.Triggers[0].Levels) != 1 || be.watchReq.Triggers[0].Levels[0] != "error" {
		t.Fatalf("regex trigger = %+v", be.watchReq.Triggers)
	}

	// --trigger-regex derives the default trigger ID when no name= prefix is given.
	be = &logCoverageBackend{}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newLogCmd() },
		"watch", "status", "--host", "node", "--trigger-regex", `x\d+`); err != nil {
		t.Fatalf("watch trigger-regex: %v", err)
	}
	if len(be.watchReq.Triggers) != 1 || be.watchReq.Triggers[0].ID != "trigger" ||
		len(be.watchReq.Triggers[0].Regex) != 1 || be.watchReq.Triggers[0].Regex[0] != `x\d+` || be.watchReq.Trigger != "trigger" {
		t.Fatalf("default trigger = %+v", be.watchReq.Triggers)
	}

	// checkpoint is an alias for save_checkpoint and requires a valid name.
	be = &logCoverageBackend{}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newLogCmd() }, "watch", "checkpoint", "--checkpoint", "cp-1"); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	if be.watchReq.Action != "save_checkpoint" || be.watchReq.Checkpoint != "cp-1" {
		t.Fatalf("checkpoint request = %+v", be.watchReq)
	}
	for _, action := range []string{"save_checkpoint", "load_checkpoint"} {
		be = &logCoverageBackend{}
		if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newLogCmd() }, "watch", action, "--checkpoint", "cp-1"); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if be.watchReq.Action != action || be.watchReq.Checkpoint != "cp-1" {
			t.Fatalf("%s request = %+v", action, be.watchReq)
		}
	}

	// events passes since-seq and limit.
	be = &logCoverageBackend{}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newLogCmd() }, "watch", "events", "w1", "--since-seq", "11", "--limit", "50"); err != nil {
		t.Fatalf("events: %v", err)
	}
	if be.watchReq.Action != "events" || be.watchReq.SinceSeq != 11 || be.watchReq.Limit != 50 || be.watchReq.Watch != "w1" {
		t.Fatalf("events request = %+v", be.watchReq)
	}

	// Invalid checkpoint name and negative limit are rejected before the backend.
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, &logCoverageBackend{}, func(e *env) *cobra.Command { return e.newLogCmd() }, "watch", "checkpoint"); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("invalid checkpoint name error = %v", err)
	}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, &logCoverageBackend{}, func(e *env) *cobra.Command { return e.newLogCmd() }, "watch", "events", "--limit", "-1"); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("negative limit error = %v", err)
	}
	// Backend errors are surfaced.
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, &logCoverageBackend{err: errors.New("watch failed")}, func(e *env) *cobra.Command { return e.newLogCmd() }, "watch", "list"); err == nil {
		t.Fatal("watch backend error not returned")
	}
}

func TestCoverageCLICaptureCommands(t *testing.T) {
	be := &logCoverageBackend{}
	out, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newCaptureCmd() }, "list")
	if err != nil || !strings.Contains(out, `"id": "cap-1"`) || be.capReq.Action != "list" {
		t.Fatalf("capture list out=%q err=%v req=%+v", out, err, be.capReq)
	}

	be = &logCoverageBackend{}
	out, _, err = runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newCaptureCmd() },
		"start", "--name", "one", "--purpose", "debug", "--source", "nodeA", "--source", "nodeB:/var/log/app.log",
		"--task", "task-1", "--from", "2026-01-02T03:04:05Z", "--to", "10m")
	if err != nil {
		t.Fatalf("capture start: %v", err)
	}
	if !strings.Contains(out, `"id": "cap-1"`) {
		t.Fatalf("capture start out = %q", out)
	}
	req := be.capReq
	if req.Action != "start" || req.Name != "one" || req.Purpose != "debug" || len(req.Tasks) != 1 {
		t.Fatalf("capture start request = %+v", req)
	}
	if len(req.Sources) != 2 || req.Sources[0].Node != "local" || req.Sources[0].Source != "nodeA" ||
		req.Sources[1].Node != "nodeB" || req.Sources[1].Source != "/var/log/app.log" {
		t.Fatalf("capture sources = %+v", req.Sources)
	}
	if req.From == nil || req.To == nil {
		t.Fatalf("capture window = %+v", req)
	}

	be = &logCoverageBackend{}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newCaptureCmd() },
		"mark", "cap-1", "--name", "deploy", "--detail", "started"); err != nil {
		t.Fatalf("capture mark: %v", err)
	}
	if be.capReq.Action != "mark" || be.capReq.CaptureID != "cap-1" || be.capReq.Mark.Name != "deploy" || be.capReq.Mark.Detail != "started" {
		t.Fatalf("capture mark request = %+v", be.capReq)
	}

	be = &logCoverageBackend{}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newCaptureCmd() }, "stop", "cap-1"); err != nil {
		t.Fatalf("capture stop: %v", err)
	}
	if be.capReq.Action != "stop" || be.capReq.CaptureID != "cap-1" {
		t.Fatalf("capture stop request = %+v", be.capReq)
	}

	// show has separate text and structured paths.
	be = &logCoverageBackend{}
	out, _, err = runLogCmd(t, &globalFlags{output: "text"}, be, func(e *env) *cobra.Command { return e.newCaptureCmd() }, "show", "cap-1")
	if err != nil || !strings.Contains(out, "cap-1") {
		t.Fatalf("capture show text out=%q err=%v", out, err)
	}
	be = &logCoverageBackend{}
	out, _, err = runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newCaptureCmd() }, "show", "cap-1")
	if err != nil || !strings.Contains(out, `"summary"`) {
		t.Fatalf("capture show json out=%q err=%v", out, err)
	}

	// export quiet prints only the path.
	be = &logCoverageBackend{}
	out, _, err = runLogCmd(t, &globalFlags{output: "quiet"}, be, func(e *env) *cobra.Command { return e.newCaptureCmd() },
		"export", "cap-1", "--format", "zip", "--out-dir", "/tmp/out", "--file", "bundle.zip", "--omit-raw")
	if err != nil || out != "/tmp/cap-1.zip\n" {
		t.Fatalf("capture export quiet out=%q err=%v", out, err)
	}
	if be.capReq.Action != "export" || be.capReq.Format != "zip" || be.capReq.OutDir != "/tmp/out" ||
		be.capReq.FileName != "bundle.zip" || !be.capReq.OmitRaw {
		t.Fatalf("capture export request = %+v", be.capReq)
	}
	be = &logCoverageBackend{}
	out, _, err = runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newCaptureCmd() }, "export", "cap-1")
	if err != nil || !strings.Contains(out, `"sha256": "abc"`) {
		t.Fatalf("capture export json out=%q err=%v", out, err)
	}

	be = &logCoverageBackend{}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newCaptureCmd() }, "compare", "a", "b", "--ignore", "x", "--ignore", "y"); err != nil {
		t.Fatalf("capture compare: %v", err)
	}
	if be.capReq.Action != "compare" || be.capReq.CaptureID != "a" || be.capReq.CompareID != "b" || len(be.capReq.IgnoreFields) != 2 {
		t.Fatalf("capture compare request = %+v", be.capReq)
	}

	// Invalid window bounds and backend failures are surfaced.
	be = &logCoverageBackend{}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newCaptureCmd() }, "start", "--from", "nope"); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("capture bad from error = %v", err)
	}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newCaptureCmd() }, "start", "--to", "nope"); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("capture bad to error = %v", err)
	}
	be = &logCoverageBackend{err: errors.New("capture failed")}
	for _, args := range [][]string{{"list"}, {"start"}, {"mark", "c"}, {"stop", "c"}, {"show", "c"}, {"export", "c"}, {"compare", "a", "b"}} {
		if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newCaptureCmd() }, args...); err == nil {
			t.Fatalf("capture %v error not returned", args)
		}
	}
}

func TestCoverageCLIDiagnoseTextAndErrors(t *testing.T) {
	be := &logCoverageBackend{}
	out, _, err := runLogCmd(t, &globalFlags{output: "text"}, be, func(e *env) *cobra.Command { return e.newDiagnoseCmd() },
		"--host", "node", "--source", "app:/var/log/app.log", "--source", "/var/log/sys.log", "--profile", "p",
		"--max-events", "4", "--probe", "disk")
	if err != nil {
		t.Fatalf("diagnose: %v", err)
	}
	if !strings.Contains(out, "2026-01-02T03:04:05Z\terror\tboom") || !strings.Contains(out, "correlation: 0 traces, 0 request groups") {
		t.Fatalf("diagnose text = %q", out)
	}
	req := be.diagReq
	if req.Host != "node" || req.Profile != "p" || req.MaxEvents != 4 || len(req.Probes) != 1 {
		t.Fatalf("diagnose request = %+v", req)
	}
	if len(req.Sources) != 2 || req.Sources[0].Kind != "app" || req.Sources[0].Path != "/var/log/app.log" ||
		req.Sources[1].Kind != "auto" || req.Sources[1].Path != "/var/log/sys.log" {
		t.Fatalf("diagnose sources = %+v", req.Sources)
	}

	be = &logCoverageBackend{}
	out, _, err = runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newDiagnoseCmd() }, "--host", "node")
	if err != nil || !strings.Contains(out, `"host": "node"`) {
		t.Fatalf("diagnose json out=%q err=%v", out, err)
	}

	if _, _, err := runLogCmd(t, &globalFlags{output: "text"}, &logCoverageBackend{}, func(e *env) *cobra.Command { return e.newDiagnoseCmd() }); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("diagnose missing host error = %v", err)
	}
	if _, _, err := runLogCmd(t, &globalFlags{output: "text"}, &logCoverageBackend{err: errors.New("diagnose failed")}, func(e *env) *cobra.Command { return e.newDiagnoseCmd() }, "--host", "node"); err == nil {
		t.Fatal("diagnose backend error not returned")
	}
}

func TestCoverageCLIAuditExportAndVerify(t *testing.T) {
	dataDir := t.TempDir()
	// Create an isolated audit store under <dataDir>/audit.
	lg, err := audit.Open(audit.Options{Dir: filepath.Join(dataDir, "audit"), Redact: func(s string) string { return s }})
	if err != nil {
		t.Fatalf("open audit: %v", err)
	}
	if err := lg.Close(); err != nil {
		t.Fatalf("close audit: %v", err)
	}

	// verify prints a text summary.
	out, _, err := runLogCmd(t, &globalFlags{output: "text", dataDir: dataDir}, &logCoverageBackend{}, func(e *env) *cobra.Command { return e.newAuditCmd() }, "verify")
	if err != nil || out != "audit chain verified (0 records)\n" {
		t.Fatalf("audit verify text out=%q err=%v", out, err)
	}
	// verify with JSON output.
	out, _, err = runLogCmd(t, &globalFlags{output: "json", dataDir: dataDir}, &logCoverageBackend{}, func(e *env) *cobra.Command { return e.newAuditCmd() }, "verify")
	if err != nil || !strings.Contains(out, `"verified": true`) || !strings.Contains(out, `"records": 0`) {
		t.Fatalf("audit verify json out=%q err=%v", out, err)
	}

	// export defaults table/text to JSON and accepts explicit formats.
	for _, format := range []string{"table", "text", "jsonl", "json"} {
		_, _, err := runLogCmd(t, &globalFlags{output: format, dataDir: dataDir}, &logCoverageBackend{}, func(e *env) *cobra.Command { return e.newAuditCmd() },
			"export", "--class", "ops", "--since", "10m", "--until", "2026-01-02T03:04:05Z", "--client", "c1", "--action", "session.open", "--limit", "5")
		if err != nil {
			t.Fatalf("audit export %s: %v", format, err)
		}
	}
	if _, _, err := runLogCmd(t, &globalFlags{output: "yaml", dataDir: dataDir}, &logCoverageBackend{}, func(e *env) *cobra.Command { return e.newAuditCmd() }, "export"); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("audit export unsupported format error = %v", err)
	}
	for _, flag := range []string{"--since", "--until"} {
		if _, _, err := runLogCmd(t, &globalFlags{output: "json", dataDir: dataDir}, &logCoverageBackend{}, func(e *env) *cobra.Command { return e.newAuditCmd() }, "export", flag, "nope"); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("audit export %s error = %v", flag, err)
		}
	}

	// A missing audit directory is reported as not found for export and verify.
	missing := t.TempDir()
	if _, _, err := runLogCmd(t, &globalFlags{output: "json", dataDir: missing}, &logCoverageBackend{}, func(e *env) *cobra.Command { return e.newAuditCmd() }, "export"); err == nil || errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("audit export missing dir error = %v", err)
	}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json", dataDir: missing}, &logCoverageBackend{}, func(e *env) *cobra.Command { return e.newAuditCmd() }, "verify"); err == nil || errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("audit verify missing dir error = %v", err)
	}

}

func TestCoverageCLIEmergencyCommands(t *testing.T) {
	be := &logCoverageBackend{}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newEmergencyCmd() }, "lock", "--reason", "incident"); err != nil {
		t.Fatalf("emergency lock: %v", err)
	}
	if len(be.lockReasons) != 1 || be.lockReasons[0] != "incident" {
		t.Fatalf("lock reasons = %+v", be.lockReasons)
	}

	// unlock with explicit passphrase.
	be = &logCoverageBackend{}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newEmergencyCmd() }, "unlock", "--passphrase", "secret"); err != nil {
		t.Fatalf("emergency unlock: %v", err)
	}
	if len(be.unlockReqs) != 1 || be.unlockReqs[0].Passphrase != "secret" {
		t.Fatalf("unlock requests = %+v", be.unlockReqs)
	}

	// unlock falls back to MSSH_PASSPHRASE.
	t.Setenv("MSSH_PASSPHRASE", "from-env")
	be = &logCoverageBackend{}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newEmergencyCmd() }, "unlock"); err != nil {
		t.Fatalf("emergency unlock env: %v", err)
	}
	if len(be.unlockReqs) != 1 || be.unlockReqs[0].Passphrase != "from-env" {
		t.Fatalf("unlock env requests = %+v", be.unlockReqs)
	}

	// A missing passphrase is rejected without calling the backend.
	t.Setenv("MSSH_PASSPHRASE", "")
	be = &logCoverageBackend{}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newEmergencyCmd() }, "unlock"); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unlock missing passphrase error = %v", err)
	}
	if len(be.unlockReqs) != 0 {
		t.Fatal("unlock called backend without passphrase")
	}

	// Backend errors for lock/unlock are surfaced.
	be = &logCoverageBackend{err: errors.New("locked out")}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newEmergencyCmd() }, "lock"); err == nil {
		t.Fatal("lock backend error not returned")
	}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newEmergencyCmd() }, "unlock", "--passphrase", "p"); err == nil {
		t.Fatal("unlock backend error not returned")
	}

	// stop goes through the raw client.
	be = &logCoverageBackend{}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newEmergencyCmd() }, "stop"); err != nil {
		t.Fatalf("emergency stop: %v", err)
	}
	if len(be.rawCalls) != 1 || be.rawCalls[0] != "daemon.stop" {
		t.Fatalf("raw calls = %+v", be.rawCalls)
	}
	be = &logCoverageBackend{rawErr: errors.New("stop failed")}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newEmergencyCmd() }, "stop"); err == nil {
		t.Fatal("stop raw error not returned")
	}

	// The emergency stop command reports a missing daemon client when the
	// injected backend cannot make raw calls.
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, &cliHelperBackend{}, func(e *env) *cobra.Command { return e.newEmergencyCmd() }, "stop"); err == nil {
		t.Fatal("stop without raw caller should fail")
	}
}

func TestCoverageCLILogHelpers(t *testing.T) {
	if !isTextOutput("table") || !isTextOutput("text") || !isTextOutput("csv") || !isTextOutput("quiet") {
		t.Fatal("isTextOutput should accept table/text/csv/quiet")
	}
	if isTextOutput("json") || isTextOutput("yaml") {
		t.Fatal("isTextOutput should reject structured formats")
	}
	// Keep the os import used when this file runs on platforms that skip the
	// audit directory setup above; the audit tests rely on real temp files.
	if _, err := os.Stat(t.TempDir()); err != nil {
		t.Fatal(err)
	}
}

func TestWatchResumeAndWaitFlags(t *testing.T) {
	for _, args := range [][]string{{"watch", "start", "--checkpoint", "resume"}, {"watch", "wait_trigger", "w-1", "--trigger", "alarm"}} {
		be := &logCoverageBackend{}
		if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newLogCmd() }, args...); err != nil {
			t.Fatal(err)
		}
		req := be.watchReq
		if args[1] == "start" && req.Checkpoint != "resume" || args[1] == "wait_trigger" && (req.Trigger != "alarm" || len(req.Triggers) > 0) {
			t.Errorf("request %+v", req)
		}
	}
}

func TestLogDiscoveryEntry(t *testing.T) {
	be := &logCoverageBackend{}
	if _, _, err := runLogCmd(t, &globalFlags{output: "json"}, be, func(e *env) *cobra.Command { return e.newLogCmd() }, "discover", "directory", "--host", "fixture", "--path", "/srv/log", "--max-files", "5"); err != nil {
		t.Fatal(err)
	}
	if be.queryReq == nil || be.queryReq.Host != "fixture" {
		t.Fatalf("discovery request: %+v", be.queryReq)
	}
}
