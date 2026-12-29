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

	"mssh/internal/batch"
	"mssh/internal/cluster"
	"mssh/internal/container"
	"mssh/internal/files"
	"mssh/internal/forward"
	"mssh/internal/inspect"
	"mssh/internal/mirror"
	"mssh/internal/transfer"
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
	Jump         []string          `json:"jump,omitempty"`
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
	CompletedBy string     `json:"completed_by,omitempty"`
	// Progress is present for tasks that report measurable byte progress,
	// currently asynchronous transfers (Q88).
	Progress *TaskProgress `json:"progress,omitempty"`
}

// TaskProgress is the unified progress view for long-running tasks. Transfer
// jobs fill Kind, Label, Source and Destination; other backends may leave
// them empty.
type TaskProgress struct {
	Kind        string  `json:"kind,omitempty"`
	Label       string  `json:"label,omitempty"`
	Source      string  `json:"source,omitempty"`
	Destination string  `json:"destination,omitempty"`
	Bytes       int64   `json:"bytes"`
	Total       int64   `json:"total"`
	Percent     float64 `json:"percent"`
	SpeedBPS    float64 `json:"speed_bps"`
	ETASeconds  int64   `json:"eta_seconds"`
	SHA256      string  `json:"sha256,omitempty"`
	Resumable   bool    `json:"resumable"`
	Pausable    bool    `json:"pausable"`
}

// ExecRequest runs a command. Session and Target are mutually exclusive;
// Command and Program are mutually exclusive.
type ExecRequest struct {
	Session         string   `json:"session_id,omitempty"`
	Target          string   `json:"target,omitempty"`
	Command         string   `json:"command,omitempty"`
	Program         []string `json:"program,omitempty"`
	Cwd             string   `json:"cwd,omitempty"`
	Env             []string `json:"env,omitempty"`
	Stdin           string   `json:"stdin,omitempty"`
	PTY             bool     `json:"pty,omitempty"`
	Encoding        string   `json:"encoding,omitempty"`
	Shell           string   `json:"shell,omitempty"`
	User            string   `json:"user,omitempty"`
	Timeout         int      `json:"timeout_seconds,omitempty"`
	Mode            string   `json:"mode,omitempty"` // sync | async | auto
	Idempotency     string   `json:"idempotency_key,omitempty"`
	ApprovalID      string   `json:"approval_id,omitempty"`
	InputPattern    string   `json:"input_pattern,omitempty"`
	CompletePattern string   `json:"complete_pattern,omitempty"`
	Interactive     bool     `json:"interactive,omitempty"`
}

