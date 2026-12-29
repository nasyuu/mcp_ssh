// Package diagnosis aggregates read-only evidence: it merges multi-node
// timelines with clock annotations, correlates Trace/Span/Request/Session and
// business IDs only through explicit evidence, clusters anomalies and compares
// datasets (Q69–Q72).
//
// Everything in this package is read-only: it never executes commands, never
// grants authorization and never writes to a target.
package diagnosis

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"mssh/internal/logsource"
)

// TimelineEvent is one log event placed on a normalized timeline.
type TimelineEvent struct {
	ID             string            `json:"id,omitempty"`
	Node           string            `json:"node"`
	Source         string            `json:"source,omitempty"`
	File           string            `json:"file,omitempty"`
	StartLine      int               `json:"start_line,omitempty"`
	EndLine        int               `json:"end_line,omitempty"`
	Position       string            `json:"position,omitempty"`
	Time           time.Time         `json:"time"`
	NodeTime       time.Time         `json:"node_time"`
	HasTime        bool              `json:"has_time"`
	TimeConfidence string            `json:"time_confidence,omitempty"`
	Timezone       string            `json:"timezone,omitempty"`
	ClockOffset    time.Duration     `json:"clock_offset"`
	ClockSkew      bool              `json:"clock_skew,omitempty"`
	ObservedAt     time.Time         `json:"observed_at,omitempty"`
	Level          string            `json:"level,omitempty"`
	Message        string            `json:"message,omitempty"`
	Raw            string            `json:"raw"`
	Fields         map[string]string `json:"fields,omitempty"`
}

// NodeEvents groups the events read from one node (and optionally one source).
type NodeEvents struct {
	Node        string
	Source      string
	Events      []logsource.Event
	ObservedAt  time.Time
	ClockOffset time.Duration // node clock minus reference clock
	Timezone    string
}

// TimelineOptions controls multi-node merging (Q69).
type TimelineOptions struct {
	// Grouped keeps the timeline grouped per node instead of interleaving.
	Grouped bool
	// SkewTolerance marks a node as skewed when |offset| exceeds it.
	// Zero uses two seconds.
	SkewTolerance time.Duration
	// AssumedLocation labels events whose timestamp confidence is assumed but
	// carry no source timezone.
	AssumedLocation string
}

// NodeTimeline is the per-node view of a merged timeline.
type NodeTimeline struct {
	Node        string          `json:"node"`
	Timezone    string          `json:"timezone,omitempty"`
	ClockOffset time.Duration   `json:"clock_offset"`
	ClockSkew   bool            `json:"clock_skew,omitempty"`
	ObservedAt  time.Time       `json:"observed_at,omitempty"`
	Events      []TimelineEvent `json:"events"`
	First       time.Time       `json:"first"`
	Last        time.Time       `json:"last"`
	Untimed     int             `json:"untimed"`
}

// Timeline is the merged result.
type Timeline struct {
	Events  []TimelineEvent `json:"events"`
	Nodes   []NodeTimeline  `json:"nodes"`
	Notes   []string        `json:"notes,omitempty"`
	Grouped bool            `json:"grouped"`
}

// EventToTimeline converts one log event with clock and source annotations.
func EventToTimeline(node, source string, e logsource.Event, offset time.Duration, timezone string, observed time.Time, skew bool) TimelineEvent {
	t := TimelineEvent{
		ID:             e.ID,
		Node:           node,
		Source:         firstNonEmpty(e.Source, source),
		File:           e.File,
		StartLine:      e.StartLine,
		EndLine:        e.EndLine,
		TimeConfidence: string(e.TimeConfidence),
		Timezone:       timezone,
		ClockOffset:    offset,
		ClockSkew:      skew,
		ObservedAt:     observed,
		Level:          e.Level,
		Message:        e.Message,
		Raw:            e.Raw,
		Fields:         stringFields(e.Fields),
	}
	if e.StartLine > 0 {
		pos := e.File
		if pos == "" {
			pos = t.Source
		}
		pos += ":" + itoa(e.StartLine)
		if e.EndLine > 0 && e.EndLine != e.StartLine {
			pos += "-" + itoa(e.EndLine)
		}
		t.Position = pos
	}
	if e.Time != nil {
		t.HasTime = true
		t.NodeTime = *e.Time
		t.Time = e.Time.Add(-offset)
	}
	return t
}

