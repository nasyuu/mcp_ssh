package cli

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/audit"
	"mssh/internal/capture"
	"mssh/internal/diagnosis"
	"mssh/internal/logsource"
	"mssh/internal/wire"
)

type covCli2OpsBackend struct {
	wire.Backend
	queryReq   wire.LogQueryRequest
	queryRes   *wire.LogQueryResult
	queryErr   error
	watchReq   wire.LogWatchRequest
	watchRes   *wire.LogWatchResult
	watchErr   error
	capReqs    []wire.CaptureRequest
	capResults map[string]*wire.CaptureResult
	capErr     error
	diagReq    wire.DiagnoseRequest
	diagRes    *wire.DiagnoseResult
	diagErr    error
	lockReason string
	unlockPass string
	lockErr    error
	rawCalls   []string
}

func (b *covCli2OpsBackend) LogQuery(_ context.Context, req wire.LogQueryRequest) (*wire.LogQueryResult, error) {
	b.queryReq = req
	if b.queryErr != nil {
		return nil, b.queryErr
	}
	if b.queryRes != nil {
		return b.queryRes, nil
	}
	return &wire.LogQueryResult{Host: req.Host}, nil
}

func (b *covCli2OpsBackend) LogWatch(_ context.Context, req wire.LogWatchRequest) (*wire.LogWatchResult, error) {
	b.watchReq = req
	if b.watchErr != nil {
		return nil, b.watchErr
	}
	if b.watchRes != nil {
		return b.watchRes, nil
	}
	return &wire.LogWatchResult{}, nil
}

func (b *covCli2OpsBackend) Capture(_ context.Context, req wire.CaptureRequest) (*wire.CaptureResult, error) {
	b.capReqs = append(b.capReqs, req)
	if b.capErr != nil {
		return nil, b.capErr
	}
	if b.capResults != nil {
		if res := b.capResults[req.Action]; res != nil {
			return res, nil
		}
	}
	return &wire.CaptureResult{}, nil
}

func (b *covCli2OpsBackend) Diagnose(_ context.Context, req wire.DiagnoseRequest) (*wire.DiagnoseResult, error) {
	b.diagReq = req
	if b.diagErr != nil {
		return nil, b.diagErr
	}
	if b.diagRes != nil {
		return b.diagRes, nil
	}
	return &wire.DiagnoseResult{Host: req.Host}, nil
}

func (b *covCli2OpsBackend) Lock(_ context.Context, reason string) error {
	b.lockReason = reason
	return b.lockErr
}

func (b *covCli2OpsBackend) Unlock(_ context.Context, req wire.UnlockRequest) error {
	b.unlockPass = req.Passphrase
	return b.lockErr
}

func (b *covCli2OpsBackend) Call(_ context.Context, method string, _ any, _ any) error {
	b.rawCalls = append(b.rawCalls, method)
	return b.lockErr
}

func covCli2OpsCLI(t *testing.T, be wire.Backend, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	root := NewRootWithBackend(strings.NewReader(""), &out, &errOut, be)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errOut.String(), err
}