// TaskInputRequest supplies interactive input to a running or waiting task.
type TaskInputRequest struct {
	TaskID string `json:"task_id"`
	Input  string `json:"input"`
	Secret bool   `json:"secret,omitempty"`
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
	HostChangePreview(ctx context.Context, req HostChangeRequest) (*HostChangePreview, error)
	HostChangeApply(ctx context.Context, req HostChangeRequest) (*HostChangePreview, error)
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
	TaskInput(ctx context.Context, req TaskInputRequest) (*TaskInfo, error)
	TaskWait(ctx context.Context, id string, timeout time.Duration) (*TaskInfo, error)

	Events(ctx context.Context, cursor string, limit int) (*EventPage, error)

	Inspect(ctx context.Context, req InspectRequest) (*inspect.Snapshot, error)
	LogQuery(ctx context.Context, req LogQueryRequest) (*LogQueryResult, error)
	LogWatch(ctx context.Context, req LogWatchRequest) (*LogWatchResult, error)
	Capture(ctx context.Context, req CaptureRequest) (*CaptureResult, error)
	Diagnose(ctx context.Context, req DiagnoseRequest) (*DiagnoseResult, error)

	FileList(ctx context.Context, req FileListRequest) (*files.ListResult, error)
	FileStat(ctx context.Context, req FileStatRequest) (*files.Entry, error)
	FileRead(ctx context.Context, req FilePreviewRequest) (*files.Preview, error)
	FileEdit(ctx context.Context, req FileEditRequest) (*files.EditResult, error)
	FileStructuredEdit(ctx context.Context, req FileStructuredEditRequest) (*files.EditResult, error)
	FileDelete(ctx context.Context, req FileDeleteRequest) error
	FileMkdir(ctx context.Context, req FileMkdirRequest) error
	FileMove(ctx context.Context, req FileMoveRequest) error
	FileSearch(ctx context.Context, req FileSearchRequest) (*files.SearchResult, error)
	FileHistory(ctx context.Context, req FileHistoryRequest) ([]files.HistoryVersion, error)
	FileRestore(ctx context.Context, req FileRestoreRequest) (*files.EditResult, error)

	TransferCopy(ctx context.Context, req TransferCopyRequest) (*TransferResult, error)
	TransferBatch(ctx context.Context, req TransferBatchRequest) (*TransferBatchResult, error)
	TransferPack(ctx context.Context, req TransferPackRequest) (*TransferResult, error)
	TransferExtract(ctx context.Context, req TransferExtractRequest) (*TransferResult, error)
	TransferJobs(ctx context.Context, status string) ([]transfer.Job, error)
	TransferJob(ctx context.Context, id string) (*transfer.Job, error)
	TransferJobPause(ctx context.Context, id string) (*transfer.Job, error)
	TransferJobResume(ctx context.Context, id string) (*transfer.Job, error)
	TransferJobCancel(ctx context.Context, id string) (*transfer.Job, error)
	SyncCompare(ctx context.Context, req SyncRequest) ([]mirror.Change, error)
	SyncApply(ctx context.Context, req SyncRequest) (*mirror.Summary, error)
	SyncPreview(ctx context.Context, req SyncRequest) (*SyncPlan, error)
	SyncExecute(ctx context.Context, plan SyncPlan) (*mirror.Summary, error)

	PlanCreate(ctx context.Context, req PlanCreateRequest) (*PlanInfo, error)
	PlanGet(ctx context.Context, id string) (*PlanInfo, error)
	PlanList(ctx context.Context) ([]PlanInfo, error)
	PlanApply(ctx context.Context, id string) (*PlanInfo, error)
	PlanCancel(ctx context.Context, id string) (*PlanInfo, error)
	AuditQuery(ctx context.Context, req AuditQueryRequest) (*AuditQueryResult, error)

	ContainerExecute(ctx context.Context, req ContainerRequest) (*ContainerResponse, error)

	ClusterExecute(ctx context.Context, req ClusterRequest) (*ClusterResponse, error)
	ForwardExecute(ctx context.Context, req ForwardRequest) (*ForwardResponse, error)

	CommandList(ctx context.Context) ([]CommandInfo, error)
	CommandRun(ctx context.Context, req CommandRunRequest) (*CommandRunResponse, error)
	ServiceList(ctx context.Context) ([]ServiceInfo, error)
	ServiceExecute(ctx context.Context, req ServiceRequest) (*ServiceResponse, error)
	BatchPlan(ctx context.Context, req BatchRequest) (*BatchPlan, error)
	BatchExecute(ctx context.Context, req BatchRequest) (*batch.Result, error)
	WorkflowList(ctx context.Context) ([]WorkflowInfo, error)
	WorkflowPlan(ctx context.Context, req WorkflowPlanRequest) (*WorkflowPlan, error)
	WorkflowRun(ctx context.Context, req WorkflowRequest) (*WorkflowResult, error)
}

// --- transfer and synchronisation (Phase 08b/08c) -------------------------

