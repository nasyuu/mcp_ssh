package mcpserver

import (
	"context"
	"encoding/json"

	"mssh/internal/capture"
	"mssh/internal/diagnosis"
	"mssh/internal/errcode"
	"mssh/internal/logsource"
	"mssh/internal/logwatch"
	"mssh/internal/wire"
)

// diagnosticCatalog contributes the log, capture and diagnosis tools to the
// catalog.
func diagnosticCatalog(c map[string]toolDef) {
	c[ToolLog] = toolDef{
		name: ToolLog,
		desc: "Read and follow host logs: historical queries, live watches, gap-aware events, checkpoints and triggers. " +
			"Triggers only notify; they never authorise an operation.",
		schema: NewSchema("Query and watch logs.").
			Prop("action", "string", "query, discover, watch, events, stats, stop, pause, resume, list, save_checkpoint, temp_checkpoint, load_checkpoint, delete_checkpoint, checkpoints or wait_trigger",
				"query", "discover", "watch", "events", "stats", "stop", "pause", "resume", "list", "save_checkpoint", "temp_checkpoint", "load_checkpoint", "delete_checkpoint", "checkpoints", "wait_trigger").
			Prop("host", "string", "host name, alias or registered address").
			Prop("discovery", "object", "discover: mode (directory/config/process/service), path, max_depth, max_files, max_age_minutes").
			Prop("profile", "string", "log profile name").
			Prop("sources", "array", "log sources: objects with name, kind, path, format, timezone, command, system, container, namespace, pod").
			Prop("filter", "object", "filter: keywords, match_any, regex, regex_match_any, levels, exclude, json_fields, line_from, line_to, from, to, relative, last").
			Prop("max_events", "integer", "cap on returned events").
			Prop("mode", "string", "query: event (default) or line granularity", "event", "line").
			Prop("context", "integer", "query: events or lines of context around each match").
			Prop("before", "integer", "query: events or lines of context before each match").
			Prop("after", "integer", "query: events or lines of context after each match").
			Prop("page_size", "integer", "query: matches per page; use with cursor").
			Prop("cursor", "integer", "query: next_cursor from the previous page").
			Prop("max_bytes", "integer", "query: maximum retained text bytes per response").
			Prop("watch_id", "string", "watch identifier returned by watch").
			Prop("since_seq", "integer", "events: return events after this sequence").
			Prop("limit", "integer", "events: maximum number of events").
			Prop("triggers", "array", "watch: trigger specs (id, source, keywords, regex, levels, count, window, silence)").
			Prop("poll_interval_seconds", "integer", "watch: polling interval").
			Prop("trigger", "string", "wait_trigger: trigger id").
			Prop("checkpoint", "string", "checkpoint name to resume on watch, save, load or delete").
			Prop("reason", "string", "why the log is being read (audited)").
			Prop("detail", "string", "compact, summary, normal or verbose", "compact", "summary", "normal", "verbose").
			Require("action").Build(),
		handler: (*Server).toolLog,
	}
	c[ToolCapture] = toolDef{
		name: ToolCapture,
		desc: "Create and inspect operations captures, add marks, export redacted diagnostic bundles to a local directory, or compare two captures.",
		schema: NewSchema("Capture management.").
			Prop("action", "string", "start, mark, stop, summary, get, list, export, compare or add_events",
				"start", "mark", "stop", "summary", "get", "list", "export", "compare", "add_events").
			Prop("capture_id", "string", "capture id").
			Prop("compare_id", "string", "compare: second capture id").
			Prop("name", "string", "capture or mark name").
			Prop("purpose", "string", "capture purpose or mark detail").
			Prop("format", "string", "export: zip, tar.gz, json or markdown", "zip", "tar.gz", "json", "markdown").
			Prop("out_dir", "string", "export: local output directory").
			Prop("file_name", "string", "export: bundle file name").
			Prop("omit_raw", "boolean", "export: omit raw log text").
			Prop("ignore_fields", "array", "compare: fields to ignore").
			Prop("sources", "array", "start: capture sources (node, source, kind, timezone)").
			ArrayOfObjects("events", "add_events: timeline events to append to the capture", map[string]any{
				"timestamp": map[string]any{"type": "string", "description": "RFC3339 event timestamp"},
				"node":      map[string]any{"type": "string", "description": "source host/node"},
				"source":    map[string]any{"type": "string", "description": "source name or path"},
				"kind":      map[string]any{"type": "string", "description": "event kind"},
				"level":     map[string]any{"type": "string", "description": "severity level"},
				"message":   map[string]any{"type": "string", "description": "event message"},
			}).
			Prop("detail", "string", "compact, summary, normal or verbose", "compact", "summary", "normal", "verbose").
			Require("action").Build(),
		handler: (*Server).toolCapture,
	}
	c[ToolDiagnose] = toolDef{
		name: ToolDiagnose,
		desc: "Build a read-only diagnosis package for one host: host evidence, log timeline, trace correlation and anomaly clusters. Missing evidence is reported.",
		schema: NewSchema("Correlated diagnosis.").
			Prop("host", "string", "host name, alias or registered address").
			Prop("profile", "string", "log profile name").
			Prop("sources", "array", "log sources; omit to use configured profiles").
			Prop("probes", "array", "host inspection probes to run").
			Prop("filter", "object", "log filter").
			Prop("max_events", "integer", "cap on fetched log events").
			Prop("skip_inspect", "boolean", "skip host evidence collection").
			Prop("skip_logs", "boolean", "skip log collection").
			Prop("grouped", "boolean", "keep timeline grouped per node instead of interleaving").
			Prop("detail", "string", "compact, summary, normal or verbose", "compact", "summary", "normal", "verbose").
			Require("host").Build(),
		handler: (*Server).toolDiagnose,
	}
	// SchemaBuilder defaults arrays to strings. These fields decode into
	// slices of structs, so advertise object items to MCP clients.
	for tool, fields := range map[string][]string{
		ToolLog: {"sources", "triggers"}, ToolCapture: {"sources"}, ToolDiagnose: {"sources"},
	} {
		props := c[tool].schema["properties"].(map[string]any)
		for _, field := range fields {
			prop := props[field].(map[string]any)
			prop["items"] = map[string]any{"type": "object"}
		}
	}
}

