package capture

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/diagnosis"
	"mssh/internal/logsource"
	"mssh/internal/logwatch"
	"mssh/internal/simulator"
)

// TestReplayFlowCaptureRedactsAndCorrelates drives the Q71/Q72 chain end to
// end: the isolated simulator emits correlated multi-node logs, the real
// parser and timeline builder normalise them, correlation links the trace,
// and an exported capture bundle carries the evidence without secrets.
func TestReplayFlowCaptureRedactsAndCorrelates(t *testing.T) {
	ctx := context.Background()
	fixed := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	sc, err := simulator.Builtin("order-service")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	product, err := simulator.Materialize(dir, *sc, simulator.Options{Now: func() time.Time { return fixed }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := product.Request(ctx, simulator.Request{Method: "POST", Path: "/orders", Count: 2}); err != nil {
		t.Fatal(err)
	}
	fail, err := product.Request(ctx, simulator.Request{Path: "/orders/fail"})
	if err != nil {
		t.Fatal(err)
	}
	if len(fail) != 1 || fail[0].Status != 500 {
		t.Fatalf("failure response = %+v", fail)
	}
	traceID := fail[0].TraceID
	if traceID == "" {
		t.Fatal("failure response has no trace id")
	}

	groups := map[string]*diagnosis.NodeEvents{}
	for _, rel := range product.Logs() {
		node := filepath.Dir(rel)
		source := strings.TrimSuffix(filepath.Base(rel), ".log")
		raw, err := os.ReadFile(filepath.Join(product.Dir(), rel))
		if err != nil {
			t.Fatal(err)
		}
		events, err := logsource.Parse(strings.NewReader(string(raw)), logsource.ParseOptions{Source: source})
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		for i := range events {
			if events[i].Source == "" {
				events[i].Source = source
			}
		}
		g := groups[node]
		if g == nil {
			g = &diagnosis.NodeEvents{Node: node, ObservedAt: fixed}
			groups[node] = g
		}
		g.Events = append(g.Events, events...)
	}
	if len(groups) < 2 {
		t.Fatalf("expected multi-node logs, got nodes %v", len(groups))
	}
	var all []diagnosis.NodeEvents
	for _, g := range groups {
		all = append(all, *g)
	}
	timeline := diagnosis.BuildTimeline(all, diagnosis.TimelineOptions{})
	if len(timeline.Events) == 0 {
		t.Fatal("timeline is empty")
	}
	correlation := diagnosis.Correlate(timeline.Events, diagnosis.DefaultTraceFields())
	foundTrace := false
	for _, tr := range correlation.Traces {
		if tr.TraceID == traceID {
			foundTrace = true
			if tr.SpanCount < 2 {
				t.Fatalf("trace %s spans = %d, want cross-node evidence", traceID, tr.SpanCount)
			}
		}
	}
	if !foundTrace {
		t.Fatalf("correlation did not link trace %s: %+v", traceID, correlation.Traces)
	}

	out := filepath.Join(dir, "bundles")
	manager, err := NewManager(Options{DataDir: dir, BundlesDir: out, Now: func() time.Time { return fixed }})
	if err != nil {
		t.Fatal(err)
	}
	c, err := manager.Start(StartOptions{Name: "replay-incident", Purpose: "verify capture redaction", Sources: []SourceInfo{{Node: "web-1", Source: "access"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AddEvents(c.ID, timeline.Events); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AddGap(c.ID, logwatch.Gap{Seq: 1, Source: "app", Kind: "rotation", Detail: "log rotated during capture"}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AddMark(c.ID, Mark{Name: "deployed", Detail: "release marker"}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Stop(c.ID); err != nil {
		t.Fatal(err)
	}
	res, err := manager.Export(ctx, c.ID, ExportOptions{Format: "zip"})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Manifest.Redacted || len(res.Manifest.Gaps) != 1 {
		t.Fatalf("manifest = %+v", res.Manifest)
	}
	data, err := os.ReadFile(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	secret := sc.Secrets["db_password"]
	if secret == "" {
		t.Fatal("scenario has no sentinel secret")
	}
	if strings.Contains(string(data), secret) {
		t.Fatal("exported bundle leaked the scenario secret")
	}
	files := readZip(t, data)
	if !strings.Contains(string(files["timeline.jsonl"]), traceID) {
		t.Fatal("bundle timeline lacks the correlated request trace")
	}
	if !strings.Contains(string(files["analysis.json"]), traceID) {
		t.Fatal("bundle analysis lacks the correlated request trace")
	}
}
