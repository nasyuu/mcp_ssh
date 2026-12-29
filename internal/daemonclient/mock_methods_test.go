package daemonclient_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"mssh/internal/daemonclient"
	"mssh/internal/ipc"
	"mssh/internal/wire"
)

type mockIPC struct {
	mu      sync.Mutex
	methods []string
}

func (m *mockIPC) Handle(_ context.Context, req *ipc.Request) (any, error) {
	m.mu.Lock()
	m.methods = append(m.methods, req.Method)
	m.mu.Unlock()
	switch req.Method {
	case "file.history", "transfer.jobs", "sync.compare", "session.list", "handover.status", "task.list":
		return []any{}, nil
	case "client.register":
		var p struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(req.Params, &p)
		return map[string]any{"client_id": "cli", "token": "mock-token"}, nil
	default:
		return map[string]any{}, nil
	}
}

func (m *mockIPC) seen(method string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.methods {
		if s == method {
			return true
		}
	}
	return false
}

func TestDaemonClientFileTransferAndDiagnosticMethodMappings(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "mssh-dcm-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "mssh.sock")
	auth := ipc.NewTokenAuthenticator()
	token := auth.Register("cli")
	opts := daemonclient.Options{DataDir: dir, SocketPath: socket, Name: "agent-a", Kind: "cli", Human: true, Version: "test", Timeout: 2 * time.Second}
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
	handler := &mockIPC{}
	srv := ipc.NewServer(ipc.ServerOptions{Path: socket, Authenticator: auth, Handler: handler, AuthTimeout: 2 * time.Second})
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	go func() { _ = srv.Serve(context.Background()) }()
	ctx := context.Background()
	c, err := daemonclient.New(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if c.Socket() != socket || c.CredentialPath() != credPath {
		t.Fatalf("accessors = %q %q", c.Socket(), c.CredentialPath())
	}
	select {
	case <-c.Done():
		t.Fatal("client done before close")
	default:
	}

	if _, err := c.FileList(ctx, wire.FileListRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.FileStat(ctx, wire.FileStatRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.FileRead(ctx, wire.FilePreviewRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.FileEdit(ctx, wire.FileEditRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.FileStructuredEdit(ctx, wire.FileStructuredEditRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := c.FileDelete(ctx, wire.FileDeleteRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := c.FileMkdir(ctx, wire.FileMkdirRequest{}); err != nil {
		t.Fatal(err)
	}
	if err := c.FileMove(ctx, wire.FileMoveRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.FileSearch(ctx, wire.FileSearchRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.FileHistory(ctx, wire.FileHistoryRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.FileRestore(ctx, wire.FileRestoreRequest{}); err != nil {
		t.Fatal(err)
	}

	if _, err := c.TransferCopy(ctx, wire.TransferCopyRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.TransferBatch(ctx, wire.TransferBatchRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.TransferPack(ctx, wire.TransferPackRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.TransferExtract(ctx, wire.TransferExtractRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.TransferJobs(ctx, "running"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.TransferJob(ctx, "j1"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.TransferJobPause(ctx, "j1"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.TransferJobResume(ctx, "j1"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.TransferJobCancel(ctx, "j1"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SyncCompare(ctx, wire.SyncRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SyncApply(ctx, wire.SyncRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SyncPreview(ctx, wire.SyncRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SyncExecute(ctx, wire.SyncPlan{}); err != nil {
		t.Fatal(err)
	}

	if _, err := c.ContainerExecute(ctx, wire.ContainerRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ClusterExecute(ctx, wire.ClusterRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ForwardExecute(ctx, wire.ForwardRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Inspect(ctx, wire.InspectRequest{}); err != nil {
		t.Fatal(err)
	}
	if out, err := c.LogQuery(ctx, wire.LogQueryRequest{}); err != nil || out.Events == nil || out.Sources == nil {
		t.Fatalf("LogQuery = %+v, %v", out, err)
	}
	if _, err := c.LogWatch(ctx, wire.LogWatchRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Capture(ctx, wire.CaptureRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Diagnose(ctx, wire.DiagnoseRequest{}); err != nil {
		t.Fatal(err)
	}

	if _, err := c.SessionList(ctx, wire.SessionFilter{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SessionExit(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SessionRelease(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if err := c.SessionClose(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.HandoverRequest(ctx, wire.HandoverRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.HandoverStatus(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	if err := c.HandoverCancel(ctx, "r1"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.TaskCancel(ctx, wire.CancelRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.TaskInput(ctx, wire.TaskInputRequest{}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.TaskWait(ctx, "t1", 1500*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{
		"file.list", "file.stat", "file.read", "file.edit", "file.structured_edit", "file.delete",
		"file.mkdir", "file.move", "file.search", "file.history", "file.restore",
		"transfer.copy", "transfer.copy_batch", "transfer.pack", "transfer.extract", "transfer.jobs",
		"transfer.job.get", "transfer.job.pause", "transfer.job.resume", "transfer.job.cancel",
		"sync.compare", "sync.apply", "sync.preview", "sync.execute", "container.execute",
		"cluster.execute", "forward.execute", "host.inspect", "log.query", "log.watch", "capture",
		"diagnose", "session.list", "session.exit", "session.release", "session.close",
		"handover.request", "handover.status", "handover.cancel", "task.cancel", "task.input",
		"task.wait",
	} {
		if !handler.seen(method) {
			t.Fatalf("method %s was not sent", method)
		}
	}
}