// BuildTimeline merges node event groups in deterministic order (Q69).
func BuildTimeline(groups []NodeEvents, opts TimelineOptions) *Timeline {
	if opts.SkewTolerance <= 0 {
		opts.SkewTolerance = 2 * time.Second
	}
	tl := &Timeline{Grouped: opts.Grouped}
	var nodes []NodeTimeline
	for _, g := range groups {
		skew := g.ClockOffset > opts.SkewTolerance || g.ClockOffset < -opts.SkewTolerance
		nt := NodeTimeline{Node: g.Node, Timezone: g.Timezone, ClockOffset: g.ClockOffset, ClockSkew: skew, ObservedAt: g.ObservedAt}
		for _, e := range g.Events {
			ev := EventToTimeline(g.Node, g.Source, e, g.ClockOffset, g.Timezone, g.ObservedAt, skew)
			if !ev.HasTime {
				ev.Time = g.ObservedAt
				nt.Untimed++
			}
			if ev.TimeConfidence == string(logsource.TimeAssumed) && ev.Timezone == "" && opts.AssumedLocation != "" {
				ev.Timezone = opts.AssumedLocation
			}
			if ev.HasTime {
				if nt.First.IsZero() || ev.Time.Before(nt.First) {
					nt.First = ev.Time
				}
				if nt.Last.IsZero() || ev.Time.After(nt.Last) {
					nt.Last = ev.Time
				}
			}
			nt.Events = append(nt.Events, ev)
		}
		sortEvents(nt.Events)
		if skew {
			tl.Notes = append(tl.Notes, "node "+g.Node+" clock offset "+g.ClockOffset.String()+" exceeds tolerance")
		}
		if nt.Untimed > 0 {
			tl.Notes = append(tl.Notes, "node "+g.Node+": "+itoa(nt.Untimed)+" event(s) without timestamp use observation time")
		}
		nodes = append(nodes, nt)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Node < nodes[j].Node })
	tl.Nodes = nodes
	if opts.Grouped {
		for _, nt := range nodes {
			tl.Events = append(tl.Events, nt.Events...)
		}
		return tl
	}
	for _, nt := range nodes {
		tl.Events = append(tl.Events, nt.Events...)
	}
	sortEvents(tl.Events)
	return tl
}

func sortEvents(events []TimelineEvent) {
	sort.SliceStable(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if !a.Time.Equal(b.Time) {
			return a.Time.Before(b.Time)
		}
		if a.Node != b.Node {
			return a.Node < b.Node
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.File != b.File {
			return a.File < b.File
		}
		return a.StartLine < b.StartLine
	})
}

func stringFields(in map[string]any) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = stringify(v)
	}
	return out
}

func stringify(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case time.Time:
		return x.Format(time.RFC3339Nano)
	case []any:
		parts := make([]string, 0, len(x))
		for _, it := range x {
			parts = append(parts, stringify(it))
		}
		return "[" + strings.Join(parts, ",") + "]"
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, k+"="+stringify(x[k]))
		}
		return "{" + strings.Join(parts, ",") + "}"
	default:
		return trimString(x)
	}
}

