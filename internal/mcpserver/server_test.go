package mcpserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mssh/internal/errcode"
	"mssh/internal/inspect"
	"mssh/internal/mcpserver"
	"mssh/internal/mirror"
	"mssh/internal/wire"
)

// fakeBackend records calls and returns canned answers; it never talks to a
// daemon so the adapter's contract is tested in isolation.
type fakeBackend struct {
	wire.Backend
	status         wire.DaemonStatus
	hosts          []wire.HostInfo
	hostErr        error
	credentialRefs []wire.CredentialInfo
	credentialErr  error
	connect        wire.SessionInfo
	exec           wire.TaskInfo
	out            wire.TaskOutput
	execReq        wire.ExecRequest
	inputReq       wire.TaskInputRequest
	connectE       error
	execE          error
	calls          []string

	containerReq  wire.ContainerRequest
	containerResp wire.ContainerResponse
	containerErr  error

	transferBatchReq wire.TransferBatchRequest
	auditReq         wire.AuditQueryRequest
	auditRes         wire.AuditQueryResult
	auditErr         error
	syncReq          wire.SyncRequest
	syncExecPlan     wire.SyncPlan
	sessionRead      wire.FilePreviewRequest
	sessionCopy      wire.TransferCopyRequest

	planCreateReq wire.PlanCreateRequest
	planErr       error

	sessionEdit       wire.FileEditRequest
	sessionStructured wire.FileStructuredEditRequest
}

func (f *fakeBackend) SyncApply(_ context.Context, r wire.SyncRequest) (*mirror.Summary, error) {
	f.record("sync.apply", r)
	f.syncReq = r
	return &mirror.Summary{}, nil
}

func (f *fakeBackend) SyncPreview(_ context.Context, r wire.SyncRequest) (*wire.SyncPlan, error) {
	f.record("sync.preview", r)
	f.syncReq = r
	return &wire.SyncPlan{
		Source: r.Source, Destination: r.Destination, Protocol: r.Protocol,
		Changes: []mirror.Change{{Path: "a.txt", Kind: mirror.KindAdd, Size: 1}},
	}, nil
}

func (f *fakeBackend) SyncExecute(_ context.Context, plan wire.SyncPlan) (*mirror.Summary, error) {
	f.record("sync.execute", plan)
	f.syncExecPlan = plan
	return &mirror.Summary{}, nil
}

func (f *fakeBackend) ContainerExecute(_ context.Context, req wire.ContainerRequest) (*wire.ContainerResponse, error) {
	f.record("container.execute", nil)
	f.containerReq = req
	if f.containerErr != nil {
		return nil, f.containerErr
	}
	out := f.containerResp
	return &out, nil
}

func (f *fakeBackend) TransferBatch(_ context.Context, r wire.TransferBatchRequest) (*wire.TransferBatchResult, error) {
	f.record("transfer.copy_batch", r)
	f.transferBatchReq = r
	return &wire.TransferBatchResult{Items: []wire.TransferBatchItem{}}, nil
}

func (f *fakeBackend) record(name string, _ any) { f.calls = append(f.calls, name) }

