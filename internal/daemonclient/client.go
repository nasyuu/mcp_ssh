// Package daemonclient implements wire.Backend over the local IPC endpoint
// (Q2, Q3, Q175, Q188). It is the transport used by the MCP server and the
// CLI: each process registers itself once, keeps the issued token in a
// private file under the data directory and authenticates every connection
// with it. Business logic lives in the daemon; this package only moves
// requests and converts transport errors into stable error codes.
package daemonclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"mssh/internal/daemon"
	"mssh/internal/errcode"
	"mssh/internal/ipc"
	"mssh/internal/wire"
)

// DefaultClientName is used when Options.Name is empty.
const DefaultClientName = "mssh"

// Options configures a daemon client.
type Options struct {
	// DataDir is the MSSH data directory; it holds the socket and the
	// persisted client credential.
	DataDir string
	// SocketPath overrides <DataDir>/run/mssh.sock.
	SocketPath string
	// Name is the registered client name (default "mssh").
	Name string
	// Kind is mcp, cli, tui or repl (default "cli").
	Kind string
	// Human marks a client driven by a person. The daemon never treats an
	// automation client as human regardless of this flag (Q151).
	Human bool
	// Version is reported to the daemon during registration.
	Version string
	// Timeout bounds dialing and registration (default ipc.DefaultDialTimeout).
	Timeout time.Duration
}