func trimString(v any) string {
	switch x := v.(type) {
	case float64:
		if x == float64(int64(x)) {
			return itoa64(int64(x))
		}
	}
	return strings.TrimSpace(strings.Trim(strings.ReplaceAll(strings.TrimSpace(fmt.Sprintf("%v", v)), "\n", " "), "\""))
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// TraceFields configures which log fields carry correlation identifiers.
type TraceFields struct {
	Trace      []string
	Span       []string
	ParentSpan []string
	Request    []string
	Session    []string
	Business   map[string][]string
	// RawPatterns also scans the raw text for key=value identifiers.
	RawPatterns bool
}

// DefaultTraceFields returns the conventional W3C/OTel/log field names.
func DefaultTraceFields() TraceFields {
	return TraceFields{
		Trace:       []string{"trace_id", "traceId", "trace.id", "x_trace_id", "X-Trace-Id"},
		Span:        []string{"span_id", "spanId", "span.id", "x_span_id"},
		ParentSpan:  []string{"parent_span_id", "parentSpanId", "parentSpanID", "parent_span", "parent.id", "parent_id"},
		Request:     []string{"request_id", "requestId", "requestID", "req_id", "reqId", "x_request_id", "X-Request-Id"},
		Session:     []string{"session_id", "sessionId", "sessionID", "x_session_id"},
		Business:    map[string][]string{"order": {"order_id", "orderId", "orderID"}},
		RawPatterns: true,
	}
}

// Identifiers are the correlation IDs extracted from one timeline event.
type Identifiers struct {
	TraceID     string            `json:"trace_id,omitempty"`
	SpanID      string            `json:"span_id,omitempty"`
	ParentSpan  string            `json:"parent_span_id,omitempty"`
	RequestID   string            `json:"request_id,omitempty"`
	SessionID   string            `json:"session_id,omitempty"`
	BusinessIDs map[string]string `json:"business_ids,omitempty"`
}

// Any reports whether the event carries at least one correlation identifier.
func (id Identifiers) Any() bool {
	return id.TraceID != "" || id.SpanID != "" || id.RequestID != "" || id.SessionID != "" || len(id.BusinessIDs) > 0
}

var rawIDPattern = regexp.MustCompile(`(?i)\b(trace[_-]?id|span[_-]?id|parent[_-]?span[_-]?id|request[_-]?id|session[_-]?id|order[_-]?id)=["']?([A-Za-z0-9._:/-]+)`)

// ExtractIdentifiers reads identifiers from structured fields first and from
// raw text only when structured fields are absent (Q70).
func ExtractIdentifiers(e TimelineEvent, cfg TraceFields) Identifiers {
	var id Identifiers
	pick := func(paths []string) string {
		for _, p := range paths {
			if v, ok := lookupField(e, p); ok && v != "" {
				return v
			}
		}
		return ""
	}
	id.TraceID = pick(cfg.Trace)
	id.SpanID = pick(cfg.Span)
	id.ParentSpan = pick(cfg.ParentSpan)
	id.RequestID = pick(cfg.Request)
	id.SessionID = pick(cfg.Session)
	if len(cfg.Business) > 0 {
		ids := map[string]string{}
		for name, paths := range cfg.Business {
			if v := pick(paths); v != "" {
				ids[name] = v
			}
		}
		if len(ids) > 0 {
			id.BusinessIDs = ids
		}
	}
	if cfg.RawPatterns {
		for _, m := range rawIDPattern.FindAllStringSubmatch(e.Raw, -1) {
			key := strings.ToLower(m[1])
			key = strings.ReplaceAll(key, "_", "")
			key = strings.ReplaceAll(key, "-", "")
			val := m[2]
			switch key {
			case "traceid":
				if id.TraceID == "" {
					id.TraceID = val
				}
			case "spanid":
				if id.SpanID == "" {
					id.SpanID = val
				}
			case "parentspanid":
				if id.ParentSpan == "" {
					id.ParentSpan = val
				}
			case "requestid":
				if id.RequestID == "" {
					id.RequestID = val
				}
			case "sessionid":
				if id.SessionID == "" {
					id.SessionID = val
				}
			case "orderid":
				if id.BusinessIDs == nil {
					id.BusinessIDs = map[string]string{}
				}
				if id.BusinessIDs["order"] == "" {
					id.BusinessIDs["order"] = val
				}
			}
		}
	}
	return id
}

func lookupField(e TimelineEvent, path string) (string, bool) {
	if e.Fields != nil {
		if v, ok := e.Fields[path]; ok && v != "" {
			return v, true
		}
		if v, ok := e.Fields[strings.ToLower(path)]; ok && v != "" {
			return v, true
		}
	}
	// Raw is scanned separately; structured lookup only consults Fields.
	return "", false
}

// EvidenceKind names why two spans are linked.
type EvidenceKind string

const (
	EvidenceParentSpan EvidenceKind = "parent_span_id"
	EvidenceTrace      EvidenceKind = "trace_id"
	EvidenceRequest    EvidenceKind = "request_id"
	EvidenceSession    EvidenceKind = "session_id"
	EvidenceBusiness   EvidenceKind = "business_id"
)

// EvidenceEdge records a parent-child link and its evidence.
type EvidenceEdge struct {
	Parent   string       `json:"parent"`
	Child    string       `json:"child"`
	Evidence EvidenceKind `json:"evidence"`
}

// SpanNode is one aggregated span in a trace tree.
type SpanNode struct {
	SpanID       string          `json:"span_id"`
	ParentSpanID string          `json:"parent_span_id,omitempty"`
	TraceID      string          `json:"trace_id,omitempty"`
	Name         string          `json:"name,omitempty"`
	Node         string          `json:"node,omitempty"`
	Source       string          `json:"source,omitempty"`
	Start        time.Time       `json:"start"`
	End          time.Time       `json:"end"`
	Duration     time.Duration   `json:"duration"`
	Level        string          `json:"level,omitempty"`
	Errors       int             `json:"errors,omitempty"`
	Events       []TimelineEvent `json:"events"`
	Children     []*SpanNode     `json:"children,omitempty"`
	Flags        []string        `json:"flags,omitempty"`
}

// Trace is one trace tree built only from evidenced parent references.
type Trace struct {
	TraceID      string         `json:"trace_id"`
	Roots        []*SpanNode    `json:"roots"`
	Orphans      []*SpanNode    `json:"orphans,omitempty"`
	SpanCount    int            `json:"span_count"`
	Flags        []string       `json:"flags,omitempty"`
	Evidence     []EvidenceEdge `json:"evidence"`
	Completeness string         `json:"completeness"` // complete, partial, rootless
}

// Group is the events sharing one Request/Session/Business identifier.
type Group struct {
	Kind     string          `json:"kind"`
	ID       string          `json:"id"`
	Events   []TimelineEvent `json:"events"`
	TraceIDs []string        `json:"trace_ids,omitempty"`
	Nodes    []string        `json:"nodes,omitempty"`
}

// Correlation is the full Q70 result.
type Correlation struct {
	Traces   []*Trace        `json:"traces,omitempty"`
	Requests []Group         `json:"requests,omitempty"`
	Sessions []Group         `json:"sessions,omitempty"`
	Business []Group         `json:"business,omitempty"`
	Unlinked []TimelineEvent `json:"unlinked,omitempty"`
	Notes    []string        `json:"notes,omitempty"`
}

// Correlate builds evidenced trace trees and identifier groups.
func Correlate(events []TimelineEvent, cfg TraceFields) *Correlation {
	res := &Correlation{}
	ids := make([]Identifiers, len(events))
	traceSpans := map[string]map[string][]int{}
	traceOrder := []string{}
	for i, e := range events {
		id := ExtractIdentifiers(e, cfg)
		ids[i] = id
		if id.TraceID != "" && id.SpanID != "" {
			spans, ok := traceSpans[id.TraceID]
			if !ok {
				spans = map[string][]int{}
				traceSpans[id.TraceID] = spans
				traceOrder = append(traceOrder, id.TraceID)
			}
			if _, ok := spans[id.SpanID]; !ok {
				// keep first-seen order via slice
			}
			spans[id.SpanID] = append(spans[id.SpanID], i)
		}
	}
	sort.Strings(traceOrder)
	for _, tid := range traceOrder {
		trace := buildTrace(tid, events, ids, traceSpans[tid])
		res.Traces = append(res.Traces, trace)
	}
	groups := map[string]map[string][]int{}
	for i, id := range ids {
		add := func(kind, val string) {
			if val == "" {
				return
			}
			m, ok := groups[kind]
			if !ok {
				m = map[string][]int{}
				groups[kind] = m
			}
			m[val] = append(m[val], i)
		}
		add("request", id.RequestID)
		add("session", id.SessionID)
		for name, val := range id.BusinessIDs {
			add("business:"+name, val)
		}
	}
	build := func(kind string) []Group {
		m := groups[kind]
		if len(m) == 0 {
			return nil
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]Group, 0, len(keys))
		for _, k := range keys {
			g := Group{Kind: kind, ID: k}
			nodes := map[string]int{}
			traces := map[string]int{}
			for _, idx := range m[k] {
				g.Events = append(g.Events, events[idx])
				nodes[events[idx].Node]++
				if ids[idx].TraceID != "" {
					traces[ids[idx].TraceID]++
				}
			}
			g.Nodes = sortedKeys(nodes)
			g.TraceIDs = sortedKeys(traces)
			out = append(out, g)
		}
		return out
	}
	res.Requests = build("request")
	res.Sessions = build("session")
	for name := range cfg.Business {
		res.Business = append(res.Business, build("business:"+name)...)
	}
	if len(res.Business) > 1 {
		sort.SliceStable(res.Business, func(i, j int) bool {
			if res.Business[i].Kind != res.Business[j].Kind {
				return res.Business[i].Kind < res.Business[j].Kind
			}
			return res.Business[i].ID < res.Business[j].ID
		})
	}
	for i, e := range events {
		if !ids[i].Any() {
			res.Unlinked = append(res.Unlinked, e)
		}
	}
	if len(res.Unlinked) > 0 {
		res.Notes = append(res.Notes, fitoa(len(res.Unlinked))+" event(s) carry no correlation identifier")
	}
	return res
}

