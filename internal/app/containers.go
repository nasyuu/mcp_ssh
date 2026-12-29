package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"mssh/internal/connect"
	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/sshx"
)

// Containers is the Phase 09 facade for container runtime operations. Every
// call is authorised by policy (Q102, Q140), executed as an argument vector
// on the target host (remote CLI through the SSH connection, or a local
// process for host "local"), and redacted before results leave the process.
type Containers struct {
	a         *App
	mu        sync.Mutex
	detectors map[string]*container.Detector
	shellMu   sync.Mutex
	shells    map[string]*containerShell
}

func newContainers(a *App) *Containers {
	return &Containers{a: a, detectors: map[string]*container.Detector{}, shells: map[string]*containerShell{}}
}

// Containers returns the application's container facade.
func (a *App) Containers() *Containers { return a.containers }

func (c *Containers) clientOf(ctx context.Context, client policy.ClientInfo) policy.ClientInfo {
	if client.Name == "" {
		if ci, ok := ClientFromContext(ctx); ok {
			return ci
		}
	}
	return client
}

func localContainerHost(h string) bool {
	h = strings.TrimSpace(h)
	return h == "" || h == "local" || h == "localhost"
}

// authorize resolves the host and asks the policy engine for permission.
func (c *Containers) authorize(ctx context.Context, client policy.ClientInfo, action, hostName, resource string, detail map[string]string, approvalID string) (string, error) {
	client = c.clientOf(ctx, client)
	resolvedName := "local"
	var hi policy.HostInfo
	hi.Name = "local"
	if !localContainerHost(hostName) {
		hosts := c.a.Hosts()
		if hosts == nil {
			return "", errcode.New(errcode.CodeUnavailable, "services not ready")
		}
		res, err := hosts.Resolve(hostName, host.Call{})
		if err != nil {
			if errors.Is(err, host.ErrNotFound) {
				return "", errcode.Wrap(errcode.CodeHostNotFound, "host not found", err)
			}
			return "", errcode.Wrap(errcode.CodePermissionDenied, "host is not accessible", err)
		}
		resolvedName = res.Name
		hi = policy.HostInfo{Name: res.Name, Groups: res.Groups, Address: res.Address}
	}
	d := map[string]string{"host": resolvedName}
	for k, v := range detail {
		d[k] = v
	}
	_, err := c.a.Authorize(ctx, policy.Request{Action: action, Client: client, Host: hi, Resource: resource},
		Subject{Action: action, Target: resolvedName + ":" + resource, Detail: d},
		AuthorizeOptions{ApprovalID: approvalID, Reason: detail["reason"]})
	if err != nil {
		return "", err
	}
	return resolvedName, nil
}

// osRunner executes the CLI as a local process without a shell.
type osRunner struct{}

func (osRunner) Run(ctx context.Context, argv []string, stdin []byte) ([]byte, []byte, int, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if err == nil {
		return out.Bytes(), errOut.Bytes(), 0, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out.Bytes(), errOut.Bytes(), ee.ExitCode(), nil
	}
	return out.Bytes(), errOut.Bytes(), -1, err
}

// sshRunner runs the CLI on a remote host through an authenticated SSH
// connection. Arguments are quoted to reach the remote login shell safely.
type sshRunner struct{ conn *connect.Connection }

func (r sshRunner) Run(ctx context.Context, argv []string, stdin []byte) ([]byte, []byte, int, error) {
	var opts []sshx.ExecOption
	if len(stdin) > 0 {
		// WithInput writes the payload to the channel's stdin and closes it, so
		// the remote command observes EOF after the last byte.
		opts = append(opts, sshx.WithInput(stdin))
	}
	res, err := r.conn.Exec(ctx, container.Quote(argv), nil, opts...)
	if err != nil {
		return nil, nil, -1, err
	}
	exit := 0
	if res.ExitCode != nil {
		exit = *res.ExitCode
	} else if res.Signaled {
		exit = 128
	}
	return []byte(res.Stdout), []byte(res.Stderr), exit, nil
}

// runtime carries the resolved connection and detector for one operation.
type containerSession struct {
	client  *container.Client
	runner  container.Runner
	host    string
	runtime string
	release func()
}