type logToolArgs struct {
	Discovery           *wire.LogDiscovery     `json:"discovery"`
	Action              string                 `json:"action"`
	Host                string                 `json:"host"`
	Profile             string                 `json:"profile"`
	Sources             []logsource.Source     `json:"sources"`
	Filter              logsource.Filter       `json:"filter"`
	MaxEvents           int                    `json:"max_events"`
	Mode                string                 `json:"mode"`
	Context             int                    `json:"context"`
	Before              int                    `json:"before"`
	After               int                    `json:"after"`
	PageSize            int                    `json:"page_size"`
	Cursor              uint64                 `json:"cursor"`
	MaxBytes            int                    `json:"max_bytes"`
	WatchID             string                 `json:"watch_id"`
	SinceSeq            uint64                 `json:"since_seq"`
	Limit               int                    `json:"limit"`
	Triggers            []logwatch.TriggerSpec `json:"triggers"`
	PollIntervalSeconds int                    `json:"poll_interval_seconds"`
	Trigger             string                 `json:"trigger"`
	Checkpoint          string                 `json:"checkpoint"`
	Reason              string                 `json:"reason"`
}

func (s *Server) toolLog(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var a logToolArgs
	if err := parse(args, &a); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolLog, err)
	}
	if !actionAllowed(ToolLog, a.Action) {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "unknown log action "+a.Action)
	}
	if a.Action == "query" || a.Action == "discover" {
		if (a.Action == "discover") != (a.Discovery != nil) {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "discovery is required only for discover")
		}
		res, err := s.backend.LogQuery(ctx, wire.LogQueryRequest{
			Discovery: a.Discovery, Host: a.Host,
			Sources:   a.Sources,
			Profile:   a.Profile,
			Filter:    a.Filter,
			MaxEvents: a.MaxEvents,
			Mode:      a.Mode,
			Context:   a.Context,
			Before:    a.Before,
			After:     a.After,
			PageSize:  a.PageSize,
			Cursor:    a.Cursor,
			MaxBytes:  a.MaxBytes,
		})
		if err != nil {
			return nil, nil, err
		}
		if a.Action == "discover" {
			return res, map[string]any{"locations": len(res.Locations), "truncated": res.Truncated}, nil
		}
		return res, map[string]any{"events": len(res.Events), "truncated": res.Truncated, "has_more": res.HasMore, "next_cursor": res.NextCursor}, nil
	}
	action := a.Action
	watchID := a.WatchID
	if action == "watch" {
		action = "start"
	} else if action == "events" && watchID == "" {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "watch_id is required for events")
	}
	res, err := s.backend.LogWatch(ctx, wire.LogWatchRequest{
		Action:              action,
		Watch:               watchID,
		Host:                a.Host,
		Sources:             a.Sources,
		Profile:             a.Profile,
		Filter:              a.Filter,
		Triggers:            a.Triggers,
		PollIntervalSeconds: a.PollIntervalSeconds,
		MaxEvents:           a.MaxEvents,
		SinceSeq:            a.SinceSeq,
		Limit:               a.Limit,
		Trigger:             a.Trigger,
		Checkpoint:          a.Checkpoint,
	})
	if err != nil {
		return nil, nil, err
	}
	return res, map[string]any{"action": a.Action}, nil
}

