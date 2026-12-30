package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/session"
)

// layerPlanFS is an in-memory filesystem used to plan a switched-layer edit
// with the same validation, diff and conflict checks as a local SFTP edit.
// Nothing here touches the remote host until the approval is granted and the
// bounded layer write probe runs.
type layerPlanFS struct {
	entries map[string]layerPlanFile
}

type layerPlanFile struct {
	data []byte
	mode fs.FileMode
}

func newLayerPlanFS(p string, meta session.LayerFileMeta, original []byte) *layerPlanFS {
	m := &layerPlanFS{entries: map[string]layerPlanFile{}}
	if meta.Exists {
		m.entries[p] = layerPlanFile{data: append([]byte(nil), original...), mode: fs.FileMode(meta.Mode).Perm()}
	}
	return m
}

func (m *layerPlanFS) Stat(_ context.Context, p string, _ bool) (files.Entry, error) {
	f, ok := m.entries[p]
	if !ok {
		return files.Entry{}, os.ErrNotExist
	}
	return files.Entry{
		Name: path.Base(p), Path: p, Kind: files.KindFile, Size: int64(len(f.data)),
		Mode: fmt.Sprintf("%04o", f.mode.Perm()), ModeBits: f.mode.Perm(), ModTime: time.Now(),
	}, nil
}

func (m *layerPlanFS) ReadDir(_ context.Context, _ string) ([]files.Entry, error) {
	return nil, nil
}

func (m *layerPlanFS) OpenRead(_ context.Context, p string) (io.ReadCloser, error) {
	f, ok := m.entries[p]
	if !ok {
		return nil, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(f.data)), nil
}

func (m *layerPlanFS) Write(_ context.Context, p string, r io.Reader, opt files.WriteOptions) (int64, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	mode := opt.Mode.Perm()
	if f, ok := m.entries[p]; ok {
		if opt.Append {
			data = append(append([]byte(nil), f.data...), data...)
		}
		if mode == 0 {
			mode = f.mode
		}
	} else if mode == 0 {
		mode = 0o644
	}
	m.entries[p] = layerPlanFile{data: data, mode: mode}
	return int64(len(data)), nil
}

func (m *layerPlanFS) Mkdir(_ context.Context, _ string, _ bool, _ fs.FileMode) error { return nil }

func (m *layerPlanFS) Remove(_ context.Context, p string, _ bool) error {
	delete(m.entries, p)
	return nil
}

func (m *layerPlanFS) Rename(_ context.Context, oldPath, newPath string) error {
	f, ok := m.entries[oldPath]
	if !ok {
		return os.ErrNotExist
	}
	delete(m.entries, oldPath)
	m.entries[newPath] = f
	return nil
}

func (m *layerPlanFS) Symlink(_ context.Context, _, _ string) error {
	return files.ErrNotAuthorized
}

func (m *layerPlanFS) Readlink(_ context.Context, _ string) (string, error) {
	return "", files.ErrNotAuthorized
}

func (m *layerPlanFS) Chmod(_ context.Context, p string, mode fs.FileMode) error {
	f, ok := m.entries[p]
	if !ok {
		return os.ErrNotExist
	}
	f.mode = mode.Perm()
	m.entries[p] = f
	return nil
}

func (m *layerPlanFS) Chtimes(_ context.Context, _ string, _, _ time.Time) error { return nil }

func (m *layerPlanFS) RealPath(_ context.Context, p string) (string, error) { return p, nil }

func (m *layerPlanFS) Free(_ context.Context, _ string) (int64, error) { return -1, nil }

func (m *layerPlanFS) Close() error { return nil }

type layerPlanBinding struct {
	Session string `json:"session"`
	Host    string `json:"host"`
	User    string `json:"user"`
	Layer   string `json:"layer"`
	Op      string `json:"operation"`
	Path    string `json:"path"`
	Before  string `json:"before_sha256"`
	After   string `json:"after_sha256"`
	Mode    uint32 `json:"mode"`
	Create  bool   `json:"create"`
}