func TestCovCli2LogQueryCommand(t *testing.T) {
	be := &covCli2OpsBackend{queryRes: &wire.LogQueryResult{
		Host: "h1",
		Events: []logsource.Event{
			{Message: "only message"},
			{Raw: "raw line"},
			{},
		},
		Truncated:  true,
		HasMore:    true,
		NextCursor: 42,
	}}
	out, errOut, err := covCli2OpsCLI(t, be, "--output", "text", "log", "query", "/var/log/syslog", "--host", "h1",
		"--source", "/var/log/app.log", "--profile", "prod", "--format", "json", "--since", "1h", "--until", "2026-01-02T03:04:05Z",
		"--level", "error", "--grep", "boom", "--regex", "err[0-9]+", "--exclude", "noise", "--last", "5", "--max", "100",
		"--timezone", "UTC", "--source-kind", "file", "--mode", "line", "--context", "2", "--before", "1", "--after", "3",
		"--page-size", "10", "--cursor", "7", "--max-bytes", "4096")
	if err != nil {
		t.Fatalf("log query text: %v", err)
	}
	if out != "only message\nraw line\n" {
		t.Fatalf("log query text out = %q", out)
	}
	if !strings.Contains(errOut, "log query truncated: has_more=true next_cursor=42") {
		t.Fatalf("log query stderr = %q", errOut)
	}
	req := be.queryReq
	if req.Host != "h1" || req.Profile != "prod" || req.Mode != "line" || req.Context != 2 || req.Before != 1 || req.After != 3 ||
		req.PageSize != 10 || req.Cursor != 7 || req.MaxBytes != 4096 || req.MaxEvents != 100 {
		t.Fatalf("log query request = %+v", req)
	}
	if len(req.Sources) != 2 || req.Sources[0].Path != "/var/log/syslog" || req.Sources[1].Path != "/var/log/app.log" {
		t.Fatalf("log query sources = %+v", req.Sources)
	}
	if req.Sources[0].Kind != "file" || req.Sources[0].Format != logsource.Format("json") || req.Sources[0].Timezone != "UTC" {
		t.Fatalf("log source fields = %+v", req.Sources[0])
	}
	if len(req.Filter.Levels) != 1 || req.Filter.Levels[0] != "error" || len(req.Filter.Keywords) != 1 || req.Filter.Keywords[0] != "boom" ||
		len(req.Filter.Regex) != 1 || req.Filter.Regex[0] != "err[0-9]+" || len(req.Filter.Exclude) != 1 || req.Filter.Exclude[0] != "noise" ||
		req.Filter.Last != 5 || req.Filter.Relative != "1h" || req.Filter.To == nil || req.Filter.To.Format(time.RFC3339) != "2026-01-02T03:04:05Z" {
		t.Fatalf("log filter = %+v", req.Filter)
	}

	// Command source overrides kind and command.
	be.queryRes = &wire.LogQueryResult{Host: "h1", Events: []logsource.Event{{Raw: "x"}}}
	out, _, err = covCli2OpsCLI(t, be, "--output", "json", "log", "query", "journal", "--host", "h1", "--source-kind", "command", "--command", "journalctl -n 10", "--since", "2026-01-02T03:04:05Z")
	if err != nil || !strings.Contains(out, `"host": "h1"`) {
		t.Fatalf("log query json = %q, %v", out, err)
	}
	if len(be.queryReq.Sources) != 1 || be.queryReq.Sources[0].Kind != "command" || be.queryReq.Sources[0].Command != "journalctl -n 10" {
		t.Fatalf("command source = %+v", be.queryReq.Sources)
	}
	if be.queryReq.Filter.Relative != "" || be.queryReq.Filter.From == nil || be.queryReq.Filter.From.Format(time.RFC3339) != "2026-01-02T03:04:05Z" {
		t.Fatalf("absolute since filter = %+v", be.queryReq.Filter)
	}
	if out, errOut, err = covCli2OpsCLI(t, be, "--output", "text", "log", "query", "x", "--host", "h1"); err != nil || errOut != "" || out != "x\n" {
		t.Fatalf("log query text no more = %q / %q, %v", out, errOut, err)
	}

	// Missing host and invalid times.
	if _, _, err := covCli2OpsCLI(t, be, "log", "query"); err == nil || !strings.Contains(err.Error(), "a host is required") {
		t.Fatalf("log query missing host = %v", err)
	}
	if _, _, err := covCli2OpsCLI(t, be, "log", "query", "--host", "h1", "--since", "not-a-time"); err == nil {
		t.Fatalf("log query invalid since should fail")
	}
	if _, _, err := covCli2OpsCLI(t, be, "log", "query", "--host", "h1", "--until", "not-a-time"); err == nil {
		t.Fatalf("log query invalid until should fail")
	}
	// Backend error propagates.
	be.queryErr = errors.New("log query failed")
	if _, _, err := covCli2OpsCLI(t, be, "log", "query", "--host", "h1"); err == nil || !strings.Contains(err.Error(), "log query failed") {
		t.Fatalf("log query backend error = %v", err)
	}
}

