package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/filex"
	"mssh/internal/host"
	"mssh/internal/policy"
)

// Files is the Phase 08 facade for local and remote file management,
// structured configuration editing, transfers and synchronisation
// (Q76–Q98). Every operation is authorised with the policy engine, bounded
// by the configured roots and redacted before it leaves the process.
//
// Host "" or "local" targets the machine running MSSH. Any other value is a
// configured host name resolved through the host registry; remote operations
// run over the SFTP subsystem of an authenticated connection and, by default,
// act as the login user of that host.
type Files struct {
	a       *App
	history *files.History
}

func newFiles(a *App, dataDir string) *Files {
	keep := config.DefaultFileHistoryKeep
	if snap := a.configSnapshot(); a.cfg != nil {
		if snap.Files.HistoryKeep > 0 {
			keep = snap.Files.HistoryKeep
		}
		_ = snap
	}
	return &Files{
		a:       a,
		history: files.NewHistory(filepath.Join(dataDir, "files", "history"), keep),
	}
}

// Files returns the application's file management facade.
func (a *App) Files() *Files { return a.files }

// Target identifies a file or directory on the local machine or a host.
type Target struct {
	Host string `json:"host,omitempty"`
	User string `json:"user,omitempty"`
	Port int    `json:"port,omitempty"`
	Path string `json:"path"`
	// Session names an existing SSH session whose authenticated identity
	// should carry the operation (Q90). When empty, User is the explicit ssh
	// user and, when also empty, the host's configured login user applies.
	// A session target is never silently downgraded to the login user.
	Session string `json:"session,omitempty"`
}

func (t Target) local() bool {
	h := strings.TrimSpace(t.Host)
	return h == "" || h == "local" || h == "localhost"
}

func (f *Files) settings() config.FileSettings {
	snap := f.a.configSnapshot()
	s := snap.Files
	if len(s.LocalRoots) == 0 {
		s.LocalRoots = []string{"/"}
	}
	if len(s.RemoteRoots) == 0 {
		s.RemoteRoots = []string{"/"}
	}
	if s.MaxReadBytes <= 0 {
		s.MaxReadBytes = config.DefaultMaxFileReadBytes
	}
	if s.MaxWriteBytes <= 0 {
		s.MaxWriteBytes = 4 * 1024 * 1024
	}
	if s.MaxSearchResults <= 0 {
		s.MaxSearchResults = config.DefaultMaxFileSearchResults
	}
	if s.MaxDepth <= 0 {
		s.MaxDepth = config.DefaultMaxFileDepth
	}
	if s.HistoryKeep <= 0 {
		s.HistoryKeep = config.DefaultFileHistoryKeep
	}
	return s
}

func (f *Files) clientOf(ctx context.Context, client policy.ClientInfo) policy.ClientInfo {
	if client.Name == "" {
		if c, ok := ClientFromContext(ctx); ok {
			return c
		}
	}
	return client
}

// authorize checks policy for a file action against a target.
func (f *Files) authorize(ctx context.Context, client policy.ClientInfo, action string, t Target, detail map[string]string, approvalID string) error {
	client = f.clientOf(ctx, client)
	hostName := "local"
	var hostInfo policy.HostInfo
	if !t.local() {
		hostName = t.Host
		if hosts := f.a.Hosts(); hosts != nil {
			if resolved, err := hosts.Resolve(t.Host, host.Call{User: t.User, Port: t.Port}); err == nil {
				hostName = resolved.Name
				hostInfo = policy.HostInfo{Name: resolved.Name, Groups: resolved.Groups, Address: resolved.Address}
			}
		}
	}
	d := map[string]string{"host": hostName, "path": t.Path}
	for k, v := range detail {
		d[k] = v
	}
	_, err := f.a.Authorize(ctx, policy.Request{
		Action:   action,
		Client:   client,
		Host:     hostInfo,
		Resource: t.Path,
	}, Subject{Action: action, Target: t.Path, Detail: d}, AuthorizeOptions{ApprovalID: approvalID, Reason: detail["reason"]})
	return err
}

