package app

import (
	"context"

	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/session"
)

func (f *Files) previewLayer(ctx context.Context, client policy.ClientInfo, req FilePreviewRequest, opt files.PreviewOptions) (*files.Preview, error) {
	t := req.Target
	if t.local() || t.Port != 0 || t.Container != "" || t.Pod != "" {
		return nil, errcode.ErrInvalidArgument
	}
	target, err := f.a.Hosts().Resolve(t.Host, host.Call{})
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
	privilege := policy.Privilege(top.Kind)
	if top.User == "root" {
		privilege = policy.PrivilegeRoot
	}
	settings := f.settings()
	if err := files.CheckProbePath(t.Path, settings.RemoteRoots); err != nil {
		return nil, classifyFileError(err)
	}
	pr := policy.Request{Action: policy.ActionFileRead, Host: policy.HostInfo{Name: t.Host, Address: target.Address, Groups: target.Groups}, Identity: t.User, Privilege: privilege, Client: client, Resource: t.Path}
	detail := map[string]string{"session": t.Session, "host": t.Host, "layer": top.Kind, "operation": "read"}
	if _, err := f.a.Authorize(ctx, pr, Subject{Action: pr.Action, Target: t.Path, User: t.User, Detail: detail}, AuthorizeOptions{ApprovalID: req.ApprovalID}); err != nil {
		return nil, err
	}
	if err := pin(); err != nil {
		return nil, err
	}
	data, err := s.ReadLayerFile(ctx, target, top, t.Path, min(settings.MaxReadBytes, 256<<10), pin)
	if err != nil {
		return nil, err
	}
	defer clear(data)
	pv, err := files.PreviewBytes(t.Path, data, opt)
	if err != nil {
		return nil, classifyFileError(err)
	}
	if !pv.Binary && f.a.Redactor() != nil {
		pv.Content = f.a.Redactor().Text(pv.Content)
	}
	if err := pin(); err != nil {
		return nil, err
	}
	return &pv, nil
}