func TestCovCli2LogWatchCommand(t *testing.T) {
	be := &covCli2OpsBackend{watchRes: &wire.LogWatchResult{Cursor: 9, Checkpoint: "cp", Trigger: "tr"}}
	out, _, err := covCli2OpsCLI(t, be, "--output", "json", "log", "watch", "status", "w1", "--host", "h1", "--profile", "p", "--interval", "5", "--max", "50", "--source", "/var/log/a")
	if err != nil || !strings.Contains(out, `"cursor": 9`) {
		t.Fatalf("log watch status = %q, %v", out, err)
	}
	if be.watchReq.Action != "stats" || be.watchReq.Watch != "w1" || be.watchReq.Host != "h1" || be.watchReq.Profile != "p" ||
		be.watchReq.PollIntervalSeconds != 5 || be.watchReq.MaxEvents != 50 || len(be.watchReq.Sources) != 1 {
		t.Fatalf("log watch status request = %+v", be.watchReq)
	}

	if _, _, err := covCli2OpsCLI(t, be, "log", "watch", "checkpoint"); err == nil || !strings.Contains(err.Error(), "provide a valid --checkpoint name") {
		t.Fatalf("checkpoint missing name = %v", err)
	}
	if _, _, err := covCli2OpsCLI(t, be, "log", "watch", "checkpoint", "--checkpoint", "../bad"); err == nil || !strings.Contains(err.Error(), "provide a valid --checkpoint name") {
		t.Fatalf("checkpoint invalid name = %v", err)
	}
	out, _, err = covCli2OpsCLI(t, be, "--output", "json", "log", "watch", "checkpoint", "--checkpoint", "cp1")
	if err != nil || !strings.Contains(out, `"checkpoint": "cp"`) {
		t.Fatalf("checkpoint save = %q, %v", out, err)
	}
	if be.watchReq.Action != "save_checkpoint" || be.watchReq.Checkpoint != "cp1" {
		t.Fatalf("checkpoint request = %+v", be.watchReq)
	}
	if _, _, err := covCli2OpsCLI(t, be, "log", "watch", "load_checkpoint", "--checkpoint", "cp1"); err != nil {
		t.Fatalf("load checkpoint: %v", err)
	}
	if be.watchReq.Action != "load_checkpoint" || be.watchReq.Checkpoint != "cp1" {
		t.Fatalf("load checkpoint request = %+v", be.watchReq)
	}

	if _, _, err := covCli2OpsCLI(t, be, "log", "watch", "events", "--limit", "-1"); err == nil || !strings.Contains(err.Error(), "--limit cannot be negative") {
		t.Fatalf("negative limit = %v", err)
	}
	if _, _, err := covCli2OpsCLI(t, be, "log", "watch", "events", "w2", "--since-seq", "5", "--limit", "20", "--trigger", "slow=latency [0-9]+", "--trigger", "plain keyword", "--trigger", "named=boom"); err != nil {
		t.Fatalf("log watch triggers: %v", err)
	}
	if be.watchReq.Action != "events" || be.watchReq.SinceSeq != 5 || be.watchReq.Limit != 20 || be.watchReq.Watch != "w2" {
		t.Fatalf("events request = %+v", be.watchReq)
	}
	if len(be.watchReq.Triggers) != 3 {
		t.Fatalf("triggers = %+v", be.watchReq.Triggers)
	}
	if tr := be.watchReq.Triggers[0]; tr.ID != "slow" || len(tr.Regex) != 1 || tr.Regex[0] != "latency [0-9]+" || len(tr.Keywords) != 0 {
		t.Fatalf("regex trigger = %+v", tr)
	}
	if tr := be.watchReq.Triggers[1]; tr.ID != "trigger" || len(tr.Keywords) != 1 || tr.Keywords[0] != "plain keyword" || len(tr.Regex) != 0 {
		t.Fatalf("keyword trigger = %+v", tr)
	}
	if tr := be.watchReq.Triggers[2]; tr.ID != "named" || len(tr.Keywords) != 1 || tr.Keywords[0] != "boom" {
		t.Fatalf("named keyword trigger = %+v", tr)
	}
	if be.watchReq.Trigger != "slow" {
		t.Fatalf("primary trigger = %q", be.watchReq.Trigger)
	}
	// --trigger-regex feeds the same trigger list; a regex-looking pattern is
	// classified as a regex even without a name.
	if _, _, err := covCli2OpsCLI(t, be, "log", "watch", "events", "--trigger-regex", "disk ?full"); err != nil {
		t.Fatalf("log watch trigger-regex: %v", err)
	}
	if len(be.watchReq.Triggers) != 1 {
		t.Fatalf("trigger-regex triggers = %+v", be.watchReq.Triggers)
	}
	if tr := be.watchReq.Triggers[0]; tr.ID != "trigger" || len(tr.Regex) != 1 || tr.Regex[0] != "disk ?full" || len(tr.Keywords) != 0 {
		t.Fatalf("trigger-regex = %+v", tr)
	}

	// Range arg errors and backend failure.
	if _, _, err := covCli2OpsCLI(t, be, "log", "watch"); err == nil {
		t.Fatalf("log watch without action should fail")
	}
	be.watchErr = errors.New("log watch failed")
	if _, _, err := covCli2OpsCLI(t, be, "log", "watch", "list"); err == nil || !strings.Contains(err.Error(), "log watch failed") {
		t.Fatalf("log watch error = %v", err)
	}
}

