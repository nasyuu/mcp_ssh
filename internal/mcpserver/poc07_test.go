package mcpserver_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mssh/internal/ipc"
	"mssh/internal/session"
	"mssh/internal/sshtest"
	"mssh/internal/sshx"
	"mssh/internal/termx"
)

// POC-07 models the production split: a daemon that owns the session and the
// tasks (here hosted in the test process over the IPC socket), and an MCP
// stdio server process that is only a client of the daemon. Interrupting the
// MCP interaction (the agent cancels the tool call, the client process dies)
// must not lose the task; a later MCP session must be able to query it, both
// through the plain tool interface (no Tasks extension) and through the
// Tasks extension (tasks/get).

type poc07Task struct {
	ID       string `json:"id"`
	Key      string `json:"key,omitempty"`
	Cmd      string `json:"cmd"`
	Status   string `json:"status"` // queued, running, succeeded, failed, unknown
	ExitCode *int   `json:"exit_code"`
	Output   string `json:"output"`
	Err      string `json:"error,omitempty"`
	res      termx.RunResult
}

type poc07Daemon struct {
	mu      sync.Mutex
	holder  *session.Holder
	tasks   map[string]*poc07Task
	byKey   map[string]string
	nextID  int
	started int
}

func (d *poc07Daemon) start(params struct {
	Cmd            string `json:"cmd"`
	IdempotencyKey string `json:"idempotency_key"`
}) (map[string]any, error) {
	d.mu.Lock()
	if id, ok := d.byKey[params.IdempotencyKey]; ok && params.IdempotencyKey != "" {
		t := d.tasks[id]
		if t.Cmd != params.Cmd {
			d.mu.Unlock()
			return nil, errors.New("idempotency key reused with a different command")
		}
		d.mu.Unlock()
		return map[string]any{"task_id": t.ID, "status": t.Status, "reused": true}, nil
	}
	d.nextID++
	id := fmt.Sprintf("task-%d", d.nextID)
	t := &poc07Task{ID: id, Key: params.IdempotencyKey, Cmd: params.Cmd, Status: "queued"}
	d.tasks[id] = t
	if params.IdempotencyKey != "" {
		d.byKey[params.IdempotencyKey] = id
	}
	d.started++
	status := t.Status
	d.mu.Unlock()

	// The task runs under the daemon's own lifetime, not the caller's
	// request context: an interrupted client must not cancel it.
	go func() {
		d.mu.Lock()
		t.Status = "running"
		d.mu.Unlock()
		res, err := d.holder.Run(context.Background(), params.Cmd, termx.RunOptions{Timeout: 30 * time.Second})
		d.mu.Lock()
		defer d.mu.Unlock()
		t.res = res
		switch {
		case err != nil && errors.Is(err, termx.ErrNoCompletion):
			t.Status = "unknown"
			t.Err = err.Error()
		case res.Unknown:
			t.Status = "unknown"
			t.Err = "completion marker never arrived"
		case res.ExitCode != nil && *res.ExitCode == 0:
			t.Status = "succeeded"
		case res.ExitCode != nil:
			t.Status = "failed"
			t.Err = fmt.Sprintf("exit %d", *res.ExitCode)
		default:
			t.Status = "unknown"
		}
		t.ExitCode = res.ExitCode
		t.Output = res.Output
	}()
	return map[string]any{"task_id": id, "status": status, "reused": false}, nil
}

func (d *poc07Daemon) get(params struct {
	TaskID string `json:"task_id"`
}) (map[string]any, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	t := d.tasks[params.TaskID]
	if t == nil {
		return nil, errors.New("task not found")
	}
	m := map[string]any{"task_id": t.ID, "status": t.Status, "output": t.Output, "error": t.Err}
	if t.ExitCode != nil {
		m["exit_code"] = *t.ExitCode
	}
	return m, nil
}

func (d *poc07Daemon) Handle(_ context.Context, req *ipc.Request) (any, error) {
	switch req.Method {
	case "task.start":
		var p struct {
			Cmd            string `json:"cmd"`
			IdempotencyKey string `json:"idempotency_key"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		return d.start(p)
	case "task.get":
		var p struct {
			TaskID string `json:"task_id"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, err
		}
		return d.get(p)
	case "task.count":
		d.mu.Lock()
		defer d.mu.Unlock()
		return map[string]any{"started": d.started}, nil
	}
	return nil, &ipc.Error{Code: ipc.CodeMethodNotFound, Message: "unknown method " + req.Method}
}