func (f *fakeBackend) Status(_ context.Context) (*wire.DaemonStatus, error) {
	f.record("status", nil)
	return &f.status, nil
}
func (f *fakeBackend) Lock(_ context.Context, reason string) error {
	f.record("lock", reason)
	return nil
}
func (f *fakeBackend) Unlock(_ context.Context, _ wire.UnlockRequest) error {
	f.record("unlock", nil)
	return nil
}
func (f *fakeBackend) HostList(_ context.Context) ([]wire.HostInfo, error) {
	f.record("host.list", nil)
	return f.hosts, f.hostErr
}
func (f *fakeBackend) CredentialList(_ context.Context) ([]wire.CredentialInfo, error) {
	f.record("credential.list", nil)
	return f.credentialRefs, f.credentialErr
}
func (f *fakeBackend) ApprovalList(_ context.Context) ([]wire.ApprovalInfo, error) {
	f.record("approval.list", nil)
	return []wire.ApprovalInfo{{ID: "ap-1", Action: "session.open", Status: "pending"}}, nil
}
func (f *fakeBackend) ApprovalGet(_ context.Context, id string) (*wire.ApprovalInfo, error) {
	f.record("approval.get", id)
	return &wire.ApprovalInfo{ID: id, Action: "session.open", Status: "pending"}, nil
}
func (f *fakeBackend) Connect(_ context.Context, r wire.ConnectRequest) (*wire.SessionInfo, error) {
	f.record("session.open", r)
	if f.connectE != nil {
		return nil, f.connectE
	}
	s := f.connect
	return &s, nil
}
func (f *fakeBackend) SessionList(_ context.Context, flt wire.SessionFilter) ([]wire.SessionInfo, error) {
	f.record("session.list", flt)
	return []wire.SessionInfo{}, nil
}
func (f *fakeBackend) SessionGet(_ context.Context, id string) (*wire.SessionInfo, error) {
	f.record("session.get", id)
	s := f.connect
	return &s, nil
}
func (f *fakeBackend) SessionEnter(_ context.Context, r wire.EnterRequest) (*wire.SessionInfo, error) {
	f.record("session.enter", r)
	return nil, errcode.New(errcode.CodePermissionDenied, "entering a layer requires approval")
}
func (f *fakeBackend) SessionExit(_ context.Context, id string) (*wire.SessionInfo, error) {
	f.record("session.exit", id)
	return nil, nil
}
func (f *fakeBackend) SessionRelease(_ context.Context, id string) (*wire.SessionInfo, error) {
	f.record("session.release", id)
	return nil, nil
}
func (f *fakeBackend) SessionClose(_ context.Context, id string) error {
	f.record("session.close", id)
	return nil
}
func (f *fakeBackend) Terminal(_ context.Context, r wire.TerminalRequest) (*wire.TerminalScreen, error) {
	f.record("terminal.screen", r)
	return &wire.TerminalScreen{Bytes: []byte("ops@node$ "), Cursor: 10, Lease: "lease-1", Holder: "agent"}, nil
}
func (f *fakeBackend) TerminalInput(_ context.Context, r wire.TerminalRequest, data []byte) (*wire.TerminalScreen, error) {
	f.record("terminal.input", string(data))
	if r.Lease != "lease-1" {
		return nil, errcode.New(errcode.CodeSessionTakenOver, "write lease held by another writer")
	}
	return &wire.TerminalScreen{Bytes: []byte("ops@node$ ls\r\nfile\r\n"), Cursor: 20, Lease: "lease-1"}, nil
}
func (f *fakeBackend) TerminalKey(_ context.Context, r wire.TerminalRequest, key string) (*wire.TerminalScreen, error) {
	f.record("terminal.key", key)
	return &wire.TerminalScreen{Bytes: []byte("ops@node$ "), Cursor: 11, Lease: r.Lease}, nil
}
func (f *fakeBackend) TerminalResize(_ context.Context, r wire.TerminalRequest) (*wire.TerminalScreen, error) {
	f.record("terminal.resize", r.Rows)
	return &wire.TerminalScreen{Cursor: 11, Lease: r.Lease}, nil
}
func (f *fakeBackend) HandoverRequest(_ context.Context, r wire.HandoverRequest) (*wire.ControlRequestInfo, error) {
	f.record("handover.request", r)
	return &wire.ControlRequestInfo{ID: "c-1", Status: "pending"}, nil
}
func (f *fakeBackend) HandoverStatus(_ context.Context, _ string) ([]wire.ControlRequestInfo, error) {
	f.record("handover.status", nil)
	return nil, nil
}
func (f *fakeBackend) HandoverCancel(_ context.Context, _ string) error {
	f.record("handover.cancel", nil)
	return nil
}
func (f *fakeBackend) Exec(_ context.Context, r wire.ExecRequest) (*wire.TaskInfo, error) {
	f.record("task.exec", r)
	f.execReq = r
	if f.execE != nil {
		return nil, f.execE
	}
	t := f.exec
	return &t, nil
}
func (f *fakeBackend) TaskGet(_ context.Context, id string) (*wire.TaskInfo, error) {
	f.record("task.get", id)
	t := f.exec
	if t.ID == "" {
		t.ID = id
	}
	return &t, nil
}
func (f *fakeBackend) TaskList(_ context.Context, flt wire.TaskFilter) ([]wire.TaskInfo, error) {
	f.record("task.list", flt)
	return []wire.TaskInfo{}, nil
}
func (f *fakeBackend) TaskOutput(_ context.Context, _ string, spec wire.OutputSpec) (*wire.TaskOutput, error) {
	f.record("task.output", spec)
	o := f.out
	return &o, nil
}
func (f *fakeBackend) TaskCancel(_ context.Context, r wire.CancelRequest) (*wire.TaskInfo, error) {
	f.record("task.cancel", r)
	t := f.exec
	t.Status = "cancelled"
	return &t, nil
}
func (f *fakeBackend) TaskInput(_ context.Context, r wire.TaskInputRequest) (*wire.TaskInfo, error) {
	f.record("task.input", r)
	f.inputReq = r
	t := f.exec
	if t.ID == "" {
		t.ID = r.TaskID
	}
	t.Status = "running"
	return &t, nil
}
func (f *fakeBackend) TaskWait(_ context.Context, _ string, timeout time.Duration) (*wire.TaskInfo, error) {
	f.record("task.wait", timeout)
	t := f.exec
	return &t, nil
}
func (f *fakeBackend) Events(_ context.Context, _ string, _ int) (*wire.EventPage, error) {
	f.record("events", nil)
	return &wire.EventPage{}, nil
}

