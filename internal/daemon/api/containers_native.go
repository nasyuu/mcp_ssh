package api

import (
	"context"
	"fmt"
	"strings"

	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

// containerNativeExecute routes the local native engine API adapter (Q100,
// Q140). The adapter is only selected when the caller explicitly asks for
// transport "native"; it never rewrites an ordinary CLI request into a native
// one and supports only the local host.
func (s *API) containerNativeExecute(ctx context.Context, who policy.ClientInfo, req wire.ContainerRequest) (*wire.ContainerResponse, error) {
	c := s.a.Containers()
	action := strings.TrimSpace(req.Action)
	resp := &wire.ContainerResponse{}
	var err error
	switch action {
	case "probe":
		resp.Probe, err = c.NativeProbe(ctx, who, req.Host)
	case "containers.list", "container.list":
		resp.Containers, err = c.NativeContainerList(ctx, who, req.Host, req.Runtime, req.All, req.ApprovalID)
	case "container.inspect":
		var info container.Inspect
		info, err = c.NativeContainerInspect(ctx, who, req.Host, req.Runtime, req.ID, req.ApprovalID)
		resp.Inspect = &info
	case "container.logs":
		resp.Logs, err = c.NativeContainerLogs(ctx, who, req.Host, req.Runtime, req.ID, req.Tail, req.Timestamps, req.ApprovalID)
	case "networks.list", "network.list":
		resp.Networks, err = c.NativeNetworks(ctx, who, req.Host, req.Runtime, req.ApprovalID)
	case "images.list", "image.list":
		resp.Images, err = c.NativeImages(ctx, who, req.Host, req.Runtime, req.All, req.ApprovalID)
	case "image.inspect":
		var img container.ImageInspect
		img, err = c.NativeImageInspect(ctx, who, req.Host, req.Runtime, req.Ref, req.ApprovalID)
		resp.Image = &img
	case "image.history":
		resp.History, err = c.NativeImageHistory(ctx, who, req.Host, req.Runtime, req.Ref, req.ApprovalID)
	case "container.run":
		if req.Run == nil {
			return nil, errcode.New(errcode.CodeInvalidArgument, "container run requires a run specification")
		}
		resp.ID, err = c.NativeContainerRun(ctx, who, req.Host, req.Runtime, *req.Run, req.ApprovalID)
	case "container.create":
		if req.Run == nil {
			return nil, errcode.New(errcode.CodeInvalidArgument, "container create requires a run specification")
		}
		resp.ID, err = c.NativeContainerCreate(ctx, who, req.Host, req.Runtime, *req.Run, req.ApprovalID)
	case "container.start", "container.stop", "container.kill", "container.pause", "container.unpause", "container.restart", "container.rename", "container.remove":
		op := strings.TrimPrefix(action, "container.")
		err = c.NativeContainerAction(ctx, who, req.Host, req.Runtime, op, req.ID, req.Args, req.ApprovalID)
	default:
		return nil, errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("unsupported native container action %q", action))
	}
	if err != nil {
		return nil, err
	}
	return resp, nil
}
