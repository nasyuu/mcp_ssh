package wire

import (
	"time"

	"mssh/internal/capture"
	"mssh/internal/diagnosis"
	"mssh/internal/inspect"
	"mssh/internal/logsource"
	"mssh/internal/logwatch"
)

// InspectRequest asks for read-only host evidence (Q57).
type InspectRequest struct {
	Host         string   `json:"host"`
	Probes       []string `json:"probes,omitempty"`
	MaxProcesses int      `json:"max_processes,omitempty"`
}

// LogDiscovery locates candidates without retrieving their log contents.
type LogDiscovery struct {
	Mode          string `json:"mode"`
	Path          string `json:"path,omitempty"`
	MaxDepth      int    `json:"max_depth,omitempty"`
	MaxFiles      int    `json:"max_files,omitempty"`
	MaxAgeMinutes int    `json:"max_age_minutes,omitempty"`
}

// LogQueryRequest reads historical log events from a host (Q58–Q62).
type LogQueryRequest struct {
	Discovery     *LogDiscovery      `json:"discovery,omitempty"`
	Host          string             `json:"host"`
	Sources       []logsource.Source `json:"sources,omitempty"`
	Profile       string             `json:"profile,omitempty"`
	TemporaryPath string             `json:"temporary_path,omitempty"`
	Filter        logsource.Filter   `json:"filter,omitempty"`
	MaxEvents     int                `json:"max_events,omitempty"`
	// Mode is "event" (default) or "line" (Q63).
	Mode string `json:"mode,omitempty"`
	// Context adds this many events or lines before and after each match.
	Context int `json:"context,omitempty"`
	Before  int `json:"before,omitempty"`
	After   int `json:"after,omitempty"`
	// PageSize and Cursor page through matching items without gaps.
	PageSize int    `json:"page_size,omitempty"`
	Cursor   uint64 `json:"cursor,omitempty"`
	// MaxBytes bounds the text retained in one response.
	MaxBytes int `json:"max_bytes,omitempty"`
}

// LogQueryResult is the parsed and filtered result of a query.
type LogQueryResult struct {
	Locations  []logsource.Located `json:"locations,omitempty"`
	Host       string              `json:"host"`
	Sources    []string            `json:"sources"`
	Events     []logsource.Event   `json:"events"`
	Truncated  bool                `json:"truncated,omitempty"`
	NextCursor uint64              `json:"next_cursor,omitempty"`
	HasMore    bool                `json:"has_more,omitempty"`
}

// LogWatchRequest drives live log watching (Q63–Q68).
type LogWatchRequest struct {
	Action              string                 `json:"action"`
	Watch               string                 `json:"watch,omitempty"`
	Host                string                 `json:"host,omitempty"`
	Sources             []logsource.Source     `json:"sources,omitempty"`
	Profile             string                 `json:"profile,omitempty"`
	Filter              logsource.Filter       `json:"filter,omitempty"`
	Triggers            []logwatch.TriggerSpec `json:"triggers,omitempty"`
	PollIntervalSeconds int                    `json:"poll_interval_seconds,omitempty"`
	MaxEvents           int                    `json:"max_events,omitempty"`
	SinceSeq            uint64                 `json:"since_seq,omitempty"`
	Limit               int                    `json:"limit,omitempty"`
	Trigger             string                 `json:"trigger,omitempty"`
	Checkpoint          string                 `json:"checkpoint,omitempty"`
}

// LogWatchInfo summarizes one watch.
type LogWatchInfo struct {
	WatchID  string                  `json:"watch_id"`
	Name     string                  `json:"name"`
	Stats    logwatch.Stats          `json:"stats"`
	Triggers []logwatch.TriggerState `json:"triggers,omitempty"`
	Gaps     []logwatch.Gap          `json:"gaps,omitempty"`
}

// LogWatchResult is the outcome of a watch action.
type LogWatchResult struct {
	Watch      *LogWatchInfo       `json:"watch,omitempty"`
	Watches    []LogWatchInfo      `json:"watches,omitempty"`
	Events     []logwatch.Buffered `json:"events,omitempty"`
	Cursor     uint64              `json:"cursor,omitempty"`
	Truncated  bool                `json:"truncated,omitempty"`
	Gaps       []logwatch.Gap      `json:"gaps,omitempty"`
	Checkpoint string              `json:"checkpoint,omitempty"`
	Trigger    string              `json:"trigger,omitempty"`
}

// CaptureRequest drives diagnostic captures and local-only bundles (Q73–Q74).
type CaptureRequest struct {
	Action       string                    `json:"action"`
	CaptureID    string                    `json:"capture_id,omitempty"`
	Name         string                    `json:"name,omitempty"`
	Purpose      string                    `json:"purpose,omitempty"`
	Sources      []capture.SourceInfo      `json:"sources,omitempty"`
	From         *time.Time                `json:"from,omitempty"`
	To           *time.Time                `json:"to,omitempty"`
	Tasks        []string                  `json:"tasks,omitempty"`
	Mark         *capture.Mark             `json:"mark,omitempty"`
	Format       string                    `json:"format,omitempty"`
	OutDir       string                    `json:"out_dir,omitempty"`
	FileName     string                    `json:"file_name,omitempty"`
	OmitRaw      bool                      `json:"omit_raw,omitempty"`
	CompareID    string                    `json:"compare_id,omitempty"`
	IgnoreFields []string                  `json:"ignore_fields,omitempty"`
	Events       []diagnosis.TimelineEvent `json:"events,omitempty"`
	Traces       diagnosis.TraceFields     `json:"traces,omitempty"`
}

// CaptureResult is the outcome of a capture action.
type CaptureResult struct {
	Capture   *capture.Capture         `json:"capture,omitempty"`
	Summary   *capture.Summary         `json:"summary,omitempty"`
	Summaries []capture.Summary        `json:"summaries,omitempty"`
	Mark      *capture.Mark            `json:"mark,omitempty"`
	Export    *capture.ExportResult    `json:"export,omitempty"`
	Compare   *diagnosis.CompareResult `json:"compare,omitempty"`
}

// DiagnoseRequest builds a correlated diagnosis package (Q69–Q72).
type DiagnoseRequest struct {
	Host        string                 `json:"host"`
	Sources     []logsource.Source     `json:"sources,omitempty"`
	Profile     string                 `json:"profile,omitempty"`
	Probes      []string               `json:"probes,omitempty"`
	Filter      logsource.Filter       `json:"filter,omitempty"`
	MaxEvents   int                    `json:"max_events,omitempty"`
	SkipInspect bool                   `json:"skip_inspect,omitempty"`
	SkipLogs    bool                   `json:"skip_logs,omitempty"`
	Grouped     bool                   `json:"grouped,omitempty"`
	TraceFields *diagnosis.TraceFields `json:"trace_fields,omitempty"`
}

// DiagnoseResult is the gathered evidence and derived analysis.
type DiagnoseResult struct {
	Host        string                 `json:"host"`
	Inspect     *inspect.Snapshot      `json:"inspect,omitempty"`
	Sources     []string               `json:"sources,omitempty"`
	Truncated   bool                   `json:"truncated,omitempty"`
	Timeline    *diagnosis.Timeline    `json:"timeline,omitempty"`
	Correlation *diagnosis.Correlation `json:"correlation,omitempty"`
	Clusters    []diagnosis.Cluster    `json:"clusters,omitempty"`
}