type captureToolArgs struct {
	Action       string                    `json:"action"`
	CaptureID    string                    `json:"capture_id"`
	CompareID    string                    `json:"compare_id"`
	Name         string                    `json:"name"`
	Purpose      string                    `json:"purpose"`
	Format       string                    `json:"format"`
	OutDir       string                    `json:"out_dir"`
	FileName     string                    `json:"file_name"`
	OmitRaw      bool                      `json:"omit_raw"`
	IgnoreFields []string                  `json:"ignore_fields"`
	Events       []diagnosis.TimelineEvent `json:"events"`
	Sources      []struct {
		Node     string `json:"node"`
		Source   string `json:"source"`
		Kind     string `json:"kind"`
		Timezone string `json:"timezone"`
	} `json:"sources"`
}

func (s *Server) toolCapture(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var a captureToolArgs
	if err := parse(args, &a); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolCapture, err)
	}
	if !actionAllowed(ToolCapture, a.Action) {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "unknown capture action "+a.Action)
	}
	req := wire.CaptureRequest{
		Action:       a.Action,
		CaptureID:    a.CaptureID,
		CompareID:    a.CompareID,
		Name:         a.Name,
		Purpose:      a.Purpose,
		Format:       a.Format,
		OutDir:       a.OutDir,
		FileName:     a.FileName,
		OmitRaw:      a.OmitRaw,
		IgnoreFields: a.IgnoreFields,
		Events:       a.Events,
	}
	for _, src := range a.Sources {
		req.Sources = append(req.Sources, capture.SourceInfo{Node: src.Node, Source: src.Source, Kind: src.Kind, Timezone: src.Timezone})
	}
	res, err := s.backend.Capture(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	return res, map[string]any{"action": a.Action}, nil
}

type diagnoseToolArgs struct {
	Host        string             `json:"host"`
	Profile     string             `json:"profile"`
	Sources     []logsource.Source `json:"sources"`
	Probes      []string           `json:"probes"`
	Filter      logsource.Filter   `json:"filter"`
	MaxEvents   int                `json:"max_events"`
	SkipInspect bool               `json:"skip_inspect"`
	SkipLogs    bool               `json:"skip_logs"`
	Grouped     bool               `json:"grouped"`
}

func (s *Server) toolDiagnose(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var a diagnoseToolArgs
	if err := parse(args, &a); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolDiagnose, err)
	}
	res, err := s.backend.Diagnose(ctx, wire.DiagnoseRequest{
		Host:        a.Host,
		Profile:     a.Profile,
		Sources:     a.Sources,
		Probes:      a.Probes,
		Filter:      a.Filter,
		MaxEvents:   a.MaxEvents,
		SkipInspect: a.SkipInspect,
		SkipLogs:    a.SkipLogs,
		Grouped:     a.Grouped,
	})
	if err != nil {
		return nil, nil, err
	}
	meta := map[string]any{"host": res.Host}
	if res.Timeline != nil {
		meta["timeline_events"] = len(res.Timeline.Events)
		meta["sources"] = res.Sources
	}
	return res, meta, nil
}
