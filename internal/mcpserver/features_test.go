package mcpserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mssh/internal/errcode"
	"mssh/internal/mcpserver"
	"mssh/internal/wire"
)

// featureBackend wraps fakeBackend with controllable behaviour for the 06c
// feature tests (resources, subscriptions, progress, tasks extension).
type featureBackend struct {
	*fakeBackend
	mu          sync.Mutex
	hostCalls   int
	hostErrFrom int

	tasks  []wire.TaskInfo
	events func(cursor string) (*wire.EventPage, error)

	waitCalls int
	waitFn    func(calls int) (*wire.TaskInfo, error)
}

func newFeatureBackend() *featureBackend {
	return &featureBackend{
		fakeBackend: &fakeBackend{
			status:  wire.DaemonStatus{Version: "1.0.0", Mode: "operations"},
			hosts:   []wire.HostInfo{{Name: "node", Address: "127.0.0.1", User: "ops"}},
			connect: wire.SessionInfo{ID: "s-9", Host: "node", Status: "ready"},
			exec:    wire.TaskInfo{ID: "t-1", Status: "running", RemoteState: "running"},
			out:     wire.TaskOutput{Bytes: []byte("hello\n"), NextCursor: 6, Done: true},
		},
	}
}

func (f *featureBackend) HostList(ctx context.Context) ([]wire.HostInfo, error) {
	f.mu.Lock()
	f.hostCalls++
	calls := f.hostCalls
	f.mu.Unlock()
	if f.hostErrFrom > 0 && calls >= f.hostErrFrom {
		return nil, errcode.New(errcode.CodePermissionDenied, "host list is not allowed for this client")
	}
	return f.fakeBackend.HostList(ctx)
}

func (f *featureBackend) Events(_ context.Context, cursor string, _ int) (*wire.EventPage, error) {
	f.mu.Lock()
	fn := f.events
	f.mu.Unlock()
	if fn != nil {
		return fn(cursor)
	}
	return &wire.EventPage{Cursor: cursor}, nil
}

func (f *featureBackend) TaskGet(_ context.Context, id string) (*wire.TaskInfo, error) {
	for i := range f.tasks {
		if f.tasks[i].ID == id {
			t := f.tasks[i]
			return &t, nil
		}
	}
	return nil, errcode.New(errcode.CodeNotFound, "task "+id+" not found")
}

func (f *featureBackend) TaskList(_ context.Context, _ wire.TaskFilter) ([]wire.TaskInfo, error) {
	out := make([]wire.TaskInfo, len(f.tasks))
	copy(out, f.tasks)
	return out, nil
}

func (f *featureBackend) TaskOutput(_ context.Context, _ string, _ wire.OutputSpec) (*wire.TaskOutput, error) {
	o := f.fakeBackend.out
	if o.NextCursor == 0 {
		o.NextCursor = uint64(len(o.Bytes))
	}
	return &o, nil
}

func (f *featureBackend) TaskCancel(_ context.Context, r wire.CancelRequest) (*wire.TaskInfo, error) {
	for i := range f.tasks {
		if f.tasks[i].ID == r.TaskID {
			t := f.tasks[i]
			t.Status = "cancelled"
			return &t, nil
		}
	}
	return nil, errcode.New(errcode.CodeNotFound, "task "+r.TaskID+" not found")
}

func (f *featureBackend) TaskWait(_ context.Context, id string, _ time.Duration) (*wire.TaskInfo, error) {
	f.mu.Lock()
	f.waitCalls++
	calls := f.waitCalls
	fn := f.waitFn
	f.mu.Unlock()
	if fn != nil {
		return fn(calls)
	}
	t := wire.TaskInfo{ID: id, Status: "succeeded", ExitCode: intPtr(0)}
	return &t, nil
}

func intPtr(v int) *int { return &v }

type featureHarness struct {
	f   *featureBackend
	cs  *mcp.ClientSession
	srv *mcpserver.Server
	cli *mcp.Client
}

func startFeature(t *testing.T, f *featureBackend, copts *mcp.ClientOptions, prepare func(*mcp.Client) error) *featureHarness {
	t.Helper()
	srv, err := mcpserver.New(mcpserver.Options{Backend: f, Preset: "debug", Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "feature-client", Version: "1"}, copts)
	if prepare != nil {
		if err := prepare(client); err != nil {
			t.Fatalf("prepare client: %v", err)
		}
	}
	ct, st := mcp.NewInMemoryTransports()
	if _, err := srv.SDKServer().Connect(t.Context(), st, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	cs, err := client.Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() {
		_ = cs.Close()
		srv.Close()
	})
	return &featureHarness{f: f, cs: cs, srv: srv, cli: client}
}