// TransferCopyRequest copies one file between targets (Q85–Q91).
type TransferCopyRequest struct {
	Source       FileTarget `json:"source"`
	Destination  FileTarget `json:"destination"`
	Overwrite    bool       `json:"overwrite,omitempty"`
	PreserveMode bool       `json:"preserve_mode,omitempty"`
	PreserveTime bool       `json:"preserve_time,omitempty"`
	Protocol     string     `json:"protocol,omitempty"`
	MaxBytes     int64      `json:"max_bytes,omitempty"`
	RateLimit    int64      `json:"rate_limit,omitempty"`
	Resume       bool       `json:"resume,omitempty"`
	Retry        int        `json:"retry,omitempty"`
	Async        bool       `json:"async,omitempty"`
	Label        string     `json:"label,omitempty"`
	ApprovalID   string     `json:"approval_id,omitempty"`
}

// TransferBatchRequest copies one file to many targets (fan-out) or many
// files into one destination directory (fan-in) through the daemon relay
// (Q89). Exactly one of Sources or Destinations must contain one item.
type TransferBatchRequest struct {
	Sources      []FileTarget `json:"sources"`
	Destinations []FileTarget `json:"destinations"`
	Overwrite    bool         `json:"overwrite,omitempty"`
	PreserveMode bool         `json:"preserve_mode,omitempty"`
	PreserveTime bool         `json:"preserve_time,omitempty"`
	MaxBytes     int64        `json:"max_bytes,omitempty"`
	RateLimit    int64        `json:"rate_limit,omitempty"`
	Resume       bool         `json:"resume,omitempty"`
	Retry        int          `json:"retry,omitempty"`
	Async        bool         `json:"async,omitempty"`
	Label        string       `json:"label,omitempty"`
	ApprovalID   string       `json:"approval_id,omitempty"`
}

// TransferBatchItem is one resolved copy pair and its result.
type TransferBatchItem struct {
	Source      FileTarget      `json:"source"`
	Destination FileTarget      `json:"destination"`
	Result      transfer.Result `json:"result"`
}

// TransferBatchResult is the synchronous item list or the asynchronous job.
type TransferBatchResult struct {
	Items []TransferBatchItem `json:"items"`
	Job   *transfer.Job       `json:"job,omitempty"`
}

// TransferPackRequest creates a tar/gz/bz2/xz/zip archive (Q95).
type TransferPackRequest struct {
	Sources    []FileTarget `json:"sources"`
	Archive    FileTarget   `json:"archive"`
	Format     string       `json:"format,omitempty"`
	Overwrite  bool         `json:"overwrite,omitempty"`
	Async      bool         `json:"async,omitempty"`
	Label      string       `json:"label,omitempty"`
	ApprovalID string       `json:"approval_id,omitempty"`
}

// TransferExtractRequest extracts an archive with traversal/link checks (Q95).
type TransferExtractRequest struct {
	Archive     FileTarget `json:"archive"`
	Destination FileTarget `json:"destination"`
	Overwrite   bool       `json:"overwrite,omitempty"`
	Strip       int        `json:"strip_components,omitempty"`
	MaxBytes    int64      `json:"max_bytes,omitempty"`
	Async       bool       `json:"async,omitempty"`
	Label       string     `json:"label,omitempty"`
	ApprovalID  string     `json:"approval_id,omitempty"`
}

// TransferResult wraps a synchronous transfer result or an async job.
type TransferResult struct {
	Result transfer.Result `json:"result"`
	Job    *transfer.Job   `json:"job,omitempty"`
}

// SyncRequest drives directory compare and synchronisation (Q94, Q97).
type SyncRequest struct {
	Source       FileTarget `json:"source"`
	Destination  FileTarget `json:"destination"`
	Include      []string   `json:"include,omitempty"`
	Exclude      []string   `json:"exclude,omitempty"`
	Recursive    bool       `json:"recursive,omitempty"`
	Delete       bool       `json:"delete,omitempty"`
	DryRun       bool       `json:"dry_run,omitempty"`
	PreserveMode bool       `json:"preserve_mode,omitempty"`
	PreserveTime bool       `json:"preserve_time,omitempty"`
	MaxBytes     int64      `json:"max_bytes,omitempty"`
	Symlinks     string     `json:"symlinks,omitempty"`
	Protocol     string     `json:"protocol,omitempty"`
	ApprovalID   string     `json:"approval_id,omitempty"`
}