func TestCovCli2CaptureCommands(t *testing.T) {
	from := "2026-01-02T03:04:05Z"
	to := "2026-01-02T04:04:05Z"
	summary := &capture.Summary{ID: "cap1", Name: "diag", Events: 3, Bytes: 120}
	be := &covCli2OpsBackend{capResults: map[string]*wire.CaptureResult{
		"list":    {Summaries: []capture.Summary{{ID: "cap1", Name: "diag", Events: 3, Bytes: 120}}},
		"start":   {Capture: &capture.Capture{ID: "cap1", Name: "diag", Purpose: "p", Status: "recording", CreatedAt: time.Now()}},
		"mark":    {Mark: &capture.Mark{ID: "m1", Name: "checkpoint", Detail: "d"}},
		"stop":    {Summary: summary},
		"get":     {Summary: summary},
		"export":  {Export: &capture.ExportResult{Path: "/tmp/cap.zip", Format: "zip", Bytes: 10, SHA256: "abc"}},
		"compare": {Compare: &diagnosis.CompareResult{Summary: diagnosis.CompareSummary{Added: 1}}},
	}}
	out, _, err := covCli2OpsCLI(t, be, "--output", "json", "capture", "list")
	if err != nil || !strings.Contains(out, `"id": "cap1"`) || be.capReqs[0].Action != "list" {
		t.Fatalf("capture list = %q, %v", out, err)
	}
	out, _, err = covCli2OpsCLI(t, be, "--output", "json", "capture", "start", "--name", "diag", "--purpose", "p",
		"--source", "h1:/var/log/syslog", "--source", "local.log", "--from", from, "--to", to, "--task", "t1", "--task", "t2")
	if err != nil || !strings.Contains(out, `"name": "diag"`) {
		t.Fatalf("capture start = %q, %v", out, err)
	}
	req := be.capReqs[len(be.capReqs)-1]
	if req.Action != "start" || req.Name != "diag" || req.Purpose != "p" || len(req.Tasks) != 2 || len(req.Sources) != 2 {
		t.Fatalf("capture start request = %+v", req)
	}
	if req.Sources[0].Node != "h1" || req.Sources[0].Source != "/var/log/syslog" || req.Sources[0].Kind != "auto" {
		t.Fatalf("capture host source = %+v", req.Sources[0])
	}
	if req.Sources[1].Node != "local" || req.Sources[1].Source != "local.log" {
		t.Fatalf("capture local source = %+v", req.Sources[1])
	}
	if req.From == nil || req.From.Format(time.RFC3339) != from || req.To == nil || req.To.Format(time.RFC3339) != to {
		t.Fatalf("capture window = %v .. %v", req.From, req.To)
	}
	if _, _, err := covCli2OpsCLI(t, be, "capture", "start", "--from", "not-a-time"); err == nil {
		t.Fatalf("capture start invalid from should fail")
	}
	if _, _, err := covCli2OpsCLI(t, be, "capture", "start", "--to", "not-a-time"); err == nil {
		t.Fatalf("capture start invalid to should fail")
	}

	out, _, err = covCli2OpsCLI(t, be, "--output", "json", "capture", "mark", "cap1", "--name", "checkpoint", "--detail", "d")
	if err != nil || !strings.Contains(out, `"name": "checkpoint"`) {
		t.Fatalf("capture mark = %q, %v", out, err)
	}
	req = be.capReqs[len(be.capReqs)-1]
	if req.Action != "mark" || req.CaptureID != "cap1" || req.Mark == nil || req.Mark.Name != "checkpoint" || req.Mark.Detail != "d" {
		t.Fatalf("capture mark request = %+v", req)
	}
	out, _, err = covCli2OpsCLI(t, be, "--output", "json", "capture", "stop", "cap1")
	if err != nil || !strings.Contains(out, `"events": 3`) {
		t.Fatalf("capture stop = %q, %v", out, err)
	}
	if req := be.capReqs[len(be.capReqs)-1]; req.Action != "stop" || req.CaptureID != "cap1" {
		t.Fatalf("capture stop request = %+v", req)
	}
	out, _, err = covCli2OpsCLI(t, be, "--output", "text", "capture", "show", "cap1")
	if err != nil || !strings.Contains(out, "cap1") || !strings.Contains(out, "diag") {
		t.Fatalf("capture show text = %q, %v", out, err)
	}
	out, _, err = covCli2OpsCLI(t, be, "--output", "json", "capture", "show", "cap1")
	if err != nil || !strings.Contains(out, `"bytes": 120`) {
		t.Fatalf("capture show json = %q, %v", out, err)
	}
	if req := be.capReqs[len(be.capReqs)-1]; req.Action != "get" || req.CaptureID != "cap1" {
		t.Fatalf("capture show request = %+v", req)
	}

	out, _, err = covCli2OpsCLI(t, be, "--output", "quiet", "capture", "export", "cap1", "--format", "zip", "--out-dir", "/tmp", "--file", "out.zip", "--omit-raw")
	if err != nil || out != "/tmp/cap.zip\n" {
		t.Fatalf("capture export quiet = %q, %v", out, err)
	}
	req = be.capReqs[len(be.capReqs)-1]
	if req.Action != "export" || req.CaptureID != "cap1" || req.Format != "zip" || req.OutDir != "/tmp" || req.FileName != "out.zip" || !req.OmitRaw {
		t.Fatalf("capture export request = %+v", req)
	}
	// Nil export with quiet is silent and successful.
	be.capResults["export"] = &wire.CaptureResult{}
	if out, _, err := covCli2OpsCLI(t, be, "--output", "quiet", "capture", "export", "cap1"); err != nil || out != "" {
		t.Fatalf("capture export nil quiet = %q, %v", out, err)
	}
	be.capResults["export"] = &wire.CaptureResult{Export: &capture.ExportResult{Path: "/tmp/cap.zip", Format: "zip", Bytes: 10, SHA256: "abc"}}
	out, _, err = covCli2OpsCLI(t, be, "--output", "json", "capture", "export", "cap1")
	if err != nil || !strings.Contains(out, `"sha256": "abc"`) {
		t.Fatalf("capture export json = %q, %v", out, err)
	}

	out, _, err = covCli2OpsCLI(t, be, "--output", "json", "capture", "compare", "a1", "b1", "--ignore", "events", "--ignore", "raw")
	if err != nil || !strings.Contains(out, `"summary"`) {
		t.Fatalf("capture compare = %q, %v", out, err)
	}
	req = be.capReqs[len(be.capReqs)-1]
	if req.Action != "compare" || req.CaptureID != "a1" || req.CompareID != "b1" || len(req.IgnoreFields) != 2 || req.IgnoreFields[0] != "events" {
		t.Fatalf("capture compare request = %+v", req)
	}

	// Arity errors.
	for _, args := range [][]string{{"capture", "mark"}, {"capture", "stop"}, {"capture", "show"}, {"capture", "export"}, {"capture", "compare", "a1"}} {
		if _, _, err := covCli2OpsCLI(t, be, args...); err == nil {
			t.Fatalf("%v should fail arity", args)
		}
	}
	be.capErr = errors.New("capture backend down")
	for _, args := range [][]string{{"capture", "list"}, {"capture", "start"}, {"capture", "mark", "c"}, {"capture", "stop", "c"}, {"capture", "show", "c"}, {"capture", "export", "c"}, {"capture", "compare", "a", "b"}} {
		if _, _, err := covCli2OpsCLI(t, be, args...); err == nil || !strings.Contains(err.Error(), "capture backend down") {
			t.Fatalf("%v error = %v", args, err)
		}
	}
}