var _ wire.Backend = (*fakeBackend)(nil)

type approvalError struct{ id string }

func (e approvalError) Error() string      { return "approval required: " + e.id }
func (e approvalError) ApprovalID() string { return e.id }
func (e approvalError) Unwrap() error      { return errcode.ErrApprovalRequired }

type harness struct {
	t   *testing.T
	f   *fakeBackend
	srv *mcpserver.Server
	cs  *mcp.ClientSession
}

func start(t *testing.T, preset string) *harness {
	t.Helper()
	f := &fakeBackend{
		status:  wire.DaemonStatus{Version: "1.0.0", Mode: "operations"},
		hosts:   []wire.HostInfo{{Name: "node", Address: "127.0.0.1", User: "ops"}},
		connect: wire.SessionInfo{ID: "s-1", Host: "node", Status: "ready", CanWrite: true},
		exec:    wire.TaskInfo{ID: "t-1", Status: "running", RemoteState: "running"},
		out:     wire.TaskOutput{Bytes: []byte("hello\n"), NextCursor: 6, Done: true},
	}
	srv, err := mcpserver.New(mcpserver.Options{Backend: f, Preset: preset, Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ct, st := mcp.NewInMemoryTransports()
	if _, err := srv.SDKServer().Connect(t.Context(), st, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil)
	cs, err := client.Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return &harness{t: t, f: f, srv: srv, cs: cs}
}

// call invokes a tool with a map of arguments and decodes the unified result.
func (h *harness) call(name string, args map[string]any) (mcpserver.Result, *mcp.CallToolResult) {
	h.t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.callRaw(name, raw)
}

// callRaw passes the arguments through unmodified (for strictness tests).
func (h *harness) callRaw(name string, raw json.RawMessage) (mcpserver.Result, *mcp.CallToolResult) {
	h.t.Helper()
	res, err := h.cs.CallTool(h.t.Context(), &mcp.CallToolParams{Name: name, Arguments: raw})
	if err != nil {
		h.t.Fatalf("CallTool %s: %v", name, err)
	}
	if res.StructuredContent == nil {
		h.t.Fatalf("CallTool %s: no structured content (text %q)", name, textOf(res))
	}
	b, _ := json.Marshal(res.StructuredContent)
	var r mcpserver.Result
	if err := json.Unmarshal(b, &r); err != nil {
		h.t.Fatalf("decode result: %v (%s)", err, b)
	}
	return r, res
}

func textOf(res *mcp.CallToolResult) string {
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

func decodeData(t *testing.T, r mcpserver.Result, v any) {
	t.Helper()
	if !r.OK {
		t.Fatalf("expected ok result, got %+v", r)
	}
	if err := json.Unmarshal(r.Data, v); err != nil {
		t.Fatalf("data %s: %v", r.Data, err)
	}
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

func TestPresetsPublishOnlyTheirTools(t *testing.T) {
	minimal := start(t, "minimal")
	if got := minimal.srv.Tools(); strings.Join(got, ",") != "mssh_approval_status,mssh_discover,mssh_session,mssh_task" {
		t.Fatalf("minimal preset tools: %v", got)
	}
	debug := start(t, "debug")
	got := debug.srv.Tools()
	if len(got) != 12 || !contains(got, "mssh_exec") || !contains(got, "mssh_terminal") || !contains(got, "mssh_log") || !contains(got, "mssh_capture") || !contains(got, "mssh_file") {
		t.Fatalf("debug preset tools: %v", got)
	}
	if !contains(mcpserver.Presets(), "kubernetes") || len(mcpserver.Presets()) != 8 {
		t.Fatalf("presets: %v", mcpserver.Presets())
	}
	custom, err := mcpserver.New(mcpserver.Options{Backend: &fakeBackend{}, Preset: "custom", Custom: []string{"mssh_discover"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := custom.Tools(); len(got) != 1 || got[0] != "mssh_discover" {
		t.Fatalf("custom preset tools: %v", got)
	}
	if _, err := mcpserver.New(mcpserver.Options{Backend: &fakeBackend{}, Preset: "custom", Custom: []string{"mssh_nope"}}); err == nil {
		t.Fatal("unknown custom tool accepted")
	}
	if _, err := mcpserver.New(mcpserver.Options{Backend: &fakeBackend{}, Preset: "bogus"}); err == nil {
		t.Fatal("unknown preset accepted")
	}
	if _, err := mcpserver.New(mcpserver.Options{}); err == nil {
		t.Fatal("missing backend accepted")
	}
	if _, err := mcpserver.New(mcpserver.Options{Backend: &fakeBackend{}}); err != nil {
		t.Fatalf("default preset must be valid: %v", err)
	}
	list, err := debug.cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Tools) != 12 {
		t.Fatalf("ListTools returned %d tools", len(list.Tools))
	}
	for _, tool := range list.Tools {
		if tool.InputSchema == nil || tool.Description == "" {
			t.Fatalf("tool %s lacks schema or description", tool.Name)
		}
	}
}

func TestDiscoverOverviewDescribeSearch(t *testing.T) {
	h := start(t, "debug")
	r, res := h.call("mssh_discover", map[string]any{"action": "overview"})
	if !r.OK || r.Error != nil || res.IsError {
		t.Fatalf("overview: %+v", r)
	}
	var overview struct {
		Mode       string          `json:"mode"`
		Hosts      []wire.HostInfo `json:"hosts"`
		Tools      []string        `json:"tools"`
		Principles []string        `json:"principles"`
	}
	decodeData(t, r, &overview)
	if overview.Mode != "operations" || len(overview.Hosts) != 1 || overview.Hosts[0].Name != "node" || len(overview.Tools) != 12 {
		t.Fatalf("overview = %+v", overview)
	}
	if len(overview.Principles) == 0 {
		t.Fatal("overview must state the operating principles")
	}
	r, _ = h.call("mssh_discover", map[string]any{"action": "describe", "query": "mssh_exec"})
	var d struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		InputSchema map[string]any `json:"input_schema"`
	}
	decodeData(t, r, &d)
	if d.Name != "mssh_exec" || d.InputSchema["additionalProperties"] != false {
		t.Fatalf("describe = %+v", d)
	}
	r, _ = h.call("mssh_discover", map[string]any{"action": "describe", "query": "mssh_nope"})
	if r.OK || r.Error == nil || r.Error.Code != "NOT_FOUND" {
		t.Fatalf("describe unknown tool = %+v", r)
	}
	r, _ = h.call("mssh_discover", map[string]any{"action": "search", "query": "task"})
	var sr struct {
		Results []map[string]any `json:"results"`
	}
	decodeData(t, r, &sr)
	names := map[string]bool{}
	for _, r := range sr.Results {
		names[r["name"].(string)] = true
	}
	if !names["mssh_task"] || names["mssh_terminal"] {
		t.Fatalf("search = %+v", sr)
	}
	r, res = h.callRaw("mssh_discover", json.RawMessage(`{"action":"bogus"}`))
	if r.OK || res.IsError != true || r.Error == nil || r.Error.Code != "INVALID_ARGUMENT" || r.Error.Retryable {
		t.Fatalf("bogus action = %+v", r)
	}
	for _, c := range h.f.calls {
		if c == "unlock" || c == "lock" {
			t.Fatal("discover must not touch the lock state")
		}
	}
}

func TestArgumentsAreValidatedStrictly(t *testing.T) {
	h := start(t, "debug")
	cases := []struct {
		name string
		args string
	}{
		{"mssh_connect", `{"host":"node","unexpected":1}`},
		{"mssh_connect", `{"host":123}`},
		{"mssh_connect", `{"port":"22"}`},
		{"mssh_exec", `{"session_id":"s-1","command":"ls","program":["ls"]}`},
		{"mssh_exec", `{"session_id":"s-1","target":"node","command":"ls"}`},
		{"mssh_exec", `{"session_id":"s-1"}`},
		{"mssh_exec", `{"command":"ls"}`},
		{"mssh_session", `{"action":"get"}`},
		{"mssh_session", `{"action":"enter","session_id":"s-1","kind":"su"}`},
		{"mssh_session", `{"action":"launch","session_id":"s-1"}`},
		{"mssh_terminal", `{"action":"key","session_id":"s-1","key":"ctrl-alt-del"}`},
		{"mssh_terminal", `{"action":"input","session_id":"s-1","lease":"x"}`},
		{"mssh_terminal", `{"action":"resize","session_id":"s-1"}`},
		{"mssh_handover", `{"action":"request"}`},
		{"mssh_handover", `{"action":"cancel"}`},
		{"mssh_task", `{"action":"status"}`},
	}
	for _, c := range cases {
		before := len(h.f.calls)
		r, res := h.callRaw(c.name, json.RawMessage(c.args))
		if res.IsError != true || r.OK || r.Error == nil {
			t.Fatalf("%s %s: expected error, got %+v", c.name, c.args, r)
		}
		if r.Error.Code != "INVALID_ARGUMENT" {
			t.Fatalf("%s %s: code %s", c.name, c.args, r.Error.Code)
		}
		if len(h.f.calls) != before {
			t.Fatalf("%s %s: backend was called before validation", c.name, c.args)
		}
	}
	// detail and _meta are protocol-level fields and always accepted
	r, res := h.callRaw("mssh_connect", json.RawMessage(`{"host":"node","detail":"verbose","_meta":{"x":1}}`))
	if res.IsError || !r.OK {
		t.Fatalf("detail/_meta must be accepted: %+v", r)
	}
	if len(h.f.calls) == 0 || h.f.calls[0] != "session.open" {
		t.Fatalf("backend not called: %v", h.f.calls)
	}
}

func TestErrorEnvelopeCarriesStableCodes(t *testing.T) {
	h := start(t, "debug")
	h.f.connectE = errcode.New(errcode.CodePermissionDenied, "mode is readonly")
	r, res := h.call("mssh_connect", map[string]any{"host": "node"})
	if !res.IsError || r.OK || r.Error == nil || r.Error.Code != "PERMISSION_DENIED" || r.Error.Retryable {
		t.Fatalf("permission error = %+v", r)
	}
	if textOf(res) == "" || !strings.Contains(textOf(res), `"code":"PERMISSION_DENIED"`) {
		t.Fatalf("text content must mirror the envelope: %s", textOf(res))
	}
	h.f.connectE = errors.New("plain failure")
	r, _ = h.call("mssh_connect", map[string]any{"host": "node"})
	if r.Error == nil || r.Error.Code != "INTERNAL_ERROR" || r.Error.Retryable || r.Error.Message != "plain failure" {
		t.Fatalf("plain error = %+v", r)
	}
	h.f.connectE = errcode.Wrap(errcode.CodeConnectionFailed, "", errors.New("dial tcp: refused"))
	r, _ = h.call("mssh_connect", map[string]any{"host": "node"})
	if r.Error == nil || r.Error.Code != "CONNECTION_FAILED" || r.Error.Message != "dial tcp: refused" || !r.Error.Retryable {
		t.Fatalf("wrapped error = %+v", r)
	}
	h.f.connectE = approvalError{id: "ap-7"}
	r, _ = h.call("mssh_connect", map[string]any{"host": "node"})
	if r.Error == nil || r.Error.Code != "APPROVAL_REQUIRED" || !r.Error.ApprovalAvailable || r.Error.ApprovalID != "ap-7" || !strings.Contains(r.Error.Recovery, "approval_id") {
		t.Fatalf("approval error = %+v", r)
	}
	h.f.connectE = errcode.New(errcode.CodeSessionTakenOver, "")
	r, _ = h.call("mssh_connect", map[string]any{"host": "node"})
	if r.Error == nil || r.Error.Code != "SESSION_TAKEN_OVER" || !strings.Contains(r.Error.Recovery, "mssh_handover") {
		t.Fatalf("takeover error = %+v", r)
	}
	h.f.connectE = errcode.New(errcode.CodeCredentialLocked, "")
	r, _ = h.call("mssh_connect", map[string]any{"host": "node"})
	if r.Error == nil || !strings.Contains(r.Error.Recovery, "unlock") {
		t.Fatalf("locked error = %+v", r)
	}
}

func TestConnectSessionContextFlow(t *testing.T) {
	h := start(t, "debug")
	r, _ := h.call("mssh_connect", map[string]any{"host": "node", "name": "work", "purpose": "check load", "profile": "app", "tmux": "auto", "pinned": true, "ttl_seconds": 600})
	if !r.OK || r.Meta["session_id"] != "s-1" {
		t.Fatalf("connect = %+v", r)
	}
	var s wire.SessionInfo
	decodeData(t, r, &s)
	if s.ID != "s-1" || s.Host != "node" {
		t.Fatalf("session = %+v", s)
	}
	r, _ = h.call("mssh_session", map[string]any{"action": "list", "host": "node"})
	if !r.OK || r.Meta["count"].(float64) != 0 {
		t.Fatalf("list = %+v", r)
	}
	r, _ = h.call("mssh_session", map[string]any{"action": "get", "session_id": "s-1"})
	decodeData(t, r, &s)
	if s.ID != "s-1" {
		t.Fatalf("get = %+v", s)
	}
	r, _ = h.call("mssh_session", map[string]any{"action": "context", "session_id": "s-1"})
	var ctxInfo map[string]any
	decodeData(t, r, &ctxInfo)
	if ctxInfo["host"] != "node" || ctxInfo["can_write"] != true || ctxInfo["status"] != "ready" {
		t.Fatalf("context = %+v", ctxInfo)
	}
	r, _ = h.call("mssh_session", map[string]any{"action": "enter", "session_id": "s-1", "kind": "su", "user": "app", "credential": "app-pw"})
	if r.OK || r.Error == nil || r.Error.Code != "PERMISSION_DENIED" {
		t.Fatalf("enter = %+v", r)
	}
	r, _ = h.call("mssh_session", map[string]any{"action": "close", "session_id": "s-1"})
	if !r.OK {
		t.Fatalf("close = %+v", r)
	}
}

func TestExecTaskFlow(t *testing.T) {
	h := start(t, "debug")
	r, _ := h.call("mssh_exec", map[string]any{"session_id": "s-1", "command": "uptime", "cwd": "/tmp", "env": []string{"LC_ALL=C"}, "stdin": "input\n", "pty": true, "encoding": "gb18030", "shell": "/bin/sh", "user": "ops", "timeout_seconds": 30, "mode": "sync", "idempotency_key": "k1"})
	if !r.OK || r.Meta["task_id"] != "t-1" || r.Meta["status"] != "running" || r.Meta["remote_state"] != "running" {
		t.Fatalf("exec = %+v", r)
	}
	var task wire.TaskInfo
	decodeData(t, r, &task)
	if task.ID != "t-1" || task.Status != "running" {
		t.Fatalf("task = %+v", task)
	}
	if h.f.execReq.Stdin != "input\n" || !h.f.execReq.PTY || h.f.execReq.Encoding != "gb18030" || h.f.execReq.Shell != "/bin/sh" || h.f.execReq.User != "ops" {
		t.Fatalf("exec request = %+v", h.f.execReq)
	}
	r, _ = h.call("mssh_task", map[string]any{"action": "status", "task_id": "t-1"})
	decodeData(t, r, &task)
	if r.Meta["remote_state"] != "running" || r.Meta["status"] != "running" {
		t.Fatalf("status = %+v", r)
	}
	r, _ = h.call("mssh_task", map[string]any{"action": "output", "task_id": "t-1", "lines": 50, "max_bytes": 1024})
	var out struct {
		TaskID string `json:"task_id"`
		Output string `json:"output"`
	}
	decodeData(t, r, &out)
	if out.Output != "hello\n" || r.Meta["cursor"].(float64) != 6 || r.Meta["done"] != true || r.Meta["truncated"] != false {
		t.Fatalf("output = %+v / %+v", out, r.Meta)
	}
	r, _ = h.call("mssh_task", map[string]any{"action": "wait", "task_id": "t-1", "timeout_seconds": 5})
	if !r.OK {
		t.Fatalf("wait = %+v", r)
	}
	// a running task's follow call streams incremental text without dropping bytes
	h.f.out = wire.TaskOutput{Bytes: []byte("partial"), NextCursor: 7, Done: false}
	r, _ = h.call("mssh_task", map[string]any{"action": "follow", "task_id": "t-1"})
	decodeData(t, r, &out)
	if out.Output != "partial" || r.Meta["done"] != false || r.Meta["cursor"].(float64) != 7 {
		t.Fatalf("follow of a running task = %+v / %+v", out, r.Meta)
	}
	r, _ = h.call("mssh_task", map[string]any{"action": "list"})
	if !r.OK || r.Meta["count"].(float64) != 0 {
		t.Fatalf("task list = %+v", r)
	}
	r, _ = h.call("mssh_task", map[string]any{"action": "cancel", "task_id": "t-1", "cancel_mode": "terminate"})
	if !r.OK || r.Meta["status"] != "cancelled" {
		t.Fatalf("cancel = %+v", r)
	}
}

func TestTerminalLeaseAndHandover(t *testing.T) {
	h := start(t, "debug")
	r, _ := h.call("mssh_terminal", map[string]any{"action": "screen", "session_id": "s-1"})
	if !r.OK || r.Meta["lease"] != "lease-1" || r.Meta["holder"] != "agent" || r.Meta["cursor"].(float64) != 10 {
		t.Fatalf("screen = %+v", r)
	}
	var scr struct {
		Screen string `json:"screen"`
	}
	decodeData(t, r, &scr)
	if scr.Screen != "ops@node$ " {
		t.Fatalf("screen = %q", scr.Screen)
	}
	r, res := h.call("mssh_terminal", map[string]any{"action": "input", "session_id": "s-1", "text": "ls\n", "lease": "stale"})
	if !res.IsError || r.Error == nil || r.Error.Code != "SESSION_TAKEN_OVER" {
		t.Fatalf("stale lease = %+v", r)
	}
	r, _ = h.call("mssh_terminal", map[string]any{"action": "input", "session_id": "s-1", "text": "ls\r", "lease": "lease-1"})
	if !r.OK {
		t.Fatalf("valid lease = %+v", r)
	}
	for _, key := range []string{"enter", "tab", "esc", "ctrl-c", "ctrl-d", "up", "down", "left", "right", "home", "end", "pageup", "pagedown", "backspace", "delete", "f1", "f5", "f12"} {
		r, res = h.call("mssh_terminal", map[string]any{"action": "key", "session_id": "s-1", "key": key, "lease": "lease-1"})
		if res.IsError {
			t.Fatalf("key %s = %+v", key, r)
		}
	}
	r, _ = h.call("mssh_terminal", map[string]any{"action": "resize", "session_id": "s-1", "rows": 40, "cols": 120, "lease": "lease-1"})
	if !r.OK {
		t.Fatalf("resize = %+v", r)
	}
	r, _ = h.call("mssh_handover", map[string]any{"action": "request", "session_id": "s-1", "reason": "need to run diagnostics"})
	if !r.OK || r.Meta["request_id"] != "c-1" || r.Meta["status"] != "pending" {
		t.Fatalf("handover request = %+v", r)
	}
	r, _ = h.call("mssh_handover", mapstringany("status", "s-1", ""))
	if !r.OK || r.Meta["count"].(float64) != 0 {
		t.Fatalf("handover status = %+v", r)
	}
	r, _ = h.call("mssh_handover", map[string]any{"action": "cancel", "request_id": "c-1"})
	if !r.OK {
		t.Fatalf("handover cancel = %+v", r)
	}
}

func mapstringany(action, sessionID, requestID string) map[string]any {
	m := map[string]any{"action": action}
	if sessionID != "" {
		m["session_id"] = sessionID
	}
	if requestID != "" {
		m["request_id"] = requestID
	}
	return m
}

func TestApprovalStatusIsReadOnly(t *testing.T) {
	h := start(t, "debug")
	r, _ := h.call("mssh_approval_status", map[string]any{})
	if !r.OK || r.Meta["count"].(float64) != 1 {
		t.Fatalf("approval list = %+v", r)
	}
	var list struct {
		Approvals []wire.ApprovalInfo `json:"approvals"`
	}
	decodeData(t, r, &list)
	if len(list.Approvals) != 1 || list.Approvals[0].ID != "ap-1" || list.Approvals[0].Status != "pending" {
		t.Fatalf("approvals = %+v", list)
	}
	r, _ = h.call("mssh_approval_status", map[string]any{"approval_id": "ap-1"})
	if !r.OK || r.Meta["status"] != "pending" {
		t.Fatalf("approval get = %+v", r)
	}
	for _, c := range h.f.calls {
		if strings.HasPrefix(c, "approval.decide") {
			t.Fatal("approval_status must never decide")
		}
	}
}

func TestDetailLevelsShapeTheText(t *testing.T) {
	h := start(t, "debug")
	r, res := h.call("mssh_connect", map[string]any{"host": "node"})
	if !r.OK || !strings.Contains(textOf(res), `"ok":true`) {
		t.Fatalf("compact text = %s", textOf(res))
	}
	if strings.Contains(strings.ToLower(string(r.Data)), "layers") && !strings.Contains(string(r.Data), `"layers"`) {
		t.Fatalf("compact data = %s", r.Data)
	}
	res, err := h.cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "mssh_connect", Arguments: json.RawMessage(`{"host":"node","detail":"summary"}`)})
	if err != nil {
		t.Fatal(err)
	}
	txt := textOf(res)
	if strings.Contains(txt, `"ok"`) || !strings.Contains(txt, "id=s-1") {
		t.Fatalf("summary text = %s", txt)
	}
	_, res = h.callRaw("mssh_connect", json.RawMessage(`{"host":"node","detail":"normal"}`))
	if !strings.Contains(textOf(res), `"ok":true`) || !strings.Contains(textOf(res), `"id":"s-1"`) {
		t.Fatalf("normal text = %s", textOf(res))
	}
}

// --- Phase 07 diagnostics methods ---------------------------------------

func (f *fakeBackend) Inspect(_ context.Context, req wire.InspectRequest) (*inspect.Snapshot, error) {
	f.record("host.inspect", req)
	return &inspect.Snapshot{Host: req.Host}, nil
}

func (f *fakeBackend) LogQuery(_ context.Context, req wire.LogQueryRequest) (*wire.LogQueryResult, error) {
	f.record("log.query", req)
	return &wire.LogQueryResult{Host: req.Host, Sources: []string{"app"}, Events: nil}, nil
}

func (f *fakeBackend) LogWatch(_ context.Context, req wire.LogWatchRequest) (*wire.LogWatchResult, error) {
	f.record("log.watch", req)
	return &wire.LogWatchResult{Cursor: 1}, nil
}

func (f *fakeBackend) Capture(_ context.Context, req wire.CaptureRequest) (*wire.CaptureResult, error) {
	f.record("capture", req)
	return &wire.CaptureResult{}, nil
}

func (f *fakeBackend) Diagnose(_ context.Context, req wire.DiagnoseRequest) (*wire.DiagnoseResult, error) {
	f.record("diagnose", req)
	return &wire.DiagnoseResult{Host: req.Host}, nil
}

func TestDiscoverEffectivePreset(t *testing.T) {
	for _, tc := range []struct{ input, want string }{{"", "debug"}, {"minimal", "minimal"}, {"full", "full"}} {
		h := start(t, tc.input)
		r, _ := h.call("mssh_discover", map[string]any{"action": "overview"})
		var result struct {
			Preset string
			Tools  []string
		}
		decodeData(t, r, &result)
		if !r.OK || result.Preset != tc.want || len(result.Tools) != len(h.srv.Tools()) || tc.input == "" && len(result.Tools) != 12 {
			t.Errorf("requested %q got %q, %d tools", tc.input, result.Preset, len(result.Tools))
		}
	}
}

func TestErrorInfoResultUnknownAndUnclassifiedNotRetryable(t *testing.T) {
	h := start(t, "debug")
	h.f.connectE = errcode.New(errcode.CodeResultUnknown, "transport dropped")
	r, _ := h.call("mssh_connect", map[string]any{"host": "node"})
	if r.Error == nil || r.Error.Code != "RESULT_UNKNOWN" || r.Error.Retryable {
		t.Fatalf("RESULT_UNKNOWN must not be retryable: %+v", r)
	}
	if !strings.Contains(strings.ToLower(r.Error.Recovery), "mssh_task") || !strings.Contains(strings.ToLower(r.Error.Recovery), "verify") {
		t.Fatalf("RESULT_UNKNOWN missing recovery guidance: %+v", r.Error)
	}
	h.f.connectE = errors.New("unexpected internal failure")
	r, _ = h.call("mssh_connect", map[string]any{"host": "node"})
	if r.Error == nil || r.Error.Code != "INTERNAL_ERROR" || r.Error.Retryable {
		t.Fatalf("unclassified INTERNAL_ERROR must not default to retryable: %+v", r)
	}
}