func TestResourcesAreReadThroughTheBackendPerCall(t *testing.T) {
	f := newFeatureBackend()
	f.hostErrFrom = 3
	h := startFeature(t, f, nil, nil)

	// mssh://hosts is listed as a concrete resource.
	res, err := h.cs.ListResources(t.Context(), nil)
	if err != nil {
		t.Fatalf("ListResources: %v", err)
	}
	found := false
	for _, r := range res.Resources {
		if r.URI == mcpserver.URIHosts {
			found = true
		}
	}
	if !found {
		t.Fatalf("mssh://hosts not listed: %+v", res.Resources)
	}
	// Session and task output templates are listed.
	tpl, err := h.cs.ListResourceTemplates(t.Context(), nil)
	if err != nil {
		t.Fatalf("ListResourceTemplates: %v", err)
	}
	uris := map[string]bool{}
	for _, r := range tpl.ResourceTemplates {
		uris[r.URITemplate] = true
	}
	if !uris["mssh://sessions/{session_id}"] || !uris["mssh://tasks/{task_id}/output"] {
		t.Fatalf("missing resource templates: %v", uris)
	}

	// First read succeeds and returns the hosts data.
	hosts, err := h.cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: mcpserver.URIHosts})
	if err != nil {
		t.Fatalf("read hosts: %v", err)
	}
	if len(hosts.Contents) != 1 || !strings.Contains(hosts.Contents[0].Text, `"node"`) {
		t.Fatalf("hosts content: %+v", hosts.Contents)
	}
	// Second read succeeds too; the backend is consulted on every read.
	before := len(f.calls)
	if _, err := h.cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: mcpserver.URIHosts}); err != nil {
		t.Fatalf("second read hosts: %v", err)
	}
	seenHostList := false
	for _, c := range f.calls[before:] {
		if c == "host.list" {
			seenHostList = true
		}
	}
	if !seenHostList {
		t.Fatalf("resource read did not call backend: %v", f.calls[before:])
	}
	// Third read is denied because permissions changed between reads.
	if _, err := h.cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: mcpserver.URIHosts}); err == nil {
		t.Fatal("third resource read succeeded after permission was revoked")
	} else if !strings.Contains(err.Error(), "PERMISSION_DENIED") {
		t.Fatalf("third read error = %v, want PERMISSION_DENIED", err)
	}

	// Session resource returns current state.
	sess, err := h.cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "mssh://sessions/s-9"})
	if err != nil {
		t.Fatalf("read session: %v", err)
	}
	if !strings.Contains(sess.Contents[0].Text, `"s-9"`) {
		t.Fatalf("session content: %s", sess.Contents[0].Text)
	}
	// Task output resource returns redacted output through the same backend.
	task, err := h.cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "mssh://tasks/t-1/output"})
	if err != nil {
		t.Fatalf("read task output: %v", err)
	}
	if !strings.Contains(task.Contents[0].Text, "hello") {
		t.Fatalf("task output content: %s", task.Contents[0].Text)
	}
	// The equivalent tool path remains available.
	r, _ := h.callTool(t, "mssh_session", map[string]any{"action": "list"})
	if !r.OK {
		t.Fatalf("mssh_session list failed: %+v", r)
	}
	// Unknown resources are rejected.
	if _, err := h.cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "mssh://captures/c-1/summary"}); err == nil {
		t.Fatal("unknown resource was accepted")
	}
}

func (h *featureHarness) callTool(t *testing.T, name string, args map[string]any) (mcpserver.Result, *mcp.CallToolResult) {
	t.Helper()
	res, err := h.cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("CallTool %s: %v", name, err)
	}
	var r mcpserver.Result
	out, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatalf("decode result: %v (%s)", err, out)
	}
	return r, res
}

