package cli

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/wire"
)

func (e *env) containerCall(ctx context.Context, req wire.ContainerRequest) (*wire.ContainerResponse, error) {
	var res *wire.ContainerResponse
	err := e.withBackend(func(b wire.Backend) error {
		var err error
		res, err = b.ContainerExecute(ctx, req)
		return err
	})
	return res, err
}

func (e *env) newContainerCmd() *cobra.Command {
	c := &cobra.Command{Use: "container", Aliases: []string{"ctr"}, Short: "Container runtime operations (Docker, Podman, containerd)"}
	var host, runtime, transport, approval string
	bind := func(cmd *cobra.Command) {
		fs := cmd.Flags()
		fs.StringVar(&host, "host", "", "host (default local)")
		fs.StringVar(&runtime, "runtime", "", "runtime: docker, podman, nerdctl")
		fs.StringVar(&transport, "transport", "", "transport: cli (default) or native (local engine API)")
		fs.StringVar(&approval, "approval", "", "approval id")
	}
	run := func(cmd *cobra.Command, action string, fill func(*wire.ContainerRequest)) (*wire.ContainerResponse, error) {
		req := wire.ContainerRequest{Action: action, Host: host, Runtime: runtime, Transport: transport, ApprovalID: approval}
		if fill != nil {
			fill(&req)
		}
		return e.containerCall(cmd.Context(), req)
	}
	add := func(cmd *cobra.Command, fns ...func(*cobra.Command)) *cobra.Command {
		bind(cmd)
		for _, fn := range fns {
			fn(cmd)
		}
		c.AddCommand(cmd)
		return cmd
	}

	add(&cobra.Command{Use: "probe", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		res, err := run(cmd, "probe", nil)
		if err != nil {
			return err
		}
		return e.render(res.Probe)
	}})
	var allContainers bool
	list := add(&cobra.Command{Use: "list", Aliases: []string{"ls", "ps"}, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		res, err := run(cmd, "containers.list", func(r *wire.ContainerRequest) { r.All = allContainers })
		if err != nil {
			return err
		}
		return e.render(res.Containers)
	}}, func(c *cobra.Command) {
		c.Flags().BoolVarP(&allContainers, "all", "a", false, "include stopped containers")
	})
	_ = list
	add(&cobra.Command{Use: "inspect <id>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		res, err := run(cmd, "container.inspect", func(r *wire.ContainerRequest) { r.ID = args[0] })
		if err != nil {
			return err
		}
		return e.render(res.Inspect)
	}})
	var tail int
	var timestamps bool
	logs := add(&cobra.Command{Use: "logs <id>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		res, err := run(cmd, "container.logs", func(r *wire.ContainerRequest) { r.ID, r.Tail, r.Timestamps = args[0], tail, timestamps })
		if err != nil {
			return err
		}
		if isTextOutput(e.g.output) {
			_, _ = fmt.Fprint(e.stdout, res.Logs)
			return nil
		}
		return e.render(res)
	}}, func(c *cobra.Command) {
		c.Flags().IntVar(&tail, "tail", 0, "tail lines")
		c.Flags().BoolVar(&timestamps, "timestamps", false, "include timestamps")
	})
	_ = logs
	var samples, intervalMS int
	stats := add(&cobra.Command{Use: "stats <id>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if samples > 1 {
			res, err := run(cmd, "container.samples", func(r *wire.ContainerRequest) {
				r.ID, r.Count, r.IntervalMS = args[0], samples, intervalMS
			})
			if err != nil {
				return err
			}
			return e.render(res.Samples)
		}
		res, err := run(cmd, "container.stats", func(r *wire.ContainerRequest) { r.ID = args[0] })
		if err != nil {
			return err
		}
		return e.render(res.Stats)
	}}, func(c *cobra.Command) {
		c.Flags().IntVar(&samples, "samples", 1, "number of resource samples (container.samples when > 1)")
		c.Flags().IntVar(&intervalMS, "interval-ms", 1000, "milliseconds between samples")
	})
	_ = stats
	add(&cobra.Command{Use: "processes <id>", Aliases: []string{"top"}, Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		res, err := run(cmd, "container.processes", func(r *wire.ContainerRequest) { r.ID = args[0] })
		if err != nil {
			return err
		}
		return e.render(res.Processes)
	}})
	var allMounts bool
	add(&cobra.Command{Use: "mounts <source>", Args: cobra.ExactArgs(1), Short: "Find containers using a host path, volume name or destination", RunE: func(cmd *cobra.Command, args []string) error {
		res, err := run(cmd, "mounts.lookup", func(r *wire.ContainerRequest) { r.Source, r.All = args[0], allMounts })
		if err != nil {
			return err
		}
		return e.render(res.Mounts)
	}}, func(c *cobra.Command) {
		c.Flags().BoolVarP(&allMounts, "all", "a", false, "include stopped containers")
	})
	add(&cobra.Command{Use: "networks", Aliases: []string{"network"}, Args: cobra.NoArgs, Short: "List runtime networks", RunE: func(cmd *cobra.Command, _ []string) error {
		res, err := run(cmd, "networks.list", nil)
		if err != nil {
			return err
		}
		return e.render(res.Networks)
	}})
	for _, verb := range []string{"start", "stop", "kill", "pause", "unpause", "restart", "remove"} {
		v := verb
		add(&cobra.Command{Use: v + " <id>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			_, err := run(cmd, "container."+v, func(r *wire.ContainerRequest) { r.ID = args[0] })
			if err != nil {
				return err
			}
			return e.render(map[string]string{"id": args[0], "action": v})
		}})
	}
	var newName string
	add(&cobra.Command{Use: "rename <id> <new-name>", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		_, err := run(cmd, "container.rename", func(r *wire.ContainerRequest) {
			r.ID = args[0]
			r.Args = map[string]any{"name": args[1]}
		})
		if err != nil {
			return err
		}
		return e.render(map[string]string{"id": args[0], "name": args[1]})
	}}, func(c *cobra.Command) { c.Flags().StringVar(&newName, "name", "", "new name") })
	_ = newName

	var user, workdir string
	var envVars []string
	var execInputText, execInputBase64 string
	var execInputStdin bool
	exec := add(&cobra.Command{Use: "exec <id> -- <command...>", Args: cobra.MinimumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		envMap := map[string]string{}
		for _, kv := range envVars {
			if i := strings.Index(kv, "="); i > 0 {
				envMap[kv[:i]] = kv[i+1:]
			}
		}
		opt := &container.ExecOptions{User: user, WorkDir: workdir, Env: envMap}
		switch {
		case execInputBase64 != "":
			data, derr := base64.StdEncoding.DecodeString(execInputBase64)
			if derr != nil {
				return errcode.Wrap(errcode.CodeInvalidArgument, "base64 input is invalid", derr)
			}
			opt.Input = data
		case execInputStdin:
			data, rerr := io.ReadAll(cmd.InOrStdin())
			if rerr != nil {
				return errcode.Wrap(errcode.CodeInvalidArgument, "read standard input", rerr)
			}
			opt.Input = data
		case execInputText != "":
			opt.Input = []byte(execInputText)
		}
		res, err := run(cmd, "container.exec", func(r *wire.ContainerRequest) {
			r.ID, r.Command, r.Exec = args[0], args[1:], opt
		})
		if err != nil {
			return err
		}
		if isTextOutput(e.g.output) && res.Exec != nil {
			_, _ = fmt.Fprint(e.stdout, res.Exec.Stdout)
			_, _ = fmt.Fprint(e.stderr, res.Exec.Stderr)
			return nil
		}
		return e.render(res.Exec)
	}}, func(c *cobra.Command) {
		c.Flags().StringVar(&user, "user", "", "exec user")
		c.Flags().StringVar(&workdir, "workdir", "", "working directory")
		c.Flags().StringSliceVar(&envVars, "env", nil, "KEY=VALUE")
		c.Flags().StringVar(&execInputText, "text", "", "literal input sent to the command standard input")
		c.Flags().StringVar(&execInputBase64, "base64", "", "base64-encoded input sent to the command standard input")
		c.Flags().BoolVar(&execInputStdin, "stdin", false, "read command standard input from this client's standard input")
	})
	_ = exec

	runC := add(&cobra.Command{Use: "run [image] -- [command...]", Args: cobra.MinimumNArgs(1), Short: "Create and start a container", RunE: func(cmd *cobra.Command, args []string) error {
		spec, err := containerSpec(args, &containerRunFlags)
		if err != nil {
			return err
		}
		res, err := run(cmd, "container.run", func(r *wire.ContainerRequest) { r.Run = spec })
		if err != nil {
			return err
		}
		return e.render(res)
	}})
	bindContainerRunFlags(runC, &containerRunFlags)
	create := add(&cobra.Command{Use: "create [image] -- [command...]", Args: cobra.MinimumNArgs(1), Short: "Create a container without starting it", RunE: func(cmd *cobra.Command, args []string) error {
		spec, err := containerSpec(args, &containerRunFlags)
		if err != nil {
			return err
		}
		res, err := run(cmd, "container.create", func(r *wire.ContainerRequest) { r.Run = spec })
		if err != nil {
			return err
		}
		return e.render(res)
	}})
	bindContainerRunFlags(create, &containerRunFlags)
	_ = runC

	shellCmd := &cobra.Command{Use: "shell", Aliases: []string{"sh"}, Short: "Persistent container shells with ownership handover (Q103)"}
	bind(shellCmd)
	shellAdd := func(cmd *cobra.Command, fns ...func(*cobra.Command)) {
		bind(cmd)
		for _, fn := range fns {
			fn(cmd)
		}
		shellCmd.AddCommand(cmd)
	}
	var shellPath, shellUser, shellWorkdir string
	var shellEnvs []string
	var shellNoTTY bool
	var shellRows, shellCols int
	shellAdd(&cobra.Command{Use: "open <id>", Args: cobra.ExactArgs(1), Short: "Open a persistent shell inside a container", RunE: func(cmd *cobra.Command, args []string) error {
		envMap := map[string]string{}
		for _, kv := range shellEnvs {
			i := strings.Index(kv, "=")
			if i <= 0 {
				return errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("environment entry %q must be KEY=VALUE", kv))
			}
			envMap[kv[:i]] = kv[i+1:]
		}
		opt := &container.ShellOptions{
			Container: args[0], User: shellUser, WorkDir: shellWorkdir, Env: envMap,
			Shell: shellPath, Rows: shellRows, Cols: shellCols, NoTTY: shellNoTTY,
		}
		res, err := run(cmd, "container.shell.open", func(r *wire.ContainerRequest) { r.Shell = opt })
		if err != nil {
			return err
		}
		if isTextOutput(e.g.output) && res.Shell != nil {
			if res.Shell.Screen != "" {
				_, _ = fmt.Fprint(e.stdout, res.Shell.Screen)
				return nil
			}
		}
		return e.render(res.Shell)
	}}, func(c *cobra.Command) {
		c.Flags().StringVar(&shellPath, "shell", "", "shell executable (default /bin/sh)")
		c.Flags().StringVar(&shellUser, "user", "", "user or uid inside the container")
		c.Flags().StringVar(&shellWorkdir, "workdir", "", "working directory")
		c.Flags().StringSliceVar(&shellEnvs, "env", nil, "KEY=VALUE")
		c.Flags().BoolVar(&shellNoTTY, "no-tty", false, "do not allocate a TTY")
		c.Flags().IntVar(&shellRows, "rows", 0, "terminal rows")
		c.Flags().IntVar(&shellCols, "cols", 0, "terminal columns")
	})
	shellAdd(&cobra.Command{Use: "list", Aliases: []string{"ls"}, Args: cobra.NoArgs, Short: "List persistent container shells", RunE: func(cmd *cobra.Command, _ []string) error {
		res, err := run(cmd, "container.shell.list", nil)
		if err != nil {
			return err
		}
		return e.render(res.Shells)
	}})
	shellAdd(&cobra.Command{Use: "info <shell-id>", Args: cobra.ExactArgs(1), Short: "Show shell state and bounded screen", RunE: func(cmd *cobra.Command, args []string) error {
		res, err := run(cmd, "container.shell.info", func(r *wire.ContainerRequest) { r.ShellID = args[0] })
		if err != nil {
			return err
		}
		if isTextOutput(e.g.output) && res.Shell != nil {
			_, _ = fmt.Fprint(e.stdout, res.Shell.Screen)
			return nil
		}
		return e.render(res.Shell)
	}})
	var shellInputText, shellInputBase64 string
	var shellInputStdin bool
	shellAdd(&cobra.Command{Use: "input <shell-id>", Args: cobra.ExactArgs(1), Short: "Send terminal input as the current writer", RunE: func(cmd *cobra.Command, args []string) error {
		var data []byte
		var err error
		switch {
		case shellInputBase64 != "":
			data, err = base64.StdEncoding.DecodeString(shellInputBase64)
			if err != nil {
				return errcode.Wrap(errcode.CodeInvalidArgument, "base64 input is invalid", err)
			}
		case shellInputText != "" && !shellInputStdin:
			data = []byte(shellInputText)
		default:
			data, err = io.ReadAll(os.Stdin)
			if err != nil {
				return errcode.Wrap(errcode.CodeInvalidArgument, "read shell input", err)
			}
		}
		_, err = run(cmd, "container.shell.input", func(r *wire.ContainerRequest) {
			r.ShellID, r.Input = args[0], data
		})
		if err != nil {
			return err
		}
		return e.render(map[string]any{"id": args[0], "bytes": len(data)})
	}}, func(c *cobra.Command) {
		c.Flags().StringVar(&shellInputText, "text", "", "literal input (no automatic newline)")
		c.Flags().StringVar(&shellInputBase64, "base64", "", "base64-encoded input")
		c.Flags().BoolVar(&shellInputStdin, "stdin", false, "read input from standard input")
	})
	shellAdd(&cobra.Command{Use: "handover <shell-id> [to]", Args: cobra.RangeArgs(1, 2), Short: "Transfer shell write ownership", RunE: func(cmd *cobra.Command, args []string) error {
		to := ""
		if len(args) == 2 {
			to = args[1]
		}
		_, err := run(cmd, "container.shell.handover", func(r *wire.ContainerRequest) {
			r.ShellID, r.To, r.Force = args[0], to, shellForceHandover
		})
		if err != nil {
			return err
		}
		return e.render(map[string]any{"id": args[0], "to": to})
	}}, func(c *cobra.Command) {
		c.Flags().BoolVar(&shellForceHandover, "force", false, "force takeover (verified human only)")
	})
	shellAdd(&cobra.Command{Use: "release <shell-id>", Args: cobra.ExactArgs(1), Short: "Release write ownership without closing the shell", RunE: func(cmd *cobra.Command, args []string) error {
		_, err := run(cmd, "container.shell.release", func(r *wire.ContainerRequest) { r.ShellID = args[0] })
		if err != nil {
			return err
		}
		return e.render(map[string]any{"id": args[0], "released": true})
	}})
	shellAdd(&cobra.Command{Use: "resize <shell-id> <rows> <cols>", Args: cobra.ExactArgs(3), Short: "Resize the shell terminal", RunE: func(cmd *cobra.Command, args []string) error {
		rows, err := strconv.Atoi(args[1])
		if err != nil {
			return errcode.New(errcode.CodeInvalidArgument, "rows must be an integer")
		}
		cols, err := strconv.Atoi(args[2])
		if err != nil {
			return errcode.New(errcode.CodeInvalidArgument, "cols must be an integer")
		}
		_, err = run(cmd, "container.shell.resize", func(r *wire.ContainerRequest) {
			r.ShellID, r.Rows, r.Cols = args[0], rows, cols
		})
		if err != nil {
			return err
		}
		return e.render(map[string]any{"id": args[0], "rows": rows, "cols": cols})
	}})
	shellAdd(&cobra.Command{Use: "close <shell-id>", Args: cobra.ExactArgs(1), Short: "Terminate and remove a persistent shell", RunE: func(cmd *cobra.Command, args []string) error {
		_, err := run(cmd, "container.shell.close", func(r *wire.ContainerRequest) { r.ShellID = args[0] })
		if err != nil {
			return err
		}
		return e.render(map[string]any{"id": args[0], "closed": true})
	}})
	c.AddCommand(shellCmd)

	c.AddCommand(e.newImagesCmd(&host, &runtime, &transport, &approval))
	c.AddCommand(e.newComposeCmd(&host, &runtime, &transport, &approval))
	return c
}

var shellForceHandover bool

// containerRunFlags are shared by container run and create.
var containerRunFlags containerRunOptions

type containerRunOptions struct {
	name, user, workdir, network, hostname, restart, entrypoint string
	envs, labels, mounts, ports                                 []string
	memory                                                      int64
	privileged, readOnlyRoot, tty, interactive, autoRemove      bool
	detach                                                      bool
}

func bindContainerRunFlags(cmd *cobra.Command, o *containerRunOptions) {
	fs := cmd.Flags()
	fs.StringVar(&o.name, "name", "", "container name")
	fs.StringVar(&o.user, "user", "", "user")
	fs.StringVar(&o.workdir, "workdir", "", "working directory")
	fs.StringVar(&o.network, "network", "", "network")
	fs.StringVar(&o.hostname, "hostname", "", "hostname")
	fs.StringVar(&o.restart, "restart", "", "restart policy")
	fs.StringVar(&o.entrypoint, "entrypoint", "", "entrypoint override")
	fs.StringSliceVar(&o.envs, "env", nil, "KEY=VALUE")
	fs.StringSliceVar(&o.labels, "label", nil, "KEY=VALUE")
	fs.StringSliceVar(&o.mounts, "mount", nil, "source:target[:ro]")
	fs.StringSliceVar(&o.ports, "port", nil, "host:container[/proto]")
	fs.Int64Var(&o.memory, "memory", 0, "memory limit bytes")
	fs.BoolVar(&o.privileged, "privileged", false, "privileged container (requires policy approval)")
	fs.BoolVar(&o.readOnlyRoot, "read-only", false, "read-only root filesystem")
	fs.BoolVarP(&o.tty, "tty", "t", false, "allocate a TTY")
	fs.BoolVarP(&o.interactive, "interactive", "i", false, "keep stdin open")
	fs.BoolVar(&o.autoRemove, "rm", false, "remove when stopped")
	fs.BoolVarP(&o.detach, "detach", "d", true, "run detached")
}

func containerSpec(args []string, o *containerRunOptions) (*container.RunRequest, error) {
	if len(args) == 0 {
		return nil, errcode.New(errcode.CodeInvalidArgument, "an image is required")
	}
	req := &container.RunRequest{
		Image: args[0], Command: args[1:], Name: o.name, User: o.user, WorkDir: o.workdir,
		Network: o.network, Hostname: o.hostname, RestartPolicy: o.restart, Entrypoint: o.entrypoint,
		Env: o.envs, Labels: o.labels, Memory: o.memory, Privileged: o.privileged,
		ReadOnlyRoot: o.readOnlyRoot, Tty: o.tty, Interactive: o.interactive, AutoRemove: o.autoRemove,
	}
	detach := o.detach
	req.Detach = &detach
	for _, m := range o.mounts {
		parts := strings.SplitN(m, ":", 3)
		if len(parts) < 2 {
			return nil, errcode.New(errcode.CodeInvalidArgument, "invalid mount "+m+": expected source:target[:ro]")
		}
		ms := container.MountSpec{Source: parts[0], Target: parts[1]}
		if len(parts) == 3 && strings.Contains(parts[2], "ro") {
			ms.ReadOnly = true
		}
		req.Mounts = append(req.Mounts, ms)
	}
	for _, p := range o.ports {
		spec, err := parsePortSpec(p)
		if err != nil {
			return nil, err
		}
		req.Ports = append(req.Ports, spec)
	}
	return req, nil
}

func parsePortSpec(s string) (container.PortSpec, error) {
	spec := container.PortSpec{}
	if i := strings.Index(s, "/"); i >= 0 {
		spec.Protocol, s = s[i+1:], s[:i]
	}
	parts := strings.Split(s, ":")
	var err error
	switch len(parts) {
	case 1:
		spec.ContainerPort, err = strconv.Atoi(parts[0])
	case 2:
		spec.ContainerPort, err = strconv.Atoi(parts[1])
		if err == nil && parts[0] != "" {
			spec.HostPort, err = strconv.Atoi(parts[0])
		}
	case 3:
		spec.HostIP = parts[0]
		spec.HostPort, err = strconv.Atoi(parts[1])
		if err == nil {
			spec.ContainerPort, err = strconv.Atoi(parts[2])
		}
	default:
		err = errcode.New(errcode.CodeInvalidArgument, "invalid port mapping "+s)
	}
	if err != nil {
		return spec, errcode.New(errcode.CodeInvalidArgument, "invalid port mapping "+s)
	}
	return spec, nil
}

func (e *env) newImagesCmd(host, runtime, transport, approval *string) *cobra.Command {
	im := &cobra.Command{Use: "images", Aliases: []string{"image"}, Short: "Manage container images"}
	im.PersistentFlags().StringVar(host, "host", "", "host (default local)")
	im.PersistentFlags().StringVar(runtime, "runtime", "", "runtime: docker, podman, nerdctl")
	im.PersistentFlags().StringVar(transport, "transport", "", "transport: cli (default) or native (local engine API)")
	im.PersistentFlags().StringVar(approval, "approval", "", "approval id")
	call := func(ctx context.Context, action string, fill func(*wire.ContainerRequest)) (*wire.ContainerResponse, error) {
		req := wire.ContainerRequest{Action: action, Host: *host, Runtime: *runtime, Transport: *transport, ApprovalID: *approval}
		if fill != nil {
			fill(&req)
		}
		return e.containerCall(ctx, req)
	}
	var all bool
	list := &cobra.Command{Use: "list", Aliases: []string{"ls"}, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		res, err := call(cmd.Context(), "images.list", func(r *wire.ContainerRequest) { r.All = all })
		if err != nil {
			return err
		}
		return e.render(res.Images)
	}}
	list.Flags().BoolVarP(&all, "all", "a", false, "include intermediate images")
	im.AddCommand(list)
	im.AddCommand(&cobra.Command{Use: "inspect <ref>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		res, err := call(cmd.Context(), "image.inspect", func(r *wire.ContainerRequest) { r.Ref = args[0] })
		if err != nil {
			return err
		}
		return e.render(res.Image)
	}})
	im.AddCommand(&cobra.Command{Use: "history <ref>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		res, err := call(cmd.Context(), "image.history", func(r *wire.ContainerRequest) { r.Ref = args[0] })
		if err != nil {
			return err
		}
		return e.render(res.History)
	}})
	for _, verb := range []string{"pull", "push", "remove"} {
		v := verb
		im.AddCommand(&cobra.Command{Use: v + " <ref>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			_, err := call(cmd.Context(), "image."+v, func(r *wire.ContainerRequest) { r.Ref = args[0] })
			if err != nil {
				return err
			}
			return e.render(map[string]string{"ref": args[0], "action": v})
		}})
	}
	im.AddCommand(&cobra.Command{Use: "tag <ref> <new-ref>", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		_, err := call(cmd.Context(), "image.tag", func(r *wire.ContainerRequest) {
			r.Ref = args[0]
			r.Args = map[string]any{"target": args[1]}
		})
		if err != nil {
			return err
		}
		return e.render(map[string]string{"ref": args[0], "tag": args[1]})
	}})
	im.AddCommand(&cobra.Command{Use: "save <ref> -o <file>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		res, err := call(cmd.Context(), "image.save", func(r *wire.ContainerRequest) { r.Ref = args[0] })
		if err != nil {
			return err
		}
		return e.render(res.Saved)
	}})
	im.AddCommand(&cobra.Command{Use: "load <path>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		res, err := call(cmd.Context(), "image.load", func(r *wire.ContainerRequest) { r.Path = args[0] })
		if err != nil {
			return err
		}
		return e.render(res)
	}})
	return im
}

