package diagnosis

import (
	"strings"
	"testing"
	"time"

	"mssh/internal/logsource"
)

func ts(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return &t
}

func logEvent(msg string, at *time.Time, fields map[string]any) logsource.Event {
	return logsource.Event{
		ID:             "e-" + msg,
		Source:         "app",
		File:           "/var/log/app.log",
		StartLine:      10,
		EndLine:        12,
		Time:           at,
		TimeConfidence: logsource.TimeExplicit,
		Level:          "error",
		Message:        msg,
		Raw:            msg,
		Fields:         fields,
	}
}

func TestBuildTimelineMergesByNormalizedTimeAndAnnotatesClock(t *testing.T) {
	base := ts("2026-03-01T10:00:00Z")
	nodeA := NodeEvents{Node: "web-1", Timezone: "UTC", Events: []logsource.Event{
		logEvent("a-late", ts("2026-03-01T10:00:05Z"), nil),
	}}
	nodeB := NodeEvents{Node: "web-2", Timezone: "Asia/Shanghai", ClockOffset: 3 * time.Second, ObservedAt: base.Add(time.Minute), Events: []logsource.Event{
		logEvent("b-first", ts("2026-03-01T18:00:03+08:00"), nil),
		logEvent("b-untimed", nil, nil),
	}}
	tl := BuildTimeline([]NodeEvents{nodeA, nodeB}, TimelineOptions{SkewTolerance: 1 * time.Second})
	if len(tl.Events) != 3 {
		t.Fatalf("events = %d", len(tl.Events))
	}
	// b-first at 10:00:03 minus 3s offset = 10:00:00Z, before a-late.
	if tl.Events[0].Message != "b-first" || !tl.Events[0].ClockSkew {
		t.Fatalf("first = %+v", tl.Events[0])
	}
	if tl.Events[0].Position != "/var/log/app.log:10-12" {
		t.Fatalf("position = %q", tl.Events[0].Position)
	}
	if tl.Events[0].Timezone != "Asia/Shanghai" {
		t.Fatalf("timezone = %q", tl.Events[0].Timezone)
	}
	// untimed event uses observation time 10:01:00Z and is last
	last := tl.Events[2]
	if last.Message != "b-untimed" || last.HasTime || !last.Time.Equal(base.Add(time.Minute)) {
		t.Fatalf("untimed = %+v", last)
	}
	if len(tl.Nodes) != 2 || !tl.Nodes[1].ClockSkew {
		t.Fatalf("nodes = %+v", tl.Nodes)
	}
	if len(tl.Notes) < 2 {
		t.Fatalf("notes = %v", tl.Notes)
	}
	// grouped mode keeps node blocks contiguous
	grouped := BuildTimeline([]NodeEvents{nodeB, nodeA}, TimelineOptions{Grouped: true})
	if grouped.Events[0].Node != "web-1" || grouped.Events[1].Node != "web-2" || grouped.Events[2].Node != "web-2" {
		t.Fatalf("grouped order = %+v", grouped.Events)
	}
}

