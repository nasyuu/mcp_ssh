package mcpserver

import (
	"context"
	"encoding/json"
	"strings"

	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/wire"
)

// ToolContainer is the container runtime/image/Compose tool (Phase 09).
const ToolContainer = "mssh_container"

// containerCatalog contributes the container tool to the catalog.
func containerCatalog(c map[string]toolDef) {
	schema := NewSchema("Container runtimes (Docker, Podman, nerdctl with Compose): probe runtimes, list/inspect/stats/sample/processes/logs/run/create/start/stop/restart/pause/unpause/kill/rename/remove containers, exec commands, manage images (list, inspect, history, pull, push, tag, remove, save, load) and Compose projects (list, validate, config, up, down, restart, stop, logs). "+
		"Policy actions container.read/write/exec/privileged, image.read/write and compose.read/write apply; privileged containers, sensitive mounts and secret-like environment variables need an explicit container.privileged grant.").
		Prop("action", "string", "probe, containers.list, container.inspect, mounts.lookup, networks.list, container.stats, container.samples, container.processes, container.logs, container.run, container.create, container.start, container.stop, container.kill, container.pause, container.unpause, container.restart, container.rename, container.remove, container.exec, images.list, image.inspect, image.history, image.pull, image.push, image.tag, image.remove, image.save, image.load, compose.list, compose.validate, compose.config, compose.up, compose.down, compose.restart, compose.stop, compose.logs",
			"probe", "containers.list", "container.inspect", "mounts.lookup", "networks.list", "container.stats", "container.samples", "container.processes", "container.logs", "container.run", "container.create", "container.start", "container.stop", "container.kill", "container.pause", "container.unpause", "container.restart", "container.rename", "container.remove", "container.exec", "images.list", "image.inspect", "image.history", "image.pull", "image.push", "image.tag", "image.remove", "image.save", "image.load", "compose.list", "compose.validate", "compose.config", "compose.up", "compose.down", "compose.restart", "compose.stop", "compose.logs").
		Prop("host", "string", "configured host name; omit or local for this machine").
		Prop("runtime", "string", "docker, podman or nerdctl; omit for auto-detection").
		Prop("all", "boolean", "containers.list/images.list: include stopped containers or untagged images").
		Prop("id", "string", "container id or name").
		Prop("ref", "string", "image reference (name:tag or digest)").
		Prop("path", "string", "image.load: archive path on the target host (local path for host local)").
		Prop("source", "string", "mounts.lookup: host path, volume name or container mount destination to search for").
		Prop("tail", "integer", "logs: number of trailing lines").
		Prop("timestamps", "boolean", "logs: show timestamps").
		Prop("count", "integer", "container.samples: number of resource samples (1-60)").
		Prop("interval_ms", "integer", "container.samples: delay in milliseconds between samples").
		Prop("name", "string", "container.run/create/rename: container name").
		Prop("image", "string", "container.run/create: image reference").
		Prop("command", "array", "container.run/create/exec: command and arguments").
		Prop("env", "array", "container.run/create: environment KEY=VALUE list").
		Prop("labels", "array", "container.run/create: KEY=VALUE labels").
		Prop("mounts", "array", "container.run/create: mounts (type, source, target, read_only)").
		Prop("ports", "array", "container.run/create: port bindings (host_ip, host_port, container_port, protocol)").
		Prop("user", "string", "run/create/exec: user or uid inside the container").
		Prop("work_dir", "string", "run/create/exec: working directory inside the container").
		Prop("network", "string", "run/create: network name").
		Prop("restart_policy", "string", "run/create: no, always, on-failure, unless-stopped").
		Prop("memory", "integer", "run/create: memory limit in bytes").
		Prop("nano_cpus", "integer", "run/create: CPU limit in nano CPUs").
		Prop("privileged", "boolean", "run/create: request a privileged container (needs container.privileged policy)").
		Prop("read_only_root", "boolean", "run/create: read-only root filesystem").
		Prop("tty", "boolean", "run/create/exec: allocate a TTY").
		Prop("interactive", "boolean", "run/create/exec: keep stdin open").
		Prop("auto_remove", "boolean", "run/create: remove the container when it exits").
		Prop("args", "object", "action-specific arguments (e.g. timeout, signal, target, force, volumes, exec stdin)").
		Prop("exec", "object", "container.exec options (user, work_dir, env, input_base64, tty, interactive)").
		Prop("compose", "object", "compose file location: project and file path on the target host").
		Prop("services", "array", "compose up/down/restart/stop/logs: service names").
		Prop("approval_id", "string", "approval id returned by a previous approval_required error").
		Require("action").Build()
	c[ToolContainer] = toolDef{
		name:    ToolContainer,
		desc:    "Manage containers, images and Compose projects on authorised hosts through the detected runtime.",
		schema:  schema,
		handler: (*Server).toolContainer,
	}
}