// openRuntime authorises the action, dials the host and picks the runtime.
func (c *Containers) openRuntime(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, action, resource string, detail map[string]string, approvalID string) (*containerSession, error) {
	hostName, err := c.authorize(ctx, client, action, hostName, resource, detail, approvalID)
	if err != nil {
		return nil, err
	}
	var runner container.Runner
	release := func() {}
	if localContainerHost(hostName) {
		runner = osRunner{}
	} else {
		conn, derr := c.a.Connect().Dial(ctx, hostName, host.Call{}, c.clientOf(ctx, client))
		if derr != nil {
			return nil, derr
		}
		runner = sshRunner{conn: conn}
		release = func() { _ = conn.Release() }
	}
	if runtimeName != "" {
		valid := false
		for _, cand := range container.Candidates {
			if runtimeName == cand {
				valid = true
			}
		}
		if !valid {
			release()
			return nil, errcode.New(errcode.CodeInvalidArgument, "unsupported container runtime "+runtimeName)
		}
		return &containerSession{client: container.NewClient(runtimeName, runner), runner: runner, host: hostName, runtime: runtimeName, release: release}, nil
	}
	det := c.detector(hostName, runner)
	probes := det.Detect(ctx, hostName)
	for _, p := range probes {
		if p.Available {
			return &containerSession{client: container.NewClient(p.Runtime, runner), runner: runner, host: hostName, runtime: p.Runtime, release: release}, nil
		}
	}
	release()
	msg := "no supported container runtime found on " + hostName
	for _, p := range probes {
		if p.Error != "" {
			msg += "; " + p.Runtime + ": " + strings.TrimSpace(firstLine(p.Error))
		}
	}
	return nil, errcode.New(errcode.CodeCapabilityUnavailable, msg)
}

func (s *containerSession) Close() {
	if s != nil && s.release != nil {
		s.release()
	}
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func (c *Containers) detector(hostName string, runner container.Runner) *container.Detector {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d, ok := c.detectors[hostName]; ok {
		d.Runner = runner
		return d
	}
	d := container.NewDetector(runner)
	c.detectors[hostName] = d
	return d
}

// Probe reports available runtimes, versions, contexts and privileges on a
// host. Results are cached briefly per host (Q99).
func (c *Containers) Probe(ctx context.Context, client policy.ClientInfo, hostName string) ([]container.Probe, error) {
	h, err := c.authorize(ctx, client, policy.ActionContainerRead, hostName, "runtime", map[string]string{"operation": "probe"}, "")
	if err != nil {
		return nil, err
	}
	var runner container.Runner
	release := func() {}
	if localContainerHost(h) {
		runner = osRunner{}
	} else {
		conn, derr := c.a.Connect().Dial(ctx, h, host.Call{}, c.clientOf(ctx, client))
		if derr != nil {
			return nil, derr
		}
		runner = sshRunner{conn: conn}
		release = func() { _ = conn.Release() }
	}
	defer release()
	return c.detector(h, runner).Detect(ctx, h), nil
}

// ContainerList lists containers on a host.
func (c *Containers) ContainerList(ctx context.Context, client policy.ClientInfo, hostName, runtimeName string, all bool, approvalID string) ([]container.Summary, error) {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionContainerRead, "containers", map[string]string{"operation": "list"}, approvalID)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	list, err := s.client.ListContainers(ctx, all)
	if err != nil {
		return nil, classifyContainerError(err)
	}
	for i := range list {
		list[i].Host = s.host
		list[i].Labels = c.a.Redactor().Text(list[i].Labels)
		list[i].Command = c.a.Redactor().Text(list[i].Command)
	}
	return list, nil
}

// ContainerInspect returns the redacted snapshot of one container.
func (c *Containers) ContainerInspect(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, id string, approvalID string) (container.Inspect, error) {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionContainerRead, id, map[string]string{"operation": "inspect"}, approvalID)
	if err != nil {
		return container.Inspect{}, err
	}
	defer s.Close()
	info, err := s.client.InspectContainer(ctx, id)
	if err != nil {
		return container.Inspect{}, classifyContainerError(err)
	}
	info.Host = s.host
	info.Env = redactEnvList(info.Env)
	info.Labels = redactStringMap(info.Labels)
	for i := range info.Env {
		info.Env[i] = c.a.Redactor().Text(info.Env[i])
	}
	return info, nil
}

