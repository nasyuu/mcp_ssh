// Package mcpserver exposes MSSH to MCP clients. It is a thin adapter: every
// tool validates its arguments strictly, calls the daemon through a
// wire.Backend and shapes the answer as one JSON result with a stable error
// envelope (Q153–Q156). Business logic lives in the daemon; this package
// never holds credentials or sessions.
package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mssh/internal/errcode"
	"mssh/internal/termkeys"
	"mssh/internal/wire"
)

// Preset names (Q151).
const (
	PresetMinimal    = "minimal"
	PresetDebug      = "debug"
	PresetDiagnosis  = "diagnosis"
	PresetDeployment = "deployment"
	PresetContainer  = "container"
	PresetKubernetes = "kubernetes"
	PresetFull       = "full"
	PresetCustom     = "custom"
)

// DefaultPreset is used when the configuration names no preset.
const DefaultPreset = PresetDebug

// Tool names of the core set (Q149).
const (
	ToolDiscover       = "mssh_discover"
	ToolConnect        = "mssh_connect"
	ToolSession        = "mssh_session"
	ToolExec           = "mssh_exec"
	ToolTask           = "mssh_task"
	ToolTerminal       = "mssh_terminal"
	ToolHandover       = "mssh_handover"
	ToolApprovalStatus = "mssh_approval_status"
	ToolLog            = "mssh_log"
	ToolCapture        = "mssh_capture"
	ToolDiagnose       = "mssh_diagnose"
	ToolTransfer       = "mssh_transfer"
)

// presets maps a preset to the tools it publishes. Tools whose module is
// not delivered yet are absent from every preset; they are added as the
// phases land (Q150: only available tools are registered).
var presets = map[string][]string{
	PresetMinimal:    {ToolDiscover, ToolSession, ToolTask, ToolApprovalStatus},
	PresetDebug:      {ToolDiscover, ToolConnect, ToolSession, ToolExec, ToolTask, ToolTerminal, ToolHandover, ToolApprovalStatus, ToolLog, ToolCapture, ToolFile, ToolTransfer},
	PresetDiagnosis:  {ToolDiscover, ToolConnect, ToolSession, ToolExec, ToolTask, ToolTerminal, ToolHandover, ToolApprovalStatus, ToolLog, ToolCapture, ToolDiagnose, ToolFile, ToolTransfer},
	PresetDeployment: {ToolDiscover, ToolConnect, ToolSession, ToolExec, ToolTask, ToolTerminal, ToolHandover, ToolApprovalStatus, ToolLog, ToolCapture, ToolFile, ToolTransfer, ToolPlan, ToolAudit, ToolContainer, ToolCluster, ToolTunnel, ToolCommand, ToolService, ToolBatch, ToolWorkflow},
	PresetContainer:  {ToolDiscover, ToolConnect, ToolSession, ToolExec, ToolTask, ToolTerminal, ToolHandover, ToolApprovalStatus, ToolLog, ToolCapture, ToolFile, ToolTransfer, ToolContainer},
	PresetKubernetes: {ToolDiscover, ToolConnect, ToolSession, ToolExec, ToolTask, ToolTerminal, ToolHandover, ToolApprovalStatus, ToolLog, ToolCapture, ToolFile, ToolTransfer, ToolCluster, ToolTunnel},
	PresetFull:       {ToolHost, ToolCredentialList, ToolDiscover, ToolConnect, ToolSession, ToolExec, ToolTask, ToolTerminal, ToolHandover, ToolApprovalStatus, ToolLog, ToolCapture, ToolDiagnose, ToolFile, ToolTransfer, ToolPlan, ToolAudit, ToolContainer, ToolCluster, ToolTunnel, ToolCommand, ToolService, ToolBatch, ToolWorkflow},
}

// Presets lists the known preset names.
func Presets() []string {
	out := make([]string, 0, len(presets)+1)
	for p := range presets {
		out = append(out, p)
	}
	out = append(out, PresetCustom)
	sort.Strings(out)
	return out
}

// Options configures the MCP server.
type Options struct {
	// Backend is the daemon (in-process or over IPC).
	Backend wire.Backend
	// Preset selects the published tool set; empty means DefaultPreset.
	Preset string
	// Custom lists the tools of a custom preset.
	Custom []string
	// Version is reported in the server implementation.
	Version string
	// ServerName is the implementation name; defaults to "mssh".
	ServerName string
	Logger     *slog.Logger
}

