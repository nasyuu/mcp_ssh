package mcpserver

import (
	"context"
	"encoding/json"
	"strings"

	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/wire"
)

// ToolFile is the file management tool of Phase 08 (Q76–Q88).
const ToolFile = "mssh_file"

// fileCatalog contributes the file tool to the catalog.
func fileCatalog(c map[string]toolDef) {
	schema := NewSchema("Local and remote file management: list, stat, read, search, edit, structured_edit, delete, mkdir, move, history and restore. "+
		"Omit host (or use local) for the MSSH machine; otherwise name a configured host. Deletes and some writes need human approval.").
		Prop("action", "string", "list, stat, read, search, edit, structured_edit, delete, mkdir, move, history or restore",
			"list", "stat", "read", "search", "edit", "structured_edit", "delete", "mkdir", "move", "history", "restore").
		Prop("host", "string", "configured host name; omit or local for this machine").
		Prop("pod", "string", "Kubernetes Pod whose filesystem is the file store (Q92); host is the machine running kubectl").
		Prop("namespace", "string", "pod: Kubernetes namespace").
		Prop("context", "string", "pod: kubeconfig context").
		Prop("kubeconfig", "string", "pod: kubeconfig file on the kubectl host").
		Prop("container", "string", "container whose filesystem is the file store (Q92), or the container inside the Pod").
		Prop("runtime", "string", "container: docker, podman or nerdctl (default first available)").
		Prop("session", "string", "verified SSH session for list, stat, read, search, edit or structured_edit; requires host and control lease").
		Prop("user", "string", "login user override without session; for session read, the expected current su or sudo user").
		Prop("port", "integer", "optional SSH port override for the host").
		Prop("path", "string", "absolute path of the file or directory").
		Prop("to_path", "string", "move: destination path on the same host").
		Prop("recursive", "boolean", "list: descend directories; delete: remove a directory tree").
		Prop("max_depth", "integer", "list/search: maximum directory levels to descend").
		Prop("limit", "integer", "list: maximum number of entries").
		Prop("offset", "integer", "list: entry offset for paging").
		Prop("include_hidden", "boolean", "list/search: include dot files").
		Prop("pattern", "string", "search: text to find").
		Prop("regex", "boolean", "search: treat pattern as a regular expression").
		Prop("ignore_case", "boolean", "search: case-insensitive matching").
		Prop("max_results", "integer", "search: maximum matches").
		Prop("include", "array", "search: file name globs to include").
		Prop("exclude", "array", "search: file name globs to exclude").
		Prop("mode", "string", "read: auto, head, tail, lines or bytes").
		Prop("lines", "integer", "read: number of lines for head/tail").
		Prop("from_line", "integer", "read lines: first line (1-based)").
		Prop("to_line", "integer", "read lines: last line (1-based)").
		Prop("offset", "integer", "read bytes: starting offset").
		Prop("length", "integer", "read bytes: number of bytes").
		Prop("max_bytes", "integer", "read: maximum bytes to return").
		Prop("expected_sha256", "string", "edit/structured_edit: require the current content to hash to this value").
		Prop("operations", "array", "edit: operations (type, find, replace, regex, all, expected_matches, line, count, text, patch, content)").
		Prop("value", "any", "structured_edit: new value for the path").
		Prop("delete", "boolean", "structured_edit: remove the key at path").
		Prop("format", "string", "structured_edit: json, yaml, toml, ini, properties, env or xml (detected from the file name when omitted)").
		Prop("key_path", "string", "structured_edit: dotted key path inside the document (defaults to path)").
		Prop("backup", "boolean", "keep a previous version; on by default for edits").
		Prop("include_changes", "boolean", "edit/structured_edit: include structured before/after changes").
		Prop("content", "string", "edit with overwrite: full new file content").
		Prop("overwrite", "boolean", "edit: write the whole file; move: replace an existing destination").
		Prop("version", "string", "history/restore: version id returned by history").
		Prop("all", "boolean", "mkdir: create missing parents").
		Prop("file_mode", "string", "mkdir: octal mode, e.g. 0755").
		Prop("approval_id", "string", "approval id returned by a previous approval_required error").
		Require("action", "path").
		Build()
	props := schema["properties"].(map[string]any)
	props["operations"] = map[string]any{"type": "array", "description": "edit operations", "items": map[string]any{"type": "object"}}
	delete(props, "value")
	props["value"] = map[string]any{"description": "structured_edit: new value for the path"}
	c[ToolFile] = toolDef{
		name:    ToolFile,
		desc:    "Manage local and remote files: list, stat, read, search, guarded edit, structured config edit, delete, mkdir, move, history and restore.",
		schema:  schema,
		handler: (*Server).toolFile,
	}
}

type fileToolArgs struct {
	Session        string                `json:"session"`
	Action         string                `json:"action"`
	Host           string                `json:"host"`
	Pod            string                `json:"pod"`
	Namespace      string                `json:"namespace"`
	Context        string                `json:"context"`
	Kubeconfig     string                `json:"kubeconfig"`
	Container      string                `json:"container"`
	Runtime        string                `json:"runtime"`
	User           string                `json:"user"`
	Port           int                   `json:"port"`
	Path           string                `json:"path"`
	ToPath         string                `json:"to_path"`
	Recursive      bool                  `json:"recursive"`
	MaxDepth       int                   `json:"max_depth"`
	Limit          int                   `json:"limit"`
	Offset         int                   `json:"offset"`
	IncludeHidden  bool                  `json:"include_hidden"`
	Pattern        string                `json:"pattern"`
	Regex          bool                  `json:"regex"`
	IgnoreCase     bool                  `json:"ignore_case"`
	MaxResults     int                   `json:"max_results"`
	Include        []string              `json:"include"`
	Exclude        []string              `json:"exclude"`
	Mode           string                `json:"mode"`
	Lines          int                   `json:"lines"`
	FromLine       int                   `json:"from_line"`
	ToLine         int                   `json:"to_line"`
	Length         int64                 `json:"length"`
	MaxBytes       int64                 `json:"max_bytes"`
	ExpectedSHA256 string                `json:"expected_sha256"`
	Operations     []files.EditOperation `json:"operations"`
	Value          json.RawMessage       `json:"value"`
	Delete         bool                  `json:"delete"`
	Format         string                `json:"format"`
	KeyPath        string                `json:"key_path"`
	Backup         *bool                 `json:"backup"`
	IncludeChanges bool                  `json:"include_changes"`
	Content        string                `json:"content"`
	Overwrite      bool                  `json:"overwrite"`
	Version        string                `json:"version"`
	All            bool                  `json:"all"`
	FileMode       string                `json:"file_mode"`
	ApprovalID     string                `json:"approval_id"`
}

func validSessionTarget(t wire.FileTarget, allowUser bool) bool {
	return t.Session != "" && strings.TrimSpace(t.Session) == t.Session && strings.TrimSpace(t.Host) != "" && t.Host != "local" && t.Host != "localhost" && t.Port == 0 && (allowUser || t.User == "") && t.Container == "" && t.Pod == ""
}