// ContainerStats samples resource usage for a container.
func (c *Containers) ContainerStats(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, id string, approvalID string) (container.Stats, error) {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionContainerRead, id, map[string]string{"operation": "stats"}, approvalID)
	if err != nil {
		return container.Stats{}, err
	}
	defer s.Close()
	st, err := s.client.ContainerStats(ctx, id)
	if err != nil {
		return container.Stats{}, classifyContainerError(err)
	}
	return st, nil
}

// ContainerProcesses returns the process snapshot of a container through the
// target runtime. Command lines are redacted before leaving the process.
func (c *Containers) ContainerProcesses(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, id string, approvalID string) (container.ProcessList, error) {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionContainerRead, id, map[string]string{"operation": "processes"}, approvalID)
	if err != nil {
		return container.ProcessList{}, err
	}
	defer s.Close()
	pl, err := s.client.Processes(ctx, id)
	if err != nil {
		return container.ProcessList{}, classifyContainerError(err)
	}
	for i := range pl.Processes {
		pl.Processes[i].Args = c.a.Redactor().Text(pl.Processes[i].Args)
	}
	return pl, nil
}

// ContainerMounts finds containers using source as a host path, volume name
// or in-container destination (Q105). Container labels are redacted.
func (c *Containers) ContainerMounts(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, source string, all bool, approvalID string) ([]container.MountUse, error) {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionContainerRead, source, map[string]string{"operation": "mounts.lookup"}, approvalID)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	uses, err := s.client.MountLookup(ctx, source, all)
	if err != nil {
		return nil, classifyContainerError(err)
	}
	for i := range uses {
		uses[i].Mount.Source = c.a.Redactor().Text(uses[i].Mount.Source)
		uses[i].Mount.Destination = c.a.Redactor().Text(uses[i].Mount.Destination)
		uses[i].Mount.Name = c.a.Redactor().Text(uses[i].Mount.Name)
	}
	return uses, nil
}

// Networks lists the networks of the target container runtime (Q105).
func (c *Containers) Networks(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, approvalID string) ([]container.NetworkInfo, error) {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionContainerRead, "networks", map[string]string{"operation": "networks.list"}, approvalID)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	networks, err := s.client.Networks(ctx)
	if err != nil {
		return nil, classifyContainerError(err)
	}
	for i := range networks {
		networks[i].Labels = c.a.Redactor().Text(networks[i].Labels)
	}
	return networks, nil
}

// ContainerStatsSeries samples resource usage count times, waiting
// intervalMS milliseconds between samples. Counts are bounded by
// container.MaxStatsSamples.
func (c *Containers) ContainerStatsSeries(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, id string, count, intervalMS int, approvalID string) (container.StatsSeries, error) {
	if count < 1 || count > container.MaxStatsSamples {
		return container.StatsSeries{}, errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("sample count must be between 1 and %d", container.MaxStatsSamples))
	}
	if intervalMS < 0 {
		return container.StatsSeries{}, errcode.New(errcode.CodeInvalidArgument, "sample interval must not be negative")
	}
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionContainerRead, id, map[string]string{"operation": "stats.samples", "count": fmt.Sprintf("%d", count)}, approvalID)
	if err != nil {
		return container.StatsSeries{}, err
	}
	defer s.Close()
	series, err := s.client.StatsSeries(ctx, id, count, time.Duration(intervalMS)*time.Millisecond)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return series, err
		}
		return series, classifyContainerError(err)
	}
	return series, nil
}

// ContainerLogs returns redacted container logs.
func (c *Containers) ContainerLogs(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, id string, tail int, timestamps bool, approvalID string) (string, error) {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionLogRead, id, map[string]string{"operation": "logs"}, approvalID)
	if err != nil {
		return "", err
	}
	defer s.Close()
	out, err := s.client.Logs(ctx, id, tail, timestamps)
	if err != nil {
		return "", classifyContainerError(err)
	}
	return c.a.Redactor().Text(out), nil
}

func (c *Containers) checkPrivileged(ctx context.Context, client policy.ClientInfo, hostName, resource string, req container.RunRequest, approvalID string) error {
	reason := ""
	if req.Privileged {
		reason = "privileged container"
	}
	for _, m := range req.Mounts {
		if container.SensitiveMount(m) {
			reason = "sensitive mount " + m.Target
			break
		}
	}
	if reason == "" && container.SensitiveEnv(req.Env) {
		reason = "secret-like environment variables"
	}
	if reason == "" {
		return nil
	}
	_, err := c.authorize(ctx, client, policy.ActionContainerPrivileged, hostName, resource,
		map[string]string{"reason": reason, "operation": "run"}, approvalID)
	if err != nil {
		return errcode.Wrap(errcode.CodePermissionDenied, "container requires container.privileged policy: "+reason, err)
	}
	return nil
}

