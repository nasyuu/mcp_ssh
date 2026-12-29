package container

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"mssh/internal/errcode"
)

// nativeMount is the engine API mount object produced from a MountSpec.
type nativeMount struct {
	Type        string             `json:"Type"`
	Source      string             `json:"Source,omitempty"`
	Target      string             `json:"Target"`
	ReadOnly    bool               `json:"ReadOnly,omitempty"`
	BindOptions *nativeBindOptions `json:"BindOptions,omitempty"`
}

type nativeBindOptions struct {
	Propagation string `json:"Propagation,omitempty"`
}

type nativeRestartPolicy struct {
	Name              string `json:"Name"`
	MaximumRetryCount int    `json:"MaximumRetryCount"`
}

type nativePortBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

type nativeHostConfig struct {
	NetworkMode    string                         `json:"NetworkMode,omitempty"`
	RestartPolicy  *nativeRestartPolicy           `json:"RestartPolicy,omitempty"`
	Memory         int64                          `json:"Memory,omitempty"`
	NanoCpus       int64                          `json:"NanoCpus,omitempty"`
	Privileged     bool                           `json:"Privileged,omitempty"`
	ReadonlyRootfs bool                           `json:"ReadonlyRootfs,omitempty"`
	AutoRemove     bool                           `json:"AutoRemove,omitempty"`
	Mounts         []nativeMount                  `json:"Mounts,omitempty"`
	PortBindings   map[string][]nativePortBinding `json:"PortBindings,omitempty"`
}

type nativeCreateConfig struct {
	Image      string            `json:"Image"`
	Cmd        []string          `json:"Cmd,omitempty"`
	Entrypoint []string          `json:"Entrypoint,omitempty"`
	Env        []string          `json:"Env,omitempty"`
	Labels     map[string]string `json:"Labels,omitempty"`
	User       string            `json:"User,omitempty"`
	WorkingDir string            `json:"WorkingDir,omitempty"`
	Hostname   string            `json:"Hostname,omitempty"`
	Tty        bool              `json:"Tty,omitempty"`
	OpenStdin  bool              `json:"OpenStdin,omitempty"`
	HostConfig nativeHostConfig  `json:"HostConfig"`
}

// normalizeNativeMount mirrors the CLI --mount/--volume/--tmpfs defaults so
// both transports interpret omitted fields identically.
func normalizeNativeMount(m MountSpec) (nativeMount, error) {
	target := strings.TrimSpace(m.Target)
	if target == "" {
		return nativeMount{}, errcode.New(errcode.CodeInvalidArgument, "mount target is required")
	}
	typ := m.Type
	if typ == "" {
		switch {
		case m.Source == "":
			typ = "tmpfs"
		case strings.HasPrefix(m.Source, "/"):
			typ = "bind"
		default:
			typ = "volume"
		}
	}
	out := nativeMount{Type: typ, Source: m.Source, Target: target, ReadOnly: m.ReadOnly}
	switch typ {
	case "bind":
		if strings.TrimSpace(m.Source) == "" {
			return nativeMount{}, errcode.New(errcode.CodeInvalidArgument, "mount source is required for bind mounts")
		}
		if m.Propagation != "" {
			out.BindOptions = &nativeBindOptions{Propagation: m.Propagation}
		}
	case "volume":
		if strings.TrimSpace(m.Source) == "" {
			return nativeMount{}, errcode.New(errcode.CodeInvalidArgument, "mount source is required for volume mounts")
		}
	case "tmpfs":
		out.Source = ""
		out.ReadOnly = false
	default:
		return nativeMount{}, errcode.New(errcode.CodeInvalidArgument, "unsupported mount type "+typ)
	}
	return out, nil
}

// nativeLabels converts KEY=VALUE pairs; a bare KEY maps to an empty value,
// matching the engine CLI label handling.
func nativeLabels(labels []string) (map[string]string, error) {
	if len(labels) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(labels))
	for _, label := range labels {
		key, value, ok := strings.Cut(label, "=")
		if key == "" || strings.ContainsAny(key, " \t\r\n") {
			return nil, errcode.New(errcode.CodeInvalidArgument, "invalid container label")
		}
		if !ok {
			value = ""
		}
		out[key] = value
	}
	return out, nil
}

// buildNativeCreate validates the run request exactly like the CLI path and
// builds the engine API configuration. autoRemove is supplied by the caller
// because Create strips --rm while Run preserves it.
func buildNativeCreate(req RunRequest, autoRemove bool) (nativeCreateConfig, error) {
	if err := validateRunRequest(req); err != nil {
		return nativeCreateConfig{}, err
	}
	body := nativeCreateConfig{
		Image:      req.Image,
		Cmd:        req.Command,
		Env:        req.Env,
		User:       req.User,
		WorkingDir: req.WorkDir,
		Hostname:   req.Hostname,
		Tty:        req.Tty,
		OpenStdin:  req.Interactive,
	}
	if req.Entrypoint != "" {
		body.Entrypoint = []string{req.Entrypoint}
	}
	labels, err := nativeLabels(req.Labels)
	if err != nil {
		return nativeCreateConfig{}, err
	}
	body.Labels = labels
	cfg := nativeHostConfig{
		NetworkMode:    req.Network,
		Memory:         req.Memory,
		NanoCpus:       req.NanoCPUs,
		Privileged:     req.Privileged,
		ReadonlyRootfs: req.ReadOnlyRoot,
		AutoRemove:     autoRemove,
	}
	if req.RestartPolicy != "" {
		cfg.RestartPolicy = &nativeRestartPolicy{Name: req.RestartPolicy}
	}
	for _, m := range req.Mounts {
		nm, err := normalizeNativeMount(m)
		if err != nil {
			return nativeCreateConfig{}, err
		}
		cfg.Mounts = append(cfg.Mounts, nm)
	}
	for _, p := range req.Ports {
		proto := p.Protocol
		if proto == "" {
			proto = "tcp"
		}
		key := fmt.Sprintf("%d/%s", p.ContainerPort, proto)
		hostPort := ""
		if p.HostPort > 0 {
			hostPort = strconv.Itoa(p.HostPort)
		}
		cfg.PortBindings = appendPortBinding(cfg.PortBindings, key, nativePortBinding{HostIP: p.HostIP, HostPort: hostPort})
	}
	body.HostConfig = cfg
	return body, nil
}