// SyncPlan is a previewed, re-validated synchronisation plan (Q97).
type SyncPlan struct {
	Source      FileTarget      `json:"source"`
	Destination FileTarget      `json:"destination"`
	Changes     []mirror.Change `json:"changes"`
	Options     mirror.Options  `json:"options"`
	Protocol    string          `json:"protocol,omitempty"`
}

// --- file management (Phase 08) ------------------------------------------

// FileTarget names a path on the local machine (Host empty or "local") or
// on a configured host. User and Port optionally override the host's login
// parameters for this operation.
type FileTarget struct {
	Host       string `json:"host,omitempty"`
	User       string `json:"user,omitempty"`
	Port       int    `json:"port,omitempty"`
	Path       string `json:"path"`
	Session    string `json:"session,omitempty"`
	Runtime    string `json:"runtime,omitempty"`
	Container  string `json:"container,omitempty"`
	Pod        string `json:"pod,omitempty"`
	Namespace  string `json:"namespace,omitempty"`
	Context    string `json:"context,omitempty"`
	Kubeconfig string `json:"kubeconfig,omitempty"`
}

// FileStatRequest asks for the metadata of one path.
type FileStatRequest struct {
	Target FileTarget `json:"target"`
}

// FileListRequest lists the entries of a directory (Q78).
type FileListRequest struct {
	Target        FileTarget `json:"target"`
	Recursive     bool       `json:"recursive,omitempty"`
	MaxDepth      int        `json:"max_depth,omitempty"`
	Limit         int        `json:"limit,omitempty"`
	Offset        int        `json:"offset,omitempty"`
	IncludeHidden bool       `json:"include_hidden,omitempty"`
	ApprovalID    string     `json:"approval_id,omitempty"`
}

// FilePreviewRequest reads a bounded preview of a file (Q77, Q79).
type FilePreviewRequest struct {
	ApprovalID string     `json:"approval_id,omitempty"`
	Target     FileTarget `json:"target"`
	Mode       string     `json:"mode,omitempty"` // auto|head|tail|lines|bytes
	Lines      int        `json:"lines,omitempty"`
	FromLine   int        `json:"from_line,omitempty"`
	ToLine     int        `json:"to_line,omitempty"`
	Offset     int64      `json:"offset,omitempty"`
	Length     int64      `json:"length,omitempty"`
	MaxBytes   int64      `json:"max_bytes,omitempty"`
}

// FileEditRequest applies guarded edits to a file (Q82, Q85). Content is
// the full replacement for overwrite/create requests (JSON base64).
type FileEditRequest struct {
	Target         FileTarget            `json:"target"`
	Operations     []files.EditOperation `json:"operations,omitempty"`
	ExpectedSHA256 string                `json:"expected_sha256,omitempty"`
	Overwrite      bool                  `json:"overwrite,omitempty"`
	Content        []byte                `json:"content,omitempty"`
	Backup         bool                  `json:"backup,omitempty"`
	IncludeChanges bool                  `json:"include_changes,omitempty"`
	ApprovalID     string                `json:"approval_id,omitempty"`
}

// FileStructuredEditRequest edits one value of a structured document.
type FileStructuredEditRequest struct {
	Target         FileTarget `json:"target"`
	Path           string     `json:"path"` // dotted path inside the document
	Value          any        `json:"value,omitempty"`
	Delete         bool       `json:"delete,omitempty"`
	Format         string     `json:"format,omitempty"`
	ExpectedSHA256 string     `json:"expected_sha256,omitempty"`
	Backup         bool       `json:"backup,omitempty"`
	IncludeChanges bool       `json:"include_changes,omitempty"`
	ApprovalID     string     `json:"approval_id,omitempty"`
}

// FileDeleteRequest removes a file or directory (Q81).
type FileDeleteRequest struct {
	Target     FileTarget `json:"target"`
	Recursive  bool       `json:"recursive,omitempty"`
	ApprovalID string     `json:"approval_id,omitempty"`
}