// ContainerRun creates and starts a container.
func (c *Containers) ContainerRun(ctx context.Context, client policy.ClientInfo, hostName, runtimeName string, req container.RunRequest, approvalID string) (string, error) {
	if err := c.checkPrivileged(ctx, client, hostName, req.Name+":"+req.Image, req, approvalID); err != nil {
		return "", err
	}
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionContainerWrite, req.Name+":"+req.Image,
		map[string]string{"operation": "run", "image": req.Image}, approvalID)
	if err != nil {
		return "", err
	}
	defer s.Close()
	id, err := s.client.Run(ctx, req)
	if err != nil {
		return "", classifyContainerError(err)
	}
	return id, nil
}

// ContainerCreate creates a container without starting it.
func (c *Containers) ContainerCreate(ctx context.Context, client policy.ClientInfo, hostName, runtimeName string, req container.RunRequest, approvalID string) (string, error) {
	if err := c.checkPrivileged(ctx, client, hostName, req.Name+":"+req.Image, req, approvalID); err != nil {
		return "", err
	}
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionContainerWrite, req.Name+":"+req.Image,
		map[string]string{"operation": "create", "image": req.Image}, approvalID)
	if err != nil {
		return "", err
	}
	defer s.Close()
	id, err := s.client.Create(ctx, req)
	if err != nil {
		return "", classifyContainerError(err)
	}
	return id, nil
}

// ContainerAction performs a lifecycle operation by name (start, stop, kill,
// pause, unpause, restart, rename, remove).
func (c *Containers) ContainerAction(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, op, id string, args map[string]any, approvalID string) error {
	resource := id
	if op == "rename" {
		resource = id + "->" + toString(args["name"])
	}
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionContainerWrite, resource,
		map[string]string{"operation": op}, approvalID)
	if err != nil {
		return err
	}
	defer s.Close()
	var opErr error
	switch op {
	case "start":
		opErr = s.client.Start(ctx, id)
	case "stop":
		opErr = s.client.Stop(ctx, id, toInt(args["timeout"]))
	case "kill":
		opErr = s.client.Kill(ctx, id, toString(args["signal"]))
	case "pause":
		opErr = s.client.Pause(ctx, id)
	case "unpause":
		opErr = s.client.Unpause(ctx, id)
	case "restart":
		opErr = s.client.Restart(ctx, id, toInt(args["timeout"]))
	case "rename":
		opErr = s.client.Rename(ctx, id, toString(args["name"]))
	case "remove":
		opErr = s.client.Remove(ctx, id, toBool(args["force"]), toBool(args["volumes"]))
	default:
		return errcode.New(errcode.CodeInvalidArgument, "unsupported container action "+op)
	}
	return classifyContainerError(opErr)
}

// ContainerExec runs a non-interactive command inside a container.
func (c *Containers) ContainerExec(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, id string, cmd []string, opt container.ExecOptions, approvalID string) (container.ExecResult, error) {
	if len(cmd) == 0 {
		return container.ExecResult{}, errcode.New(errcode.CodeInvalidArgument, "container exec requires a command")
	}
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionContainerExec, id,
		map[string]string{"operation": "exec", "command": strings.Join(cmd, " ")}, approvalID)
	if err != nil {
		return container.ExecResult{}, err
	}
	defer s.Close()
	res, err := s.client.Exec(ctx, id, cmd, opt)
	if err != nil {
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			return container.ExecResult{}, errcode.Wrap(errcode.CodeCommandTimeout, "container command timed out", err)
		case errors.Is(ctx.Err(), context.Canceled):
			return container.ExecResult{}, errcode.Wrap(errcode.CodeUnavailable, "container command cancelled", err)
		}
		return container.ExecResult{}, classifyContainerError(err)
	}
	res.Stdout = c.a.Redactor().Text(res.Stdout)
	res.Stderr = c.a.Redactor().Text(res.Stderr)
	return res, nil
}