func buildTrace(traceID string, events []TimelineEvent, ids []Identifiers, spanElems map[string][]int) *Trace {
	tr := &Trace{TraceID: traceID}
	nodes := map[string]*SpanNode{}
	for spanID, idxs := range spanElems {
		// deterministic event order within a span
		sort.Ints(idxs)
		node := &SpanNode{SpanID: spanID, TraceID: traceID}
		for _, idx := range idxs {
			e := events[idx]
			node.Events = append(node.Events, e)
			if node.Start.IsZero() || e.Time.Before(node.Start) {
				node.Start = e.Time
			}
			if node.End.IsZero() || e.Time.After(node.End) {
				node.End = e.Time
			}
			if node.Name == "" {
				if v := e.Fields["operation"]; v != "" {
					node.Name = v
				} else if v := e.Fields["name"]; v != "" {
					node.Name = v
				} else if v := e.Fields["span.name"]; v != "" {
					node.Name = v
				} else if e.Message != "" {
					node.Name = firstLine(e.Message)
				}
			}
			if node.Node == "" {
				node.Node = e.Node
			}
			if node.Source == "" {
				node.Source = e.Source
			}
			if isErrorLevel(e.Level) {
				node.Errors++
			}
			if e.Level != "" {
				node.Level = worstLevel(node.Level, e.Level)
			}
			if ids[idx].ParentSpan != "" && node.ParentSpanID == "" {
				node.ParentSpanID = ids[idx].ParentSpan
			}
		}
		node.Duration = node.End.Sub(node.Start)
		nodes[spanID] = node
	}
	// Attach children only when the parent span exists in the same trace.
	spanIDs := make([]string, 0, len(nodes))
	for id := range nodes {
		spanIDs = append(spanIDs, id)
	}
	sort.Slice(spanIDs, func(i, j int) bool {
		a, b := nodes[spanIDs[i]], nodes[spanIDs[j]]
		if !a.Start.Equal(b.Start) {
			return a.Start.Before(b.Start)
		}
		return a.SpanID < b.SpanID
	})
	missingParents := 0
	for _, id := range spanIDs {
		node := nodes[id]
		if node.ParentSpanID == "" {
			tr.Roots = append(tr.Roots, node)
			continue
		}
		parent, ok := nodes[node.ParentSpanID]
		if !ok || node.ParentSpanID == node.SpanID {
			node.Flags = append(node.Flags, "missing_parent")
			missingParents++
			tr.Roots = append(tr.Roots, node)
			continue
		}
		parent.Children = append(parent.Children, node)
		tr.Evidence = append(tr.Evidence, EvidenceEdge{Parent: parent.SpanID, Child: node.SpanID, Evidence: EvidenceParentSpan})
	}
	tr.SpanCount = len(nodes)
	if missingParents > 0 {
		tr.Flags = append(tr.Flags, fitoa(missingParents)+" span(s) reference a parent not present")
	}
	switch {
	case tr.SpanCount == 0:
		tr.Completeness = "rootless"
	case missingParents > 0:
		tr.Completeness = "partial"
	default:
		tr.Completeness = "complete"
	}
	return tr
}