func appendPortBinding(bindings map[string][]nativePortBinding, key string, binding nativePortBinding) map[string][]nativePortBinding {
	if bindings == nil {
		bindings = make(map[string][]nativePortBinding)
	}
	bindings[key] = append(bindings[key], binding)
	return bindings
}

func (n *NativeClient) create(ctx context.Context, req RunRequest, autoRemove bool) (string, error) {
	body, err := buildNativeCreate(req, autoRemove)
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return "", errcode.Wrap(errcode.CodeInternal, "encode container create request", err)
	}
	query := url.Values{}
	if req.Name != "" {
		query.Set("name", req.Name)
	}
	resp, _, err := n.do(ctx, http.MethodPost, "/containers/create", query, payload)
	if err != nil {
		return "", err
	}
	var created struct {
		ID string `json:"Id"`
	}
	if err := decodeNativeJSON(resp, &created); err != nil {
		return "", err
	}
	if strings.TrimSpace(created.ID) == "" {
		return "", errcode.New(errcode.CodeUnavailable, "container native API returned an empty container id")
	}
	return created.ID, nil
}

// Create creates a container without starting it. Like the CLI create
// command it ignores Detach and AutoRemove.
func (n *NativeClient) Create(ctx context.Context, req RunRequest) (string, error) {
	return n.create(ctx, req, false)
}

// Run creates and starts a container. The native adapter only supports
// detached runs; an explicit attached run is rejected before any request.
func (n *NativeClient) Run(ctx context.Context, req RunRequest) (string, error) {
	if req.Detach != nil && !*req.Detach {
		return "", errcode.New(errcode.CodeCapabilityUnavailable, "container native API only supports detached runs")
	}
	id, err := n.create(ctx, req, req.AutoRemove)
	if err != nil {
		return "", err
	}
	if err := n.Start(ctx, id); err != nil {
		return "", err
	}
	return id, nil
}

func (n *NativeClient) containerAction(ctx context.Context, method, id, action string, query url.Values) error {
	if strings.TrimSpace(id) == "" {
		return errcode.New(errcode.CodeInvalidArgument, "invalid container reference")
	}
	path := "/containers/" + url.PathEscape(id)
	if action != "" {
		path += "/" + action
	}
	_, _, err := n.do(ctx, method, path, query, nil)
	return err
}

// Start starts a created container through the local engine API.
func (n *NativeClient) Start(ctx context.Context, id string) error {
	return n.containerAction(ctx, http.MethodPost, id, "start", nil)
}

// Stop stops a container through the local engine API.
func (n *NativeClient) Stop(ctx context.Context, id string, timeout int) error {
	query := url.Values{}
	if timeout > 0 {
		query.Set("t", strconv.Itoa(timeout))
	}
	return n.containerAction(ctx, http.MethodPost, id, "stop", query)
}

// Kill sends a signal to a container through the local engine API.
func (n *NativeClient) Kill(ctx context.Context, id string, signal string) error {
	if signal == "" {
		signal = "SIGKILL"
	}
	query := url.Values{}
	query.Set("signal", signal)
	return n.containerAction(ctx, http.MethodPost, id, "kill", query)
}

// Pause pauses a container through the local engine API.
func (n *NativeClient) Pause(ctx context.Context, id string) error {
	return n.containerAction(ctx, http.MethodPost, id, "pause", nil)
}

// Unpause resumes a paused container through the local engine API.
func (n *NativeClient) Unpause(ctx context.Context, id string) error {
	return n.containerAction(ctx, http.MethodPost, id, "unpause", nil)
}

// Restart restarts a container through the local engine API.
func (n *NativeClient) Restart(ctx context.Context, id string, timeout int) error {
	query := url.Values{}
	if timeout > 0 {
		query.Set("t", strconv.Itoa(timeout))
	}
	return n.containerAction(ctx, http.MethodPost, id, "restart", query)
}

// Rename renames a container through the local engine API.
func (n *NativeClient) Rename(ctx context.Context, id string, newName string) error {
	if strings.TrimSpace(newName) == "" || strings.ContainsAny(newName, " \t\r\n/") {
		return errcode.New(errcode.CodeInvalidArgument, "invalid container name")
	}
	query := url.Values{}
	query.Set("name", newName)
	return n.containerAction(ctx, http.MethodPost, id, "rename", query)
}

// Remove deletes a container through the local engine API.
func (n *NativeClient) Remove(ctx context.Context, id string, force bool, removeVolumes bool) error {
	if strings.TrimSpace(id) == "" || strings.HasPrefix(id, "-") {
		return errcode.New(errcode.CodeInvalidArgument, "invalid container reference")
	}
	query := url.Values{}
	if force {
		query.Set("force", "1")
	}
	if removeVolumes {
		query.Set("v", "1")
	}
	return n.containerAction(ctx, http.MethodDelete, id, "", query)
}