func TestCovCli2DiagnoseCommand(t *testing.T) {
	t0 := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	be := &covCli2OpsBackend{diagRes: &wire.DiagnoseResult{
		Host: "h1",
		Timeline: &diagnosis.Timeline{Events: []diagnosis.TimelineEvent{
			{Time: t0, Level: "error", Message: "disk full"},
			{Time: t0.Add(time.Second), Level: "warn", Message: "retry"},
		}},
		Correlation: &diagnosis.Correlation{Traces: make([]*diagnosis.Trace, 2), Requests: make([]diagnosis.Group, 1)},
	}}
	out, _, err := covCli2OpsCLI(t, be, "--output", "text", "diagnose", "--host", "h1", "--profile", "prod", "--max-events", "25",
		"--source", "/var/log/a", "--source", "file:/var/log/b", "--probe", "disk")
	if err != nil {
		t.Fatalf("diagnose text: %v", err)
	}
	want := "2026-01-02T03:04:05Z\terror\tdisk full\n2026-01-02T03:04:06Z\twarn\tretry\ncorrelation: 2 traces, 1 request groups\n"
	if out != want {
		t.Fatalf("diagnose text out = %q, want %q", out, want)
	}
	req := be.diagReq
	if req.Host != "h1" || req.Profile != "prod" || req.MaxEvents != 25 || len(req.Sources) != 2 || len(req.Probes) != 1 {
		t.Fatalf("diagnose request = %+v", req)
	}
	if req.Sources[0].Name != "/var/log/a" || req.Sources[0].Kind != "auto" || req.Sources[0].Path != "/var/log/a" {
		t.Fatalf("diagnose auto source = %+v", req.Sources[0])
	}
	if req.Sources[1].Name != "/var/log/b" || req.Sources[1].Kind != "file" || req.Sources[1].Path != "/var/log/b" {
		t.Fatalf("diagnose file source = %+v", req.Sources[1])
	}

	// JSON path renders the full result; timeline without correlation is also accepted.
	be.diagRes = &wire.DiagnoseResult{Host: "h1", Timeline: &diagnosis.Timeline{Events: []diagnosis.TimelineEvent{{Time: t0, Level: "info", Message: "ok"}}}}
	out, _, err = covCli2OpsCLI(t, be, "--output", "text", "diagnose", "--host", "h1")
	if err != nil || out != "2026-01-02T03:04:05Z\tinfo\tok\n" {
		t.Fatalf("diagnose timeline only = %q, %v", out, err)
	}
	be.diagRes = &wire.DiagnoseResult{Host: "h1"}
	out, _, err = covCli2OpsCLI(t, be, "--output", "json", "diagnose", "--host", "h1")
	if err != nil || !strings.Contains(out, `"host": "h1"`) {
		t.Fatalf("diagnose json = %q, %v", out, err)
	}
	if out, _, err := covCli2OpsCLI(t, be, "--output", "text", "diagnose", "--host", "h1"); err != nil || out != "" {
		t.Fatalf("diagnose empty text = %q, %v", out, err)
	}
	if _, _, err := covCli2OpsCLI(t, be, "diagnose"); err == nil || !strings.Contains(err.Error(), "a host is required") {
		t.Fatalf("diagnose missing host = %v", err)
	}
	be.diagErr = errors.New("diagnose failed")
	if _, _, err := covCli2OpsCLI(t, be, "diagnose", "--host", "h1"); err == nil || !strings.Contains(err.Error(), "diagnose failed") {
		t.Fatalf("diagnose error = %v", err)
	}
}