// Images lists images on a host.
func (c *Containers) Images(ctx context.Context, client policy.ClientInfo, hostName, runtimeName string, all bool, approvalID string) ([]container.Image, error) {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionImageRead, "images", map[string]string{"operation": "list"}, approvalID)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	list, err := s.client.Images(ctx, all)
	if err != nil {
		return nil, classifyContainerError(err)
	}
	return list, nil
}

// ImageInspect returns image metadata.
func (c *Containers) ImageInspect(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, ref string, approvalID string) (container.ImageInspect, error) {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionImageRead, ref, map[string]string{"operation": "inspect"}, approvalID)
	if err != nil {
		return container.ImageInspect{}, err
	}
	defer s.Close()
	img, err := s.client.InspectImage(ctx, ref)
	if err != nil {
		return container.ImageInspect{}, classifyContainerError(err)
	}
	img.Env = redactEnvList(img.Env)
	return img, nil
}

// ImageHistory returns image build history rows.
func (c *Containers) ImageHistory(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, ref string, approvalID string) ([]container.ImageHistoryEntry, error) {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionImageRead, ref, map[string]string{"operation": "history"}, approvalID)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	h, err := s.client.ImageHistory(ctx, ref)
	if err != nil {
		return nil, classifyContainerError(err)
	}
	return h, nil
}

// ImageAction performs pull, push, tag or remove.
func (c *Containers) ImageAction(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, op, ref string, args map[string]any, approvalID string) error {
	res := ref
	if op == "tag" {
		res = ref + "->" + toString(args["target"])
	}
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionImageWrite, res, map[string]string{"operation": op}, approvalID)
	if err != nil {
		return err
	}
	defer s.Close()
	var opErr error
	switch op {
	case "pull":
		opErr = s.client.PullImage(ctx, ref)
	case "push":
		opErr = s.client.PushImage(ctx, ref)
	case "tag":
		opErr = s.client.TagImage(ctx, ref, toString(args["target"]))
	case "remove":
		opErr = s.client.RemoveImage(ctx, ref, toBool(args["force"]))
	default:
		return errcode.New(errcode.CodeInvalidArgument, "unsupported image action "+op)
	}
	return classifyContainerError(opErr)
}

// ImageSave exports an image tar.
func (c *Containers) ImageSave(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, ref string, approvalID string) ([]byte, error) {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionImageWrite, ref, map[string]string{"operation": "save"}, approvalID)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	data, err := s.client.SaveImage(ctx, ref)
	if err != nil {
		return nil, classifyContainerError(err)
	}
	return data, nil
}

// ImageLoad imports an image archive located at path on the target host (or
// the local filesystem for host "local").
func (c *Containers) ImageLoad(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, path string, approvalID string) (string, error) {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionImageWrite, path, map[string]string{"operation": "load"}, approvalID)
	if err != nil {
		return "", err
	}
	defer s.Close()
	if localContainerHost(hostName) {
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return "", errcode.Wrap(errcode.CodeNotFound, "image archive not found", rerr)
		}
		out, lerr := s.client.LoadImageData(ctx, data)
		if lerr != nil {
			return "", classifyContainerError(lerr)
		}
		return c.a.Redactor().Text(out), nil
	}
	out, err := s.client.LoadImageFile(ctx, path)
	if err != nil {
		return "", classifyContainerError(err)
	}
	return c.a.Redactor().Text(out), nil
}

// ComposeList lists Compose projects.
func (c *Containers) ComposeList(ctx context.Context, client policy.ClientInfo, hostName, runtimeName string, approvalID string) ([]container.ComposeProject, error) {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionComposeRead, "projects", map[string]string{"operation": "list"}, approvalID)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	out, err := s.client.ComposeList(ctx)
	if err != nil {
		return nil, classifyContainerError(err)
	}
	return out, nil
}

// ComposeValidate checks a Compose file.
func (c *Containers) ComposeValidate(ctx context.Context, client policy.ClientInfo, hostName, runtimeName string, cf container.ComposeFile, approvalID string) error {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionComposeRead, cf.Project+":"+cf.File, map[string]string{"operation": "validate"}, approvalID)
	if err != nil {
		return err
	}
	defer s.Close()
	return classifyContainerError(s.client.ComposeValidate(ctx, cf))
}

