package container

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"mssh/internal/errcode"
)

// MountSpec describes a mount requested at container creation.
type MountSpec struct {
	Type        string `json:"type,omitempty"` // bind, volume, tmpfs
	Source      string `json:"source,omitempty"`
	Target      string `json:"target"`
	ReadOnly    bool   `json:"read_only,omitempty"`
	Propagation string `json:"propagation,omitempty"`
}

// PortSpec publishes a container port.
type PortSpec struct {
	HostIP        string `json:"host_ip,omitempty"`
	HostPort      int    `json:"host_port,omitempty"`
	ContainerPort int    `json:"container_port"`
	Protocol      string `json:"protocol,omitempty"`
}

// RunRequest creates and starts a detached container (Q102).
type RunRequest struct {
	Name          string      `json:"name,omitempty"`
	Image         string      `json:"image"`
	Command       []string    `json:"command,omitempty"`
	Entrypoint    string      `json:"entrypoint,omitempty"`
	Env           []string    `json:"env,omitempty"`    // K=V
	Labels        []string    `json:"labels,omitempty"` // K=V
	Mounts        []MountSpec `json:"mounts,omitempty"`
	Ports         []PortSpec  `json:"ports,omitempty"`
	User          string      `json:"user,omitempty"`
	WorkDir       string      `json:"working_dir,omitempty"`
	Network       string      `json:"network,omitempty"`
	Hostname      string      `json:"hostname,omitempty"`
	RestartPolicy string      `json:"restart_policy,omitempty"` // no, on-failure, always, unless-stopped
	Memory        int64       `json:"memory_bytes,omitempty"`
	NanoCPUs      int64       `json:"nano_cpus,omitempty"`
	Privileged    bool        `json:"privileged,omitempty"`
	ReadOnlyRoot  bool        `json:"readonly_rootfs,omitempty"`
	Tty           bool        `json:"tty,omitempty"`
	Interactive   bool        `json:"interactive,omitempty"`
	AutoRemove    bool        `json:"auto_remove,omitempty"`
	Detach        *bool       `json:"detach,omitempty"`
}

// SensitiveMount reports whether a mount exposes a host-sensitive location
// that requires the explicit container.privileged policy (Q140).
func SensitiveMount(m MountSpec) bool {
	dest := strings.TrimSpace(m.Target)
	if dest == "/" || dest == "/etc" || dest == "/proc" || dest == "/sys" || dest == "/dev" || dest == "/boot" || dest == "/root" {
		return true
	}
	if strings.HasPrefix(dest, "/etc/") || strings.HasPrefix(dest, "/proc/") || strings.HasPrefix(dest, "/sys/") {
		return true
	}
	if strings.HasSuffix(dest, ".sock") || strings.HasSuffix(m.Source, ".sock") {
		return true
	}
	if m.Type == "bind" && (m.Source == "/" || m.Source == "/etc" || strings.HasPrefix(m.Source, "/etc/")) {
		return true
	}
	return false
}

// SensitiveEnv reports whether any env key looks like a secret value.
func SensitiveEnv(env []string) bool {
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		u := strings.ToUpper(k)
		for _, w := range []string{"SECRET", "PASSWORD", "PASSWD", "TOKEN", "PRIVATE_KEY", "API_KEY", "ACCESS_KEY"} {
			if strings.Contains(u, w) {
				return true
			}
		}
	}
	return false
}

func validateRunRequest(req RunRequest) error {
	if strings.TrimSpace(req.Image) == "" {
		return errcode.New(errcode.CodeInvalidArgument, "image is required")
	}
	if req.Name != "" && strings.ContainsAny(req.Name, " \t\r\n/") {
		return errcode.New(errcode.CodeInvalidArgument, "invalid container name")
	}
	for _, p := range req.Ports {
		if p.ContainerPort < 1 || p.ContainerPort > 65535 {
			return errcode.New(errcode.CodeInvalidArgument, "container port out of range")
		}
		if p.HostPort < 0 || p.HostPort > 65535 {
			return errcode.New(errcode.CodeInvalidArgument, "host port out of range")
		}
		proto := strings.ToLower(p.Protocol)
		if proto != "" && proto != "tcp" && proto != "udp" && proto != "sctp" {
			return errcode.New(errcode.CodeInvalidArgument, "unsupported port protocol "+p.Protocol)
		}
	}
	switch strings.ToLower(req.RestartPolicy) {
	case "", "no", "on-failure", "always", "unless-stopped":
	default:
		return errcode.New(errcode.CodeInvalidArgument, "unsupported restart policy "+req.RestartPolicy)
	}
	if req.Memory < 0 || req.NanoCPUs < 0 {
		return errcode.New(errcode.CodeInvalidArgument, "resource limits must not be negative")
	}
	return nil
}