func covCli2SeedAudit(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	auditDir := filepath.Join(dir, "audit")
	lg, err := audit.Open(audit.Options{Dir: auditDir, Redact: func(s string) string { return s }})
	if err != nil {
		t.Fatalf("open audit for seeding: %v", err)
	}
	ctx := context.Background()
	for _, rec := range []audit.Record{
		{Class: audit.ClassOps, Actor: audit.Actor{ClientID: "cl1", ClientKind: "cli"}, Action: "task.exec", Result: "ok", Target: "h1"},
		{Class: audit.ClassSecurity, Actor: audit.Actor{ClientID: "cl2"}, Action: "client.register", Result: "ok"},
	} {
		if err := lg.Log(ctx, rec); err != nil {
			t.Fatalf("seed audit: %v", err)
		}
	}
	if err := lg.Close(); err != nil {
		t.Fatalf("close seeded audit: %v", err)
	}
	return dir
}

func TestCovCli2AuditCommands(t *testing.T) {
	be := &covCli2OpsBackend{}
	// Missing audit directory is reported as not found.
	missing := t.TempDir()
	if _, _, err := covCli2OpsCLI(t, be, "--data-dir", missing, "audit", "verify"); err == nil || !strings.Contains(err.Error(), "audit directory not found") {
		t.Fatalf("audit verify missing dir = %v", err)
	}
	if _, _, err := covCli2OpsCLI(t, be, "--data-dir", missing, "audit", "export"); err == nil || !strings.Contains(err.Error(), "audit directory not found") {
		t.Fatalf("audit export missing dir = %v", err)
	}

	dir := covCli2SeedAudit(t)
	out, _, err := covCli2OpsCLI(t, be, "--data-dir", dir, "--output", "text", "audit", "verify")
	if err != nil || out != "audit chain verified (2 records)\n" {
		t.Fatalf("audit verify text = %q, %v", out, err)
	}
	out, _, err = covCli2OpsCLI(t, be, "--data-dir", dir, "--output", "json", "audit", "verify")
	if err != nil || !strings.Contains(out, `"verified": true`) || !strings.Contains(out, `"records": 2`) {
		t.Fatalf("audit verify json = %q, %v", out, err)
	}

	// Export in each accepted output format.
	for _, tc := range []struct {
		output string
		want   string
	}{{"json", "task.exec"}, {"csv", "task.exec"}, {"markdown", "task.exec"}, {"table", "task.exec"}, {"text", "client.register"}, {"jsonl", "task.exec"}} {
		out, _, err := covCli2OpsCLI(t, be, "--data-dir", dir, "--output", tc.output, "audit", "export")
		if err != nil || !strings.Contains(out, tc.want) {
			t.Fatalf("audit export output=%s out=%q err=%v", tc.output, out, err)
		}
	}
	if _, _, err := covCli2OpsCLI(t, be, "--data-dir", dir, "--output", "quiet", "audit", "export"); err == nil || !strings.Contains(err.Error(), "audit export supports") {
		t.Fatalf("audit export quiet should fail: %v", err)
	}
	// Filters and invalid times.
	out, _, err = covCli2OpsCLI(t, be, "--data-dir", dir, "--output", "json", "audit", "export", "--class", "ops", "--client", "cl1", "--action", "task.exec", "--limit", "1",
		"--since", "2020-01-01T00:00:00Z", "--until", "2030-01-01T00:00:00Z")
	if err != nil || !strings.Contains(out, "task.exec") || strings.Contains(out, "client.register") {
		t.Fatalf("audit export filtered = %q, %v", out, err)
	}
	if _, _, err := covCli2OpsCLI(t, be, "--data-dir", dir, "--output", "json", "audit", "export", "--since", "bad"); err == nil {
		t.Fatalf("audit export invalid since should fail")
	}
	if _, _, err := covCli2OpsCLI(t, be, "--data-dir", dir, "--output", "json", "audit", "export", "--until", "bad"); err == nil {
		t.Fatalf("audit export invalid until should fail")
	}
}