type containerToolArgs struct {
	Action        string                 `json:"action"`
	Host          string                 `json:"host"`
	Runtime       string                 `json:"runtime"`
	All           bool                   `json:"all"`
	ID            string                 `json:"id"`
	Ref           string                 `json:"ref"`
	Path          string                 `json:"path"`
	Source        string                 `json:"source"`
	Tail          int                    `json:"tail"`
	Timestamps    bool                   `json:"timestamps"`
	Count         int                    `json:"count"`
	IntervalMS    int                    `json:"interval_ms"`
	Name          string                 `json:"name"`
	Image         string                 `json:"image"`
	Command       []string               `json:"command"`
	Env           []string               `json:"env"`
	Labels        []string               `json:"labels"`
	Mounts        []container.MountSpec  `json:"mounts"`
	Ports         []container.PortSpec   `json:"ports"`
	User          string                 `json:"user"`
	WorkDir       string                 `json:"work_dir"`
	Network       string                 `json:"network"`
	RestartPolicy string                 `json:"restart_policy"`
	Memory        int64                  `json:"memory"`
	NanoCPUs      int64                  `json:"nano_cpus"`
	Privileged    bool                   `json:"privileged"`
	ReadOnlyRoot  bool                   `json:"read_only_root"`
	Tty           bool                   `json:"tty"`
	Interactive   bool                   `json:"interactive"`
	AutoRemove    bool                   `json:"auto_remove"`
	Args          map[string]any         `json:"args"`
	Exec          *container.ExecOptions `json:"exec"`
	Compose       *container.ComposeFile `json:"compose"`
	Services      []string               `json:"services"`
	ApprovalID    string                 `json:"approval_id"`
}

func (s *Server) toolContainer(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in containerToolArgs
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolContainer, err)
	}
	req := wire.ContainerRequest{
		Host: in.Host, Runtime: in.Runtime, Action: strings.TrimSpace(in.Action), All: in.All,
		ID: in.ID, Ref: in.Ref, Path: in.Path, Source: in.Source, Tail: in.Tail, Timestamps: in.Timestamps,
		Count: in.Count, IntervalMS: in.IntervalMS,
		Args: in.Args, Command: in.Command, Exec: in.Exec, Compose: in.Compose,
		Services: in.Services, ApprovalID: in.ApprovalID,
	}
	switch req.Action {
	case "container.run", "container.create":
		if strings.TrimSpace(in.Image) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "image is required")
		}
		req.Run = &container.RunRequest{
			Name: in.Name, Image: in.Image, Command: in.Command, Env: in.Env, Labels: in.Labels,
			Mounts: in.Mounts, Ports: in.Ports, User: in.User, WorkDir: in.WorkDir, Network: in.Network,
			RestartPolicy: in.RestartPolicy, Memory: in.Memory, NanoCPUs: in.NanoCPUs,
			Privileged: in.Privileged, ReadOnlyRoot: in.ReadOnlyRoot, Tty: in.Tty,
			Interactive: in.Interactive, AutoRemove: in.AutoRemove,
		}
	case "container.exec":
		if strings.TrimSpace(in.ID) == "" || len(in.Command) == 0 {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "container.exec requires id and command")
		}
	case "container.rename":
		if strings.TrimSpace(in.Name) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "container.rename requires name")
		}
		if req.Args == nil {
			req.Args = map[string]any{}
		}
		req.Args["name"] = in.Name
	case "image.tag":
		if in.Args == nil || in.Args["target"] == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "image.tag requires args.target")
		}
	}
	return toolResult(s.backend.ContainerExecute(ctx, req))
}