// RunArgs builds the argv used to create and start a detached container.
func (c *Client) RunArgs(req RunRequest) ([]string, error) {
	if err := validateRunRequest(req); err != nil {
		return nil, err
	}
	detach := req.Detach == nil || *req.Detach
	args := []string{"run"}
	if detach {
		args = append(args, "-d")
	} else {
		args = append(args, "--rm")
	}
	if req.Name != "" {
		args = append(args, "--name", req.Name)
	}
	if req.User != "" {
		args = append(args, "-u", req.User)
	}
	if req.WorkDir != "" {
		args = append(args, "-w", req.WorkDir)
	}
	if req.Hostname != "" {
		args = append(args, "--hostname", req.Hostname)
	}
	if req.Network != "" {
		args = append(args, "--network", req.Network)
	}
	if req.RestartPolicy != "" {
		args = append(args, "--restart", req.RestartPolicy)
	}
	if req.Memory > 0 {
		args = append(args, "--memory", strconv.FormatInt(req.Memory, 10))
	}
	if req.NanoCPUs > 0 {
		args = append(args, "--cpus", fmt.Sprintf("%.2f", float64(req.NanoCPUs)/1e9))
	}
	if req.Privileged {
		args = append(args, "--privileged")
	}
	if req.ReadOnlyRoot {
		args = append(args, "--read-only")
	}
	if req.Tty {
		args = append(args, "-t")
	}
	if req.Interactive {
		args = append(args, "-i")
	}
	if req.AutoRemove {
		args = append(args, "--rm")
	}
	for _, e := range req.Env {
		args = append(args, "-e", e)
	}
	for _, l := range req.Labels {
		args = append(args, "--label", l)
	}
	for _, m := range req.Mounts {
		if strings.TrimSpace(m.Target) == "" {
			return nil, errcode.New(errcode.CodeInvalidArgument, "mount target is required")
		}
		typ := m.Type
		if typ == "" {
			if m.Source == "" {
				typ = "tmpfs"
			} else if strings.HasPrefix(m.Source, "/") {
				typ = "bind"
			} else {
				typ = "volume"
			}
		}
		if m.Source == "" && typ != "tmpfs" {
			return nil, errcode.New(errcode.CodeInvalidArgument, "mount source is required for "+typ+" mounts")
		}
		switch typ {
		case "bind":
			spec := "type=bind,source=" + m.Source + ",target=" + m.Target
			if m.ReadOnly {
				spec += ",readonly"
			}
			if m.Propagation != "" {
				spec += ",bind-propagation=" + m.Propagation
			}
			args = append(args, "--mount", spec)
		case "volume":
			spec := "type=volume,source=" + m.Source + ",target=" + m.Target
			if m.ReadOnly {
				spec += ",readonly"
			}
			args = append(args, "--mount", spec)
		case "tmpfs":
			args = append(args, "--tmpfs", m.Target)
		default:
			return nil, errcode.New(errcode.CodeInvalidArgument, "unsupported mount type "+typ)
		}
	}
	for _, p := range req.Ports {
		spec := ""
		if p.HostIP != "" {
			spec += p.HostIP + ":"
		}
		if p.HostPort > 0 {
			spec += strconv.Itoa(p.HostPort) + ":"
		}
		spec += strconv.Itoa(p.ContainerPort)
		if p.Protocol != "" {
			spec += "/" + strings.ToLower(p.Protocol)
		}
		args = append(args, "-p", spec)
	}
	if req.Entrypoint != "" {
		args = append(args, "--entrypoint", req.Entrypoint)
	}
	args = append(args, req.Image)
	args = append(args, req.Command...)
	return append([]string{c.Runtime}, args...), nil
}