func (e *env) newComposeCmd(host, runtime, transport, approval *string) *cobra.Command {
	c := &cobra.Command{Use: "compose", Short: "Compose project operations"}
	c.PersistentFlags().StringVar(host, "host", "", "host (default local)")
	c.PersistentFlags().StringVar(runtime, "runtime", "", "runtime: docker, podman, nerdctl")
	c.PersistentFlags().StringVar(transport, "transport", "", "transport: cli (default) or native (local engine API)")
	c.PersistentFlags().StringVar(approval, "approval", "", "approval id")
	call := func(ctx context.Context, action string, fill func(*wire.ContainerRequest)) (*wire.ContainerResponse, error) {
		req := wire.ContainerRequest{Action: action, Host: *host, Runtime: *runtime, Transport: *transport, ApprovalID: *approval}
		if fill != nil {
			fill(&req)
		}
		return e.containerCall(ctx, req)
	}
	c.AddCommand(&cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		res, err := call(cmd.Context(), "compose.list", nil)
		if err != nil {
			return err
		}
		return e.render(res.Projects)
	}})
	fileCmd := func(action, use string, withLogs bool) *cobra.Command {
		var file, project string
		var services []string
		var tail int
		var timestamps bool
		cmd := &cobra.Command{Use: use, RunE: func(cmd *cobra.Command, args []string) error {
			if file == "" && len(args) > 0 {
				file = args[0]
			}
			cf := &container.ComposeFile{Project: project, File: file}
			res, err := call(cmd.Context(), action, func(r *wire.ContainerRequest) {
				r.Compose, r.Services, r.Tail, r.Timestamps = cf, services, tail, timestamps
			})
			if err != nil {
				return err
			}
			if isTextOutput(e.g.output) && res.Logs != "" {
				_, _ = fmt.Fprint(e.stdout, res.Logs)
				return nil
			}
			return e.render(res)
		}}
		cmd.Flags().StringVarP(&file, "file", "f", "", "compose file")
		cmd.Flags().StringVarP(&project, "project", "p", "", "compose project name")
		cmd.Flags().StringSliceVar(&services, "service", nil, "services")
		if withLogs {
			cmd.Flags().IntVar(&tail, "tail", 0, "tail lines")
			cmd.Flags().BoolVar(&timestamps, "timestamps", false, "include timestamps")
		}
		return cmd
	}
	c.AddCommand(fileCmd("compose.validate", "validate <file>", false))
	c.AddCommand(fileCmd("compose.config", "config <file>", false))
	c.AddCommand(fileCmd("compose.up", "up <file>", false))
	c.AddCommand(fileCmd("compose.down", "down <file>", false))
	c.AddCommand(fileCmd("compose.restart", "restart <file>", false))
	c.AddCommand(fileCmd("compose.stop", "stop <file>", false))
	c.AddCommand(fileCmd("compose.logs", "logs <file>", true))
	return c
}