// ComposeConfig parses the Compose configuration and dependencies.
func (c *Containers) ComposeConfig(ctx context.Context, client policy.ClientInfo, hostName, runtimeName string, cf container.ComposeFile, approvalID string) (container.ComposeConfig, error) {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionComposeRead, cf.Project+":"+cf.File, map[string]string{"operation": "config"}, approvalID)
	if err != nil {
		return container.ComposeConfig{}, err
	}
	defer s.Close()
	cfg, err := s.client.ComposeConfig(ctx, cf)
	if err != nil {
		return container.ComposeConfig{}, classifyContainerError(err)
	}
	return cfg, nil
}

// ComposeAction drives compose up/down/restart/stop.
func (c *Containers) ComposeAction(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, op string, cf container.ComposeFile, services []string, approvalID string) error {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionComposeWrite, cf.Project+":"+cf.File,
		map[string]string{"operation": op, "services": strings.Join(services, ",")}, approvalID)
	if err != nil {
		return err
	}
	defer s.Close()
	var opErr error
	switch op {
	case "up":
		opErr = s.client.ComposeUp(ctx, cf, services, false)
	case "down":
		opErr = s.client.ComposeDown(ctx, cf)
	case "restart":
		opErr = s.client.ComposeRestart(ctx, cf, services)
	case "stop":
		opErr = s.client.ComposeStop(ctx, cf, services)
	default:
		return errcode.New(errcode.CodeInvalidArgument, "unsupported compose action "+op)
	}
	return classifyContainerError(opErr)
}

// ComposeLogs returns the aggregated logs for services.
func (c *Containers) ComposeLogs(ctx context.Context, client policy.ClientInfo, hostName, runtimeName string, cf container.ComposeFile, services []string, tail int, timestamps bool, approvalID string) (string, error) {
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionComposeRead, cf.Project+":"+cf.File, map[string]string{"operation": "logs"}, approvalID)
	if err != nil {
		return "", err
	}
	defer s.Close()
	out, err := s.client.ComposeLogs(ctx, cf, services, tail, timestamps)
	if err != nil {
		return "", classifyContainerError(err)
	}
	return c.a.Redactor().Text(out), nil
}

func classifyContainerError(err error) error {
	if err == nil {
		return nil
	}
	if code := errcode.Code(err); code != "" {
		return err
	}
	var ce *container.CommandError
	if errors.As(err, &ce) {
		stderr := strings.ToLower(ce.Stderr)
		switch {
		case strings.Contains(stderr, "no such container"), strings.Contains(stderr, "no such image"), strings.Contains(stderr, "no such object"), strings.Contains(stderr, "not found"):
			return errcode.Wrap(errcode.CodeNotFound, "container object not found", err)
		case strings.Contains(stderr, "permission denied"), strings.Contains(stderr, "access denied"), strings.Contains(stderr, "unauthorized"):
			return errcode.Wrap(errcode.CodePermissionDenied, "container runtime permission denied", err)
		case strings.Contains(stderr, "cannot connect to the docker daemon"), strings.Contains(stderr, "is the docker daemon running"), strings.Contains(stderr, "connection refused"), strings.Contains(stderr, "process is not running"):
			return errcode.Wrap(errcode.CodeUnavailable, "container runtime is not available", err)
		}
		return errcode.Wrap(errcode.CodeInvalidArgument, ce.Error(), err)
	}
	return errcode.Wrap(errcode.CodeInternal, "container operation failed", err)
}

func redactEnvList(env []string) []string {
	out := make([]string, len(env))
	for i, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if ok && isSecretLikeKey(k) {
			out[i] = k + "=<redacted>"
		} else {
			out[i] = kv
		}
	}
	return out
}

func isSecretLikeKey(k string) bool {
	u := strings.ToUpper(k)
	for _, w := range []string{"SECRET", "PASSWORD", "PASSWD", "TOKEN", "PRIVATE_KEY", "API_KEY", "ACCESS_KEY", "CREDENTIAL"} {
		if strings.Contains(u, w) {
			return true
		}
	}
	return false
}

func redactStringMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		if isSecretLikeKey(k) {
			out[k] = "<redacted>"
		} else {
			out[k] = v
		}
	}
	return out
}

func toString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func toInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	}
	return 0
}

func toBool(v any) bool {
	b, _ := v.(bool)
	return b
}