func TestResourceSubscriptionsPushUpdatesFromEvents(t *testing.T) {
	f := newFeatureBackend()
	var mu sync.Mutex
	emitted := 0
	f.events = func(cursor string) (*wire.EventPage, error) {
		mu.Lock()
		defer mu.Unlock()
		if emitted == 0 {
			emitted++
			return &wire.EventPage{
				Events: []wire.EventInfo{{ID: "ev-1", Stream: "task:t-1", Kind: "task.completed"}},
				Cursor: "c-1",
			}, nil
		}
		return &wire.EventPage{Cursor: "c-1"}, nil
	}
	updated := make(chan string, 8)
	opts := &mcp.ClientOptions{
		ResourceUpdatedHandler: func(_ context.Context, req *mcp.ResourceUpdatedNotificationRequest) {
			updated <- req.Params.URI
		},
	}
	h := startFeature(t, f, opts, nil)

	if err := h.cs.Subscribe(t.Context(), &mcp.SubscribeParams{URI: "mssh://tasks/t-1/output"}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	select {
	case uri := <-updated:
		if uri != "mssh://tasks/t-1/output" {
			t.Fatalf("updated uri = %q", uri)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no resources/updated notification received")
	}
	if err := h.cs.Unsubscribe(t.Context(), &mcp.UnsubscribeParams{URI: "mssh://tasks/t-1/output"}); err != nil {
		t.Fatalf("Unsubscribe: %v", err)
	}
	// After unsubscribing, a new event must not be pushed to this client.
	mu.Lock()
	emitted = 0
	mu.Unlock()
	time.Sleep(600 * time.Millisecond)
	select {
	case uri := <-updated:
		t.Fatalf("notification %q arrived after unsubscribe", uri)
	default:
	}
}

// Custom-method helpers used by tests.
type extCallParams struct {
	mcp.ParamsBase
	TaskID string `json:"taskId"`
	Cursor string `json:"cursor,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type extTask struct {
	TaskID        string `json:"taskId"`
	Status        string `json:"status"`
	StatusMessage string `json:"statusMessage,omitempty"`
	RemoteState   string `json:"remoteState,omitempty"`
	ExitCode      *int   `json:"exitCode,omitempty"`
}

type extTaskEnvelope struct {
	mcp.ResultBase
	Task *extTask `json:"task"`
}

type extListEnvelope struct {
	mcp.ResultBase
	Tasks      []*extTask `json:"tasks"`
	NextCursor string     `json:"nextCursor,omitempty"`
}

type extResultEnvelope struct {
	mcp.ResultBase
	Task   *extTask `json:"task"`
	Output struct {
		TaskID    string `json:"taskId"`
		Output    string `json:"output"`
		Cursor    uint64 `json:"cursor"`
		Truncated bool   `json:"truncated"`
		Done      bool   `json:"done"`
	} `json:"output"`
}

func TestTasksExtensionNegotiationAndMethods(t *testing.T) {
	f := newFeatureBackend()
	f.tasks = []wire.TaskInfo{
		{ID: "t-1", Status: "running", RemoteState: "running"},
		{ID: "t-2", Status: "succeeded", ExitCode: intPtr(0), CreatedAt: time.Unix(100, 0).UTC()},
	}
	h := startFeature(t, f, nil, func(c *mcp.Client) error {
		if err := mcp.AddSendingCustomMethod[*extCallParams, *extTaskEnvelope](c, "tasks/get"); err != nil {
			return err
		}
		if err := mcp.AddSendingCustomMethod[*extCallParams, *extTaskEnvelope](c, "tasks/cancel"); err != nil {
			return err
		}
		if err := mcp.AddSendingCustomMethod[*extCallParams, *extListEnvelope](c, "tasks/list"); err != nil {
			return err
		}
		return mcp.AddSendingCustomMethod[*extCallParams, *extResultEnvelope](c, "tasks/result")
	})

	// Capability negotiation: the server advertises the tasks extension.
	init := h.cs.InitializeResult()
	if init == nil || init.Capabilities == nil || init.Capabilities.Experimental == nil {
		t.Fatalf("no capabilities: %+v", init)
	}
	if _, ok := init.Capabilities.Experimental["tasks"]; !ok {
		t.Fatalf("tasks extension not advertised: %+v", init.Capabilities.Experimental)
	}

	// tasks/get maps a running task to "working".
	env, err := mcp.CallCustomMethod[*extCallParams, *extTaskEnvelope](t.Context(), h.cs, "tasks/get", &extCallParams{TaskID: "t-1"})
	if err != nil {
		t.Fatalf("tasks/get: %v", err)
	}
	if env.Task == nil || env.Task.TaskID != "t-1" || env.Task.Status != "working" {
		t.Fatalf("tasks/get result: %+v", env.Task)
	}
	// A succeeded task maps to "completed" and exposes the exit code.
	env, err = mcp.CallCustomMethod[*extCallParams, *extTaskEnvelope](t.Context(), h.cs, "tasks/get", &extCallParams{TaskID: "t-2"})
	if err != nil {
		t.Fatalf("tasks/get t-2: %v", err)
	}
	if env.Task.Status != "completed" || env.Task.ExitCode == nil || *env.Task.ExitCode != 0 {
		t.Fatalf("tasks/get t-2 result: %+v", env.Task)
	}
	// Unknown task surfaces NOT_FOUND.
	if _, err := mcp.CallCustomMethod[*extCallParams, *extTaskEnvelope](t.Context(), h.cs, "tasks/get", &extCallParams{TaskID: "t-missing"}); err == nil {
		t.Fatal("tasks/get for unknown task succeeded")
	} else if !strings.Contains(err.Error(), "NOT_FOUND") {
		t.Fatalf("tasks/get unknown error = %v", err)
	}

	// tasks/list paginates in creation order.
	list, err := mcp.CallCustomMethod[*extCallParams, *extListEnvelope](t.Context(), h.cs, "tasks/list", &extCallParams{Limit: 1})
	if err != nil {
		t.Fatalf("tasks/list: %v", err)
	}
	if len(list.Tasks) != 1 || list.NextCursor == "" {
		t.Fatalf("tasks/list page 1: %+v", list)
	}
	list2, err := mcp.CallCustomMethod[*extCallParams, *extListEnvelope](t.Context(), h.cs, "tasks/list", &extCallParams{Limit: 1, Cursor: list.NextCursor})
	if err != nil {
		t.Fatalf("tasks/list page 2: %v", err)
	}
	if len(list2.Tasks) != 1 || list2.NextCursor != "" {
		t.Fatalf("tasks/list page 2: %+v", list2)
	}

	// tasks/result refuses non-terminal tasks and returns output for finished ones.
	if _, err := mcp.CallCustomMethod[*extCallParams, *extResultEnvelope](t.Context(), h.cs, "tasks/result", &extCallParams{TaskID: "t-1"}); err == nil {
		t.Fatal("tasks/result for running task succeeded")
	}
	res, err := mcp.CallCustomMethod[*extCallParams, *extResultEnvelope](t.Context(), h.cs, "tasks/result", &extCallParams{TaskID: "t-2"})
	if err != nil {
		t.Fatalf("tasks/result: %v", err)
	}
	if res.Output.TaskID != "t-2" || !strings.Contains(res.Output.Output, "hello") || res.Task.Status != "completed" {
		t.Fatalf("tasks/result: %+v", res)
	}

	// tasks/cancel reaches the daemon cancel path.
	cancelled, err := mcp.CallCustomMethod[*extCallParams, *extTaskEnvelope](t.Context(), h.cs, "tasks/cancel", &extCallParams{TaskID: "t-1"})
	if err != nil {
		t.Fatalf("tasks/cancel: %v", err)
	}
	if cancelled.Task == nil || cancelled.Task.Status != "cancelled" {
		t.Fatalf("tasks/cancel result: %+v", cancelled.Task)
	}

	// Clients without the extension keep polling by task id through mssh_task.
	r, _ := h.callTool(t, "mssh_task", map[string]any{"action": "status", "task_id": "t-2"})
	if !r.OK {
		t.Fatalf("mssh_task status failed: %+v", r)
	}
}

func TestTaskWaitEmitsProgressNotifications(t *testing.T) {
	f := newFeatureBackend()
	f.waitFn = func(calls int) (*wire.TaskInfo, error) {
		if calls < 2 {
			return &wire.TaskInfo{ID: "t-1", Status: "running", RemoteState: "running"}, nil
		}
		return &wire.TaskInfo{ID: "t-1", Status: "succeeded", ExitCode: intPtr(0)}, nil
	}
	progress := make(chan *mcp.ProgressNotificationParams, 8)
	opts := &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
			progress <- req.Params
		},
	}
	h := startFeature(t, f, opts, nil)
	params := &mcp.CallToolParams{
		Name:      "mssh_task",
		Arguments: map[string]any{"action": "wait", "task_id": "t-1", "timeout_seconds": 4},
	}
	params.SetProgressToken("p-1")
	res, err := h.cs.CallTool(t.Context(), params)
	if err != nil {
		t.Fatalf("CallTool wait: %v", err)
	}
	if res.IsError {
		t.Fatalf("wait returned error: %+v", res)
	}
	select {
	case p := <-progress:
		if p.ProgressToken != "p-1" {
			t.Fatalf("progress token = %v", p.ProgressToken)
		}
		if !strings.Contains(p.Message, "running") {
			t.Fatalf("progress message = %q", p.Message)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no progress notification received")
	}
	if f.waitCalls < 2 {
		t.Fatalf("expected chunked waits, got %d call(s)", f.waitCalls)
	}
}

func TestHTTPTransportIsOptInAndTokenProtected(t *testing.T) {
	f := newFeatureBackend()
	srv, err := mcpserver.New(mcpserver.Options{Backend: f, Preset: "debug", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// Configuration errors: no listener by default, token required.
	if err := srv.ServeHTTP(t.Context(), mcpserver.HTTPOptions{}); err == nil {
		t.Fatal("empty HTTP options accepted")
	}
	if err := srv.ServeHTTP(t.Context(), mcpserver.HTTPOptions{Addr: "127.0.0.1:0"}); err == nil {
		t.Fatal("HTTP without token accepted")
	}
	if err := srv.ServeHTTP(t.Context(), mcpserver.HTTPOptions{Addr: "0.0.0.0:0", Token: "tok"}); err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Fatalf("non-loopback HTTP without TLS: %v", err)
	}
	if err := srv.ServeHTTP(t.Context(), mcpserver.HTTPOptions{Addr: "127.0.0.1:0", Token: "tok", CertFile: "only-cert"}); err == nil {
		t.Fatal("TLS with only a certificate accepted")
	}

	// Handler-level protection: unknown routes are 404, missing or wrong token 401.
	ts := httptest.NewServer(srv.HTTPHandler("s3cret", nil))
	defer ts.Close()
	post := func(path, token string) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	if resp := post("/mcp", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /mcp status = %d", resp.StatusCode)
	}
	if resp := post("/mcp", "wrong"); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d", resp.StatusCode)
	}
	if resp := post("/daemon/status", "s3cret"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("management route status = %d, want 404", resp.StatusCode)
	}
	if resp := post("/mcp", "s3cret"); resp.StatusCode == http.StatusUnauthorized {
		t.Fatalf("valid token rejected: %d", resp.StatusCode)
	}

	// A real MCP client over Streamable HTTP requires the token to connect.
	withoutAuth := mcp.NewClient(&mcp.Implementation{Name: "http-client", Version: "1"}, nil)
	if cs, err := withoutAuth.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", MaxRetries: -1}, nil); err == nil {
		_ = cs.Close()
		t.Fatal("unauthenticated MCP client connected")
	}
	withAuth := mcp.NewClient(&mcp.Implementation{Name: "http-client", Version: "1"}, nil)
	tr := &mcp.StreamableClientTransport{
		Endpoint:             ts.URL + "/mcp",
		HTTPClient:           &http.Client{Transport: bearerTransport{token: "s3cret"}},
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
	}
	cs, err := withAuth.Connect(t.Context(), tr, nil)
	if err != nil {
		t.Fatalf("authenticated MCP HTTP connect: %v", err)
	}
	defer cs.Close()
	tools, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("HTTP list tools: %v", err)
	}
	for _, tool := range tools.Tools {
		for _, forbidden := range []string{"daemon.", "approval.decide", "client.revoke", "unlock"} {
			if strings.Contains(tool.Name, forbidden) {
				t.Fatalf("management capability %q exposed over HTTP", tool.Name)
			}
		}
	}
	// The backend called over HTTP is the same daemon client identity.
	if _, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "mssh_discover", Arguments: map[string]any{"action": "overview"}}); err != nil {
		t.Fatalf("HTTP tool call: %v", err)
	}

	// Loopback listener with a token starts and stops cleanly with its context.
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- srv.ServeHTTP(ctx, mcpserver.HTTPOptions{Addr: "127.0.0.1:0", Token: "tok"}) }()
	select {
	case err := <-done:
		t.Fatalf("HTTP listener exited early: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("HTTP listener shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("HTTP listener did not stop after context cancel")
	}
}

type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c := r.Clone(r.Context())
	c.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(c)
}