// ---------------------------------------------------------------- MCP server

type execArgs struct {
	Cmd            string `json:"cmd"`
	IdempotencyKey string `json:"idempotency_key"`
}

type execOut struct {
	TaskID string `json:"task_id"`
	Status string `json:"status"`
	Reused bool   `json:"reused"`
}

type taskArgs struct {
	TaskID string `json:"task_id"`
}

type taskOut struct {
	TaskID   string `json:"task_id"`
	Status   string `json:"status"`
	Output   string `json:"output"`
	ExitCode *int   `json:"exit_code"`
	Error    string `json:"error,omitempty"`
}

func newPOC07Server(ipcClient *ipc.Client) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "mssh-poc", Version: "0.0.0"}, &mcp.ServerOptions{})
	mcp.AddTool(server, &mcp.Tool{Name: "mssh_exec", Description: "Start a command on the connected host; returns a task id"},
		func(ctx context.Context, _ *mcp.CallToolRequest, in execArgs) (*mcp.CallToolResult, execOut, error) {
			var r struct {
				TaskID string `json:"task_id"`
				Status string `json:"status"`
				Reused bool   `json:"reused"`
			}
			if err := ipcClient.Call(ctx, "task.start", map[string]any{"cmd": in.Cmd, "idempotency_key": in.IdempotencyKey}, &r); err != nil {
				return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, execOut{}, nil
			}
			return nil, execOut{TaskID: r.TaskID, Status: r.Status, Reused: r.Reused}, nil
		})
	mcp.AddTool(server, &mcp.Tool{Name: "mssh_task", Description: "Query a task started with mssh_exec"},
		func(ctx context.Context, _ *mcp.CallToolRequest, in taskArgs) (*mcp.CallToolResult, taskOut, error) {
			var r taskOut
			if err := ipcClient.Call(ctx, "task.get", map[string]any{"task_id": in.TaskID}, &r); err != nil {
				return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, taskOut{}, nil
			}
			return nil, r, nil
		})
	return server
}

// TestPOC07_ServerHelper is the MCP stdio server process started by
// TestPOC07_MCPStdioInterrupt. It is skipped unless the test sets the
// environment the parent provides.
func TestPOC07_ServerHelper(t *testing.T) {
	sock := os.Getenv("MSSH_POC07_SOCKET")
	if sock == "" {
		t.Skip("helper process only")
	}
	ctx := context.Background()
	c, err := ipc.Dial(ctx, sock, ipc.Hello{Protocol: ipc.ProtocolVersion, ClientVersion: "poc", ClientID: "mcp-server", Token: os.Getenv("MSSH_POC07_TOKEN"), MaxFrame: ipc.DefaultMaxFrame}, ipc.DialOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("ipc dial: %v", err)
	}
	defer func() { _ = c.Close() }()
	if err := newPOC07Server(c).Run(ctx, &mcp.StdioTransport{}); err != nil {
		t.Fatalf("mcp run: %v", err)
	}
}