// Run creates and starts a container, returning its new ID.
func (c *Client) Run(ctx context.Context, req RunRequest) (string, error) {
	argv, err := c.RunArgs(req)
	if err != nil {
		return "", err
	}
	stdout, stderr, exit, err := c.Runner.Run(ctx, argv, nil)
	if err != nil {
		return "", errcode.Wrap(errcode.CodeUnavailable, "container runtime unavailable", err)
	}
	if exit != 0 {
		return "", &CommandError{Runtime: c.Runtime, Op: "run", Exit: exit, Stderr: string(stderr)}
	}
	return strings.TrimSpace(string(stdout)), nil
}

// CreateArgs builds the argv for `create` without starting the container.
func (c *Client) CreateArgs(req RunRequest) ([]string, error) {
	argv, err := c.RunArgs(req)
	if err != nil {
		return nil, err
	}
	argv[1] = "create"
	// `create` accepts neither -d nor --rm; drop both.
	out := argv[:2]
	for i := 2; i < len(argv); i++ {
		if argv[i] == "-d" || argv[i] == "--rm" {
			continue
		}
		out = append(out, argv[i])
	}
	return out, nil
}

// Create creates a container without starting it.
func (c *Client) Create(ctx context.Context, req RunRequest) (string, error) {
	argv, err := c.CreateArgs(req)
	if err != nil {
		return "", err
	}
	stdout, stderr, exit, err := c.Runner.Run(ctx, argv, nil)
	if err != nil {
		return "", errcode.Wrap(errcode.CodeUnavailable, "container runtime unavailable", err)
	}
	if exit != 0 {
		return "", &CommandError{Runtime: c.Runtime, Op: "create", Exit: exit, Stderr: string(stderr)}
	}
	return strings.TrimSpace(string(stdout)), nil
}

// Start starts a created container.
func (c *Client) Start(ctx context.Context, id string) error { return c.simple(ctx, "start", id) }

// Stop stops a running container, waiting up to timeout seconds.
func (c *Client) Stop(ctx context.Context, id string, timeout int) error {
	args := []string{"stop"}
	if timeout > 0 {
		args = append(args, "--time", strconv.Itoa(timeout))
	}
	return c.simple(ctx, append(args, id)...)
}

// Kill sends a signal to a container (SIGKILL by default).
func (c *Client) Kill(ctx context.Context, id, signal string) error {
	if signal == "" {
		signal = "SIGKILL"
	}
	return c.simple(ctx, "kill", "--signal", signal, id)
}

// Pause pauses a running container.
func (c *Client) Pause(ctx context.Context, id string) error { return c.simple(ctx, "pause", id) }

// Unpause resumes a paused container.
func (c *Client) Unpause(ctx context.Context, id string) error { return c.simple(ctx, "unpause", id) }

// Restart restarts a container.
func (c *Client) Restart(ctx context.Context, id string, timeout int) error {
	args := []string{"restart"}
	if timeout > 0 {
		args = append(args, "--time", strconv.Itoa(timeout))
	}
	return c.simple(ctx, append(args, id)...)
}

// Rename renames a container.
func (c *Client) Rename(ctx context.Context, id, newName string) error {
	if strings.TrimSpace(newName) == "" || strings.ContainsAny(newName, " \t\r\n/") {
		return errcode.New(errcode.CodeInvalidArgument, "invalid container name")
	}
	return c.simple(ctx, "rename", id, newName)
}

// Remove removes a container. Volumes are removed only when removeVolumes
// is true and the container has none attached by other containers.
func (c *Client) Remove(ctx context.Context, id string, force, removeVolumes bool) error {
	args := []string{"rm"}
	if force {
		args = append(args, "--force")
	}
	if removeVolumes {
		args = append(args, "--volumes")
	}
	if id == "" || strings.HasPrefix(id, "-") {
		return errcode.New(errcode.CodeInvalidArgument, "invalid container reference")
	}
	return c.simple(ctx, append(args, id)...)
}

func (c *Client) simple(ctx context.Context, args ...string) error {
	_, err := c.run(ctx, args...)
	return err
}

// sortedPairs turns a map into sorted K=V pairs for deterministic argv.
func sortedPairs(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+m[k])
	}
	return out
}

// ParseKeyValues parses K=V strings into a map; malformed entries are kept
// under their original text with an empty value marker? No: they are
// rejected to avoid silently dropping request data.
func ParseKeyValues(pairs []string) (map[string]string, error) {
	out := make(map[string]string, len(pairs))
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, errcode.New(errcode.CodeInvalidArgument, "expected KEY=VALUE, got "+strconv.Quote(p))
		}
		out[k] = v
	}
	return out, nil
}