// open resolves the filesystem for a target, authorises the action and runs
// fn. The filesystem is closed when fn returns.
func (f *Files) open(ctx context.Context, client policy.ClientInfo, t Target, action, op string, approvalID string, fn func(fsys files.FS, hostName string) error) error {
	client = f.clientOf(ctx, client)
	if strings.TrimSpace(t.Path) == "" {
		return errcode.New(errcode.CodeInvalidArgument, "path is required")
	}
	// Authorise before opening any remote connection (policy first, then dial).
	if t.local() {
		if err := f.authorize(ctx, client, action, t, map[string]string{"operation": op}, approvalID); err != nil {
			return err
		}
	} else {
		hosts := f.a.Hosts()
		if hosts == nil {
			return errcode.New(errcode.CodeUnavailable, "services not ready")
		}
		resolved, err := hosts.Resolve(t.Host, host.Call{User: t.User, Port: t.Port})
		if err != nil {
			return classifyFileTargetError(err)
		}
		t.Host = resolved.Name
		if err := f.authorize(ctx, client, action, t, map[string]string{"operation": op}, approvalID); err != nil {
			return err
		}
	}
	return f.openNoAuth(ctx, t, fn)
}

// openNoAuth resolves and opens the filesystem for an already-authorised
// target. Asynchronous jobs call it with a fresh context after their
// authorisation was checked at submission time.
func (f *Files) openNoAuth(ctx context.Context, t Target, fn func(fsys files.FS, hostName string) error) error {
	if strings.TrimSpace(t.Path) == "" {
		return errcode.New(errcode.CodeInvalidArgument, "path is required")
	}
	settings := f.settings()
	if t.local() {
		home, _ := os.UserHomeDir()
		local, err := files.NewLocal(settings.LocalRoots, home)
		if err != nil {
			return errcode.Wrap(errcode.CodeUnavailable, "open local filesystem", err)
		}
		defer func() { _ = local.Close() }()
		return fn(local, "local")
	}
	hosts := f.a.Hosts()
	if hosts == nil {
		return errcode.New(errcode.CodeUnavailable, "services not ready")
	}
	resolved, err := hosts.Resolve(t.Host, host.Call{User: t.User, Port: t.Port})
	if err != nil {
		return classifyFileTargetError(err)
	}
	t.Host = resolved.Name
	// Session-scoped transfers are not silently downgraded to the login user:
	// targets that name a session resolve through the explicit user fields.
	if strings.TrimSpace(t.Session) != "" {
		return errcode.New(errcode.CodeCapabilityUnavailable, "session-scoped transfers are not available; name the ssh user explicitly")
	}
	client := policy.ClientInfo{}
	conn, err := f.a.Connect().Dial(ctx, t.Host, host.Call{User: t.User, Port: t.Port}, client)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Release() }()
	sftp, err := filex.OpenSFTP(conn.Conn.Client())
	if err != nil {
		return errcode.Wrap(errcode.CodeCapabilityUnavailable, "remote host does not offer the SFTP subsystem", err)
	}
	var uid uint32
	if res, uerr := conn.Exec(ctx, "id -u", nil); uerr == nil && res.ExitCode != nil && *res.ExitCode == 0 {
		if n, perr := strconv.ParseUint(strings.TrimSpace(res.Stdout), 10, 32); perr == nil {
			uid = uint32(n)
		}
	}
	sf, err := files.NewSFTP(sftp, resolved.Name, resolved.Params.User, settings.RemoteRoots, uid)
	if err != nil {
		_ = sftp.Close()
		return classifyFileError(err)
	}
	defer func() { _ = sf.Close() }()
	return fn(sf, resolved.Name)
}

func classifyFileTargetError(err error) error {
	if errors.Is(err, host.ErrNotFound) {
		return errcode.Wrap(errcode.CodeHostNotFound, "host not found", err)
	}
	if errcode.Code(err) != "" {
		return err
	}
	return errcode.Wrap(errcode.CodePermissionDenied, "host is not accessible", err)
}

func classifyFileError(err error) error {
	if err == nil {
		return nil
	}
	if code := errcode.Code(err); code != "" {
		return err
	}
	switch {
	case errors.Is(err, files.ErrNotAuthorized):
		return errcode.Wrap(errcode.CodePermissionDenied, "path is outside the authorised roots", err)
	case errors.Is(err, files.ErrNotAbsolute):
		return errcode.Wrap(errcode.CodeInvalidArgument, "path must be absolute", err)
	case errors.Is(err, files.ErrConflict):
		return errcode.Wrap(errcode.CodeFileConflict, "file changed or already exists", err)
	case errors.Is(err, files.ErrValidation):
		return errcode.Wrap(errcode.CodeInvalidArgument, err.Error(), err)
	case errors.Is(err, files.ErrLimit):
		return errcode.Wrap(errcode.CodeInvalidArgument, err.Error(), err)
	case errors.Is(err, files.ErrUnavailable):
		return errcode.Wrap(errcode.CodeUnavailable, err.Error(), err)
	case errors.Is(err, os.ErrNotExist):
		return errcode.Wrap(errcode.CodeNotFound, "path does not exist", err)
	case errors.Is(err, os.ErrPermission):
		return errcode.Wrap(errcode.CodePermissionDenied, "permission denied", err)
	}
	return errcode.Wrap(errcode.CodeUnavailable, err.Error(), err)
}

// --- request types -------------------------------------------------------

// FileListRequest is a file-operation request handled by the file facade.
type FileListRequest struct {
	Target        Target
	Recursive     bool
	MaxDepth      int
	Limit         int
	Offset        int
	IncludeHidden bool
	ApprovalID    string
}

// FilePreviewRequest is a file-operation request handled by the file facade.
type FilePreviewRequest struct {
	Target   Target
	Mode     string // auto|head|tail|lines|bytes
	Lines    int
	FromLine int
	ToLine   int
	Offset   int64
	Length   int64
	MaxBytes int
}

// FileEditRequest is a file-operation request handled by the file facade.
type FileEditRequest struct {
	Target         Target
	Operations     []files.EditOperation
	ExpectedSHA256 string
	Overwrite      bool
	Content        []byte
	Backup         bool
	IncludeChanges bool
	ApprovalID     string
}

// FileStructuredEditRequest is a file-operation request handled by the file facade.
type FileStructuredEditRequest struct {
	Target         Target
	Value          any
	Delete         bool
	Format         string
	ExpectedSHA256 string
	Backup         bool
	IncludeChanges bool
	ApprovalID     string
}

// FileDeleteRequest is a file-operation request handled by the file facade.
type FileDeleteRequest struct {
	Target     Target
	Recursive  bool
	ApprovalID string
}

// FileMkdirRequest is a file-operation request handled by the file facade.
type FileMkdirRequest struct {
	Target     Target
	All        bool
	Mode       string
	ApprovalID string
}

// FileMoveRequest is a file-operation request handled by the file facade.
type FileMoveRequest struct {
	From       Target
	To         Target
	Overwrite  bool
	ApprovalID string
}

// FileSearchRequest is a file-operation request handled by the file facade.
type FileSearchRequest struct {
	Target        Target
	Pattern       string
	Regex         bool
	IgnoreCase    bool
	MaxDepth      int
	MaxResults    int
	Include       []string
	Exclude       []string
	IncludeHidden bool
	ApprovalID    string
}

// FileHistoryRequest is a file-operation request handled by the file facade.
type FileHistoryRequest struct {
	Target  Target
	Version string
}

// FileRestoreRequest is a file-operation request handled by the file facade.
type FileRestoreRequest struct {
	Target     Target
	Version    string
	ApprovalID string
}

// --- operations -----------------------------------------------------------