// FileMkdirRequest creates a directory.
type FileMkdirRequest struct {
	Target     FileTarget `json:"target"`
	All        bool       `json:"all,omitempty"`
	Mode       string     `json:"mode,omitempty"`
	ApprovalID string     `json:"approval_id,omitempty"`
}

// FileMoveRequest renames or moves a path within one filesystem.
type FileMoveRequest struct {
	From       FileTarget `json:"from"`
	To         FileTarget `json:"to"`
	Overwrite  bool       `json:"overwrite,omitempty"`
	ApprovalID string     `json:"approval_id,omitempty"`
}

// FileSearchRequest greps file contents below a directory (Q80).
type FileSearchRequest struct {
	Target        FileTarget `json:"target"`
	Pattern       string     `json:"pattern"`
	Regex         bool       `json:"regex,omitempty"`
	IgnoreCase    bool       `json:"ignore_case,omitempty"`
	MaxDepth      int        `json:"max_depth,omitempty"`
	MaxResults    int        `json:"max_results,omitempty"`
	Include       []string   `json:"include,omitempty"`
	Exclude       []string   `json:"exclude,omitempty"`
	IncludeHidden bool       `json:"include_hidden,omitempty"`
	ApprovalID    string     `json:"approval_id,omitempty"`
}

// FileHistoryRequest lists versions of a file or reads one version's path.
type FileHistoryRequest struct {
	Target  FileTarget `json:"target"`
	Version string     `json:"version,omitempty"`
}

// FileRestoreRequest writes a saved version back (Q83).
type FileRestoreRequest struct {
	Target     FileTarget `json:"target"`
	Version    string     `json:"version"`
	ApprovalID string     `json:"approval_id,omitempty"`
}

// --- container runtimes and images (Phase 09, Q98–Q107) -------------------

// ContainerRequest is the unified request for runtime probing, container
// lifecycle/exec, images and Compose. Action selects the operation.
type ContainerRequest struct {
	Host       string                  `json:"host,omitempty"`
	Runtime    string                  `json:"runtime,omitempty"`
	Transport  string                  `json:"transport,omitempty"`
	Action     string                  `json:"action"`
	All        bool                    `json:"all,omitempty"`
	ID         string                  `json:"id,omitempty"`
	Ref        string                  `json:"ref,omitempty"`
	Path       string                  `json:"path,omitempty"`
	Source     string                  `json:"source,omitempty"`
	Tail       int                     `json:"tail,omitempty"`
	Timestamps bool                    `json:"timestamps,omitempty"`
	Run        *container.RunRequest   `json:"run,omitempty"`
	Args       map[string]any          `json:"args,omitempty"`
	Command    []string                `json:"command,omitempty"`
	Exec       *container.ExecOptions  `json:"exec,omitempty"`
	Compose    *container.ComposeFile  `json:"compose,omitempty"`
	Services   []string                `json:"services,omitempty"`
	Count      int                     `json:"count,omitempty"`
	IntervalMS int                     `json:"interval_ms,omitempty"`
	Shell      *container.ShellOptions `json:"shell,omitempty"`
	ShellID    string                  `json:"shell_id,omitempty"`
	To         string                  `json:"to,omitempty"`
	Force      bool                    `json:"force,omitempty"`
	Input      []byte                  `json:"input,omitempty"`
	Rows       int                     `json:"rows,omitempty"`
	Cols       int                     `json:"cols,omitempty"`
	ApprovalID string                  `json:"approval_id,omitempty"`
}

