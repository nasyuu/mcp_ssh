package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

// containerRoutes registers the Phase 09 container/image/compose methods
// (Q98–Q107, Q140) under a single typed request envelope.
func (s *API) containerRoutes() {
	s.route("container.execute", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		var req wire.ContainerRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "invalid container request", err)
		}
		return s.containerExecute(ctx, who, req)
	})
}

func (s *API) containerExecute(ctx context.Context, who policy.ClientInfo, req wire.ContainerRequest) (*wire.ContainerResponse, error) {
	c := s.a.Containers()
	if c == nil {
		return nil, errcode.New(errcode.CodeUnavailable, "container services are not available")
	}
	// Transport selects the adapter. The default remains the CLI path used by
	// remote hosts; "native" is the independently authorised local engine API
	// (Q100, Q140) and never falls back to the CLI.
	switch transport := strings.TrimSpace(req.Transport); transport {
	case "", "cli":
	case "native":
		return s.containerNativeExecute(ctx, who, req)
	default:
		return nil, errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("unsupported container transport %q", transport))
	}
	action := strings.TrimSpace(req.Action)
	resp := &wire.ContainerResponse{}
	var err error
	switch action {
	case "probe":
		resp.Probe, err = c.Probe(ctx, who, req.Host)
	case "containers.list", "container.list":
		resp.Containers, err = c.ContainerList(ctx, who, req.Host, req.Runtime, req.All, req.ApprovalID)
	case "container.inspect":
		var info container.Inspect
		info, err = c.ContainerInspect(ctx, who, req.Host, req.Runtime, req.ID, req.ApprovalID)
		resp.Inspect = &info
	case "container.stats":
		var st container.Stats
		st, err = c.ContainerStats(ctx, who, req.Host, req.Runtime, req.ID, req.ApprovalID)
		resp.Stats = &st
	case "container.processes":
		var processes container.ProcessList
		processes, err = c.ContainerProcesses(ctx, who, req.Host, req.Runtime, req.ID, req.ApprovalID)
		resp.Processes = &processes
	case "container.samples":
		var series container.StatsSeries
		series, err = c.ContainerStatsSeries(ctx, who, req.Host, req.Runtime, req.ID, req.Count, req.IntervalMS, req.ApprovalID)
		resp.Samples = series.Samples
	case "mounts.lookup", "container.mounts":
		resp.Mounts, err = c.ContainerMounts(ctx, who, req.Host, req.Runtime, req.Source, req.All, req.ApprovalID)
	case "networks.list", "network.list":
		resp.Networks, err = c.Networks(ctx, who, req.Host, req.Runtime, req.ApprovalID)
	case "container.logs":
		resp.Logs, err = c.ContainerLogs(ctx, who, req.Host, req.Runtime, req.ID, req.Tail, req.Timestamps, req.ApprovalID)
	case "container.run":
		if req.Run == nil {
			return nil, errcode.New(errcode.CodeInvalidArgument, "container run requires a run specification")
		}
		resp.ID, err = c.ContainerRun(ctx, who, req.Host, req.Runtime, *req.Run, req.ApprovalID)
	case "container.create":
		if req.Run == nil {
			return nil, errcode.New(errcode.CodeInvalidArgument, "container create requires a run specification")
		}
		resp.ID, err = c.ContainerCreate(ctx, who, req.Host, req.Runtime, *req.Run, req.ApprovalID)
	case "container.start", "container.stop", "container.kill", "container.pause", "container.unpause", "container.restart", "container.rename", "container.remove":
		op := strings.TrimPrefix(action, "container.")
		err = c.ContainerAction(ctx, who, req.Host, req.Runtime, op, req.ID, req.Args, req.ApprovalID)
	case "container.exec":
		if len(req.Command) == 0 {
			return nil, errcode.New(errcode.CodeInvalidArgument, "container exec requires a command")
		}
		opt := container.ExecOptions{}
		if req.Exec != nil {
			opt = *req.Exec
		}
		var res container.ExecResult
		res, err = c.ContainerExec(ctx, who, req.Host, req.Runtime, req.ID, req.Command, opt, req.ApprovalID)
		resp.Exec = &res
	case "images.list", "image.list":
		resp.Images, err = c.Images(ctx, who, req.Host, req.Runtime, req.All, req.ApprovalID)
	case "image.inspect":
		var img container.ImageInspect
		img, err = c.ImageInspect(ctx, who, req.Host, req.Runtime, req.Ref, req.ApprovalID)
		resp.Image = &img
	case "image.history":
		resp.History, err = c.ImageHistory(ctx, who, req.Host, req.Runtime, req.Ref, req.ApprovalID)
	case "image.pull", "image.push", "image.tag", "image.remove":
		err = c.ImageAction(ctx, who, req.Host, req.Runtime, strings.TrimPrefix(action, "image."), req.Ref, req.Args, req.ApprovalID)
	case "image.save":
		resp.Saved, err = c.ImageSave(ctx, who, req.Host, req.Runtime, req.Ref, req.ApprovalID)
	case "image.load":
		resp.Loaded, err = c.ImageLoad(ctx, who, req.Host, req.Runtime, req.Path, req.ApprovalID)
	case "compose.list":
		resp.Projects, err = c.ComposeList(ctx, who, req.Host, req.Runtime, req.ApprovalID)
	case "compose.validate":
		if req.Compose == nil {
			return nil, errcode.New(errcode.CodeInvalidArgument, "compose validate requires a compose file")
		}
		err = c.ComposeValidate(ctx, who, req.Host, req.Runtime, *req.Compose, req.ApprovalID)
	case "compose.config":
		if req.Compose == nil {
			return nil, errcode.New(errcode.CodeInvalidArgument, "compose config requires a compose file")
		}
		var cfg container.ComposeConfig
		cfg, err = c.ComposeConfig(ctx, who, req.Host, req.Runtime, *req.Compose, req.ApprovalID)
		resp.Compose = &cfg
	case "compose.up", "compose.down", "compose.restart", "compose.stop":
		if req.Compose == nil {
			return nil, errcode.New(errcode.CodeInvalidArgument, "compose action requires a compose file")
		}
		err = c.ComposeAction(ctx, who, req.Host, req.Runtime, strings.TrimPrefix(action, "compose."), *req.Compose, req.Services, req.ApprovalID)
	case "compose.logs":
		if req.Compose == nil {
			return nil, errcode.New(errcode.CodeInvalidArgument, "compose logs requires a compose file")
		}
		resp.Logs, err = c.ComposeLogs(ctx, who, req.Host, req.Runtime, *req.Compose, req.Services, req.Tail, req.Timestamps, req.ApprovalID)
	case "container.shell.open":
		opt := container.ShellOptions{}
		if req.Shell != nil {
			opt = *req.Shell
		}
		if opt.Container == "" {
			opt.Container = req.ID
		}
		if strings.TrimSpace(opt.Container) == "" {
			return nil, errcode.New(errcode.CodeInvalidArgument, "container shell open requires a container id")
		}
		opt.Owner = who.Name
		var info container.ShellInfo
		info, err = c.OpenContainerShell(ctx, who, req.Host, req.Runtime, opt, req.ApprovalID)
		resp.Shell = &info
	case "container.shell.list", "container.shells":
		resp.Shells, err = c.ContainerShellList(ctx, who, req.ApprovalID)
	case "container.shell.info":
		var info container.ShellInfo
		info, err = c.ContainerShellInfo(ctx, who, req.ShellID, req.ApprovalID)
		resp.Shell = &info
	case "container.shell.input":
		err = c.ContainerShellInput(ctx, who, req.ShellID, req.Input, req.ApprovalID)
	case "container.shell.handover":
		err = c.ContainerShellHandover(ctx, who, req.ShellID, req.To, req.Force, req.ApprovalID)
	case "container.shell.release":
		err = c.ContainerShellRelease(ctx, who, req.ShellID, req.ApprovalID)
	case "container.shell.resize":
		err = c.ContainerShellResize(ctx, who, req.ShellID, req.Rows, req.Cols, req.ApprovalID)
	case "container.shell.close":
		err = c.ContainerShellClose(ctx, who, req.ShellID, req.ApprovalID)
	default:
		return nil, errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("unsupported container action %q", action))
	}
	if err != nil {
		return nil, err
	}
	return resp, nil
}