// List returns the entries of a directory.
func (f *Files) List(ctx context.Context, client policy.ClientInfo, req FileListRequest) (*files.ListResult, error) {
	var res files.ListResult
	err := f.open(ctx, client, req.Target, policy.ActionFileRead, "list", req.ApprovalID, func(fsys files.FS, _ string) error {
		opt := files.ListOptions{Recursive: req.Recursive, MaxDepth: req.MaxDepth, Limit: req.Limit, Offset: req.Offset, IncludeHidden: req.IncludeHidden}
		r, lerr := files.List(ctx, fsys, req.Target.Path, opt)
		if lerr != nil {
			return lerr
		}
		res = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// Stat returns metadata of one path.
func (f *Files) Stat(ctx context.Context, client policy.ClientInfo, req FileHistoryRequest) (*files.Entry, error) {
	var entry files.Entry
	err := f.open(ctx, client, req.Target, policy.ActionFileRead, "stat", "", func(fsys files.FS, _ string) error {
		e, serr := fsys.Stat(ctx, req.Target.Path, true)
		if serr != nil {
			return serr
		}
		entry = e
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &entry, nil
}

// Preview reads a bounded, decoded preview of a file. Binary content is
// returned base64-encoded and sensitive text values are redacted.
func (f *Files) Preview(ctx context.Context, client policy.ClientInfo, req FilePreviewRequest) (*files.Preview, error) {
	var preview *files.Preview
	maxBytes := req.MaxBytes
	limit := f.settings().MaxReadBytes
	if maxBytes <= 0 || int64(maxBytes) > limit {
		maxBytes = int(limit)
	}
	err := f.open(ctx, client, req.Target, policy.ActionFileRead, "read", "", func(fsys files.FS, _ string) error {
		opt := files.PreviewOptions{Mode: req.Mode, Lines: req.Lines, FromLine: req.FromLine, ToLine: req.ToLine, Offset: req.Offset, Length: req.Length, MaxBytes: int64(maxBytes)}
		p, perr := files.PreviewFile(ctx, fsys, req.Target.Path, opt)
		if perr != nil {
			return perr
		}
		if !p.Binary && f.a.Redactor() != nil {
			p.Content = f.a.Redactor().Text(p.Content)
		}
		preview = &p
		return nil
	})
	if err != nil {
		return nil, err
	}
	return preview, nil
}

// Search greps file contents below a directory (Q80).
func (f *Files) Search(ctx context.Context, client policy.ClientInfo, req FileSearchRequest) (*files.SearchResult, error) {
	var res files.SearchResult
	settings := f.settings()
	maxDepth := req.MaxDepth
	if maxDepth <= 0 || maxDepth > settings.MaxDepth {
		maxDepth = settings.MaxDepth
	}
	err := f.open(ctx, client, req.Target, policy.ActionFileRead, "search", req.ApprovalID, func(fsys files.FS, _ string) error {
		r, serr := files.Search(ctx, fsys, req.Target.Path, files.SearchOptions{
			Pattern: req.Pattern, Regex: req.Regex, IgnoreCase: req.IgnoreCase, MaxDepth: maxDepth,
			MaxResults: req.MaxResults, Include: req.Include, Exclude: req.Exclude, IncludeHidden: req.IncludeHidden,
		})
		if serr != nil {
			return serr
		}
		if f.a.Redactor() != nil {
			for i := range r.Matches {
				r.Matches[i].Text = f.a.Redactor().Text(r.Matches[i].Text)
			}
		}
		res = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// Edit applies guarded text edits to a file (Q82, Q85). The file is only
// written when the content hash, syntax and validation checks pass; a backup
// version is kept according to the request and configuration.
func (f *Files) Edit(ctx context.Context, client policy.ClientInfo, req FileEditRequest) (*files.EditResult, error) {
	var res files.EditResult
	settings := f.settings()
	err := f.open(ctx, client, req.Target, policy.ActionFileWrite, "edit", req.ApprovalID, func(fsys files.FS, _ string) error {
		var validate func([]byte) error
		if req.Overwrite && len(req.Operations) == 0 && strings.TrimSpace(req.Target.Path) != "" {
			validate = func(b []byte) error { return files.ValidateSyntax(req.Target.Path, b) }
		}
		filesReq := files.EditRequest{
			ExpectedSHA256: req.ExpectedSHA256,
			Operations:     req.Operations,
			Overwrite:      req.Overwrite,
			Content:        req.Content,
			Validate:       validate,
			History:        f.history,
			Backup:         req.Backup,
			IncludeChanges: req.IncludeChanges,
			MaxBytes:       settings.MaxWriteBytes,
		}
		if f.a.Redactor() != nil {
			filesReq.Redact = f.a.Redactor().Text
		}
		r, eerr := files.EditFile(ctx, fsys, req.Target.Path, filesReq)
		if eerr != nil {
			return eerr
		}
		res = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// StructuredEdit edits one value of a JSON, YAML, TOML, INI, properties,
// XML or .env document while preserving formatting and comments.
func (f *Files) StructuredEdit(ctx context.Context, client policy.ClientInfo, req FileStructuredEditRequest) (*files.EditResult, error) {
	var res files.EditResult
	settings := f.settings()
	err := f.open(ctx, client, req.Target, policy.ActionFileWrite, "structured_edit", req.ApprovalID, func(fsys files.FS, _ string) error {
		r, eerr := files.StructuredEdit(ctx, fsys, req.Target.Path, files.StructuredEditRequest{
			Path: strings.TrimPrefix(req.Target.Path, "/"), Value: req.Value, Delete: req.Delete, Format: req.Format,
			EditRequest: files.EditRequest{
				ExpectedSHA256: req.ExpectedSHA256,
				History:        f.history,
				Backup:         req.Backup,
				IncludeChanges: req.IncludeChanges,
				MaxBytes:       settings.MaxWriteBytes,
			},
		})
		if eerr != nil {
			return eerr
		}
		res = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// Delete removes a file or directory (Q81). Missing paths are reported as
// not found.
func (f *Files) Delete(ctx context.Context, client policy.ClientInfo, req FileDeleteRequest) error {
	return f.open(ctx, client, req.Target, policy.ActionFileDelete, "delete", req.ApprovalID, func(fsys files.FS, _ string) error {
		return fsys.Remove(ctx, req.Target.Path, req.Recursive)
	})
}

// Mkdir creates a directory.
func (f *Files) Mkdir(ctx context.Context, client policy.ClientInfo, req FileMkdirRequest) error {
	mode, err := parseFileMode(req.Mode)
	if err != nil {
		return errcode.New(errcode.CodeInvalidArgument, err.Error())
	}
	return f.open(ctx, client, req.Target, policy.ActionFileWrite, "mkdir", req.ApprovalID, func(fsys files.FS, _ string) error {
		if err := fsys.Mkdir(ctx, req.Target.Path, req.All, mode); err != nil {
			if errors.Is(err, os.ErrExist) && !req.All {
				return errcode.Wrap(errcode.CodeFileConflict, "directory already exists", err)
			}
			return err
		}
		return nil
	})
}

// Move renames or moves a file or directory. A single filesystem is used:
// moving across hosts or between the local machine and a host is rejected.
func (f *Files) Move(ctx context.Context, client policy.ClientInfo, req FileMoveRequest) error {
	if req.From.local() != req.To.local() || (!req.From.local() && (req.From.Host != req.To.Host)) {
		return errcode.New(errcode.CodeInvalidArgument, "move requires source and destination on the same filesystem; use transfer for cross-host copies")
	}
	settings := f.settings()
	_ = settings
	return f.open(ctx, client, req.From, policy.ActionFileWrite, "move", req.ApprovalID, func(fsys files.FS, _ string) error {
		from, err := fsys.RealPath(ctx, req.From.Path)
		if err != nil {
			return err
		}
		to, err := fsys.RealPath(ctx, req.To.Path)
		if err != nil {
			return err
		}
		if !req.Overwrite {
			if _, serr := fsys.Stat(ctx, to, false); serr == nil {
				return errcode.New(errcode.CodeFileConflict, "destination already exists")
			}
		}
		return fsys.Rename(ctx, from, to)
	})
}

// History lists the saved versions of a file, newest first.
func (f *Files) History(ctx context.Context, client policy.ClientInfo, req FileHistoryRequest) ([]files.HistoryVersion, error) {
	if err := f.authorize(ctx, client, policy.ActionFileRead, req.Target, map[string]string{"operation": "history"}, ""); err != nil {
		return nil, err
	}
	versions, err := f.history.List(req.Target.Path)
	if err != nil {
		return nil, errcode.Wrap(errcode.CodeUnavailable, "read file history", err)
	}
	return versions, nil
}

// Restore writes a previous version back after the usual conflict and syntax
// checks.
func (f *Files) Restore(ctx context.Context, client policy.ClientInfo, req FileRestoreRequest) (*files.EditResult, error) {
	var res files.EditResult
	settings := f.settings()
	err := f.open(ctx, client, req.Target, policy.ActionFileWrite, "restore", req.ApprovalID, func(fsys files.FS, _ string) error {
		r, rerr := f.history.Restore(ctx, fsys, req.Target.Path, req.Version, func(b []byte) error {
			return files.ValidateSyntax(req.Target.Path, b)
		})
		if rerr != nil {
			return rerr
		}
		if r.Bytes > settings.MaxWriteBytes {
			return errcode.New(errcode.CodeInvalidArgument, "restored content exceeds the write limit")
		}
		res = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// Diff renders a preview diff of two local contents without touching a file.
func (f *Files) Diff(_ context.Context, before, after string, contextLines int) string {
	return files.DiffText(before, after, contextLines)
}

func parseFileMode(s string) (os.FileMode, error) {
	if strings.TrimSpace(s) == "" {
		return 0o644, nil
	}
	u, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimSpace(s), "0o"), 8, 32)
	if err != nil || u > 0o7777 {
		return 0, fmt.Errorf("invalid file mode %q", s)
	}
	return os.FileMode(u), nil
}

// Ensure path import is used for future transfer helpers.
var _ = path.Join