type credential struct {
	ClientID string `json:"client_id"`
	Token    string `json:"token"`
	Name     string `json:"name,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Socket   string `json:"socket,omitempty"`
}

// Client is an authenticated daemon connection implementing wire.Backend.
type Client struct {
	conn   *ipc.Client
	socket string
	name   string
	cred   string
}

// CredentialPath returns where the client credential for opts is stored.
func CredentialPath(opts Options) (string, error) {
	dataDir := opts.DataDir
	if dataDir == "" {
		return "", errcode.New(errcode.CodeInvalidArgument, "data directory is required")
	}
	kind := opts.Kind
	if kind == "" {
		kind = "cli"
	}
	name := opts.Name
	if name == "" {
		name = DefaultClientName
	}
	switch kind {
	case "mcp", "cli", "tui", "repl":
	default:
		return "", errcode.New(errcode.CodeInvalidArgument, "client kind must be mcp, cli, tui or repl")
	}
	if !safeName(name) {
		return "", errcode.New(errcode.CodeInvalidArgument, "client name must contain only letters, digits, dashes and underscores")
	}
	return filepath.Join(dataDir, "clients", kind+"-"+name+".json"), nil
}

func safeName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return name != "." && name != ".."
}

// New connects to the daemon. When no credential is stored yet it registers
// a new client over the control channel and persists the issued token with
// mode 0600. A rejected stored token is never silently replaced: a revoked
// client stays revoked until its credential file is removed by a person.
func New(ctx context.Context, opts Options) (*Client, error) {
	path, err := CredentialPath(opts)
	if err != nil {
		return nil, err
	}
	if opts.SocketPath == "" {
		opts.SocketPath = daemon.SocketPath(opts.DataDir)
	}
	if opts.Name == "" {
		opts.Name = DefaultClientName
	}
	if opts.Kind == "" {
		opts.Kind = "cli"
	}
	dialOpts := ipc.DialOptions{Timeout: opts.Timeout}

	var c credential
	data, rerr := os.ReadFile(path)
	switch {
	case rerr == nil:
		if jerr := json.Unmarshal(data, &c); jerr != nil || c.ClientID == "" || c.Token == "" {
			return nil, errcode.New(errcode.CodeConfigInvalid, "client credential file "+path+" is malformed; remove it to register again")
		}
		conn, derr := dial(ctx, opts, c, dialOpts)
		if derr == nil {
			return &Client{conn: conn, socket: opts.SocketPath, name: opts.Name, cred: path}, nil
		}
		if isUnauthorized(derr) {
			return nil, errcode.Wrap(errcode.CodeAuthFailed, "daemon rejected the stored client credential "+path+" (revoked?); remove the file to register again", derr)
		}
		return nil, transportError(derr)
	case errors.Is(rerr, os.ErrNotExist):
		c, err = register(ctx, opts, path, dialOpts)
		if err != nil {
			return nil, err
		}
		conn, derr := dial(ctx, opts, c, dialOpts)
		if derr != nil {
			return nil, transportError(derr)
		}
		return &Client{conn: conn, socket: opts.SocketPath, name: opts.Name, cred: path}, nil
	default:
		return nil, errcode.Wrap(errcode.CodeInternal, "reading client credential", rerr)
	}
}

func isUnauthorized(err error) bool {
	var ie *ipc.Error
	return errors.As(err, &ie) && ie.Code == ipc.CodeUnauthorized
}

func dial(ctx context.Context, opts Options, c credential, dialOpts ipc.DialOptions) (*ipc.Client, error) {
	return ipc.Dial(ctx, opts.SocketPath, ipc.Hello{
		ClientVersion: opts.Version,
		ClientID:      c.ClientID,
		Token:         c.Token,
	}, dialOpts)
}

func register(ctx context.Context, opts Options, path string, dialOpts ipc.DialOptions) (credential, error) {
	ctrl, err := ipc.Dial(ctx, opts.SocketPath, ipc.Hello{ClientVersion: opts.Version}, dialOpts)
	if err != nil {
		return credential{}, transportError(err)
	}
	defer func() { _ = ctrl.Close() }()
	var resp struct {
		ClientID string `json:"client_id"`
		Token    string `json:"token"`
	}
	err = ctrl.Call(ctx, "client.register", map[string]any{
		"name":  opts.Name,
		"kind":  opts.Kind,
		"human": opts.Human,
	}, &resp)
	if err != nil {
		return credential{}, transportError(err)
	}
	if resp.ClientID == "" || resp.Token == "" {
		return credential{}, errcode.New(errcode.CodeInternal, "client registration returned no credential")
	}
	c := credential{ClientID: resp.ClientID, Token: resp.Token, Name: opts.Name, Kind: opts.Kind, Socket: opts.SocketPath}
	if err := saveCredential(path, c); err != nil {
		return credential{}, err
	}
	return c, nil
}

func saveCredential(path string, c credential) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errcode.Wrap(errcode.CodeInternal, "creating client credential directory", err)
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return errcode.Wrap(errcode.CodeInternal, "encoding client credential", err)
	}
	tmp, err := os.CreateTemp(dir, ".client-*.json")
	if err != nil {
		return errcode.Wrap(errcode.CodeInternal, "writing client credential", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return errcode.Wrap(errcode.CodeInternal, "protecting client credential", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return errcode.Wrap(errcode.CodeInternal, "writing client credential", err)
	}
	if err := tmp.Close(); err != nil {
		return errcode.Wrap(errcode.CodeInternal, "writing client credential", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return errcode.Wrap(errcode.CodeInternal, "installing client credential", err)
	}
	return nil
}

// Close disconnects from the daemon. The client credential stays on disk so
// the next process reuses the same registration.
func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

// Socket returns the endpoint this client is connected to.
func (c *Client) Socket() string { return c.socket }

// CredentialPath returns the file holding this client's token.
func (c *Client) CredentialPath() string { return c.cred }

// Done closes when the connection is gone.
func (c *Client) Done() <-chan struct{} { return c.conn.Done() }

// ApprovalIDError is an error that requires an approval decision. It keeps
// the stable code and exposes the pending approval identifier so the MCP
// envelope can attach approval_available and approval_id (Q156).
type ApprovalIDError struct {
	Coded *errcode.Error
	ID    string
}

// Error implements error.
func (e *ApprovalIDError) Error() string { return e.Coded.Error() }

// Unwrap exposes the coded error so errors.As and errors.Is keep working.
func (e *ApprovalIDError) Unwrap() error { return e.Coded }

// ApprovalID returns the pending approval's identifier.
func (e *ApprovalIDError) ApprovalID() string { return e.ID }

// ConvertError maps a transport or daemon error into an *errcode.Error. It
// is exported so other IPC front ends share the same classification.
func ConvertError(err error) error {
	if err == nil {
		return nil
	}
	var ce *errcode.Error
	if errors.As(err, &ce) {
		return err
	}
	var ie *ipc.Error
	if errors.As(err, &ie) {
		code := ie.Code
		switch code {
		case ipc.CodeInvalidParams:
			code = errcode.CodeInvalidArgument
		case ipc.CodeMethodNotFound:
			code = errcode.CodeUnavailable
		case ipc.CodeTimeout:
			code = errcode.CodeCommandTimeout
		case ipc.CodeClosed, ipc.CodeCanceled:
			code = errcode.CodeUnavailable
		}
		base := &errcode.Error{Code: code, Message: ie.Message, Retryable: ie.Retryable}
		if ie.Code == errcode.CodeApprovalRequired {
			id := ""
			if m, ok := ie.Data.(map[string]any); ok {
				if s, ok := m["approval_id"].(string); ok {
					id = s
				}
			}
			return &ApprovalIDError{Coded: base, ID: id}
		}
		return base
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errcode.Wrap(errcode.CodeCommandTimeout, "request timed out", err)
	}
	if errors.Is(err, context.Canceled) {
		return errcode.Wrap(errcode.CodeUnavailable, "request canceled", err)
	}
	return errcode.Wrap(errcode.CodeUnavailable, "daemon connection failed", err)
}

func transportError(err error) error {
	if err == nil {
		return nil
	}
	if converted := ConvertError(err); converted != err {
		return converted
	}
	var ie *ipc.Error
	if errors.As(err, &ie) {
		return ConvertError(err)
	}
	return errcode.Wrap(errcode.CodeUnavailable, "cannot reach the MSSH daemon (is it running?)", err)
}

func (c *Client) call(ctx context.Context, method string, params, out any) error {
	if c == nil || c.conn == nil {
		return errcode.New(errcode.CodeUnavailable, "daemon client is not connected")
	}
	if err := c.conn.Call(ctx, method, params, out); err != nil {
		return ConvertError(err)
	}
	return nil
}

// Call invokes a raw daemon method. It exists for methods outside the wire
// contract (for example client administration) used by the CLI.
func (c *Client) Call(ctx context.Context, method string, params, out any) error {
	return c.call(ctx, method, params, out)
}

// Status implements wire.Backend.
func (c *Client) Status(ctx context.Context) (*wire.DaemonStatus, error) {
	var out wire.DaemonStatus
	if err := c.call(ctx, "daemon.status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Lock implements wire.Backend.
func (c *Client) Lock(ctx context.Context, reason string) error {
	return c.call(ctx, "daemon.lock", map[string]any{"reason": reason}, nil)
}

// Unlock implements wire.Backend.
func (c *Client) Unlock(ctx context.Context, req wire.UnlockRequest) error {
	return c.call(ctx, "daemon.unlock", req, nil)
}

// HostList implements wire.Backend.
func (c *Client) HostList(ctx context.Context) ([]wire.HostInfo, error) {
	var out []wire.HostInfo
	if err := c.call(ctx, "host.list", nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []wire.HostInfo{}
	}
	return out, nil
}

// CredentialList implements wire.Backend.
func (c *Client) CredentialList(ctx context.Context) ([]wire.CredentialInfo, error) {
	var out []wire.CredentialInfo
	if err := c.call(ctx, "credential.list", nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []wire.CredentialInfo{}
	}
	return out, nil
}

// ApprovalList implements wire.Backend.
func (c *Client) ApprovalList(ctx context.Context) ([]wire.ApprovalInfo, error) {
	var out []wire.ApprovalInfo
	if err := c.call(ctx, "approval.list", nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []wire.ApprovalInfo{}
	}
	return out, nil
}

// ApprovalGet implements wire.Backend.
func (c *Client) ApprovalGet(ctx context.Context, id string) (*wire.ApprovalInfo, error) {
	var out wire.ApprovalInfo
	if err := c.call(ctx, "approval.get", map[string]any{"id": id}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Connect implements wire.Backend.
func (c *Client) Connect(ctx context.Context, req wire.ConnectRequest) (*wire.SessionInfo, error) {
	var out wire.SessionInfo
	if err := c.call(ctx, "session.open", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SessionList implements wire.Backend.
func (c *Client) SessionList(ctx context.Context, f wire.SessionFilter) ([]wire.SessionInfo, error) {
	var out []wire.SessionInfo
	if err := c.call(ctx, "session.list", f, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []wire.SessionInfo{}
	}
	return out, nil
}

// SessionGet implements wire.Backend.
func (c *Client) SessionGet(ctx context.Context, id string) (*wire.SessionInfo, error) {
	var out wire.SessionInfo
	if err := c.call(ctx, "session.get", sessionID(id), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SessionEnter implements wire.Backend.
func (c *Client) SessionEnter(ctx context.Context, req wire.EnterRequest) (*wire.SessionInfo, error) {
	var out wire.SessionInfo
	if err := c.call(ctx, "session.enter", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SessionExit implements wire.Backend.
func (c *Client) SessionExit(ctx context.Context, id string) (*wire.SessionInfo, error) {
	var out wire.SessionInfo
	if err := c.call(ctx, "session.exit", sessionID(id), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SessionRelease implements wire.Backend.
func (c *Client) SessionRelease(ctx context.Context, id string) (*wire.SessionInfo, error) {
	var out wire.SessionInfo
	if err := c.call(ctx, "session.release", sessionID(id), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SessionClose implements wire.Backend.
func (c *Client) SessionClose(ctx context.Context, id string) error {
	return c.call(ctx, "session.close", sessionID(id), nil)
}

type terminalInputParams struct {
	wire.TerminalRequest
	DataBase64 string `json:"data_base64"`
}

type terminalKeyParams struct {
	wire.TerminalRequest
	Key string `json:"key"`
}

// Terminal implements wire.Backend.
func (c *Client) Terminal(ctx context.Context, req wire.TerminalRequest) (*wire.TerminalScreen, error) {
	var out wire.TerminalScreen
	if err := c.call(ctx, "terminal.screen", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TerminalInput implements wire.Backend. Input is sent base64 encoded so
// arbitrary control bytes survive the JSON transport unchanged.
func (c *Client) TerminalInput(ctx context.Context, req wire.TerminalRequest, data []byte) (*wire.TerminalScreen, error) {
	var out wire.TerminalScreen
	params := terminalInputParams{TerminalRequest: req, DataBase64: encodeBase64(data)}
	if err := c.call(ctx, "terminal.input", params, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TerminalKey implements wire.Backend.
func (c *Client) TerminalKey(ctx context.Context, req wire.TerminalRequest, key string) (*wire.TerminalScreen, error) {
	var out wire.TerminalScreen
	params := terminalKeyParams{TerminalRequest: req, Key: key}
	if err := c.call(ctx, "terminal.key", params, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TerminalResize implements wire.Backend.
func (c *Client) TerminalResize(ctx context.Context, req wire.TerminalRequest) (*wire.TerminalScreen, error) {
	var out wire.TerminalScreen
	if err := c.call(ctx, "terminal.resize", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// HandoverRequest implements wire.Backend.
func (c *Client) HandoverRequest(ctx context.Context, req wire.HandoverRequest) (*wire.ControlRequestInfo, error) {
	var out wire.ControlRequestInfo
	if err := c.call(ctx, "handover.request", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// HandoverStatus implements wire.Backend.
func (c *Client) HandoverStatus(ctx context.Context, sessionID string) ([]wire.ControlRequestInfo, error) {
	var out []wire.ControlRequestInfo
	if err := c.call(ctx, "handover.status", map[string]any{"session_id": sessionID}, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []wire.ControlRequestInfo{}
	}
	return out, nil
}

// HandoverCancel implements wire.Backend.
func (c *Client) HandoverCancel(ctx context.Context, requestID string) error {
	return c.call(ctx, "handover.cancel", map[string]any{"request_id": requestID}, nil)
}

// Exec implements wire.Backend.
func (c *Client) Exec(ctx context.Context, req wire.ExecRequest) (*wire.TaskInfo, error) {
	var out wire.TaskInfo
	if err := c.call(ctx, "task.exec", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TaskGet implements wire.Backend.
func (c *Client) TaskGet(ctx context.Context, id string) (*wire.TaskInfo, error) {
	var out wire.TaskInfo
	if err := c.call(ctx, "task.get", map[string]any{"task_id": id}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TaskList implements wire.Backend.
func (c *Client) TaskList(ctx context.Context, f wire.TaskFilter) ([]wire.TaskInfo, error) {
	var out []wire.TaskInfo
	if err := c.call(ctx, "task.list", f, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []wire.TaskInfo{}
	}
	return out, nil
}

// TaskOutput implements wire.Backend.
func (c *Client) TaskOutput(ctx context.Context, id string, spec wire.OutputSpec) (*wire.TaskOutput, error) {
	var out wire.TaskOutput
	params := map[string]any{"task_id": id, "spec": spec}
	if err := c.call(ctx, "task.output", params, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TaskCancel implements wire.Backend.
func (c *Client) TaskCancel(ctx context.Context, req wire.CancelRequest) (*wire.TaskInfo, error) {
	var out wire.TaskInfo
	if err := c.call(ctx, "task.cancel", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TaskInput implements wire.Backend.
func (c *Client) TaskInput(ctx context.Context, req wire.TaskInputRequest) (*wire.TaskInfo, error) {
	var out wire.TaskInfo
	if err := c.call(ctx, "task.input", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TaskWait implements wire.Backend. The timeout is sent as whole seconds.
func (c *Client) TaskWait(ctx context.Context, id string, timeout time.Duration) (*wire.TaskInfo, error) {
	var out wire.TaskInfo
	seconds := int(timeout / time.Second)
	if timeout > 0 && seconds == 0 {
		seconds = 1
	}
	params := map[string]any{"task_id": id, "timeout_seconds": seconds}
	if err := c.call(ctx, "task.wait", params, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Events implements wire.Backend.
func (c *Client) Events(ctx context.Context, cursor string, limit int) (*wire.EventPage, error) {
	var out wire.EventPage
	params := map[string]any{"cursor": cursor, "limit": limit}
	if err := c.call(ctx, "events", params, &out); err != nil {
		return nil, err
	}
	if out.Events == nil {
		out.Events = []wire.EventInfo{}
	}
	return &out, nil
}

func sessionID(id string) map[string]any { return map[string]any{"session_id": id} }

func encodeBase64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }
