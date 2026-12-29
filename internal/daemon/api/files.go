package api

import (
	"context"
	"encoding/json"

	"mssh/internal/app"
	"mssh/internal/files"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

// fileRoutes registers the Phase 08 file management methods (Q76–Q88).
func (s *API) fileRoutes() {
	s.route("file.list", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.FileListRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.a.Files().List(ctx, who, app.FileListRequest{
			Target: fileTarget(p.Target), Recursive: p.Recursive, MaxDepth: p.MaxDepth,
			Limit: p.Limit, Offset: p.Offset, IncludeHidden: p.IncludeHidden, ApprovalID: p.ApprovalID,
		})
	})
	s.route("file.stat", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.FileStatRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.a.Files().Stat(ctx, who, app.FileHistoryRequest{Target: fileTarget(p.Target)})
	})
	s.route("file.read", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.FilePreviewRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.a.Files().Preview(ctx, who, app.FilePreviewRequest{ApprovalID: p.ApprovalID,
			Target: fileTarget(p.Target), Mode: p.Mode, Lines: p.Lines, FromLine: p.FromLine, ToLine: p.ToLine,
			Offset: p.Offset, Length: p.Length, MaxBytes: int(p.MaxBytes),
		})
	})
	s.route("file.edit", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.FileEditRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.a.Files().Edit(ctx, who, app.FileEditRequest{
			Target: fileTarget(p.Target), Operations: p.Operations, ExpectedSHA256: p.ExpectedSHA256,
			Overwrite: p.Overwrite, Content: p.Content, Backup: p.Backup, IncludeChanges: p.IncludeChanges, ApprovalID: p.ApprovalID,
		})
	})
	s.route("file.structured_edit", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.FileStructuredEditRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.a.Files().StructuredEdit(ctx, who, app.FileStructuredEditRequest{
			Target: func() app.Target { t := fileTarget(p.Target); t.Path = p.Path; return t }(),
			Value:  p.Value, Delete: p.Delete, Format: p.Format, ExpectedSHA256: p.ExpectedSHA256,
			Backup: p.Backup, IncludeChanges: p.IncludeChanges, ApprovalID: p.ApprovalID,
		})
	})
	s.route("file.delete", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.FileDeleteRequest](raw)
		if err != nil {
			return nil, err
		}
		return nil, s.a.Files().Delete(ctx, who, app.FileDeleteRequest{Target: fileTarget(p.Target), Recursive: p.Recursive, ApprovalID: p.ApprovalID})
	})
	s.route("file.mkdir", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.FileMkdirRequest](raw)
		if err != nil {
			return nil, err
		}
		return nil, s.a.Files().Mkdir(ctx, who, app.FileMkdirRequest{Target: fileTarget(p.Target), All: p.All, Mode: p.Mode, ApprovalID: p.ApprovalID})
	})
	s.route("file.move", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.FileMoveRequest](raw)
		if err != nil {
			return nil, err
		}
		return nil, s.a.Files().Move(ctx, who, app.FileMoveRequest{From: fileTarget(p.From), To: fileTarget(p.To), Overwrite: p.Overwrite, ApprovalID: p.ApprovalID})
	})
	s.route("file.search", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.FileSearchRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.a.Files().Search(ctx, who, app.FileSearchRequest{
			Target: fileTarget(p.Target), Pattern: p.Pattern, Regex: p.Regex, IgnoreCase: p.IgnoreCase,
			MaxDepth: p.MaxDepth, MaxResults: p.MaxResults, Include: p.Include, Exclude: p.Exclude,
			IncludeHidden: p.IncludeHidden, ApprovalID: p.ApprovalID,
		})
	})
	s.route("file.history", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.FileHistoryRequest](raw)
		if err != nil {
			return nil, err
		}
		versions, herr := s.a.Files().History(ctx, who, app.FileHistoryRequest{Target: fileTarget(p.Target), Version: p.Version})
		if herr != nil {
			return nil, herr
		}
		if versions == nil {
			versions = []files.HistoryVersion{}
		}
		return versions, nil
	})
	s.route("file.restore", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.FileRestoreRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.a.Files().Restore(ctx, who, app.FileRestoreRequest{Target: fileTarget(p.Target), Version: p.Version, ApprovalID: p.ApprovalID})
	})
}

func fileTarget(t wire.FileTarget) app.Target {
	return app.Target{
		Host: t.Host, User: t.User, Port: t.Port, Path: t.Path, Session: t.Session,
		Runtime: t.Runtime, Container: t.Container, Pod: t.Pod,
		Namespace: t.Namespace, Context: t.Context, Kubeconfig: t.Kubeconfig,
	}
}
