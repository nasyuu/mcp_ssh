package daemonclient_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/daemonclient"
	"mssh/internal/errcode"
	"mssh/internal/ipc"
	"mssh/internal/wire"
)

type covDaemonHandler struct {
	mu      sync.Mutex
	fail    bool
	methods []string
}

func (h *covDaemonHandler) setFail(v bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fail = v
}

func (h *covDaemonHandler) seen() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.methods)
}

func (h *covDaemonHandler) Handle(_ context.Context, req *ipc.Request) (any, error) {
	h.mu.Lock()
	fail := h.fail
	h.methods = append(h.methods, req.Method)
	h.mu.Unlock()
	if fail {
		return nil, &ipc.Error{Code: "MOCK_FAILURE", Message: "mock failure: " + req.Method}
	}
	switch req.Method {
	case "host.list", "credential.list", "approval.list", "session.list",
		"handover.status", "task.list", "file.history", "transfer.jobs",
		"sync.compare", "command.list", "service.list", "workflow.list",
		"plan.list":
		return []any{}, nil
	default:
		return map[string]any{}, nil
	}
}

// shortCovDir creates a temporary directory with a short path so unix
// socket paths stay under the platform length limit.
func shortCovDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "mssh-dccov-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// startCoverageDaemonClient starts an isolated loopback IPC server with a
// pre-registered client credential and returns a connected client.
func startCoverageDaemonClient(t *testing.T, handler *covDaemonHandler) (*daemonclient.Client, daemonclient.Options) {
	t.Helper()
	dir := shortCovDir(t)
	socket := filepath.Join(dir, "mssh.sock")
	auth := ipc.NewTokenAuthenticator()
	token := auth.Register("cli")
	opts := daemonclient.Options{
		DataDir:    dir,
		SocketPath: socket,
		Name:       "agent-cov",
		Kind:       "cli",
		Human:      true,
		Version:    "test",
		Timeout:    2 * time.Second,
	}
	credPath, err := daemonclient.CredentialPath(opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(credPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(credPath, []byte(fmt.Sprintf(`{"client_id":"cli","token":%q}`, token)), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := ipc.NewServer(ipc.ServerOptions{Path: socket, Authenticator: auth, Handler: handler, AuthTimeout: 2 * time.Second})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	go func() { _ = srv.Serve(context.Background()) }()
	c, err := daemonclient.New(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, opts
}

func covExpect[T any](t *testing.T, name string, v T, err error, expectErr bool) T {
	t.Helper()
	if expectErr {
		if err == nil {
			t.Fatalf("%s: expected an error, got value %+v", name, v)
		}
		if code := errcode.Code(err); code != "MOCK_FAILURE" {
			t.Fatalf("%s: error = %v (code %s), want MOCK_FAILURE", name, err, code)
		}
		return v
	}
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return v
}

func covExpectErr(t *testing.T, name string, err error, expectErr bool) {
	t.Helper()
	if expectErr {
		if err == nil {
			t.Fatalf("%s: expected an error", name)
		}
		if code := errcode.Code(err); code != "MOCK_FAILURE" {
			t.Fatalf("%s: error = %v (code %s), want MOCK_FAILURE", name, err, code)
		}
		return
	}
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func exerciseDaemonClient(t *testing.T, c *daemonclient.Client, expectErr bool) {
	t.Helper()
	ctx := context.Background()
	_, err := c.Status(ctx)
	covExpect(t, "Status", struct{}{}, err, expectErr)
	covExpectErr(t, "Lock", c.Lock(ctx, "manual"), expectErr)
	covExpectErr(t, "Unlock", c.Unlock(ctx, wire.UnlockRequest{}), expectErr)
	hosts, err := c.HostList(ctx)
	if hosts = covExpect(t, "HostList", hosts, err, expectErr); !expectErr && hosts == nil {
		t.Fatal("HostList returned a nil slice")
	}
	creds, err := c.CredentialList(ctx)
	if creds = covExpect(t, "CredentialList", creds, err, expectErr); !expectErr && creds == nil {
		t.Fatal("CredentialList returned a nil slice")
	}
	approvals, err := c.ApprovalList(ctx)
	if approvals = covExpect(t, "ApprovalList", approvals, err, expectErr); !expectErr && approvals == nil {
		t.Fatal("ApprovalList returned a nil slice")
	}
	_, err = c.ApprovalGet(ctx, "a1")
	covExpect(t, "ApprovalGet", struct{}{}, err, expectErr)
	_, err = c.Connect(ctx, wire.ConnectRequest{})
	covExpect(t, "Connect", struct{}{}, err, expectErr)
	list, err := c.SessionList(ctx, wire.SessionFilter{})
	if list = covExpect(t, "SessionList", list, err, expectErr); !expectErr && list == nil {
		t.Fatal("SessionList returned a nil slice")
	}
	_, err = c.SessionGet(ctx, "s1")
	covExpect(t, "SessionGet", struct{}{}, err, expectErr)
	_, err = c.SessionEnter(ctx, wire.EnterRequest{})
	covExpect(t, "SessionEnter", struct{}{}, err, expectErr)
	_, err = c.SessionExit(ctx, "s1")
	covExpect(t, "SessionExit", struct{}{}, err, expectErr)
	_, err = c.SessionRelease(ctx, "s1")
	covExpect(t, "SessionRelease", struct{}{}, err, expectErr)
	covExpectErr(t, "SessionClose", c.SessionClose(ctx, "s1"), expectErr)
	_, err = c.Terminal(ctx, wire.TerminalRequest{})
	covExpect(t, "Terminal", struct{}{}, err, expectErr)
	_, err = c.TerminalInput(ctx, wire.TerminalRequest{}, []byte("ls\r"))
	covExpect(t, "TerminalInput", struct{}{}, err, expectErr)
	_, err = c.TerminalKey(ctx, wire.TerminalRequest{}, "Enter")
	covExpect(t, "TerminalKey", struct{}{}, err, expectErr)
	_, err = c.TerminalResize(ctx, wire.TerminalRequest{})
	covExpect(t, "TerminalResize", struct{}{}, err, expectErr)
	_, err = c.HandoverRequest(ctx, wire.HandoverRequest{})
	covExpect(t, "HandoverRequest", struct{}{}, err, expectErr)
	handovers, err := c.HandoverStatus(ctx, "s1")
	if handovers = covExpect(t, "HandoverStatus", handovers, err, expectErr); !expectErr && handovers == nil {
		t.Fatal("HandoverStatus returned a nil slice")
	}
	covExpectErr(t, "HandoverCancel", c.HandoverCancel(ctx, "r1"), expectErr)
	_, err = c.Exec(ctx, wire.ExecRequest{})
	covExpect(t, "Exec", struct{}{}, err, expectErr)
	_, err = c.TaskGet(ctx, "t1")
	covExpect(t, "TaskGet", struct{}{}, err, expectErr)
	tasks, err := c.TaskList(ctx, wire.TaskFilter{})
	if tasks = covExpect(t, "TaskList", tasks, err, expectErr); !expectErr && tasks == nil {
		t.Fatal("TaskList returned a nil slice")
	}
	_, err = c.TaskOutput(ctx, "t1", wire.OutputSpec{})
	covExpect(t, "TaskOutput", struct{}{}, err, expectErr)
	_, err = c.TaskCancel(ctx, wire.CancelRequest{})
	covExpect(t, "TaskCancel", struct{}{}, err, expectErr)
	_, err = c.TaskInput(ctx, wire.TaskInputRequest{})
	covExpect(t, "TaskInput", struct{}{}, err, expectErr)
	_, err = c.TaskWait(ctx, "t1", time.Second)
	covExpect(t, "TaskWait", struct{}{}, err, expectErr)
	page, err := c.Events(ctx, "", 10)
	if page = covExpect(t, "Events", page, err, expectErr); !expectErr && page.Events == nil {
		t.Fatal("Events returned a nil event list")
	}
	var resp map[string]any
	covExpectErr(t, "Call", c.Call(ctx, "custom.method", map[string]any{"x": 1}, &resp), expectErr)

	_, err = c.PlanCreate(ctx, wire.PlanCreateRequest{})
	covExpect(t, "PlanCreate", struct{}{}, err, expectErr)
	_, err = c.PlanGet(ctx, "p1")
	covExpect(t, "PlanGet", struct{}{}, err, expectErr)
	plans, err := c.PlanList(ctx)
	if plans = covExpect(t, "PlanList", plans, err, expectErr); !expectErr && plans == nil {
		t.Fatal("PlanList returned a nil slice")
	}
	_, err = c.PlanApply(ctx, "p1")
	covExpect(t, "PlanApply", struct{}{}, err, expectErr)
	_, err = c.PlanCancel(ctx, "p1")
	covExpect(t, "PlanCancel", struct{}{}, err, expectErr)
	_, err = c.HostChangePreview(ctx, wire.HostChangeRequest{})
	covExpect(t, "HostChangePreview", struct{}{}, err, expectErr)
	_, err = c.HostChangeApply(ctx, wire.HostChangeRequest{})
	covExpect(t, "HostChangeApply", struct{}{}, err, expectErr)
	audit, err := c.AuditQuery(ctx, wire.AuditQueryRequest{})
	if audit = covExpect(t, "AuditQuery", audit, err, expectErr); !expectErr && audit.Records == nil {
		t.Fatal("AuditQuery returned nil records")
	}

	_, err = c.FileList(ctx, wire.FileListRequest{})
	covExpect(t, "FileList", struct{}{}, err, expectErr)
	_, err = c.FileStat(ctx, wire.FileStatRequest{})
	covExpect(t, "FileStat", struct{}{}, err, expectErr)
	_, err = c.FileRead(ctx, wire.FilePreviewRequest{})
	covExpect(t, "FileRead", struct{}{}, err, expectErr)
	_, err = c.FileEdit(ctx, wire.FileEditRequest{})
	covExpect(t, "FileEdit", struct{}{}, err, expectErr)
	_, err = c.FileStructuredEdit(ctx, wire.FileStructuredEditRequest{})
	covExpect(t, "FileStructuredEdit", struct{}{}, err, expectErr)
	covExpectErr(t, "FileDelete", c.FileDelete(ctx, wire.FileDeleteRequest{}), expectErr)
	covExpectErr(t, "FileMkdir", c.FileMkdir(ctx, wire.FileMkdirRequest{}), expectErr)
	covExpectErr(t, "FileMove", c.FileMove(ctx, wire.FileMoveRequest{}), expectErr)
	_, err = c.FileSearch(ctx, wire.FileSearchRequest{})
	covExpect(t, "FileSearch", struct{}{}, err, expectErr)
	history, err := c.FileHistory(ctx, wire.FileHistoryRequest{})
	if history = covExpect(t, "FileHistory", history, err, expectErr); !expectErr && history == nil {
		t.Fatal("FileHistory returned a nil slice")
	}
	_, err = c.FileRestore(ctx, wire.FileRestoreRequest{})
	covExpect(t, "FileRestore", struct{}{}, err, expectErr)

	_, err = c.TransferCopy(ctx, wire.TransferCopyRequest{})
	covExpect(t, "TransferCopy", struct{}{}, err, expectErr)
	_, err = c.TransferBatch(ctx, wire.TransferBatchRequest{})
	covExpect(t, "TransferBatch", struct{}{}, err, expectErr)
	_, err = c.TransferPack(ctx, wire.TransferPackRequest{})
	covExpect(t, "TransferPack", struct{}{}, err, expectErr)
	_, err = c.TransferExtract(ctx, wire.TransferExtractRequest{})
	covExpect(t, "TransferExtract", struct{}{}, err, expectErr)
	jobs, err := c.TransferJobs(ctx, "running")
	if jobs = covExpect(t, "TransferJobs", jobs, err, expectErr); !expectErr && jobs == nil {
		t.Fatal("TransferJobs returned a nil slice")
	}
	_, err = c.TransferJob(ctx, "j1")
	covExpect(t, "TransferJob", struct{}{}, err, expectErr)
	_, err = c.TransferJobPause(ctx, "j1")
	covExpect(t, "TransferJobPause", struct{}{}, err, expectErr)
	_, err = c.TransferJobResume(ctx, "j1")
	covExpect(t, "TransferJobResume", struct{}{}, err, expectErr)
	_, err = c.TransferJobCancel(ctx, "j1")
	covExpect(t, "TransferJobCancel", struct{}{}, err, expectErr)
	changes, err := c.SyncCompare(ctx, wire.SyncRequest{})
	if changes = covExpect(t, "SyncCompare", changes, err, expectErr); !expectErr && changes == nil {
		t.Fatal("SyncCompare returned a nil slice")
	}
	_, err = c.SyncApply(ctx, wire.SyncRequest{})
	covExpect(t, "SyncApply", struct{}{}, err, expectErr)
	_, err = c.SyncPreview(ctx, wire.SyncRequest{})
	covExpect(t, "SyncPreview", struct{}{}, err, expectErr)
	_, err = c.SyncExecute(ctx, wire.SyncPlan{})
	covExpect(t, "SyncExecute", struct{}{}, err, expectErr)

	_, err = c.ContainerExecute(ctx, wire.ContainerRequest{})
	covExpect(t, "ContainerExecute", struct{}{}, err, expectErr)
	_, err = c.ClusterExecute(ctx, wire.ClusterRequest{})
	covExpect(t, "ClusterExecute", struct{}{}, err, expectErr)
	_, err = c.ForwardExecute(ctx, wire.ForwardRequest{})
	covExpect(t, "ForwardExecute", struct{}{}, err, expectErr)
	_, err = c.Inspect(ctx, wire.InspectRequest{})
	covExpect(t, "Inspect", struct{}{}, err, expectErr)
	logs, err := c.LogQuery(ctx, wire.LogQueryRequest{})
	if logs = covExpect(t, "LogQuery", logs, err, expectErr); !expectErr && (logs.Events == nil || logs.Sources == nil) {
		t.Fatal("LogQuery returned nil events or sources")
	}
	_, err = c.LogWatch(ctx, wire.LogWatchRequest{})
	covExpect(t, "LogWatch", struct{}{}, err, expectErr)
	_, err = c.Capture(ctx, wire.CaptureRequest{})
	covExpect(t, "Capture", struct{}{}, err, expectErr)
	_, err = c.Diagnose(ctx, wire.DiagnoseRequest{})
	covExpect(t, "Diagnose", struct{}{}, err, expectErr)

	commands, err := c.CommandList(ctx)
	if commands = covExpect(t, "CommandList", commands, err, expectErr); !expectErr && commands == nil {
		t.Fatal("CommandList returned a nil slice")
	}
	_, err = c.CommandRun(ctx, wire.CommandRunRequest{})
	covExpect(t, "CommandRun", struct{}{}, err, expectErr)
	services, err := c.ServiceList(ctx)
	if services = covExpect(t, "ServiceList", services, err, expectErr); !expectErr && services == nil {
		t.Fatal("ServiceList returned a nil slice")
	}
	_, err = c.ServiceExecute(ctx, wire.ServiceRequest{})
	covExpect(t, "ServiceExecute", struct{}{}, err, expectErr)
	_, err = c.BatchPlan(ctx, wire.BatchRequest{})
	covExpect(t, "BatchPlan", struct{}{}, err, expectErr)
	_, err = c.BatchExecute(ctx, wire.BatchRequest{})
	covExpect(t, "BatchExecute", struct{}{}, err, expectErr)
	workflows, err := c.WorkflowList(ctx)
	if workflows = covExpect(t, "WorkflowList", workflows, err, expectErr); !expectErr && workflows == nil {
		t.Fatal("WorkflowList returned a nil slice")
	}
	_, err = c.WorkflowPlan(ctx, wire.WorkflowPlanRequest{})
	covExpect(t, "WorkflowPlan", struct{}{}, err, expectErr)
	_, err = c.WorkflowRun(ctx, wire.WorkflowRequest{})
	covExpect(t, "WorkflowRun", struct{}{}, err, expectErr)
}

func TestCoverageDaemonClientWireErrorAndSuccessPaths(t *testing.T) {
	handler := &covDaemonHandler{}
	c, opts := startCoverageDaemonClient(t, handler)
	exerciseDaemonClient(t, c, false)
	if handler.seen() == 0 {
		t.Fatal("handler saw no methods")
	}
	handler.setFail(true)
	exerciseDaemonClient(t, c, true)
	if got := c.Socket(); got != opts.SocketPath {
		t.Fatalf("Socket = %q, want %q", got, opts.SocketPath)
	}
}

func TestCoverageDaemonClientNilAndClosedHelpers(t *testing.T) {
	ctx := context.Background()
	empty := &daemonclient.Client{}
	if _, err := empty.Status(ctx); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("unconnected Status = %v, want UNAVAILABLE", err)
	}
	if err := empty.Close(); err != nil {
		t.Fatalf("zero-value Close = %v", err)
	}
	var nilClient *daemonclient.Client
	if err := nilClient.Close(); err != nil {
		t.Fatalf("nil Close = %v", err)
	}

	if got := daemonclient.ConvertError(nil); got != nil {
		t.Fatalf("ConvertError(nil) = %v", got)
	}
	coded := errcode.New(errcode.CodeConfigInvalid, "already coded")
	if got := daemonclient.ConvertError(coded); got != coded {
		t.Fatalf("ConvertError(coded) = %v, want pass-through", got)
	}
	cases := []struct {
		ipcCode string
		want    string
	}{
		{ipc.CodeInvalidParams, errcode.CodeInvalidArgument},
		{ipc.CodeMethodNotFound, errcode.CodeUnavailable},
		{ipc.CodeTimeout, errcode.CodeCommandTimeout},
		{ipc.CodeClosed, errcode.CodeUnavailable},
		{ipc.CodeCanceled, errcode.CodeUnavailable},
		{"MOCK_FAILURE", "MOCK_FAILURE"},
	}
	for _, tc := range cases {
		err := daemonclient.ConvertError(&ipc.Error{Code: tc.ipcCode, Message: "boom", Retryable: true})
		if errcode.Code(err) != tc.want {
			t.Fatalf("ConvertError(%s) code = %s, want %s", tc.ipcCode, errcode.Code(err), tc.want)
		}
		var ce *errcode.Error
		if !errors.As(err, &ce) || !ce.Retryable || ce.Message != "boom" {
			t.Fatalf("ConvertError(%s) = %#v", tc.ipcCode, err)
		}
	}
	approval := daemonclient.ConvertError(&ipc.Error{Code: errcode.CodeApprovalRequired, Message: "needs approval", Data: map[string]any{"approval_id": "ap-7"}})
	var idErr *daemonclient.ApprovalIDError
	if !errors.As(approval, &idErr) || idErr.ApprovalID() != "ap-7" || idErr.Error() != approval.Error() {
		t.Fatalf("approval error = %#v", approval)
	}
	if !errors.Is(approval, approval) || idErr.Unwrap() == nil {
		t.Fatal("approval error must unwrap to its coded error")
	}
	noData := daemonclient.ConvertError(&ipc.Error{Code: errcode.CodeApprovalRequired, Message: "needs approval", Data: "not-a-map"})
	if !errors.As(noData, &idErr) || idErr.ApprovalID() != "" {
		t.Fatalf("approval error without data = %#v", noData)
	}
	badID := daemonclient.ConvertError(&ipc.Error{Code: errcode.CodeApprovalRequired, Message: "needs approval", Data: map[string]any{"approval_id": 7}})
	if !errors.As(badID, &idErr) || idErr.ApprovalID() != "" {
		t.Fatalf("approval error with non-string id = %#v", badID)
	}
	if err := daemonclient.ConvertError(context.DeadlineExceeded); errcode.Code(err) != errcode.CodeCommandTimeout {
		t.Fatalf("deadline error code = %s", errcode.Code(err))
	}
	if err := daemonclient.ConvertError(context.Canceled); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("canceled error code = %s", errcode.Code(err))
	}
	if err := daemonclient.ConvertError(errors.New("broken pipe")); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("generic error code = %s", errcode.Code(err))
	}
}

func TestCoverageDaemonClientCredentialPathValidation(t *testing.T) {
	cases := []struct {
		name    string
		opts    daemonclient.Options
		wantErr bool
	}{
		{"missing data dir", daemonclient.Options{}, true},
		{"invalid kind", daemonclient.Options{DataDir: "/tmp/x", Kind: "bogus"}, true},
		{"bad name space", daemonclient.Options{DataDir: "/tmp/x", Name: "bad name"}, true},
		{"bad name slash", daemonclient.Options{DataDir: "/tmp/x", Name: "a/b"}, true},
		{"bad name dot", daemonclient.Options{DataDir: "/tmp/x", Name: "."}, true},
		{"bad name dotdot", daemonclient.Options{DataDir: "/tmp/x", Name: ".."}, true},
		{"name too long", daemonclient.Options{DataDir: "/tmp/x", Name: strings.Repeat("a", 65)}, true},
		{"defaults", daemonclient.Options{DataDir: "/tmp/x"}, false},
		{"explicit", daemonclient.Options{DataDir: "/tmp/x", Kind: "mcp", Name: "agent_1.2-3"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := daemonclient.CredentialPath(tc.opts)
			if tc.wantErr {
				if err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
					t.Fatalf("CredentialPath(%+v) = %q, %v; want INVALID_ARGUMENT", tc.opts, got, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("CredentialPath(%+v) = %v", tc.opts, err)
			}
			kind, name := tc.opts.Kind, tc.opts.Name
			if kind == "" {
				kind = "cli"
			}
			if name == "" {
				name = daemonclient.DefaultClientName
			}
			want := filepath.Join("/tmp/x", "clients", kind+"-"+name+".json")
			if got != want {
				t.Fatalf("CredentialPath = %q, want %q", got, want)
			}
		})
	}
}

func TestCoverageDaemonClientNewFailures(t *testing.T) {
	ctx := context.Background()

	t.Run("malformed credential file", func(t *testing.T) {
		dir := t.TempDir()
		opts := daemonclient.Options{DataDir: dir, Name: "agent-a", Kind: "cli"}
		path, err := daemonclient.CredentialPath(opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := daemonclient.New(ctx, opts); errcode.Code(err) != errcode.CodeConfigInvalid {
			t.Fatalf("New with malformed credential = %v, want CONFIG_INVALID", err)
		}
	})

	t.Run("credential path is a directory", func(t *testing.T) {
		dir := t.TempDir()
		opts := daemonclient.Options{DataDir: dir, Name: "agent-a", Kind: "cli"}
		path, err := daemonclient.CredentialPath(opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := daemonclient.New(ctx, opts); errcode.Code(err) != errcode.CodeInternal {
			t.Fatalf("New with directory credential = %v, want INTERNAL", err)
		}
	})

	t.Run("unreachable socket", func(t *testing.T) {
		dir := t.TempDir()
		opts := daemonclient.Options{
			DataDir:    dir,
			SocketPath: filepath.Join(dir, "missing.sock"),
			Name:       "agent-a",
			Kind:       "cli",
			Timeout:    500 * time.Millisecond,
		}
		if _, err := daemonclient.New(ctx, opts); errcode.Code(err) != errcode.CodeUnavailable {
			t.Fatalf("New without daemon = %v, want UNAVAILABLE", err)
		}
	})

	t.Run("stored token rejected", func(t *testing.T) {
		dir := shortCovDir(t)
		socket := filepath.Join(dir, "mssh.sock")
		auth := ipc.NewTokenAuthenticator()
		auth.Register("cli")
		opts := daemonclient.Options{
			DataDir:    dir,
			SocketPath: socket,
			Name:       "agent-a",
			Kind:       "cli",
			Version:    "test",
			Timeout:    2 * time.Second,
		}
		path, err := daemonclient.CredentialPath(opts)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(map[string]string{"client_id": "cli", "token": "revoked-token"})
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		handler := &covDaemonHandler{}
		srv := ipc.NewServer(ipc.ServerOptions{Path: socket, Authenticator: auth, Handler: handler, AuthTimeout: 2 * time.Second})
		if err := srv.Listen(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = srv.Close() })
		go func() { _ = srv.Serve(context.Background()) }()
		if _, err := daemonclient.New(ctx, opts); errcode.Code(err) != errcode.CodeAuthFailed {
			t.Fatalf("New with rejected token = %v, want AUTH_FAILED", err)
		}
	})
}
