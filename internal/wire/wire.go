// Package wire defines the data exchanged between entry points (CLI, TUI,
// REPL, MCP server) and the daemon. The daemon implements Backend against
// the application core; the client side (daemonclient) implements the same
// interface over the local IPC connection, so a caller never sees whether
// it runs in-process or over the socket.
//
// Every structure is plain data with JSON tags and never carries secrets:
// credentials are referenced by name only.
package wire

import (
	"context"
	"time"

	"mssh/internal/inspect"
)

// ClientIdentity is the caller the daemon acts for. It is derived by the
// daemon from the registered client and the OS peer, never from request
// fields (Q146).
type ClientIdentity struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Human bool   `json:"human"`
}

// DaemonStatus reports the daemon's identity and health.
type DaemonStatus struct {
	PID         int       `json:"pid"`
	Version     string    `json:"version"`
	InstanceID  string    `json:"instance_id"`
	StartedAt   time.Time `json:"started_at"`
	DataDir     string    `json:"data_dir"`
	Locked      bool      `json:"locked"`
	Mode        string    `json:"mode"`
	Clients     int       `json:"clients"`
	Sessions    int       `json:"sessions"`
	Tasks       int       `json:"tasks"`
	Approvals   int       `json:"pending_approvals"`
	ConfigError string    `json:"config_error,omitempty"`
}

// HostInfo describes a registered host.
type HostInfo struct {
	Name      string            `json:"name"`
	Address   string            `json:"address"`
	Port      int               `json:"port"`
	User      string            `json:"user,omitempty"`
	Groups    []string          `json:"groups,omitempty"`
	Tags      map[string]string `json:"tags,omitempty"`
	Jump      []string          `json:"jump,omitempty"`
	Profile   string            `json:"login_profile,omitempty"`
	Temporary bool              `json:"temporary"`
}

// SessionInfo is the wire form of a session.
type SessionInfo struct {
	ID           string      `json:"id"`
	Name         string      `json:"name,omitempty"`
	Purpose      string      `json:"purpose,omitempty"`
	Spec         string      `json:"spec"`
	Host         string      `json:"host,omitempty"`
	Address      string      `json:"address,omitempty"`
	User         string      `json:"user"`
	Client       string      `json:"client"`
	Status       string      `json:"status"`
	Layers       []LayerInfo `json:"layers,omitempty"`
	LostLayers   []LayerInfo `json:"lost_layers,omitempty"`
	CanWrite     bool        `json:"can_write"`
	Control      string      `json:"control"` // holder client name, "" when free
	ControlHuman bool        `json:"control_human"`
	Pending      []string    `json:"pending_control,omitempty"`
	TmuxSession  string      `json:"tmux_session,omitempty"`
	CreatedAt    time.Time   `json:"created_at"`
	LastActive   time.Time   `json:"last_active"`
	ExpiresAt    *time.Time  `json:"expires_at,omitempty"`
	CloseReason  string      `json:"close_reason,omitempty"`
}

// LayerInfo is one verified login layer.
type LayerInfo struct {
	Index         int       `json:"index"`
	Kind          string    `json:"kind"`
	User          string    `json:"user"`
	Host          string    `json:"host"`
	Cwd           string    `json:"cwd,omitempty"`
	IdentityKnown bool      `json:"identity_known"`
	VerifiedAt    time.Time `json:"verified_at"`
}

// ConnectRequest opens a session.
type ConnectRequest struct {
	Spec         string            `json:"spec"`
	User         string            `json:"user,omitempty"`
	Port         int               `json:"port,omitempty"`
	Name         string            `json:"name,omitempty"`
	Purpose      string            `json:"purpose,omitempty"`
	Tags         map[string]string `json:"tags,omitempty"`
	LoginProfile string            `json:"profile,omitempty"`
	Credential   string            `json:"credential,omitempty"`
	Tmux         string            `json:"tmux,omitempty"`
	Pinned       bool              `json:"pinned,omitempty"`
	TTLSeconds   int               `json:"ttl_seconds,omitempty"`
	ApprovalID   string            `json:"approval_id,omitempty"`
}

// EnterRequest adds a login layer to a session.
type EnterRequest struct {
	SessionID  string `json:"session_id"`
	Kind       string `json:"kind"` // su | sudo
	User       string `json:"user"`
	Credential string `json:"credential,omitempty"`
}

// TaskInfo is the wire form of a task.
type TaskInfo struct {
	ID          string     `json:"id"`
	Parent      string     `json:"parent,omitempty"`
	Client      string     `json:"client"`
	Session     string     `json:"session,omitempty"`
	Target      string     `json:"target,omitempty"`
	Command     string     `json:"command,omitempty"`
	Program     []string   `json:"program,omitempty"`
	Backend     string     `json:"backend"`
	Status      string     `json:"status"`
	RemoteState string     `json:"remote_state,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	ExitCode    *int       `json:"exit_code,omitempty"`
	Signaled    bool       `json:"signaled"`
	Signal      string     `json:"signal,omitempty"`
	Error       string     `json:"error,omitempty"`
	Truncated   bool       `json:"truncated"`
	OutputBytes int64      `json:"output_bytes"`
	Detached    bool       `json:"detached"`
}

// ExecRequest runs a command. Session and Target are mutually exclusive;
// Command and Program are mutually exclusive.
type ExecRequest struct {
	Session     string   `json:"session_id,omitempty"`
	Target      string   `json:"target,omitempty"`
	Command     string   `json:"command,omitempty"`
	Program     []string `json:"program,omitempty"`
	Cwd         string   `json:"cwd,omitempty"`
	Env         []string `json:"env,omitempty"`
	Timeout     int      `json:"timeout_seconds,omitempty"`
	Mode        string   `json:"mode,omitempty"` // sync | async | auto
	Idempotency string   `json:"idempotency_key,omitempty"`
	ApprovalID  string   `json:"approval_id,omitempty"`
}

// OutputSpec selects a slice of a task's output.
type OutputSpec struct {
	Mode     string `json:"mode,omitempty"` // head|tail|head_tail|range|filter|full|reference|since
	Lines    int    `json:"lines,omitempty"`
	Filter   string `json:"filter,omitempty"`
	Cursor   uint64 `json:"cursor,omitempty"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

// TaskOutput is a slice of output with its cursor.
type TaskOutput struct {
	Bytes      []byte `json:"bytes"`
	NextCursor uint64 `json:"next_cursor"`
	Truncated  bool   `json:"truncated"`
	Done       bool   `json:"done"`
}

// CancelRequest interrupts a task.
type CancelRequest struct {
	TaskID string `json:"task_id"`
	Mode   string `json:"mode"` // interrupt | terminate | kill | detach
}

// HandoverRequest asks for control of a session.
type HandoverRequest struct {
	SessionID string `json:"session_id"`
	Reason    string `json:"reason,omitempty"`
	Mode      string `json:"mode,omitempty"` // queue | force
}

// ControlRequestInfo is a pending or decided control request.
type ControlRequestInfo struct {
	ID        string    `json:"id"`
	Session   string    `json:"session"`
	Requester string    `json:"requester"`
	Reason    string    `json:"reason,omitempty"`
	Status    string    `json:"status"`
	Mode      string    `json:"mode,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// HandoverReportInfo is a pending or finished hand-back.
type HandoverReportInfo struct {
	ID        string    `json:"id"`
	Session   string    `json:"session"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Status    string    `json:"status"`
	Verified  bool      `json:"verified"`
	Summary   string    `json:"summary,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// ApprovalInfo is a pending or decided approval.
type ApprovalInfo struct {
	ID             string     `json:"id"`
	Requester      string     `json:"requester"`
	Approver       string     `json:"approver,omitempty"`
	Action         string     `json:"action"`
	Subject        string     `json:"subject"`
	Reason         string     `json:"reason,omitempty"`
	Scope          string     `json:"scope"`
	Status         string     `json:"status"`
	CreatedAt      time.Time  `json:"created_at"`
	ExpiresAt      time.Time  `json:"expires_at"`
	DecidedAt      *time.Time `json:"decided_at,omitempty"`
	DecisionReason string     `json:"decision_reason,omitempty"`
}

// TerminalRequest addresses a terminal.
type TerminalRequest struct {
	SessionID string `json:"session_id"`
	// Lease identifies the writer's lease; required for input and key.
	Lease    string `json:"lease,omitempty"`
	Rows     int    `json:"rows,omitempty"`
	Cols     int    `json:"cols,omitempty"`
	Since    uint64 `json:"since,omitempty"`
	MaxBytes int    `json:"max_bytes,omitempty"`
}

// TerminalScreen is a snapshot of the terminal output.
type TerminalScreen struct {
	Bytes  []byte `json:"bytes"`
	Cursor uint64 `json:"cursor"`
	// Lease is the caller's current lease token, or empty when the caller
	// does not hold the write lease.
	Lease string `json:"lease"`
	// Holder is the client that currently holds write control.
	Holder string `json:"holder"`
	// Waiting is true when the caller's input request is queued behind the
	// holder.
	Waiting bool `json:"waiting"`
}

// SessionFilter selects sessions.
type SessionFilter struct {
	Client string `json:"client,omitempty"`
	Host   string `json:"host,omitempty"`
	Status string `json:"status,omitempty"`
}

// TaskFilter selects tasks.
type TaskFilter struct {
	Client string `json:"client,omitempty"`
	Target string `json:"target,omitempty"`
	Status string `json:"status,omitempty"`
}

// ListFilter is the generic list request.
type ListFilter struct {
	Client string `json:"client,omitempty"`
	Host   string `json:"host,omitempty"`
	Status string `json:"status,omitempty"`
}

// CredentialInfo is metadata about a stored credential reference.
type CredentialInfo struct {
	Name      string    `json:"name"`
	Kind      string    `json:"kind"`
	Target    string    `json:"target,omitempty"`
	User      string    `json:"user,omitempty"`
	Stage     string    `json:"stage,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// UnlockRequest unlocks the credential store.
type UnlockRequest struct {
	Passphrase string `json:"passphrase"`
}

// EventPage is a page of events read after a cursor.
type EventPage struct {
	Events  []EventInfo `json:"events"`
	Cursor  string      `json:"cursor"`
	Dropped int         `json:"dropped"`
}

// EventInfo is one wire event.
type EventInfo struct {
	ID     string         `json:"id"`
	Stream string         `json:"stream"`
	Seq    uint64         `json:"seq"`
	Time   time.Time      `json:"time"`
	Kind   string         `json:"kind"`
	Data   map[string]any `json:"data,omitempty"`
}

// Backend is the daemon's business surface. Every method returns errors
// that carry a stable errcode code; the daemon must never return secrets.
type Backend interface {
	Status(ctx context.Context) (*DaemonStatus, error)
	Lock(ctx context.Context, reason string) error
	Unlock(ctx context.Context, req UnlockRequest) error

	HostList(ctx context.Context) ([]HostInfo, error)
	CredentialList(ctx context.Context) ([]CredentialInfo, error)
	ApprovalList(ctx context.Context) ([]ApprovalInfo, error)
	ApprovalGet(ctx context.Context, id string) (*ApprovalInfo, error)

	Connect(ctx context.Context, req ConnectRequest) (*SessionInfo, error)
	SessionList(ctx context.Context, f SessionFilter) ([]SessionInfo, error)
	SessionGet(ctx context.Context, id string) (*SessionInfo, error)
	SessionEnter(ctx context.Context, req EnterRequest) (*SessionInfo, error)
	SessionExit(ctx context.Context, id string) (*SessionInfo, error)
	SessionRelease(ctx context.Context, id string) (*SessionInfo, error)
	SessionClose(ctx context.Context, id string) error
	Terminal(ctx context.Context, req TerminalRequest) (*TerminalScreen, error)
	TerminalInput(ctx context.Context, req TerminalRequest, data []byte) (*TerminalScreen, error)
	TerminalKey(ctx context.Context, req TerminalRequest, key string) (*TerminalScreen, error)
	TerminalResize(ctx context.Context, req TerminalRequest) (*TerminalScreen, error)

	HandoverRequest(ctx context.Context, req HandoverRequest) (*ControlRequestInfo, error)
	HandoverStatus(ctx context.Context, sessionID string) ([]ControlRequestInfo, error)
	HandoverCancel(ctx context.Context, requestID string) error

	Exec(ctx context.Context, req ExecRequest) (*TaskInfo, error)
	TaskGet(ctx context.Context, id string) (*TaskInfo, error)
	TaskList(ctx context.Context, f TaskFilter) ([]TaskInfo, error)
	TaskOutput(ctx context.Context, id string, spec OutputSpec) (*TaskOutput, error)
	TaskCancel(ctx context.Context, req CancelRequest) (*TaskInfo, error)
	TaskWait(ctx context.Context, id string, timeout time.Duration) (*TaskInfo, error)

	Events(ctx context.Context, cursor string, limit int) (*EventPage, error)

	Inspect(ctx context.Context, req InspectRequest) (*inspect.Snapshot, error)
	LogQuery(ctx context.Context, req LogQueryRequest) (*LogQueryResult, error)
	LogWatch(ctx context.Context, req LogWatchRequest) (*LogWatchResult, error)
	Capture(ctx context.Context, req CaptureRequest) (*CaptureResult, error)
	Diagnose(ctx context.Context, req DiagnoseRequest) (*DiagnoseResult, error)
}