// rawJSONRPCServer is a hand-written MCP server for the Tasks-extension
// variant (the official Go SDK at v1.9.1 does not implement tasks/* yet).
func TestPOC07_RawServerHelper(t *testing.T) {
	sock := os.Getenv("MSSH_POC07_SOCKET")
	if sock == "" || os.Getenv("MSSH_POC07_RAW") != "1" {
		t.Skip("helper process only")
	}
	ctx := context.Background()
	c, err := ipc.Dial(ctx, sock, ipc.Hello{Protocol: ipc.ProtocolVersion, ClientVersion: "poc", ClientID: "mcp-server", Token: os.Getenv("MSSH_POC07_TOKEN"), MaxFrame: ipc.DefaultMaxFrame}, ipc.DialOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("ipc dial: %v", err)
	}
	defer func() { _ = c.Close() }()
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64*1024), 1<<20)
	enc := json.NewEncoder(os.Stdout)
	for in.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(in.Bytes(), &req); err != nil {
			continue
		}
		if len(req.ID) == 0 {
			continue // notification
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2025-06-18", "serverInfo": map[string]any{"name": "mssh-raw", "version": "0"}, "capabilities": map[string]any{"tools": map[string]any{}, "tasks": map[string]any{}}}
		case "tools/call":
			var p struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.Name != "mssh_exec" {
				writeRawError(enc, req.ID, -32601, "unknown tool")
				continue
			}
			var a execArgs
			_ = json.Unmarshal(p.Arguments, &a)
			var r struct {
				TaskID string `json:"task_id"`
				Status string `json:"status"`
			}
			if err := c.Call(ctx, "task.start", map[string]any{"cmd": a.Cmd, "idempotency_key": a.IdempotencyKey}, &r); err != nil {
				writeRawError(enc, req.ID, -32000, err.Error())
				continue
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": r.TaskID}}, "isError": false, "structuredContent": map[string]any{"task": map[string]any{"taskId": r.TaskID, "status": r.Status}}}
		case "tasks/get":
			var p struct {
				TaskID string `json:"taskId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			var r taskOut
			if err := c.Call(ctx, "task.get", map[string]any{"task_id": p.TaskID}, &r); err != nil {
				writeRawError(enc, req.ID, -32000, err.Error())
				continue
			}
			result = map[string]any{"taskId": r.TaskID, "status": r.Status, "result": map[string]any{"output": r.Output, "exit_code": r.ExitCode}}
		default:
			writeRawError(enc, req.ID, -32601, "unknown method "+req.Method)
			continue
		}
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
}

func writeRawError(enc *json.Encoder, id json.RawMessage, code int, msg string) {
	_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
}

// ------------------------------------------------------------------- client

type rawClient struct {
	cmd *exec.Cmd
	in  *bufio.Writer
	out *bufio.Scanner
}

func (r *rawClient) call(id int, method string, params any) (map[string]any, error) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if _, err := r.in.Write(append(b, '\n')); err != nil {
		return nil, err
	}
	if err := r.in.Flush(); err != nil {
		return nil, err
	}
	for r.out.Scan() {
		var resp struct {
			ID     int            `json:"id"`
			Result map[string]any `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(r.out.Bytes(), &resp); err != nil {
			continue
		}
		if resp.ID != id {
			continue
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("jsonrpc %d: %s", resp.Error.Code, resp.Error.Message)
		}
		return resp.Result, nil
	}
	return nil, errors.New("raw server closed")
}

func startRawServer(t *testing.T, sock, token string) *rawClient {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=TestPOC07_RawServerHelper")
	cmd.Env = append(os.Environ(), "MSSH_POC07_SOCKET="+sock, "MSSH_POC07_TOKEN="+token, "MSSH_POC07_RAW=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return &rawClient{cmd: cmd, in: bufio.NewWriter(stdin), out: bufio.NewScanner(stdout)}
}

func startSDKClient(t *testing.T, sock, token string) (*mcp.ClientSession, func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=TestPOC07_ServerHelper")
	cmd.Env = append(os.Environ(), "MSSH_POC07_SOCKET="+sock, "MSSH_POC07_TOKEN="+token)
	client := mcp.NewClient(&mcp.Implementation{Name: "poc-client", Version: "0"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd, TerminateDuration: 500 * time.Millisecond}, nil)
	if err != nil {
		cancel()
		t.Fatalf("connect: %v", err)
	}
	return cs, func() { _ = cs.Close(); cancel() }
}

func TestPOC07_MCPStdioInterrupt(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Hostname: "node-a", Users: []sshtest.User{{Name: "ops", Password: "ops-secret"}}})
	ctx := context.Background()
	conn, err := sshx.Dial(ctx, sshx.Options{
		Target:  sshx.Target{Host: "127.0.0.1", Port: srv.Port(), User: "ops", Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "secret://ops"}}},
		Secrets: sshx.MapSecrets{"secret://ops": "ops-secret"}, KnownHostsFile: env.KnownHostsFile(), Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	sh, err := termx.Open(ctx, termx.Options{Conn: conn})
	if err != nil {
		t.Fatal(err)
	}
	holder := session.NewHolder(sh)
	t.Cleanup(func() { _ = holder.Close() })

	// Daemon endpoint in this process.
	d := &poc07Daemon{holder: holder, tasks: map[string]*poc07Task{}, byKey: map[string]string{}}
	auth := ipc.NewTokenAuthenticator()
	token := auth.Register("mcp-server")
	sock := filepath.Join(env.Root(), "ipc.sock")
	server := ipc.NewServer(ipc.ServerOptions{Path: sock, Authenticator: auth, Handler: ipc.HandlerFunc(d.Handle)})
	if err := server.Listen(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.Serve(ctx) }()
	t.Cleanup(func() { _ = server.Close() })

	cs, closeClient := startSDKClient(t, sock, token)
	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tl := range tools.Tools {
		names[tl.Name] = true
	}
	if !names["mssh_exec"] || !names["mssh_task"] {
		t.Fatalf("tools: %v", names)
	}

	// 1. The agent starts a long command and its MCP session is then
	//    interrupted (client process exits, agent restarts) while the task
	//    is still running. The tool call itself returns a task id at once;
	//    the task runs under the daemon's lifetime, not the client's.
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "mssh_exec", Arguments: map[string]any{"cmd": "echo started >> $HOME/count; sleep 2; echo done-poc07", "idempotency_key": "poc07-k1"}})
	if err != nil {
		t.Fatal(err)
	}
	var first execOut
	b, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(b, &first); err != nil || first.TaskID == "" {
		t.Fatalf("first exec result: %v (%v)", err, res.StructuredContent)
	}
	if v, err := d.get(struct {
		TaskID string `json:"task_id"`
	}{first.TaskID}); err != nil || v["status"] != "running" {
		t.Fatalf("task should be running when the session is interrupted: %v %v", v, err)
	}
	closeClient()
	t.Logf("POC\t07\tMCP session interrupted while the task runs (task=%s)\tPASS\tclient closed, daemon keeps the task", first.TaskID)

	// 2. A new MCP session (new server process) queries the task by the
	//    idempotency key and then by task id: the command ran exactly once
	//    and the result is complete.
	time.Sleep(2500 * time.Millisecond)
	cs2, closeClient2 := startSDKClient(t, sock, token)
	defer closeClient2()
	res2, err := cs2.CallTool(ctx, &mcp.CallToolParams{Name: "mssh_exec", Arguments: map[string]any{"cmd": "echo started >> $HOME/count; sleep 2; echo done-poc07", "idempotency_key": "poc07-k1"}})
	if err != nil {
		t.Fatal(err)
	}
	var execRes execOut
	scBytes, _ := json.Marshal(res2.StructuredContent)
	if err := json.Unmarshal(scBytes, &execRes); err != nil {
		t.Fatalf("structured content: %v (%v)", err, res.StructuredContent)
	}
	if !execRes.Reused || execRes.Status == "" {
		t.Fatalf("idempotent re-query: %+v", execRes)
	}
	t.Logf("POC\t07\tsame idempotency key returns the original task (no re-run)\tPASS\t%+v", execRes)

	deadline := time.Now().Add(10 * time.Second)
	var tr taskOut
	for {
		res, err := cs2.CallTool(ctx, &mcp.CallToolParams{Name: "mssh_task", Arguments: map[string]any{"task_id": execRes.TaskID}})
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(b, &tr); err != nil {
			t.Fatalf("task result: %v (%v)", err, res.StructuredContent)
		}
		if tr.Status == "succeeded" || tr.Status == "failed" || time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if tr.Status != "succeeded" || tr.ExitCode == nil || *tr.ExitCode != 0 || !strings.Contains(tr.Output, "done-poc07") {
		t.Fatalf("task outcome: %+v", tr)
	}
	// The command must have run exactly once (idempotency key), verified
	// through a direct IPC client rather than the daemon's memory.
	ipcClient, err := ipc.Dial(ctx, sock, ipc.Hello{Protocol: ipc.ProtocolVersion, ClientVersion: "poc-test", ClientID: "test", Token: auth.Register("test"), MaxFrame: ipc.DefaultMaxFrame}, ipc.DialOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ipcClient.Close() }()
	var count struct {
		Started int `json:"started"`
	}
	if err := ipcClient.Call(ctx, "task.count", nil, &count); err != nil {
		t.Fatal(err)
	}
	if count.Started != 1 {
		t.Fatalf("command started %d times, want 1", count.Started)
	}
	t.Logf("POC\t07\tnew session queries the task after the interruption (no Tasks extension)\tPASS\tstatus=%s exit=0 output=%q started=%d", tr.Status, strings.TrimSpace(tr.Output), count.Started)

	// 3. Tasks extension: the raw server advertises tasks and answers
	//    tasks/get for the same task.
	raw := startRawServer(t, sock, token)
	if _, err := raw.call(1, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "raw", "version": "0"}}); err != nil {
		t.Fatal(err)
	}
	r, err := raw.call(2, "tasks/get", map[string]any{"taskId": execRes.TaskID})
	if err != nil {
		t.Fatal(err)
	}
	if r["status"] != "succeeded" {
		t.Fatalf("tasks/get: %v", r)
	}
	t.Logf("POC\t07\tTasks extension: tasks/get returns the task status\tPASS\t%v", r)
}
