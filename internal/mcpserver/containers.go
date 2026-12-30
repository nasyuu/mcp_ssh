package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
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
		Prop("action", "string", "probe, containers.list, container.inspect, mounts.lookup, networks.list, container.stats, container.samples, container.processes, container.logs, container.run, container.create, container.start, container.stop, container.kill, container.pause, container.unpause, container.restart, container.rename, container.remove, container.exec, container.shell.open, container.shell.list, container.shell.info, container.shell.input, container.shell.handover, container.shell.release, container.shell.resize, container.shell.close, images.list, image.inspect, image.history, image.pull, image.push, image.tag, image.remove, image.save, image.load, compose.list, compose.validate, compose.config, compose.up, compose.down, compose.restart, compose.stop, compose.logs",
			"probe", "containers.list", "container.inspect", "mounts.lookup", "networks.list", "container.stats", "container.samples", "container.processes", "container.logs", "container.run", "container.create", "container.start", "container.stop", "container.kill", "container.pause", "container.unpause", "container.restart", "container.rename", "container.remove", "container.exec", "container.shell.open", "container.shell.list", "container.shell.info", "container.shell.input", "container.shell.handover", "container.shell.release", "container.shell.resize", "container.shell.close", "images.list", "image.inspect", "image.history", "image.pull", "image.push", "image.tag", "image.remove", "image.save", "image.load", "compose.list", "compose.validate", "compose.config", "compose.up", "compose.down", "compose.restart", "compose.stop", "compose.logs").
		Prop("host", "string", "configured host name; omit or local for this machine").
		Prop("runtime", "string", "docker, podman or nerdctl; omit for auto-detection").
		Prop("transport", "string", "cli (default) or native: the independently authorised local engine API (local host only)").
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
		ArrayOfObjects("mounts", "container.run/create: mounts (type, source, target, read_only)", map[string]any{
			"type":      map[string]any{"type": "string", "description": "bind or volume"},
			"source":    map[string]any{"type": "string", "description": "host path or volume name"},
			"target":    map[string]any{"type": "string", "description": "container destination path"},
			"read_only": map[string]any{"type": "boolean", "description": "mount read-only"},
		}, "source", "target").
		ArrayOfObjects("ports", "container.run/create: port bindings (host_ip, host_port, container_port, protocol)", map[string]any{
			"host_ip":        map[string]any{"type": "string", "description": "optional bind IP (default 127.0.0.1)"},
			"host_port":      map[string]any{"type": "integer", "description": "host port"},
			"container_port": map[string]any{"type": "integer", "description": "container port"},
			"protocol":       map[string]any{"type": "string", "description": "tcp or udp"},
		}, "container_port").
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
		Prop("shell", "string", "container.shell.open: shell executable (default /bin/sh)").
		Prop("no_tty", "boolean", "container.shell.open: do not allocate a TTY").
		Prop("rows", "integer", "container.shell.open/resize: terminal rows").
		Prop("cols", "integer", "container.shell.open/resize: terminal columns").
		Prop("shell_id", "string", "container.shell.info/input/handover/release/resize/close: persistent shell id").
		Prop("to", "string", "container.shell.handover: client name receiving write ownership").
		Prop("force", "boolean", "container.shell.handover: force takeover (verified human only)").
		Prop("input_base64", "string", "container.shell.input: base64-encoded terminal input").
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
	Transport     string                 `json:"transport"`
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
	Shell         string                 `json:"shell"`
	NoTTY         bool                   `json:"no_tty"`
	Rows          int                    `json:"rows"`
	Cols          int                    `json:"cols"`
	ShellID       string                 `json:"shell_id"`
	To            string                 `json:"to"`
	Force         bool                   `json:"force"`
	InputBase64   string                 `json:"input_base64"`
	ApprovalID    string                 `json:"approval_id"`
}

func (s *Server) toolContainer(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in containerToolArgs
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolContainer, err)
	}
	req := wire.ContainerRequest{
		Host: in.Host, Runtime: in.Runtime, Transport: strings.TrimSpace(in.Transport), Action: strings.TrimSpace(in.Action), All: in.All,
		ID: in.ID, Ref: in.Ref, Path: in.Path, Source: in.Source, Tail: in.Tail, Timestamps: in.Timestamps,
		Count: in.Count, IntervalMS: in.IntervalMS,
		Args: in.Args, Command: in.Command, Exec: in.Exec, Compose: in.Compose,
		Services: in.Services, ApprovalID: in.ApprovalID,
	}
	if !actionAllowed(ToolContainer, req.Action) {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "unknown container action "+in.Action)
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
	case "container.shell.open":
		if strings.TrimSpace(in.ID) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "container.shell.open requires id")
		}
		env, err := shellEnvMap(in.Env)
		if err != nil {
			return nil, nil, err
		}
		req.Shell = &container.ShellOptions{
			Container: in.ID, User: in.User, WorkDir: in.WorkDir, Env: env,
			Shell: in.Shell, Rows: in.Rows, Cols: in.Cols, NoTTY: in.NoTTY,
		}
	case "container.shell.info", "container.shell.input", "container.shell.handover", "container.shell.release", "container.shell.resize", "container.shell.close":
		if strings.TrimSpace(in.ShellID) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, req.Action+" requires shell_id")
		}
		req.ShellID = in.ShellID
		req.To = in.To
		req.Force = in.Force
		req.Rows = in.Rows
		req.Cols = in.Cols
		if req.Action == "container.shell.input" {
			data, err := base64.StdEncoding.DecodeString(in.InputBase64)
			if err != nil {
				return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, "input_base64 is not valid base64", err)
			}
			req.Input = data
		}
	case "container.shell.list":
		// No additional fields.
	}
	return toolResult(s.backend.ContainerExecute(ctx, req))
}

func shellEnvMap(list []string) (map[string]string, error) {
	out := make(map[string]string, len(list))
	for _, kv := range list {
		i := strings.Index(kv, "=")
		if i <= 0 {
			return nil, errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("environment entry %q must be KEY=VALUE", kv))
		}
		out[kv[:i]] = kv[i+1:]
	}
	return out, nil
}