func (b layerPlanBinding) hash() string {
	raw, _ := json.Marshal(b)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// runLayerEdit plans and applies a bounded edit as the verified active layer
// user (Q90, Q96). The approval is bound to the target, user, operation and
// the original/final digests; file content never enters history, replay or
// audit output.
func (f *Files) runLayerEdit(ctx context.Context, client policy.ClientInfo, t Target, op string, approvalID string, backup bool, planFn func(context.Context, *layerPlanFS, string) (files.EditResult, error)) (*files.EditResult, error) {
	client = f.clientOf(ctx, client)
	if t.local() || t.Port != 0 || t.Container != "" || t.Pod != "" || strings.TrimSpace(t.Path) == "" || strings.TrimSpace(t.User) == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "a switched-layer edit requires a session, user and path")
	}
	hosts := f.a.Hosts()
	if hosts == nil {
		return nil, errcode.New(errcode.CodeUnavailable, "services not ready")
	}
	target, err := hosts.Resolve(t.Host, host.Call{})
	if err != nil || target.Temporary || target.Name != t.Host {
		return nil, errcode.ErrPermissionDenied
	}
	s, err := f.a.Sessions().Get(session.ID(t.Session))
	if err != nil {
		return nil, err
	}
	pin, err := s.PinLoginLease(client)
	if err != nil {
		return nil, err
	}
	layers := s.Layers()
	if len(layers) < 2 {
		return nil, errcode.ErrPermissionDenied
	}
	top := layers[len(layers)-1]
	if !top.IdentityKnown || top.User != t.User || (top.Kind != "su" && top.Kind != "sudo") {
		return nil, errcode.ErrPermissionDenied
	}
	settings := f.settings()
	if err := files.CheckProbePath(t.Path, settings.RemoteRoots); err != nil {
		return nil, classifyFileError(err)
	}
	limit := int64(session.MaxLayerEditBytes)
	if settings.MaxWriteBytes > 0 && settings.MaxWriteBytes < limit {
		limit = settings.MaxWriteBytes
	}
	meta, err := s.LayerFileMeta(ctx, target, top, t.Path, pin)
	if err != nil {
		return nil, err
	}
	var original []byte
	if meta.Exists {
		if meta.Size > limit {
			return nil, errcode.New(errcode.CodeInvalidArgument, "file exceeds switched-layer edit limit")
		}
		original, err = s.ReadLayerFile(ctx, target, top, t.Path, limit, pin)
		if err != nil {
			return nil, err
		}
		defer clear(original)
	}
	planFS := newLayerPlanFS(t.Path, meta, original)
	res, err := planFn(ctx, planFS, t.Path)
	if err != nil {
		return nil, classifyFileError(err)
	}
	final, ok := planFS.entries[t.Path]
	if !ok {
		return nil, errcode.New(errcode.CodeUnavailable, "edit produced no content")
	}
	if int64(len(final.data)) > limit {
		return nil, errcode.New(errcode.CodeInvalidArgument, "file exceeds switched-layer edit limit")
	}
	before := ""
	if meta.Exists {
		sum := sha256.Sum256(original)
		before = hex.EncodeToString(sum[:])
		if !strings.EqualFold(before, res.BeforeSHA256) {
			return nil, errcode.New(errcode.CodeFileConflict, "file changed during edit planning")
		}
	}
	sum := sha256.Sum256(final.data)
	after := hex.EncodeToString(sum[:])
	mode := uint32(final.mode.Perm())
	if mode == 0 || mode > 0o777 {
		mode = meta.Mode & 0o777
		if mode == 0 {
			mode = 0o644
		}
	}
	binding := layerPlanBinding{Session: t.Session, Host: target.Name, User: t.User, Layer: top.Kind, Op: op, Path: t.Path, Before: before, After: after, Mode: mode, Create: !meta.Exists}
	privilege := policy.Privilege(top.Kind)
	if top.User == "root" {
		privilege = policy.PrivilegeRoot
	}
	pr := policy.Request{Action: policy.ActionFileWrite, Host: policy.HostInfo{Name: target.Name, Address: target.Address, Groups: target.Groups}, Identity: t.User, Privilege: privilege, Client: client, Resource: t.Path}
	detail := map[string]string{
		"session": t.Session, "host": t.Host, "user": t.User, "layer": top.Kind,
		"operation": op, "path": t.Path, "before_sha256": before, "after_sha256": after,
	}
	if _, err := f.a.Authorize(ctx, pr, Subject{Action: pr.Action, Target: t.Path, User: t.User, Detail: detail}, AuthorizeOptions{ApprovalID: approvalID, PlanHash: binding.hash(), Reason: op}); err != nil {
		return nil, err
	}
	if err := pin(); err != nil {
		return nil, err
	}
	if backup && meta.Exists && f.history != nil {
		v, herr := f.historyFor(t).Save(t.Path, original, os.FileMode(meta.Mode), "")
		if herr != nil {
			return nil, errcode.Wrap(errcode.CodeUnavailable, "backup failed", herr)
		}
		res.BackupID = v.ID
	}
	err = s.WriteLayerFile(ctx, target, top, session.LayerWriteRequest{
		Path: t.Path, Create: !meta.Exists, Mode: mode, BeforeSHA256: before, AfterSHA256: after, Content: final.data,
	}, pin)
	if err != nil {
		return nil, classifyFileError(err)
	}
	res.Path = t.Path
	res.AfterSHA256 = after
	res.Bytes = int64(len(final.data))
	res.Created = !meta.Exists
	return &res, nil
}