func TestCorrelateBuildsTreesOnlyWithEvidence(t *testing.T) {
	fields := DefaultTraceFields()
	events := []TimelineEvent{
		{Node: "web-1", Time: *ts("2026-03-01T10:00:00Z"), Level: "info", Message: "GET /orders", Raw: `{"trace_id":"t1","span_id":"root","request_id":"r1"}`,
			Fields: map[string]string{"trace_id": "t1", "span_id": "root", "request_id": "r1", "order_id": "o-7"}},
		{Node: "db-1", Time: *ts("2026-03-01T10:00:01Z"), Level: "info", Message: "SELECT", Raw: `{"trace_id":"t1","span_id":"child","parent_span_id":"root"}`,
			Fields: map[string]string{"trace_id": "t1", "span_id": "child", "parent_span_id": "root"}},
		{Node: "api-1", Time: *ts("2026-03-01T10:00:02Z"), Level: "error", Message: "timeout", Raw: `{"trace_id":"t1","span_id":"orphan","parent_span_id":"ghost"}`,
			Fields: map[string]string{"trace_id": "t1", "span_id": "orphan", "parent_span_id": "ghost"}},
		{Node: "web-1", Time: *ts("2026-03-01T10:00:03Z"), Level: "info", Message: "cache miss",
			Raw: `op=select trace_id=t1 span_id=cache parent_span_id=root request_id=r1`},
		{Node: "web-1", Time: *ts("2026-03-01T10:00:04Z"), Level: "info", Message: "unrelated", Raw: "no identifiers here"},
		{Node: "worker", Time: *ts("2026-03-01T10:00:05Z"), Level: "info", Message: "job", Raw: "job done order_id=o-7"},
	}
	c := Correlate(events, fields)
	if len(c.Traces) != 1 {
		t.Fatalf("traces = %d", len(c.Traces))
	}
	tr := c.Traces[0]
	if tr.TraceID != "t1" || tr.SpanCount != 4 || tr.Completeness != "partial" {
		t.Fatalf("trace = %+v", tr)
	}
	if len(tr.Roots) != 2 {
		t.Fatalf("roots = %d", len(tr.Roots))
	}
	var root, orphan *SpanNode
	for _, r := range tr.Roots {
		switch r.SpanID {
		case "root":
			root = r
		case "orphan":
			orphan = r
		}
	}
	if root == nil || orphan == nil {
		t.Fatalf("missing roots: %+v", tr.Roots)
	}
	if len(root.Children) != 2 {
		t.Fatalf("root children = %d", len(root.Children))
	}
	for _, ch := range root.Children {
		if ch.SpanID == "orphan" {
			t.Fatal("orphan attached without parent evidence")
		}
	}
	if len(orphan.Flags) == 0 || !strings.Contains(tr.Flags[0], "parent") {
		t.Fatalf("orphan flags = %v / trace flags = %v", orphan.Flags, tr.Flags)
	}
	if root.Duration != 0 || root.Name != "GET /orders" {
		t.Fatalf("root = %+v", root)
	}
	if len(tr.Evidence) != 2 {
		t.Fatalf("evidence = %+v", tr.Evidence)
	}
	// request correlation contains r1 and links trace; business order ID spans nodes
	if len(c.Requests) != 1 || c.Requests[0].ID != "r1" || len(c.Requests[0].Events) != 2 {
		t.Fatalf("requests = %+v", c.Requests)
	}
	if len(c.Business) != 1 || c.Business[0].ID != "o-7" || len(c.Business[0].Nodes) != 2 {
		t.Fatalf("business = %+v", c.Business)
	}
	if len(c.Unlinked) != 1 || c.Unlinked[0].Message != "unrelated" {
		t.Fatalf("unlinked = %+v", c.Unlinked)
	}
	// A child referencing a parent in another trace must not attach.
	cross := Correlate([]TimelineEvent{
		{Fields: map[string]string{"trace_id": "t2", "span_id": "a"}, Message: "a"},
		{Fields: map[string]string{"trace_id": "t3", "span_id": "b", "parent_span_id": "a"}, Message: "b"},
	}, fields)
	if len(cross.Traces) != 2 || len(cross.Traces[0].Roots) != 1 || len(cross.Traces[1].Roots) != 1 {
		t.Fatalf("cross trace attached: %+v", cross.Traces)
	}
}

func TestClusterAnomaliesNormalizesAndReportsStats(t *testing.T) {
	events := []TimelineEvent{
		{Node: "web-1", Source: "app", File: "/var/log/app.log", StartLine: 10, Time: *ts("2026-03-01T10:00:00Z"), Level: "error", Message: "request 550e8400-e29b-41d4-a716-446655440000 failed for 10.0.0.1:8080 after 123ms", Raw: "raw-1"},
		{Node: "web-2", Source: "app", Time: *ts("2026-03-01T10:00:05Z"), Level: "error", Message: "request 550e8400-e29b-41d4-a716-446655440001 failed for 10.0.0.2:8080 after 456ms", Raw: "raw-2"},
		{Node: "web-1", Source: "app", Time: *ts("2026-03-01T10:00:06Z"), Level: "warn", Message: "retry scheduled"},
		{Node: "web-1", Source: "app", Time: *ts("2026-03-01T10:00:07Z"), Level: "info", Message: "ignored info"},
	}
	clusters := ClusterAnomalies(events, ClusterOptions{MaxSamples: 1})
	if len(clusters) != 2 {
		t.Fatalf("clusters = %+v", clusters)
	}
	c := clusters[0]
	if c.Count != 2 || c.Level != "error" {
		t.Fatalf("cluster = %+v", c)
	}
	if strings.Contains(c.Template, "550e8400") || !strings.Contains(c.Template, "<uuid>") || !strings.Contains(c.Template, "<ip>") || !strings.Contains(c.Template, "<n>") {
		t.Fatalf("template = %q", c.Template)
	}
	if len(c.Nodes) != 2 || c.First.After(c.Last) || len(c.Samples) != 1 || c.Samples[0].Line != 10 {
		t.Fatalf("stats = %+v", c)
	}
	// IgnoreFields excludes volatile fields from the template.
	withFields := []TimelineEvent{
		{Node: "n1", Level: "error", Time: *ts("2026-03-01T10:00:00Z"), Message: "boom", Fields: map[string]string{"pid": "1", "code": "E1"}},
		{Node: "n1", Level: "error", Time: *ts("2026-03-01T10:00:01Z"), Message: "boom", Fields: map[string]string{"pid": "2", "code": "E1"}},
	}
	cs := ClusterAnomalies(withFields, ClusterOptions{IgnoreFields: []string{"pid"}})
	if len(cs) != 1 || cs[0].Count != 2 {
		t.Fatalf("fields cluster = %+v", cs)
	}
	// Levels filter: all levels accepted with "*".
	if all := ClusterAnomalies(events, ClusterOptions{Levels: []string{"*"}}); len(all) != 3 {
		t.Fatalf("all levels = %+v", all)
	}
}

