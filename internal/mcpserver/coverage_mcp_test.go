package mcpserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mssh/internal/capture"
	"mssh/internal/diagnosis"
	"mssh/internal/logsource"
	"mssh/internal/mcpserver"
	"mssh/internal/wire"
)

// covDiagBackend wraps fakeBackend with the diagnostics-side backend methods
// that fakeBackend intentionally omits, recording every request.
type covDiagBackend struct {
	*fakeBackend
	logQueryReq wire.LogQueryRequest
	logQueryRes *wire.LogQueryResult
	logQueryErr error

	logWatchReq wire.LogWatchRequest
	logWatchRes *wire.LogWatchResult
	logWatchErr error

	captureReq wire.CaptureRequest
	captureRes *wire.CaptureResult
	captureErr error

	diagnoseReq wire.DiagnoseRequest
	diagnoseRes *wire.DiagnoseResult
	diagnoseErr error
}

func (b *covDiagBackend) LogQuery(_ context.Context, req wire.LogQueryRequest) (*wire.LogQueryResult, error) {
	b.logQueryReq = req
	return b.logQueryRes, b.logQueryErr
}

func (b *covDiagBackend) LogWatch(_ context.Context, req wire.LogWatchRequest) (*wire.LogWatchResult, error) {
	b.logWatchReq = req
	return b.logWatchRes, b.logWatchErr
}

func (b *covDiagBackend) Capture(_ context.Context, req wire.CaptureRequest) (*wire.CaptureResult, error) {
	b.captureReq = req
	return b.captureRes, b.captureErr
}

func (b *covDiagBackend) Diagnose(_ context.Context, req wire.DiagnoseRequest) (*wire.DiagnoseResult, error) {
	b.diagnoseReq = req
	return b.diagnoseRes, b.diagnoseErr
}

func startCovServer(t *testing.T, preset string, b wire.Backend) (*mcpserver.Server, *mcp.ClientSession) {
	t.Helper()
	srv, err := mcpserver.New(mcpserver.Options{Backend: b, Preset: preset, Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ct, st := mcp.NewInMemoryTransports()
	if _, err := srv.SDKServer().Connect(t.Context(), st, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "cov-client", Version: "1"}, nil)
	cs, err := client.Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() {
		_ = cs.Close()
		srv.Close()
	})
	return srv, cs
}

func callCovTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) mcpserver.Result {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: json.RawMessage(raw)})
	if err != nil {
		t.Fatalf("CallTool %s: %v", name, err)
	}
	if res.StructuredContent == nil {
		t.Fatalf("CallTool %s: no structured content", name)
	}
	b, _ := json.Marshal(res.StructuredContent)
	var r mcpserver.Result
	if err := json.Unmarshal(b, &r); err != nil {
		t.Fatalf("decode result: %v (%s)", err, b)
	}
	return r
}