// Result is the unified tool result (Q154): structuredContent carries it
// and the text content is its JSON encoding.
type Result struct {
	OK    bool            `json:"ok"`
	Error *ErrorInfo      `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
	Meta  map[string]any  `json:"meta,omitempty"`
}

// ErrorInfo is the stable error envelope (Q156).
type ErrorInfo struct {
	Code              string `json:"code"`
	Message           string `json:"message"`
	Retryable         bool   `json:"retryable"`
	ApprovalAvailable bool   `json:"approval_available"`
	ApprovalID        string `json:"approval_id,omitempty"`
	Recovery          string `json:"recovery,omitempty"`
}

// SchemaBuilder builds strict JSON schemas (Q153): objects with declared
// properties, required fields and no additional properties.
type SchemaBuilder struct {
	props    map[string]any
	required []string
	desc     string
}

// NewSchema starts an object schema.
func NewSchema(desc string) *SchemaBuilder {
	return &SchemaBuilder{props: map[string]any{}, desc: desc}
}

// Prop declares a property.
func (s *SchemaBuilder) Prop(name, typ, desc string, enum ...string) *SchemaBuilder {
	p := map[string]any{"type": typ}
	if desc != "" {
		p["description"] = desc
	}
	if len(enum) > 0 {
		p["enum"] = enum
	}
	if typ == "array" {
		p["items"] = map[string]any{"type": "string"}
	}
	s.props[name] = p
	return s
}

// ArrayOfObjects declares an array property whose items are structured objects.
func (s *SchemaBuilder) ArrayOfObjects(name, desc string, props map[string]any, required ...string) *SchemaBuilder {
	item := map[string]any{"type": "object"}
	if len(props) > 0 {
		item["properties"] = props
	}
	if len(required) > 0 {
		item["required"] = required
	}
	p := map[string]any{"type": "array", "items": item}
	if desc != "" {
		p["description"] = desc
	}
	s.props[name] = p
	return s
}

// Require marks properties as required.
func (s *SchemaBuilder) Require(names ...string) *SchemaBuilder {
	s.required = append(s.required, names...)
	return s
}

// Build returns the schema value for mcp.Tool.InputSchema.
func (s *SchemaBuilder) Build() map[string]any {
	return map[string]any{
		"type":                 "object",
		"description":          s.desc,
		"properties":           s.props,
		"required":             s.required,
		"additionalProperties": false,
	}
}

// toolDef is one tool of the catalog.
type toolDef struct {
	name    string
	desc    string
	schema  map[string]any
	handler func(s *Server, ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error)
}

// Server is the MCP server together with its backend.
type Server struct {
	opts    Options
	backend wire.Backend
	log     *slog.Logger
	mcp     *mcp.Server
	tools   []string

	subMu       sync.Mutex
	subs        map[string]map[*mcp.ServerSession]struct{}
	watchCancel context.CancelFunc
	watchDone   chan struct{}
}

// ValidateToolSelection checks custom tool names before opening a daemon connection.
func ValidateToolSelection(preset string, names []string) error {
	if preset != PresetCustom {
		if len(names) > 0 {
			return fmt.Errorf("tool selection requires --preset custom")
		}
		return nil
	}
	if len(names) == 0 {
		return fmt.Errorf("custom preset requires at least one tool")
	}
	known := catalog()
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if _, ok := known[name]; !ok {
			return fmt.Errorf("unknown tool %q", name)
		}
		if seen[name] {
			return fmt.Errorf("duplicate tool %q", name)
		}
		seen[name] = true
	}
	return nil
}

// New builds the MCP server with the tools of the selected preset.
func New(opts Options) (*Server, error) {
	if err := ValidateToolSelection(opts.Preset, opts.Custom); err != nil {
		return nil, err
	}
	preset := opts.Preset
	if preset == "" {
		preset = DefaultPreset
		opts.Preset = preset
	}
	var names []string
	switch preset {
	case PresetCustom:
		names = opts.Custom
	default:
		known, ok := presets[preset]
		if !ok {
			return nil, fmt.Errorf("mcpserver: unknown preset %q", preset)
		}
		names = known
	}
	if opts.Backend == nil {
		return nil, errors.New("mcpserver: backend is required")
	}
	if opts.ServerName == "" {
		opts.ServerName = "mssh"
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	s := &Server{opts: opts, backend: opts.Backend, log: log}
	s.mcp = mcp.NewServer(&mcp.Implementation{Name: opts.ServerName, Version: opts.Version}, &mcp.ServerOptions{
		Instructions: "MSSH operates remote hosts through the local daemon. Every call is subject to the configured permission mode; " +
			"approvals are answered by a human operator, never by the agent. Start with mssh_discover.",
		Capabilities: &mcp.ServerCapabilities{
			Experimental: map[string]any{
				"tasks": map[string]any{
					"list":   map[string]any{},
					"cancel": map[string]any{},
					"requests": map[string]any{
						"tools": map[string]any{"call": map[string]any{}},
					},
				},
			},
		},
		SubscribeHandler:   s.handleSubscribe,
		UnsubscribeHandler: s.handleUnsubscribe,
	})
	catalog := catalog()
	for _, n := range names {
		def, ok := catalog[n]
		if !ok {
			return nil, fmt.Errorf("mcpserver: unknown tool %q", n)
		}
		s.register(def)
	}
	s.registerResources()
	s.registerTasksExtension()
	return s, nil
}

// Tools returns the published tool names in stable order.
func (s *Server) Tools() []string {
	names := make([]string, len(s.tools))
	copy(names, s.tools)
	sort.Strings(names)
	return names
}

// Serve runs the server on the transport until ctx ends.
func (s *Server) Serve(ctx context.Context, tr mcp.Transport) error {
	defer s.stopWatcher()
	return s.mcp.Run(ctx, tr)
}

// SDKServer exposes the underlying SDK server for in-memory tests.
func (s *Server) SDKServer() *mcp.Server { return s.mcp }

func (s *Server) register(def toolDef) {
	tool := &mcp.Tool{
		Name:        def.name,
		Description: def.desc,
		InputSchema: def.schema,
		OutputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"ok":    map[string]any{"type": "boolean"},
				"error": map[string]any{"type": "object"},
				"data":  map[string]any{},
				"meta":  map[string]any{"type": "object"},
			},
			"required":             []string{"ok"},
			"additionalProperties": false,
		},
		Annotations: &mcp.ToolAnnotations{
			Title:        def.name,
			ReadOnlyHint: def.name == ToolDiscover || def.name == ToolApprovalStatus || def.name == ToolCredentialList || def.name == ToolAudit || def.name == ToolDiagnose,
		},
	}
	s.tools = append(s.tools, def.name)
	s.mcp.AddTool(tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if req.Session != nil && req.Params != nil {
			ctx = withProgress(ctx, req.Session, req.Params.GetProgressToken())
		}
		args, err := decodeArgs(req.Params.Arguments)
		if err != nil {
			return s.errorResult(errcode.Wrap(errcode.CodeInvalidArgument, "arguments", err)), nil
		}
		data, meta, err := def.handler(s, ctx, args)
		if err != nil {
			return s.errorResult(err), nil
		}
		return s.okResult(data, meta, detailOf(args)), nil
	})
}

func (s *Server) okResult(data any, meta map[string]any, detail string) *mcp.CallToolResult {
	if data == nil && meta == nil {
		data = map[string]any{}
	}
	raw, _ := json.Marshal(data)
	if detail == "summary" || detail == "compact" {
		raw = compactJSON(raw, detail)
	}
	res := Result{OK: true, Data: raw, Meta: meta}
	if detail == "compact" && len(meta) == 0 {
		res.Meta = nil
	}
	structured, _ := json.Marshal(res)
	var sc map[string]any
	_ = json.Unmarshal(structured, &sc)
	text := string(structured)
	if detail == "summary" {
		text = summarizeText(raw, meta)
	}
	return &mcp.CallToolResult{
		StructuredContent: sc,
		Content:           []mcp.Content{&mcp.TextContent{Text: text}},
	}
}

func (s *Server) errorResult(err error) *mcp.CallToolResult {
	info := errorInfo(err)
	res := Result{OK: false, Error: &info}
	structured, _ := json.Marshal(res)
	var sc map[string]any
	_ = json.Unmarshal(structured, &sc)
	return &mcp.CallToolResult{
		IsError:           true,
		StructuredContent: sc,
		Content:           []mcp.Content{&mcp.TextContent{Text: string(structured)}},
	}
}

// errorInfo maps an error onto the stable envelope.
func errorInfo(err error) ErrorInfo {
	// Unknown/unclassified errors are not assumed safe to retry (Q156).
	info := ErrorInfo{Code: errcode.CodeInternal, Message: err.Error(), Retryable: false}
	var ce *errcode.Error
	if errors.As(err, &ce) {
		info.Code = ce.Code
		info.Message = ce.Message
		if info.Message == "" && ce.Cause != nil {
			info.Message = ce.Cause.Error()
		}
		info.Retryable = errcode.IsRetryable(err)
	}
	if info.Code == errcode.CodeResultUnknown {
		info.Retryable = false
		info.Recovery = "remote result is unknown; inspect task status/output with mssh_task and verify remote state before retrying"
	}
	if info.Code == errcode.CodeApprovalRequired {
		info.ApprovalAvailable = true
		info.Recovery = "ask a human operator to approve the pending request, then retry with approval_id"
	}
	var withID interface{ ApprovalID() string }
	if errors.As(err, &withID) {
		info.ApprovalID = withID.ApprovalID()
		if info.Code == errcode.CodeInternal {
			// An error that names an approval is an approval requirement even
			// when the backend did not classify it.
			info.Code = errcode.CodeApprovalRequired
			info.ApprovalAvailable = true
		}
	}
	if info.Code == errcode.CodePermissionDenied && info.ApprovalID == "" {
		info.ApprovalAvailable = false
	}
	if info.Retryable && info.Recovery == "" {
		info.Recovery = "retry after a short delay; check daemon status if the error persists"
	}
	if info.Code == errcode.CodeSessionTakenOver {
		info.Recovery = "another writer holds the session; request a handover with mssh_handover"
	}
	if info.Code == errcode.CodeCredentialLocked {
		info.Recovery = "the credential store is locked; a human must unlock it"
	}
	if info.Code == errcode.CodeHostKeyChanged {
		info.Recovery = "the host key changed; a human must verify the new fingerprint before connecting"
	}
	return info
}

// decodeArgs strictly decodes the raw arguments: unknown fields and wrong
// types are rejected (Q153).
func decodeArgs(raw json.RawMessage) (map[string]json.RawMessage, error) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return map[string]json.RawMessage{}, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("arguments must be a JSON object: %w", err)
	}
	return m, nil
}

// parse decodes the arguments into a typed struct, rejecting unknown fields.
// "detail" and "_meta" are protocol-level fields handled by the adapter, so
// they are stripped before the strict decode.
func parse(args map[string]json.RawMessage, out any) error {
	if out == nil {
		return nil
	}
	filtered := make(map[string]json.RawMessage, len(args))
	for k, v := range args {
		if k == "detail" || k == "_meta" {
			continue
		}
		filtered[k] = v
	}
	b, _ := json.Marshal(filtered)
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

func str(args map[string]json.RawMessage, key string) string {
	var v string
	if raw, ok := args[key]; ok && json.Unmarshal(raw, &v) == nil {
		return v
	}
	return ""
}

func detailOf(args map[string]json.RawMessage) string {
	switch d := str(args, "detail"); d {
	case "summary", "normal", "verbose":
		return d
	}
	return "compact"
}

// compactJSON drops empty values at the top level for compact output.
// compactJSON removes keys that carry no information (null, empty lists and
// empty objects) so the default answer stays short. Strings, numbers and
// booleans are kept: an empty output string is a meaningful result.
func compactJSON(b []byte, _ string) []byte {
	var v any
	if json.Unmarshal(b, &v) != nil {
		return b
	}
	m, ok := v.(map[string]any)
	if !ok {
		return b
	}
	for k, val := range m {
		switch t := val.(type) {
		case nil:
			delete(m, k)
		case []any:
			if len(t) == 0 {
				delete(m, k)
			}
		case map[string]any:
			if len(t) == 0 {
				delete(m, k)
			}
		}
	}
	out, _ := json.Marshal(m)
	return out
}

func summarizeText(raw []byte, meta map[string]any) string {
	var v any
	_ = json.Unmarshal(raw, &v)
	m, _ := v.(map[string]any)
	parts := []string{}
	for _, k := range sortedKeys(m) {
		switch t := m[k].(type) {
		case string:
			parts = append(parts, fmt.Sprintf("%s=%s", k, t))
		case float64, bool:
			parts = append(parts, fmt.Sprintf("%s=%v", k, t))
		}
	}
	if len(meta) > 0 {
		parts = append(parts, fmt.Sprintf("meta=%v", meta))
	}
	return strings.Join(parts, "\n")
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---- tools ----

func catalog() map[string]toolDef {
	c := map[string]toolDef{}
	addInventoryTools(c)
	c[ToolDiscover] = toolDef{
		name: ToolDiscover,
		desc: "Overview of what this MSSH instance allows: authorised hosts, tools, limits and examples. " +
			"discover never grants anything (Q152).",
		schema: NewSchema("Discover authorised resources and capabilities.").
			Prop("action", "string", "overview, describe or search", "overview", "describe", "search").
			Prop("query", "string", "describe: tool or resource name; search: free text").
			Require("action").Build(),
		handler: (*Server).toolDiscover,
	}
	c[ToolConnect] = toolDef{
		name: ToolConnect,
		desc: "Open a session to an authorised host, applying an optional login profile. Credentials are referenced by name, never passed.",
		schema: NewSchema("Open a session.").
			Prop("host", "string", "host name, alias or registered address").
			Prop("user", "string", "login user; defaults to the host user").
			Prop("port", "integer", "SSH port; defaults to the host port").
			Prop("profile", "string", "login profile name").
			Prop("credential", "string", "credential reference for a temporary address").
			Prop("name", "string", "session name").
			Prop("purpose", "string", "why the session is needed (audited)").
			Prop("tmux", "string", "off, auto or required", "off", "auto", "required").
			Prop("pinned", "boolean", "exempt the session from idle reclaim").
			Prop("ttl_seconds", "integer", "authorisation deadline").
			Prop("approval_id", "string", "approval consumed for this call").
			Prop("detail", "string", "compact, summary, normal or verbose", "compact", "summary", "normal", "verbose").
			Require("host").Build(),
		handler: (*Server).toolConnect,
	}
	c[ToolSession] = toolDef{
		name: ToolSession,
		desc: "List sessions, inspect one, restore its context, enter or exit a login layer, or release control.",
		schema: NewSchema("Session management.").
			Prop("action", "string", "list, get, context, enter, exit, release or close", "list", "get", "context", "enter", "exit", "release", "close").
			Prop("session_id", "string", "session id (required except for list)").
			Prop("host", "string", "list filter by host").
			Prop("status", "string", "list filter by status").
			Prop("kind", "string", "enter: su or sudo", "su", "sudo").
			Prop("user", "string", "enter: target user").
			Prop("credential", "string", "enter: credential reference bound to the target user").
			Prop("detail", "string", "compact, summary, normal or verbose", "compact", "summary", "normal", "verbose").
			Require("action").Build(),
		handler: (*Server).toolSession,
	}
	c[ToolExec] = toolDef{
		name: ToolExec,
		desc: "Run a command on a session or an authorised host. Returns a task id; the status is checked with mssh_task. " +
			"command and program are mutually exclusive, as are session_id and target.",
		schema: NewSchema("Execute a command.").
			Prop("session_id", "string", "run inside this session (persistent shell)").
			Prop("target", "string", "run on this host without a session").
			Prop("command", "string", "shell command text").
			Prop("program", "array", "program and arguments").
			Prop("cwd", "string", "working directory").
			Prop("env", "array", "environment entries NAME=VALUE").
			Prop("stdin", "string", "text written to the command's standard input").
			Prop("pty", "boolean", "request a pseudo-terminal for the command").
			Prop("encoding", "string", "text encoding of stdin and output (utf-8, gb18030, gbk, big5, shift_jis, euc-jp, euc-kr, latin1, windows-1252)").
			Prop("shell", "string", "shell used to interpret the command text").
			Prop("user", "string", "remote login user for an exec target").
			Prop("timeout_seconds", "integer", "command timeout").
			Prop("mode", "string", "sync waits for completion, async returns at once, auto decides", "sync", "async", "auto").
			Prop("idempotency_key", "string", "reuse the result of an identical request").
			Prop("approval_id", "string", "approval consumed for this call").
			Prop("input_pattern", "string", "regexp on task output that marks waiting_input").
			Prop("complete_pattern", "string", "fallback regexp on output that marks the task succeeded").
			Prop("interactive", "boolean", "allow input while the command is running").
			Prop("detail", "string", "compact, summary, normal or verbose", "compact", "summary", "normal", "verbose").
			Build(),
		handler: (*Server).toolExec,
	}
	c[ToolTask] = toolDef{
		name: ToolTask,
		desc: "Query, follow, list, input, cancel or wait for tasks started with mssh_exec and asynchronous transfers. Output is read with cursors.",
		schema: NewSchema("Task management.").
			Prop("action", "string", "status, output, follow, input, cancel, wait or list", "status", "output", "follow", "input", "cancel", "wait", "list").
			Prop("task_id", "string", "task id").
			Prop("cursor", "integer", "output: read bytes after this position").
			Prop("lines", "integer", "output: number of lines for head or tail").
			Prop("filter", "string", "output: only lines matching this text").
			Prop("max_bytes", "integer", "output: cap on returned bytes").
			Prop("input", "string", "input: text for a task waiting on stdin").
			Prop("secret", "boolean", "input: redact the value from task output").
			Prop("cancel_mode", "string", "cancel: interrupt, terminate, kill or detach", "interrupt", "terminate", "kill", "detach").
			Prop("timeout_seconds", "integer", "wait: give up after this many seconds").
			Prop("target", "string", "list filter by target").
			Prop("status", "string", "list filter by status").
			Prop("detail", "string", "compact, summary, normal or verbose", "compact", "summary", "normal", "verbose").
			Require("action").Build(),
		handler: (*Server).toolTask,
	}
	c[ToolTerminal] = toolDef{
		name: ToolTerminal,
		desc: "Interactive terminal of a session: read the screen, send input or keys, resize. Input requires the current write lease.",
		schema: NewSchema("Terminal access.").
			Prop("action", "string", "screen, input, key or resize", "screen", "input", "key", "resize").
			Prop("session_id", "string", "session id").
			Prop("lease", "string", "write lease token returned by screen").
			Prop("text", "string", "input: text to send (send \\n for Enter)").
			Prop("key", "string", "key: enter, tab, esc, ctrl-c, ctrl-d, up, down, left, right, f1-f12").
			Prop("rows", "integer", "resize: rows").
			Prop("cols", "integer", "resize: columns").
			Prop("since", "integer", "screen: cursor of the last read").
			Prop("max_bytes", "integer", "screen: cap on returned bytes").
			Prop("detail", "string", "compact, summary, normal or verbose", "compact", "summary", "normal", "verbose").
			Require("action", "session_id").Build(),
		handler: (*Server).toolTerminal,
	}
	c[ToolHandover] = toolDef{
		name: ToolHandover,
		desc: "Request control of a session held by another client, check pending requests, or cancel one.",
		schema: NewSchema("Control handover.").
			Prop("action", "string", "request, status or cancel", "request", "status", "cancel").
			Prop("session_id", "string", "session id").
			Prop("request_id", "string", "cancel: request id").
			Prop("reason", "string", "why control is needed").
			Prop("mode", "string", "queue behind the holder (default) or force (humans only)", "queue", "force").
			Prop("detail", "string", "compact, summary, normal or verbose", "compact", "summary", "normal", "verbose").
			Require("action").Build(),
		handler: (*Server).toolHandover,
	}
	c[ToolApprovalStatus] = toolDef{
		name: ToolApprovalStatus,
		desc: "Read-only view of approvals: one approval or the pending list. Agents cannot decide approvals.",
		schema: NewSchema("Approval status.").
			Prop("approval_id", "string", "approval id; omit to list pending approvals").
			Prop("detail", "string", "compact, summary, normal or verbose", "compact", "summary", "normal", "verbose").
			Build(),
		handler: (*Server).toolApproval,
	}
	diagnosticCatalog(c)
	fileCatalog(c)
	transferCatalog(c)
	auditCatalog(c)
	planCatalog(c)
	containerCatalog(c)
	clusterCatalog(c)
	automationCatalog(c)
	return c
}

func (s *Server) toolDiscover(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in struct {
		Action string `json:"action"`
		Query  string `json:"query"`
	}
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, "mssh_discover", err)
	}
	switch in.Action {
	case "overview":
		st, err := s.backend.Status(ctx)
		if err != nil {
			return nil, nil, err
		}
		hosts, err := s.backend.HostList(ctx)
		if err != nil {
			return nil, nil, err
		}
		names := s.Tools()
		tools := make([]string, 0, len(names))
		tools = append(tools, names...)
		// Examples reference only tools published by this preset, so the
		// overview never suggests a call the client cannot make.
		examples := []string{}
		published := make(map[string]bool, len(names))
		for _, n := range names {
			published[n] = true
		}
		if published[ToolDiscover] {
			examples = append(examples, `{"name":"mssh_discover","arguments":{"action":"overview"}}`)
		}
		if published[ToolExec] && published[ToolTask] {
			examples = append(examples, `{"name":"mssh_exec","arguments":{"session_id":"s-...","command":"pwd"}}`)
		}
		if published[ToolTask] {
			examples = append(examples, `{"name":"mssh_task","arguments":{"action":"output","task_id":"t-..."}}`)
		}
		return map[string]any{
			"server":     st.Version,
			"mode":       st.Mode,
			"locked":     st.Locked,
			"hosts":      hosts,
			"tools":      tools,
			"preset":     s.opts.Preset,
			"limits":     map[string]any{"note": "concurrency limits are enforced by the daemon; see daemon.status"},
			"principles": []string{"approvals are decided by humans only", "credentials are referenced by name", "discover grants nothing"},
			"examples":   examples,
		}, nil, nil
	case "describe":
		return s.describeTool(in.Query)
	case "search":
		return s.searchCatalog(in.Query)
	}
	return nil, nil, errcode.New(errcode.CodeInvalidArgument, "action must be overview, describe or search")
}

// describeTool describes one tool published by the effective preset. Tools
// outside the preset are not part of the client's capability set and are
// reported as absent (Q152: discover never widens what a client can call).
func (s *Server) describeTool(name string) (any, map[string]any, error) {
	if !containsTool(s.Tools(), name) {
		return nil, nil, errcode.New(errcode.CodeNotFound, "no such tool")
	}
	def, ok := catalog()[name]
	if !ok {
		return nil, nil, errcode.New(errcode.CodeNotFound, "no such tool")
	}
	return map[string]any{"name": def.name, "description": def.desc, "input_schema": def.schema}, nil, nil
}

// searchCatalog searches only the tools published by the effective preset.
func (s *Server) searchCatalog(q string) (any, map[string]any, error) {
	q = strings.ToLower(strings.TrimSpace(q))
	out := []map[string]any{}
	cat := catalog()
	for _, n := range s.Tools() {
		def, ok := cat[n]
		if !ok {
			continue
		}
		if q == "" || strings.Contains(strings.ToLower(def.name+" "+def.desc), q) {
			out = append(out, map[string]any{"name": def.name, "description": def.desc})
		}
	}
	return map[string]any{"results": out}, nil, nil
}

// actionAllowed reports whether the tool's published action enum lists the
// given action. Handlers use it so a schema-only enum is also enforced at
// call time (Q153).
func actionAllowed(tool, action string) bool {
	def, ok := catalog()[tool]
	if !ok {
		return false
	}
	props, ok := def.schema["properties"].(map[string]any)
	if !ok {
		return false
	}
	prop, ok := props["action"].(map[string]any)
	if !ok {
		return false
	}
	enum, ok := prop["enum"].([]string)
	if !ok {
		return false
	}
	for _, v := range enum {
		if v == action {
			return true
		}
	}
	return false
}

func containsTool(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

func (s *Server) toolConnect(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in struct {
		Host       string `json:"host"`
		User       string `json:"user"`
		Port       int    `json:"port"`
		Profile    string `json:"profile"`
		Credential string `json:"credential"`
		Name       string `json:"name"`
		Purpose    string `json:"purpose"`
		Tmux       string `json:"tmux"`
		Pinned     bool   `json:"pinned"`
		TTLSeconds int    `json:"ttl_seconds"`
		ApprovalID string `json:"approval_id"`
	}
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, "mssh_connect", err)
	}
	if in.Host == "" {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "host is required")
	}
	info, err := s.backend.Connect(ctx, wire.ConnectRequest{
		Spec: in.Host, User: in.User, Port: in.Port, Name: in.Name, Purpose: in.Purpose,
		LoginProfile: in.Profile, Credential: in.Credential, Tmux: in.Tmux, Pinned: in.Pinned,
		TTLSeconds: in.TTLSeconds, ApprovalID: in.ApprovalID,
	})
	if err != nil {
		return nil, nil, err
	}
	return info, map[string]any{"session_id": info.ID}, nil
}

func (s *Server) toolSession(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in struct {
		Action     string `json:"action"`
		SessionID  string `json:"session_id"`
		Host       string `json:"host"`
		Status     string `json:"status"`
		Kind       string `json:"kind"`
		User       string `json:"user"`
		Credential string `json:"credential"`
	}
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, "mssh_session", err)
	}
	if in.Action == "" {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "action is required")
	}
	if in.Action != "list" && in.SessionID == "" {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "session_id is required")
	}
	var (
		info *wire.SessionInfo
		list []wire.SessionInfo
		err  error
	)
	switch in.Action {
	case "list":
		list, err = s.backend.SessionList(ctx, wire.SessionFilter{Host: in.Host, Status: in.Status})
	case "get":
		info, err = s.backend.SessionGet(ctx, in.SessionID)
	case "context":
		info, err = s.backend.SessionGet(ctx, in.SessionID)
		if err == nil {
			return info, map[string]any{"context": contextOf(info)}, nil
		}
	case "enter":
		if in.Kind == "" || in.User == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "enter requires kind and user")
		}
		info, err = s.backend.SessionEnter(ctx, wire.EnterRequest{SessionID: in.SessionID, Kind: in.Kind, User: in.User, Credential: in.Credential})
	case "exit":
		info, err = s.backend.SessionExit(ctx, in.SessionID)
	case "release":
		info, err = s.backend.SessionRelease(ctx, in.SessionID)
	case "close":
		err = s.backend.SessionClose(ctx, in.SessionID)
		if err == nil {
			return map[string]any{"closed": in.SessionID}, nil, nil
		}
	default:
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "action must be list, get, context, enter, exit, release or close")
	}
	if err != nil {
		return nil, nil, err
	}
	if list != nil {
		return map[string]any{"sessions": list}, map[string]any{"count": len(list)}, nil
	}
	return info, nil, nil
}

func contextOf(info *wire.SessionInfo) map[string]any {
	layers := make([]string, 0, len(info.Layers))
	for _, l := range info.Layers {
		layers = append(layers, fmt.Sprintf("%s:%s@%s", l.Kind, l.User, l.Host))
	}
	return map[string]any{
		"host": info.Host, "address": info.Address, "user": info.User, "status": info.Status,
		"layers": layers, "lost_layers": len(info.LostLayers), "can_write": info.CanWrite, "control": info.Control,
	}
}

func (s *Server) toolExec(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in struct {
		Session         string   `json:"session_id"`
		Target          string   `json:"target"`
		Command         string   `json:"command"`
		Program         []string `json:"program"`
		Cwd             string   `json:"cwd"`
		Env             []string `json:"env"`
		Stdin           string   `json:"stdin"`
		PTY             bool     `json:"pty"`
		Encoding        string   `json:"encoding"`
		Shell           string   `json:"shell"`
		User            string   `json:"user"`
		Timeout         int      `json:"timeout_seconds"`
		Mode            string   `json:"mode"`
		Idempotency     string   `json:"idempotency_key"`
		ApprovalID      string   `json:"approval_id"`
		InputPattern    string   `json:"input_pattern"`
		CompletePattern string   `json:"complete_pattern"`
		Interactive     bool     `json:"interactive"`
	}
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, "mssh_exec", err)
	}
	switch {
	case in.Session != "" && in.Target != "":
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "session_id and target are mutually exclusive")
	case in.Session == "" && in.Target == "":
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "session_id or target is required")
	case in.Command != "" && len(in.Program) > 0:
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "command and program are mutually exclusive")
	case in.Command == "" && len(in.Program) == 0:
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "command or program is required")
	}
	if in.Mode == "" {
		in.Mode = "auto"
	}
	info, err := s.backend.Exec(ctx, wire.ExecRequest{
		Session: in.Session, Target: in.Target, Command: in.Command, Program: in.Program, Cwd: in.Cwd, Env: in.Env,
		Stdin: in.Stdin, PTY: in.PTY, Encoding: in.Encoding, Shell: in.Shell,
		User:    in.User,
		Timeout: in.Timeout, Mode: in.Mode, Idempotency: in.Idempotency, ApprovalID: in.ApprovalID,
		InputPattern: in.InputPattern, CompletePattern: in.CompletePattern, Interactive: in.Interactive,
	})
	if err != nil {
		return nil, nil, err
	}
	return info, map[string]any{"task_id": info.ID, "status": info.Status, "remote_state": info.RemoteState}, nil
}

func (s *Server) toolTask(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in struct {
		Action         string `json:"action"`
		TaskID         string `json:"task_id"`
		Cursor         uint64 `json:"cursor"`
		Lines          int    `json:"lines"`
		Filter         string `json:"filter"`
		MaxBytes       int    `json:"max_bytes"`
		CancelMode     string `json:"cancel_mode"`
		TimeoutSeconds int    `json:"timeout_seconds"`
		Target         string `json:"target"`
		Status         string `json:"status"`
		Input          string `json:"input"`
		Secret         bool   `json:"secret"`
	}
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, "mssh_task", err)
	}
	if in.Action == "" {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "action is required")
	}
	if in.Action != "list" && in.TaskID == "" {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "task_id is required")
	}
	switch in.Action {
	case "list":
		list, err := s.backend.TaskList(ctx, wire.TaskFilter{Target: in.Target, Status: in.Status})
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"tasks": list}, map[string]any{"count": len(list)}, nil
	case "status":
		info, err := s.backend.TaskGet(ctx, in.TaskID)
		if err != nil {
			return nil, nil, err
		}
		return info, taskMeta(info), nil
	case "output", "follow":
		spec := wire.OutputSpec{Mode: "tail", Lines: 200, Cursor: in.Cursor, MaxBytes: in.MaxBytes, Filter: in.Filter}
		if in.Cursor > 0 {
			spec.Mode = "since"
		} else if in.Filter != "" {
			spec.Mode = "filter"
		}
		if in.Lines > 0 && in.Cursor == 0 {
			spec.Lines = in.Lines
		}
		out, err := s.backend.TaskOutput(ctx, in.TaskID, spec)
		if err != nil {
			return nil, nil, err
		}
		info, _ := s.backend.TaskGet(ctx, in.TaskID)
		text := string(out.Bytes)
		meta := map[string]any{"cursor": out.NextCursor, "truncated": out.Truncated, "done": out.Done}
		if info != nil {
			meta["status"] = info.Status
			meta["remote_state"] = info.RemoteState
		}
		return map[string]any{"task_id": in.TaskID, "output": text}, meta, nil
	case "input":
		if in.Input == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "input is required")
		}
		info, err := s.backend.TaskInput(ctx, wire.TaskInputRequest{TaskID: in.TaskID, Input: in.Input, Secret: in.Secret})
		if err != nil {
			return nil, nil, err
		}
		return info, taskMeta(info), nil
	case "wait":
		return s.waitTask(ctx, in.TaskID, secondsOr(in.TimeoutSeconds, 30))
	case "cancel":
		mode := in.CancelMode
		if mode == "" {
			mode = "interrupt"
		}
		info, err := s.backend.TaskCancel(ctx, wire.CancelRequest{TaskID: in.TaskID, Mode: mode})
		if err != nil {
			return nil, nil, err
		}
		return info, taskMeta(info), nil
	}
	return nil, nil, errcode.New(errcode.CodeInvalidArgument, "action must be status, output, follow, input, cancel, wait or list")
}

func secondsOr(v, def int) time.Duration {
	if v <= 0 {
		return time.Duration(def) * time.Second
	}
	return time.Duration(v) * time.Second
}

func taskMeta(info *wire.TaskInfo) map[string]any {
	m := map[string]any{"status": info.Status, "remote_state": info.RemoteState}
	if info.ExitCode != nil {
		m["exit_code"] = *info.ExitCode
	}
	if info.Truncated {
		m["truncated"] = true
	}
	if info.CompletedBy != "" {
		m["completed_by"] = info.CompletedBy
	}
	if info.Progress != nil {
		m["progress"] = info.Progress
	}
	return m
}

func (s *Server) toolTerminal(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in struct {
		Action    string `json:"action"`
		SessionID string `json:"session_id"`
		Lease     string `json:"lease"`
		Text      string `json:"text"`
		Key       string `json:"key"`
		Rows      int    `json:"rows"`
		Cols      int    `json:"cols"`
		Since     uint64 `json:"since"`
		MaxBytes  int    `json:"max_bytes"`
	}
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, "mssh_terminal", err)
	}
	req := wire.TerminalRequest{SessionID: in.SessionID, Lease: in.Lease, Rows: in.Rows, Cols: in.Cols, Since: in.Since, MaxBytes: in.MaxBytes}
	var (
		screen *wire.TerminalScreen
		err    error
	)
	switch in.Action {
	case "screen":
		screen, err = s.backend.Terminal(ctx, req)
	case "input":
		if in.Text == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "text is required")
		}
		screen, err = s.backend.TerminalInput(ctx, req, []byte(in.Text))
	case "key":
		if _, ok := keyBytes(in.Key); !ok {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "unknown key")
		}
		screen, err = s.backend.TerminalKey(ctx, req, in.Key)
	case "resize":
		if in.Rows <= 0 || in.Cols <= 0 {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "rows and cols are required")
		}
		screen, err = s.backend.TerminalResize(ctx, req)
	default:
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "action must be screen, input, key or resize")
	}
	if err != nil {
		return nil, nil, err
	}
	meta := map[string]any{"cursor": screen.Cursor}
	if screen.Lease != "" {
		meta["lease"] = screen.Lease
	}
	if screen.Holder != "" {
		meta["holder"] = screen.Holder
	}
	return map[string]any{"session_id": in.SessionID, "screen": string(screen.Bytes)}, meta, nil
}

func keyBytes(key string) ([]byte, bool) {
	return termkeys.Bytes(key)
}

func (s *Server) toolHandover(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in struct {
		Action    string `json:"action"`
		SessionID string `json:"session_id"`
		RequestID string `json:"request_id"`
		Reason    string `json:"reason"`
		Mode      string `json:"mode"`
	}
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, "mssh_handover", err)
	}
	switch in.Action {
	case "request":
		if in.SessionID == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "session_id is required")
		}
		req, err := s.backend.HandoverRequest(ctx, wire.HandoverRequest{SessionID: in.SessionID, Reason: in.Reason, Mode: in.Mode})
		if err != nil {
			return nil, nil, err
		}
		return req, map[string]any{"request_id": req.ID, "status": req.Status}, nil
	case "status":
		if in.SessionID == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "session_id is required")
		}
		list, err := s.backend.HandoverStatus(ctx, in.SessionID)
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"requests": list}, map[string]any{"count": len(list)}, nil
	case "cancel":
		if in.RequestID == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "request_id is required")
		}
		if err := s.backend.HandoverCancel(ctx, in.RequestID); err != nil {
			return nil, nil, err
		}
		return map[string]any{"cancelled": in.RequestID}, nil, nil
	}
	return nil, nil, errcode.New(errcode.CodeInvalidArgument, "action must be request, status or cancel")
}

func (s *Server) toolApproval(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in struct {
		ApprovalID string `json:"approval_id"`
	}
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, "mssh_approval_status", err)
	}
	if in.ApprovalID != "" {
		info, err := s.backend.ApprovalGet(ctx, in.ApprovalID)
		if err != nil {
			return nil, nil, err
		}
		return info, map[string]any{"status": info.Status}, nil
	}
	list, err := s.backend.ApprovalList(ctx)
	if err != nil {
		return nil, nil, err
	}
	return map[string]any{"approvals": list}, map[string]any{"count": len(list)}, nil
}

// Logger returns the server logger.
func (s *Server) Logger() *slog.Logger { return s.log }