// ContainerResponse carries the result of one ContainerRequest action.
type ContainerResponse struct {
	Probe      []container.Probe             `json:"probe,omitempty"`
	Containers []container.Summary           `json:"containers,omitempty"`
	Inspect    *container.Inspect            `json:"inspect,omitempty"`
	Stats      *container.Stats              `json:"stats,omitempty"`
	Processes  *container.ProcessList        `json:"processes,omitempty"`
	Samples    []container.Stats             `json:"samples,omitempty"`
	Mounts     []container.MountUse          `json:"mounts,omitempty"`
	Networks   []container.NetworkInfo       `json:"networks,omitempty"`
	Logs       string                        `json:"logs,omitempty"`
	ID         string                        `json:"id,omitempty"`
	Exec       *container.ExecResult         `json:"exec,omitempty"`
	Images     []container.Image             `json:"images,omitempty"`
	Image      *container.ImageInspect       `json:"image,omitempty"`
	History    []container.ImageHistoryEntry `json:"history,omitempty"`
	Saved      []byte                        `json:"saved,omitempty"`
	Loaded     string                        `json:"loaded,omitempty"`
	Projects   []container.ComposeProject    `json:"projects,omitempty"`
	Compose    *container.ComposeConfig      `json:"compose,omitempty"`
	Shell      *container.ShellInfo          `json:"shell,omitempty"`
	Shells     []container.ShellInfo         `json:"shells,omitempty"`
}

// --- cluster and port forwarding (Phase 10) -------------------------------

// ClusterRequest is one Kubernetes, Helm or Kustomize operation. Target
// bindings (kubeconfig/context/namespace) are explicit per request; no shared
// current-context is ever mutated.
type ClusterRequest struct {
	Action                  string            `json:"action"`
	Host                    string            `json:"host,omitempty"`
	Kubeconfig              string            `json:"kubeconfig,omitempty"`
	Context                 string            `json:"context,omitempty"`
	Namespace               string            `json:"namespace,omitempty"`
	Kind                    string            `json:"kind,omitempty"`
	Name                    string            `json:"name,omitempty"`
	ResourceKind            string            `json:"resource_kind,omitempty"`
	ResourceName            string            `json:"resource_name,omitempty"`
	Selector                string            `json:"selector,omitempty"`
	FieldSelector           string            `json:"field_selector,omitempty"`
	AllNamespaces           bool              `json:"all_namespaces,omitempty"`
	Limit                   int               `json:"limit,omitempty"`
	Continue                string            `json:"continue,omitempty"`
	Pod                     string            `json:"pod,omitempty"`
	WorkloadKind            string            `json:"workload_kind,omitempty"`
	WorkloadName            string            `json:"workload_name,omitempty"`
	Service                 string            `json:"service,omitempty"`
	Container               string            `json:"container,omitempty"`
	Previous                bool              `json:"previous,omitempty"`
	Init                    bool              `json:"init,omitempty"`
	AllContainers           bool              `json:"all_containers,omitempty"`
	Tail                    int64             `json:"tail,omitempty"`
	Timestamps              bool              `json:"timestamps,omitempty"`
	Since                   string            `json:"since,omitempty"`
	MaxBytes                int64             `json:"max_bytes,omitempty"`
	Command                 []string          `json:"command,omitempty"`
	Stdin                   []byte            `json:"stdin,omitempty"`
	NoShell                 bool              `json:"no_shell,omitempty"`
	ExecUser                string            `json:"exec_user,omitempty"`
	Manifests               string            `json:"manifests,omitempty"`
	DryRun                  string            `json:"dry_run,omitempty"`
	ServerSide              bool              `json:"server_side,omitempty"`
	Force                   bool              `json:"force,omitempty"`
	FieldManager            string            `json:"field_manager,omitempty"`
	PatchType               string            `json:"patch_type,omitempty"`
	Patch                   string            `json:"patch,omitempty"`
	Replicas                *int              `json:"replicas,omitempty"`
	Revision                int64             `json:"revision,omitempty"`
	TimeoutSeconds          int               `json:"timeout_seconds,omitempty"`
	Condition               string            `json:"condition,omitempty"`
	GracePeriod             *int64            `json:"grace_period,omitempty"`
	Cascade                 string            `json:"cascade,omitempty"`
	All                     bool              `json:"all,omitempty"`
	Dir                     string            `json:"dir,omitempty"`
	LoadRestrictorNone      bool              `json:"load_restrictor_none,omitempty"`
	EnableHelm              bool              `json:"enable_helm,omitempty"`
	Data                    map[string]string `json:"data,omitempty"`
	ExpectedResourceVersion string            `json:"expected_resource_version,omitempty"`
	CompareTo               string            `json:"compare_to,omitempty"`
	Release                 string            `json:"release,omitempty"`
	Chart                   string            `json:"chart,omitempty"`
	Values                  string            `json:"values,omitempty"`
	CreateNamespace         bool              `json:"create_namespace,omitempty"`
	Wait                    bool              `json:"wait,omitempty"`
	Atomic                  bool              `json:"atomic,omitempty"`
	Offline                 bool              `json:"offline,omitempty"`
	ChartVersion            string            `json:"chart_version,omitempty"`
	KeepHistory             bool              `json:"keep_history,omitempty"`
	AllValues               bool              `json:"all_values,omitempty"`
	Ingress                 string            `json:"ingress,omitempty"`
	ApprovalID              string            `json:"approval_id,omitempty"`
}