func TestCovCli2EmergencyCommands(t *testing.T) {
	t.Setenv("MSSH_PASSPHRASE", "")
	be := &covCli2OpsBackend{}
	out, _, err := covCli2OpsCLI(t, be, "--output", "json", "emergency", "lock", "--reason", "compromised")
	if err != nil || !strings.Contains(out, `"locked": true`) || be.lockReason != "compromised" {
		t.Fatalf("emergency lock = %q, %v (reason %q)", out, err, be.lockReason)
	}
	if _, _, err := covCli2OpsCLI(t, be, "--output", "json", "emergency", "unlock"); err == nil || !strings.Contains(err.Error(), "passphrase is required") {
		t.Fatalf("emergency unlock without passphrase = %v", err)
	}
	out, _, err = covCli2OpsCLI(t, be, "--output", "json", "emergency", "unlock", "--passphrase", "secret")
	if err != nil || !strings.Contains(out, `"locked": false`) || be.unlockPass != "secret" {
		t.Fatalf("emergency unlock flag = %q, %v (pass %q)", out, err, be.unlockPass)
	}
	t.Setenv("MSSH_PASSPHRASE", "env-secret")
	out, _, err = covCli2OpsCLI(t, be, "--output", "json", "emergency", "unlock")
	if err != nil || !strings.Contains(out, `"locked": false`) || be.unlockPass != "env-secret" {
		t.Fatalf("emergency unlock env = %q, %v (pass %q)", out, err, be.unlockPass)
	}
	out, _, err = covCli2OpsCLI(t, be, "--output", "json", "emergency", "stop")
	if err != nil || !strings.Contains(out, `"stopped": true`) || len(be.rawCalls) != 1 || be.rawCalls[0] != "daemon.stop" {
		t.Fatalf("emergency stop = %q, %v (calls %v)", out, err, be.rawCalls)
	}

	be.lockErr = errors.New("vault backend down")
	if _, _, err := covCli2OpsCLI(t, be, "emergency", "lock"); err == nil || !strings.Contains(err.Error(), "vault backend down") {
		t.Fatalf("emergency lock error = %v", err)
	}
	if _, _, err := covCli2OpsCLI(t, be, "emergency", "unlock", "--passphrase", "x"); err == nil || !strings.Contains(err.Error(), "vault backend down") {
		t.Fatalf("emergency unlock error = %v", err)
	}
	if _, _, err := covCli2OpsCLI(t, be, "emergency", "stop"); err == nil || !strings.Contains(err.Error(), "vault backend down") {
		t.Fatalf("emergency stop error = %v", err)
	}

	// A backend without raw support cannot stop the daemon.
	plain := struct{ wire.Backend }{}
	if _, _, err := covCli2OpsCLI(t, plain, "emergency", "stop"); err == nil || !strings.Contains(err.Error(), "daemon connection") {
		t.Fatalf("emergency stop without rawCaller = %v", err)
	}
}
