package app

import (
	"context"
	"strings"

	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/session"
)

// openLayerSession opens a bounded filesystem view of the verified top
// su/sudo layer for a session target that names its user. The original SSH
// login identity is never used for the transfer, and the target user must
// match the layer that was actually verified on this session.
func (f *Files) openLayerSession(ctx context.Context, client policy.ClientInfo, t Target, action, op, approvalID string, fn func(files.FS, string) error) error {
	if t.local() || t.Port != 0 || t.Container != "" || t.Pod != "" || strings.TrimSpace(t.Path) == "" || strings.TrimSpace(t.User) == "" {
		return errcode.New(errcode.CodeInvalidArgument, "a switched-layer session target requires a host, session, user and path")
	}
	if op != "transfer-source" && op != "transfer-destination" {
		return errcode.New(errcode.CodeCapabilityUnavailable, "switched-layer session operation unavailable")
	}
	hosts := f.a.Hosts()
	if hosts == nil {
		return errcode.New(errcode.CodeUnavailable, "services not ready")
	}
	target, err := hosts.Resolve(t.Host, host.Call{})
	if err != nil || target.Temporary || target.Name != t.Host {
		return errcode.ErrPermissionDenied
	}
	s, err := f.a.Sessions().Get(session.ID(t.Session))
	if err != nil {
		return err
	}
	pin, err := s.PinLoginLease(client)
	if err != nil {
		return err
	}
	layers := s.Layers()
	if len(layers) < 2 {
		return errcode.ErrPermissionDenied
	}
	top := layers[len(layers)-1]
	if !top.IdentityKnown || top.User != t.User || (top.Kind != "su" && top.Kind != "sudo") {
		return errcode.ErrPermissionDenied
	}
	settings := f.settings()
	if err := files.CheckProbePath(t.Path, settings.RemoteRoots); err != nil {
		return classifyFileError(err)
	}
	privilege := policy.Privilege(top.Kind)
	if top.User == "root" {
		privilege = policy.PrivilegeRoot
	}
	req := policy.Request{
		Action: action, Client: client,
		Host:      policy.HostInfo{Name: target.Name, Address: target.Address, Groups: target.Groups},
		Resource:  t.Path,
		Identity:  t.User,
		Privilege: privilege,
	}
	detail := map[string]string{
		"session": t.Session, "host": t.Host, "user": t.User, "layer": top.Kind,
		"operation": op, "path": t.Path,
	}
	if _, err := f.a.Authorize(ctx, req, Subject{Action: action, Target: t.Path, User: t.User, Detail: detail}, AuthorizeOptions{ApprovalID: approvalID, Reason: op}); err != nil {
		return err
	}
	if err := pin(); err != nil {
		return err
	}
	return classifyFileError(fn(s.LayerFS(target, top, pin), target.Name))
}