func TestCoverageLogToolActions(t *testing.T) {
	f := &covDiagBackend{fakeBackend: &fakeBackend{status: wire.DaemonStatus{Version: "1.0.0", Mode: "operations"}}}
	srv, cs := startCovServer(t, "debug", f)
	if srv.Logger() == nil {
		t.Fatal("Logger() returned nil")
	}

	// query maps every query field and summarises the result in meta.
	f.logQueryRes = &wire.LogQueryResult{
		Host:       "node",
		Sources:    []string{"app"},
		Events:     []logsource.Event{{ID: "e1", StartLine: 1, EndLine: 1, Raw: "boom", Level: "error"}},
		Truncated:  true,
		HasMore:    true,
		NextCursor: 4,
	}
	r := callCovTool(t, cs, "mssh_log", map[string]any{
		"action":     "query",
		"host":       "node",
		"profile":    "prod",
		"max_events": 5,
		"mode":       "line",
		"context":    1,
		"before":     1,
		"after":      2,
		"page_size":  2,
		"cursor":     3,
		"max_bytes":  100,
		"filter":     map[string]any{"keywords": []string{"boom"}, "levels": []string{"error"}},
		"sources":    []map[string]any{{"name": "app", "kind": "file", "path": "/var/log/app.log"}},
	})
	if !r.OK {
		t.Fatalf("query failed: %+v", r)
	}
	req := f.logQueryReq
	if req.Host != "node" || req.Profile != "prod" || req.MaxEvents != 5 || req.Mode != "line" ||
		req.Context != 1 || req.Before != 1 || req.After != 2 || req.PageSize != 2 ||
		req.Cursor != 3 || req.MaxBytes != 100 {
		t.Fatalf("query request not mapped: %+v", req)
	}
	if len(req.Filter.Keywords) != 1 || req.Filter.Keywords[0] != "boom" || len(req.Sources) != 1 || req.Sources[0].Name != "app" {
		t.Fatalf("query filter/sources not mapped: %+v", req)
	}
	if len(r.Data) == 0 {
		t.Fatal("query result data missing")
	}
	var decoded wire.LogQueryResult
	if err := json.Unmarshal(r.Data, &decoded); err != nil || len(decoded.Events) != 1 || decoded.NextCursor != 4 {
		t.Fatalf("query data = %+v, %v", decoded, err)
	}
	if r.Meta["events"] != float64(1) || r.Meta["truncated"] != true || r.Meta["has_more"] != true || r.Meta["next_cursor"] != float64(4) {
		t.Fatalf("query meta = %+v", r.Meta)
	}

	// Backend errors are surfaced.
	f.logQueryErr = errors.New("query failed")
	r = callCovTool(t, cs, "mssh_log", map[string]any{"action": "query", "host": "node"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "query failed") {
		t.Fatalf("query error result = %+v", r)
	}
	f.logQueryErr = nil

	// "watch" is translated to the daemon's "start" action.
	f.logWatchRes = &wire.LogWatchResult{Watch: &wire.LogWatchInfo{WatchID: "w-1", Name: "live"}}
	r = callCovTool(t, cs, "mssh_log", map[string]any{
		"action":                "watch",
		"watch_id":              "w-1",
		"host":                  "node",
		"profile":               "prod",
		"poll_interval_seconds": 2,
		"max_events":            10,
		"triggers":              []map[string]any{{"id": "err", "keywords": []string{"ERROR"}}},
	})
	if !r.OK {
		t.Fatalf("watch failed: %+v", r)
	}
	if f.logWatchReq.Action != "start" || f.logWatchReq.Watch != "w-1" || f.logWatchReq.Host != "node" ||
		f.logWatchReq.PollIntervalSeconds != 2 || f.logWatchReq.MaxEvents != 10 || len(f.logWatchReq.Triggers) != 1 {
		t.Fatalf("watch request = %+v", f.logWatchReq)
	}
	if r.Meta["action"] != "watch" {
		t.Fatalf("watch meta = %+v", r.Meta)
	}

	// events without a watch id is rejected before reaching the backend.
	r = callCovTool(t, cs, "mssh_log", map[string]any{"action": "events"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "watch_id is required") {
		t.Fatalf("events without watch_id = %+v", r)
	}

	// events passes through with cursor and limit.
	r = callCovTool(t, cs, "mssh_log", map[string]any{"action": "events", "watch_id": "w-1", "since_seq": 7, "limit": 2})
	if !r.OK || f.logWatchReq.Action != "events" || f.logWatchReq.Watch != "w-1" || f.logWatchReq.SinceSeq != 7 || f.logWatchReq.Limit != 2 {
		t.Fatalf("events request = %+v, result = %+v", f.logWatchReq, r)
	}

	// Other watch lifecycle actions pass through unchanged.
	r = callCovTool(t, cs, "mssh_log", map[string]any{"action": "stop", "watch_id": "w-1"})
	if !r.OK || f.logWatchReq.Action != "stop" || f.logWatchReq.Watch != "w-1" || r.Meta["action"] != "stop" {
		t.Fatalf("stop request = %+v, result = %+v", f.logWatchReq, r)
	}

	// Unknown actions are rejected.
	r = callCovTool(t, cs, "mssh_log", map[string]any{"action": "bogus"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "unknown log action bogus") {
		t.Fatalf("invalid action result = %+v", r)
	}

	// Backend errors from watch actions are surfaced.
	f.logWatchErr = errors.New("watch failed")
	r = callCovTool(t, cs, "mssh_log", map[string]any{"action": "stats", "watch_id": "w-1"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "watch failed") {
		t.Fatalf("watch error result = %+v", r)
	}
}

func TestCoverageCaptureToolActions(t *testing.T) {
	f := &covDiagBackend{fakeBackend: &fakeBackend{status: wire.DaemonStatus{Version: "1.0.0", Mode: "operations"}}}
	_, cs := startCovServer(t, "debug", f)

	f.captureRes = &wire.CaptureResult{Capture: &capture.Capture{ID: "c-1"}}
	r := callCovTool(t, cs, "mssh_capture", map[string]any{
		"action":        "start",
		"capture_id":    "c-1",
		"name":          "incident",
		"purpose":       "why",
		"format":        "zip",
		"out_dir":       "/tmp/out",
		"file_name":     "bundle.zip",
		"omit_raw":      true,
		"ignore_fields": []string{"pid"},
		"sources":       []map[string]any{{"node": "node", "source": "app", "kind": "file", "timezone": "UTC"}},
	})
	if !r.OK {
		t.Fatalf("capture failed: %+v", r)
	}
	req := f.captureReq
	if req.Action != "start" || req.CaptureID != "c-1" || req.Name != "incident" || req.Purpose != "why" ||
		req.Format != "zip" || req.OutDir != "/tmp/out" || req.FileName != "bundle.zip" || !req.OmitRaw {
		t.Fatalf("capture request not mapped: %+v", req)
	}
	if len(req.IgnoreFields) != 1 || req.IgnoreFields[0] != "pid" {
		t.Fatalf("ignore fields = %+v", req.IgnoreFields)
	}
	if len(req.Sources) != 1 || req.Sources[0] != (capture.SourceInfo{Node: "node", Source: "app", Kind: "file", Timezone: "UTC"}) {
		t.Fatalf("capture sources = %+v", req.Sources)
	}
	if r.Meta["action"] != "start" {
		t.Fatalf("capture meta = %+v", r.Meta)
	}

	r = callCovTool(t, cs, "mssh_capture", map[string]any{"action": "bogus"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "unknown capture action bogus") {
		t.Fatalf("invalid capture action = %+v", r)
	}

	f.captureErr = errors.New("capture failed")
	r = callCovTool(t, cs, "mssh_capture", map[string]any{"action": "list"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "capture failed") {
		t.Fatalf("capture error result = %+v", r)
	}
}

func TestCoverageDiagnoseToolMapping(t *testing.T) {
	f := &covDiagBackend{fakeBackend: &fakeBackend{status: wire.DaemonStatus{Version: "1.0.0", Mode: "operations"}}}
	_, cs := startCovServer(t, "diagnosis", f)

	f.diagnoseRes = &wire.DiagnoseResult{
		Host:    "node",
		Sources: []string{"app", "sys"},
		Timeline: &diagnosis.Timeline{Events: []diagnosis.TimelineEvent{
			{Node: "node", Source: "app"},
			{Node: "node", Source: "sys"},
		}},
	}
	r := callCovTool(t, cs, "mssh_diagnose", map[string]any{
		"host":         "node",
		"profile":      "prod",
		"sources":      []map[string]any{{"name": "app", "kind": "file", "path": "/var/log/app.log"}},
		"probes":       []string{"os", "disk"},
		"filter":       map[string]any{"keywords": []string{"boom"}},
		"max_events":   3,
		"skip_inspect": true,
		"skip_logs":    true,
		"grouped":      true,
	})
	if !r.OK {
		t.Fatalf("diagnose failed: %+v", r)
	}
	req := f.diagnoseReq
	if req.Host != "node" || req.Profile != "prod" || req.MaxEvents != 3 || !req.SkipInspect || !req.SkipLogs || !req.Grouped {
		t.Fatalf("diagnose request not mapped: %+v", req)
	}
	if len(req.Probes) != 2 || len(req.Sources) != 1 || len(req.Filter.Keywords) != 1 || req.Filter.Keywords[0] != "boom" {
		t.Fatalf("diagnose probes/sources/filter = %+v", req)
	}
	if r.Meta["host"] != "node" || r.Meta["timeline_events"] != float64(2) {
		t.Fatalf("diagnose meta = %+v", r.Meta)
	}
	if _, ok := r.Meta["sources"]; !ok {
		t.Fatalf("diagnose meta missing sources: %+v", r.Meta)
	}

	// A nil timeline omits timeline-specific meta.
	f.diagnoseRes = &wire.DiagnoseResult{Host: "other"}
	r = callCovTool(t, cs, "mssh_diagnose", map[string]any{"host": "other"})
	if !r.OK {
		t.Fatalf("diagnose without timeline failed: %+v", r)
	}
	if r.Meta["host"] != "other" {
		t.Fatalf("diagnose meta host = %+v", r.Meta)
	}
	if _, ok := r.Meta["timeline_events"]; ok {
		t.Fatalf("nil timeline produced timeline meta: %+v", r.Meta)
	}

	f.diagnoseErr = errors.New("diagnose failed")
	r = callCovTool(t, cs, "mssh_diagnose", map[string]any{"host": "node"})
	if r.OK || r.Error == nil || !strings.Contains(r.Error.Message, "diagnose failed") {
		t.Fatalf("diagnose error result = %+v", r)
	}
}