// ClusterResponse carries the typed result of one cluster action.
type ClusterResponse struct {
	Probe         *cluster.Probe            `json:"probe,omitempty"`
	Contexts      []string                  `json:"contexts,omitempty"`
	Namespaces    []string                  `json:"namespaces,omitempty"`
	List          *cluster.ListResult       `json:"list,omitempty"`
	Text          string                    `json:"text,omitempty"`
	HasDiff       bool                      `json:"has_diff,omitempty"`
	Exec          *cluster.ExecResult       `json:"exec,omitempty"`
	Logs          string                    `json:"logs,omitempty"`
	Pods          []cluster.PodRef          `json:"pods,omitempty"`
	PodLogs       []cluster.PodLogsResult   `json:"pod_logs,omitempty"`
	Diagnosis     *cluster.PodDiagnosis     `json:"diagnosis,omitempty"`
	Inspection    *cluster.InspectionResult `json:"inspection,omitempty"`
	Trace         *cluster.IngressTrace     `json:"trace,omitempty"`
	ConfigMaps    []cluster.ConfigMapInfo   `json:"configmaps,omitempty"`
	ConfigMapDiff *cluster.ConfigMapDiff    `json:"configmap_diff,omitempty"`
	ConfigMapRefs []cluster.ConfigMapRef    `json:"configmap_refs,omitempty"`
	Secrets       []cluster.SecretMeta      `json:"secrets,omitempty"`
	HelmReleases  []cluster.HelmRelease     `json:"helm_releases,omitempty"`
	Checks        []cluster.CheckResult     `json:"checks,omitempty"`
	Events        []cluster.WatchEvent      `json:"events,omitempty"`
	Apply         *cluster.ApplyResult      `json:"apply,omitempty"`
	Versions      []string                  `json:"versions,omitempty"`
}

// ForwardRequest opens, lists or closes a tunnel (Phase 10d).
type ForwardRequest struct {
	Action       string `json:"action"`
	ID           string `json:"id,omitempty"`
	Mode         string `json:"mode,omitempty"`
	Host         string `json:"host,omitempty"`
	Namespace    string `json:"namespace,omitempty"`
	Kubeconfig   string `json:"kubeconfig,omitempty"`
	Context      string `json:"context,omitempty"`
	Pod          string `json:"pod,omitempty"`
	Service      string `json:"service,omitempty"`
	Target       string `json:"target,omitempty"`
	Listen       string `json:"listen,omitempty"`
	LocalTarget  string `json:"local_target,omitempty"`
	RemoteListen string `json:"remote_listen,omitempty"`
	Port         int    `json:"port,omitempty"`
	TTLSeconds   int    `json:"ttl_seconds,omitempty"`
	ApprovalID   string `json:"approval_id,omitempty"`
}

// ForwardResponse carries tunnel state.
type ForwardResponse struct {
	Tunnel  *forward.Info  `json:"tunnel,omitempty"`
	Tunnels []forward.Info `json:"tunnels,omitempty"`
}