func (s *Server) toolFile(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in fileToolArgs
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolFile, err)
	}
	target := wire.FileTarget{
		Host: in.Host, User: in.User, Port: in.Port, Path: in.Path, Session: in.Session,
		Pod: in.Pod, Namespace: in.Namespace, Context: in.Context, Kubeconfig: in.Kubeconfig,
		Container: in.Container, Runtime: in.Runtime,
	}
	if _, ok := args["session"]; ok {
		switch in.Action {
		case "read", "list", "stat", "search", "edit", "structured_edit":
			if !validSessionTarget(target, in.Action == "read" || in.Action == "edit" || in.Action == "structured_edit") {
				return nil, nil, errcode.New(errcode.CodeInvalidArgument, "invalid session file target")
			}
		default:
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "session unavailable for this file action")
		}
	}
	// "offset" is shared by list (int) and read (int64); decode it separately
	// when reading bytes.
	var byteOffset int64
	if in.Action == "read" {
		if raw, ok := args["offset"]; ok {
			if err := json.Unmarshal(raw, &byteOffset); err != nil {
				return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolFile, err)
			}
		}
	}
	if strings.TrimSpace(in.Path) == "" {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "path is required")
	}
	backup := in.Action == "edit" || in.Action == "structured_edit"
	if in.Backup != nil {
		backup = *in.Backup
	}
	switch in.Action {
	case "list":
		return toolResult(s.backend.FileList(ctx, wire.FileListRequest{
			Target: target, Recursive: in.Recursive, MaxDepth: in.MaxDepth, Limit: in.Limit,
			Offset: in.Offset, IncludeHidden: in.IncludeHidden, ApprovalID: in.ApprovalID,
		}))
	case "stat":
		return toolResult(s.backend.FileStat(ctx, wire.FileStatRequest{Target: target}))
	case "read":
		return toolResult(s.backend.FileRead(ctx, wire.FilePreviewRequest{ApprovalID: in.ApprovalID,
			Target: target, Mode: in.Mode, Lines: in.Lines, FromLine: in.FromLine, ToLine: in.ToLine,
			Offset: byteOffset, Length: in.Length, MaxBytes: in.MaxBytes,
		}))
	case "search":
		if strings.TrimSpace(in.Pattern) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "pattern is required")
		}
		return toolResult(s.backend.FileSearch(ctx, wire.FileSearchRequest{
			Target: target, Pattern: in.Pattern, Regex: in.Regex, IgnoreCase: in.IgnoreCase,
			MaxDepth: in.MaxDepth, MaxResults: in.MaxResults, Include: in.Include, Exclude: in.Exclude,
			IncludeHidden: in.IncludeHidden, ApprovalID: in.ApprovalID,
		}))
	case "edit":
		if len(in.Operations) == 0 && !in.Overwrite {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "edit requires operations or overwrite with content")
		}
		return toolResult(s.backend.FileEdit(ctx, wire.FileEditRequest{
			Target: target, Operations: in.Operations, ExpectedSHA256: in.ExpectedSHA256,
			Overwrite: in.Overwrite, Content: []byte(in.Content), Backup: backup,
			IncludeChanges: in.IncludeChanges, ApprovalID: in.ApprovalID,
		}))
	case "structured_edit":
		if len(in.Value) == 0 && !in.Delete {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "structured_edit requires value or delete")
		}
		var value any
		if len(in.Value) > 0 {
			if err := json.Unmarshal(in.Value, &value); err != nil {
				return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, "value", err)
			}
		}
		keyPath := in.KeyPath
		if keyPath == "" {
			keyPath = in.Path
		}
		return toolResult(s.backend.FileStructuredEdit(ctx, wire.FileStructuredEditRequest{
			Target: target, Path: keyPath, Value: value, Delete: in.Delete, Format: in.Format,
			ExpectedSHA256: in.ExpectedSHA256, Backup: backup, IncludeChanges: in.IncludeChanges, ApprovalID: in.ApprovalID,
		}))
	case "delete":
		if err := s.backend.FileDelete(ctx, wire.FileDeleteRequest{Target: target, Recursive: in.Recursive, ApprovalID: in.ApprovalID}); err != nil {
			return nil, nil, err
		}
		return map[string]any{"deleted": in.Path}, nil, nil
	case "mkdir":
		if err := s.backend.FileMkdir(ctx, wire.FileMkdirRequest{Target: target, All: in.All, Mode: in.FileMode, ApprovalID: in.ApprovalID}); err != nil {
			return nil, nil, err
		}
		return map[string]any{"created": in.Path}, nil, nil
	case "move":
		if strings.TrimSpace(in.ToPath) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "to_path is required for move")
		}
		dest := wire.FileTarget{
			Host: in.Host, User: in.User, Port: in.Port, Path: in.ToPath,
			Pod: in.Pod, Namespace: in.Namespace, Context: in.Context, Kubeconfig: in.Kubeconfig,
			Container: in.Container, Runtime: in.Runtime,
		}
		if err := s.backend.FileMove(ctx, wire.FileMoveRequest{From: target, To: dest, Overwrite: in.Overwrite, ApprovalID: in.ApprovalID}); err != nil {
			return nil, nil, err
		}
		return map[string]any{"moved": in.ToPath}, nil, nil
	case "history":
		versions, err := s.backend.FileHistory(ctx, wire.FileHistoryRequest{Target: target, Version: in.Version})
		if err != nil {
			return nil, nil, err
		}
		return map[string]any{"versions": versions}, nil, nil
	case "restore":
		if strings.TrimSpace(in.Version) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "version is required for restore")
		}
		return toolResult(s.backend.FileRestore(ctx, wire.FileRestoreRequest{Target: target, Version: in.Version, ApprovalID: in.ApprovalID}))
	default:
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "action must be list, stat, read, search, edit, structured_edit, delete, mkdir, move, history or restore")
	}
}

func toolResult(res any, err error) (any, map[string]any, error) {
	if err != nil {
		return nil, nil, err
	}
	return res, nil, nil
}