// editLayer plans a switched-layer edit through the same guarded EditFile
// path used for SFTP edits, then applies it with a bounded layer write.
func (f *Files) editLayer(ctx context.Context, client policy.ClientInfo, req FileEditRequest) (*files.EditResult, error) {
	settings := f.settings()
	return f.runLayerEdit(ctx, client, req.Target, "edit", req.ApprovalID, req.Backup, func(ctx context.Context, planFS *layerPlanFS, p string) (files.EditResult, error) {
		var validate func([]byte) error
		limit := int64(session.MaxLayerEditBytes)
		if settings.MaxWriteBytes > 0 && settings.MaxWriteBytes < limit {
			limit = settings.MaxWriteBytes
		}
		validate = func(b []byte) error {
			if int64(len(b)) > limit {
				return errcode.New(errcode.CodeInvalidArgument, "switched-layer edit exceeds the write limit")
			}
			return nil
		}
		filesReq := files.EditRequest{
			ExpectedSHA256: req.ExpectedSHA256,
			Operations:     req.Operations,
			Overwrite:      req.Overwrite,
			Content:        req.Content,
			Validate:       validate,
			Backup:         false,
			IncludeChanges: req.IncludeChanges,
			MaxBytes:       limit,
		}
		if f.a.Redactor() != nil {
			filesReq.Redact = f.a.Redactor().Text
		}
		return files.EditFile(ctx, planFS, p, filesReq)
	})
}

// structuredEditLayer applies a structured edit as the verified active layer.
func (f *Files) structuredEditLayer(ctx context.Context, client policy.ClientInfo, req FileStructuredEditRequest) (*files.EditResult, error) {
	settings := f.settings()
	return f.runLayerEdit(ctx, client, req.Target, "structured_edit", req.ApprovalID, req.Backup, func(ctx context.Context, planFS *layerPlanFS, p string) (files.EditResult, error) {
		var redact func(string) string
		if f.a.Redactor() != nil {
			redact = f.a.Redactor().Text
		}
		limit := int64(session.MaxLayerEditBytes)
		if settings.MaxWriteBytes > 0 && settings.MaxWriteBytes < limit {
			limit = settings.MaxWriteBytes
		}
		keyPath := req.KeyPath
		if keyPath == "" {
			keyPath = strings.TrimPrefix(p, "/")
		}
		return files.StructuredEdit(ctx, planFS, p, files.StructuredEditRequest{
			Path: keyPath, Value: req.Value, Delete: req.Delete, Format: req.Format,
			EditRequest: files.EditRequest{
				ExpectedSHA256: req.ExpectedSHA256,
				IncludeChanges: true,
				Redact:         redact,
				MaxBytes:       limit,
			},
		})
	})
}

var _ = errors.Is