// ClusterOptions controls anomaly clustering (Q71).
type ClusterOptions struct {
	// Levels limits clustering to these levels (lowercase). Empty defaults to
	// warn, error, critical, fatal, panic.
	Levels []string
	// MaxSamples bounds the raw samples kept per cluster (default 3).
	MaxSamples int
	// IgnoreFields are structured fields excluded from normalization.
	IgnoreFields []string
}

// ClusterSample is one raw evidence sample.
type ClusterSample struct {
	Node   string    `json:"node"`
	Source string    `json:"source,omitempty"`
	File   string    `json:"file,omitempty"`
	Line   int       `json:"line,omitempty"`
	Time   time.Time `json:"time"`
	Raw    string    `json:"raw"`
}

// Cluster groups anomalies normalized to a common template.
type Cluster struct {
	Template string          `json:"template"`
	Level    string          `json:"level,omitempty"`
	Count    int             `json:"count"`
	First    time.Time       `json:"first"`
	Last     time.Time       `json:"last"`
	Nodes    []string        `json:"nodes"`
	Sources  []string        `json:"sources,omitempty"`
	Samples  []ClusterSample `json:"samples"`
}

// ClusterAnomalies normalizes and clusters anomaly-like events.
func ClusterAnomalies(events []TimelineEvent, opts ClusterOptions) []Cluster {
	levels := opts.Levels
	if len(levels) == 0 {
		levels = []string{"warn", "error", "critical", "fatal", "panic"}
	}
	allowed := map[string]bool{}
	// "*" means every level.
	all := false
	for _, l := range levels {
		l = strings.ToLower(l)
		if l == "*" {
			all = true
		}
		allowed[l] = true
	}
	if opts.MaxSamples <= 0 {
		opts.MaxSamples = 3
	}
	ignored := map[string]bool{}
	for _, f := range opts.IgnoreFields {
		ignored[f] = true
	}
	index := map[string]*Cluster{}
	order := []string{}
	for _, e := range events {
		level := strings.ToLower(e.Level)
		if !all && (level == "" || !allowed[level]) {
			continue
		}
		tmpl := NormalizeMessage(e.Message)
		if tmpl == "" {
			tmpl = NormalizeMessage(e.Raw)
		}
		// include non-ignored structured fields with normalized values
		if len(e.Fields) > 0 {
			keys := make([]string, 0, len(e.Fields))
			for k := range e.Fields {
				if ignored[k] {
					continue
				}
				keys = append(keys, k)
			}
			sort.Strings(keys)
			parts := make([]string, 0, len(keys))
			for _, k := range keys {
				parts = append(parts, k+"="+NormalizeMessage(e.Fields[k]))
			}
			if len(parts) > 0 {
				tmpl += " | " + strings.Join(parts, " ")
			}
		}
		if tmpl == "" {
			continue
		}
		// Severity is part of the identity; avoid mixing warnings and errors.
		key := level + "\x00" + tmpl
		c, ok := index[key]
		if !ok {
			c = &Cluster{Template: tmpl, Level: level, First: e.Time, Last: e.Time}
			index[key] = c
			order = append(order, key)
		}
		c.Count++
		if !e.Time.IsZero() {
			if c.First.IsZero() || e.Time.Before(c.First) {
				c.First = e.Time
			}
			if c.Last.IsZero() || e.Time.After(c.Last) {
				c.Last = e.Time
			}
		}
		c.Nodes = addUnique(c.Nodes, e.Node)
		c.Sources = addUnique(c.Sources, e.Source)
		if len(c.Samples) < opts.MaxSamples {
			c.Samples = append(c.Samples, ClusterSample{Node: e.Node, Source: e.Source, File: e.File, Line: e.StartLine, Time: e.Time, Raw: truncateRaw(e.Raw, 2048)})
		}
	}
	out := make([]Cluster, 0, len(order))
	for _, k := range order {
		c := index[k]
		sort.Strings(c.Nodes)
		sort.Strings(c.Sources)
		out = append(out, *c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Template < out[j].Template
	})
	return out
}