func TestComparePeriodsIgnoresDynamicValues(t *testing.T) {
	a := []TimelineEvent{
		{Node: "web-1", Time: *ts("2026-03-01T10:00:00Z"), Level: "error", Message: "request 1 failed after 10ms", Fields: map[string]string{"pid": "100", "code": "E1"}, Raw: "a1"},
		{Node: "web-1", Time: *ts("2026-03-01T10:00:01Z"), Level: "error", Message: "request 2 failed after 20ms", Fields: map[string]string{"pid": "101", "code": "E1"}, Raw: "a2"},
		{Node: "web-1", Time: *ts("2026-03-01T10:00:02Z"), Level: "info", Message: "only in A", Raw: "a3"},
		{Node: "web-1", Time: *ts("2026-03-01T09:59:00Z"), Level: "error", Message: "outside window", Raw: "a4"},
	}
	b := []TimelineEvent{
		{Node: "web-2", Time: *ts("2026-03-01T11:00:00Z"), Level: "error", Message: "request 9 failed after 99ms", Fields: map[string]string{"pid": "900", "code": "E1"}, Raw: "b1"},
		{Node: "web-2", Time: *ts("2026-03-01T11:00:01Z"), Level: "info", Message: "new in B 1", Raw: "b2"},
		{Node: "web-2", Time: *ts("2026-03-01T11:00:02Z"), Level: "info", Message: "new in B 2", Raw: "b3"},
	}
	opts := CompareOptions{
		A:             Span{Label: "before", From: *ts("2026-03-01T10:00:00Z"), To: *ts("2026-03-01T10:00:10Z")},
		B:             Span{Label: "after", From: *ts("2026-03-01T11:00:00Z"), To: *ts("2026-03-01T11:00:10Z")},
		IgnoreDynamic: true,
		IgnoreFields:  []string{"pid"},
	}
	res := Compare(a, b, opts)
	if res.Summary.EventsA != 3 || res.Summary.EventsB != 3 {
		t.Fatalf("summary = %+v", res.Summary)
	}
	byStatus := map[string][]Diff{}
	for _, d := range res.Diffs {
		byStatus[d.Status] = append(byStatus[d.Status], d)
	}
	if len(byStatus["decreased"]) != 1 || byStatus["decreased"][0].CountA != 2 || byStatus["decreased"][0].CountB != 1 {
		t.Fatalf("decreased = %+v", byStatus["decreased"])
	}
	if len(byStatus["removed"]) != 1 || len(byStatus["added"]) != 1 {
		t.Fatalf("diffs = %+v", res.Diffs)
	}
	removed := byStatus["removed"][0]
	if removed.CountA != 1 || removed.CountB != 0 || len(removed.SamplesA) == 0 {
		t.Fatalf("removed = %+v", removed)
	}
	if res.Summary.Removed != 1 || res.Summary.Added != 1 || res.Summary.Decreased != 1 {
		t.Fatalf("summary = %+v", res.Summary)
	}
	// Ignoring a field is honored only when listed: pid diffs would otherwise split.
	res2 := Compare(a, b, CompareOptions{A: opts.A, B: opts.B, IgnoreDynamic: true})
	foundSplit := false
	for _, d := range res2.Diffs {
		if strings.Contains(d.Template, "pid=") {
			foundSplit = true
		}
	}
	if !foundSplit {
		t.Fatalf("pid field not included when not ignored: %+v", res2.Diffs)
	}
}