var (
	reUUID    = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reHex     = regexp.MustCompile(`(?i)\b0x[0-9a-f]+\b|\b[0-9a-f]{16,}\b`)
	reRFC3339 = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:?\d{2})?\b`)
	reIP      = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?\b`)
	reEmail   = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	reQuoted  = regexp.MustCompile(`"[^"]*"|'[^']*'`)
	reNum     = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:ms|s|us|µs|ns)?\b`)
	reSpace   = regexp.MustCompile(`\s+`)
)

// NormalizeMessage replaces volatile tokens with stable placeholders.
func NormalizeMessage(msg string) string {
	s := strings.TrimSpace(msg)
	if s == "" {
		return ""
	}
	s = reRFC3339.ReplaceAllString(s, "<ts>")
	s = reUUID.ReplaceAllString(s, "<uuid>")
	s = reEmail.ReplaceAllString(s, "<email>")
	s = reIP.ReplaceAllString(s, "<ip>")
	s = reHex.ReplaceAllString(s, "<hex>")
	s = reQuoted.ReplaceAllString(s, "<str>")
	s = reNum.ReplaceAllString(s, "<n>")
	s = reSpace.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// Span is a labeled time range. For comparisons without time bounds leave
// From/To zero.
type Span struct {
	Label string    `json:"label,omitempty"`
	From  time.Time `json:"from,omitempty"`
	To    time.Time `json:"to,omitempty"`
}

// Contains reports whether t is inside the span (bounds inclusive).
func (s Span) Contains(t time.Time) bool {
	if !s.From.IsZero() && t.Before(s.From) {
		return false
	}
	if !s.To.IsZero() && t.After(s.To) {
		return false
	}
	return true
}

// CompareOptions controls dataset comparison (Q72).
type CompareOptions struct {
	A            Span
	B            Span
	IgnoreFields []string
	// IgnoreDynamic normalizes volatile tokens in messages (default true
	// when NormalizeDynamic is set; templates are always normalized when
	// IgnoreDynamic is true).
	IgnoreDynamic bool
	// IncludeFields includes structured fields in the signature (default true).
	IncludeFields bool
	DisableFields bool
	// MinCount hides unchanged templates below this count in both datasets.
	MinCount int
	// MaxSamples bounds samples per diff (default 2).
	MaxSamples int
}

// Diff is the per-template comparison row.
type Diff struct {
	Template string   `json:"template"`
	Level    string   `json:"level,omitempty"`
	CountA   int      `json:"count_a"`
	CountB   int      `json:"count_b"`
	Delta    int      `json:"delta"`
	Status   string   `json:"status"` // added, removed, increased, decreased, unchanged
	NodesA   []string `json:"nodes_a,omitempty"`
	NodesB   []string `json:"nodes_b,omitempty"`
	SamplesA []string `json:"samples_a,omitempty"`
	SamplesB []string `json:"samples_b,omitempty"`
}

// CompareSummary summarizes the diff.
type CompareSummary struct {
	EventsA   int `json:"events_a"`
	EventsB   int `json:"events_b"`
	Added     int `json:"added"`
	Removed   int `json:"removed"`
	Increased int `json:"increased"`
	Decreased int `json:"decreased"`
	Unchanged int `json:"unchanged"`
}

// CompareResult is the Q72 result.
type CompareResult struct {
	A       Span           `json:"a"`
	B       Span           `json:"b"`
	Diffs   []Diff         `json:"diffs"`
	Summary CompareSummary `json:"summary"`
	Notes   []string       `json:"notes,omitempty"`
}

// Compare compares two event sets over their spans, normalizing dynamic values.
func Compare(a, b []TimelineEvent, opts CompareOptions) *CompareResult {
	res := &CompareResult{A: opts.A, B: opts.B}
	if opts.MaxSamples <= 0 {
		opts.MaxSamples = 2
	}
	ignored := map[string]bool{}
	for _, f := range opts.IgnoreFields {
		ignored[f] = true
	}
	type acc struct {
		count   int
		nodes   map[string]int
		samples []string
		level   string
		tmpl    string
	}
	build := func(events []TimelineEvent, span Span) map[string]*acc {
		m := map[string]*acc{}
		for _, e := range events {
			if !span.Contains(e.Time) {
				continue
			}
			tmpl := e.Message
			if opts.IgnoreDynamic {
				tmpl = NormalizeMessage(tmpl)
			}
			if !opts.DisableFields && len(e.Fields) > 0 {
				keys := make([]string, 0, len(e.Fields))
				for k := range e.Fields {
					if ignored[k] {
						continue
					}
					keys = append(keys, k)
				}
				sort.Strings(keys)
				parts := make([]string, 0, len(keys))
				for _, k := range keys {
					v := e.Fields[k]
					if opts.IgnoreDynamic {
						v = NormalizeMessage(v)
					}
					parts = append(parts, k+"="+v)
				}
				if len(parts) > 0 {
					tmpl += " | " + strings.Join(parts, " ")
				}
			}
			tmpl = strings.TrimSpace(tmpl)
			if tmpl == "" {
				tmpl = NormalizeMessage(e.Raw)
			}
			if tmpl == "" {
				continue
			}
			key := strings.ToLower(e.Level) + "\x00" + tmpl
			item, ok := m[key]
			if !ok {
				item = &acc{nodes: map[string]int{}, level: strings.ToLower(e.Level), tmpl: tmpl}
				m[key] = item
			}
			item.count++
			if e.Node != "" {
				item.nodes[e.Node]++
			}
			if len(item.samples) < opts.MaxSamples {
				item.samples = append(item.samples, truncateRaw(e.Raw, 1024))
			}
		}
		return m
	}
	ma := build(a, opts.A)
	mb := build(b, opts.B)
	for _, x := range ma {
		res.Summary.EventsA += x.count
	}
	for _, x := range mb {
		res.Summary.EventsB += x.count
	}
	keys := map[string]bool{}
	for k := range ma {
		keys[k] = true
	}
	for k := range mb {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		ia, ib := ma[k], mb[k]
		ca, cb := 0, 0
		if ia != nil {
			ca = ia.count
		}
		if ib != nil {
			cb = ib.count
		}
		if ca == 0 && cb == 0 {
			continue
		}
		if ca == cb && ca < opts.MinCount {
			continue
		}
		row := Diff{Template: k[strings.IndexByte(k, '\x00')+1:], CountA: ca, CountB: cb, Delta: cb - ca}
		if ia != nil {
			row.Level = ia.level
			row.NodesA = sortedKeys(ia.nodes)
			row.SamplesA = ia.samples
		} else if ib != nil {
			row.Level = ib.level
		}
		if ib != nil {
			if row.Level == "" {
				row.Level = ib.level
			}
			row.NodesB = sortedKeys(ib.nodes)
			row.SamplesB = ib.samples
		}
		switch {
		case ca == 0:
			row.Status = "added"
			res.Summary.Added++
		case cb == 0:
			row.Status = "removed"
			res.Summary.Removed++
		case cb > ca:
			row.Status = "increased"
			res.Summary.Increased++
		case cb < ca:
			row.Status = "decreased"
			res.Summary.Decreased++
		default:
			row.Status = "unchanged"
			res.Summary.Unchanged++
		}
		res.Diffs = append(res.Diffs, row)
	}
	sort.SliceStable(res.Diffs, func(i, j int) bool {
		if res.Diffs[i].Status != res.Diffs[j].Status {
			return diffRank(res.Diffs[i].Status) < diffRank(res.Diffs[j].Status)
		}
		di, dj := res.Diffs[i].Delta, res.Diffs[j].Delta
		if di < 0 {
			di = -di
		}
		if dj < 0 {
			dj = -dj
		}
		if di != dj {
			return di > dj
		}
		return res.Diffs[i].Template < res.Diffs[j].Template
	})
	return res
}

func diffRank(status string) int {
	switch status {
	case "added":
		return 0
	case "removed":
		return 1
	case "increased":
		return 2
	case "decreased":
		return 3
	default:
		return 4
	}
}

func isErrorLevel(level string) bool {
	switch strings.ToLower(level) {
	case "error", "critical", "fatal", "panic":
		return true
	}
	return false
}

func worstLevel(a, b string) string {
	rank := map[string]int{"": 0, "debug": 1, "trace": 1, "info": 2, "warn": 3, "warning": 3, "error": 4, "critical": 5, "fatal": 5, "panic": 5}
	if rank[strings.ToLower(b)] > rank[strings.ToLower(a)] {
		return b
	}
	return a
}

func addUnique(list []string, v string) []string {
	if v == "" {
		return list
	}
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return truncateRaw(strings.TrimSpace(s), 64)
}

func truncateRaw(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

func itoa(n int) string { return fitoa(n) }

func itoa64(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func fitoa(n int) string { return itoa64(int64(n)) }
