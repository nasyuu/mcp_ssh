package app

import (
	"context"
	"strings"

	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

// Local container native API adapter (Q100, Q140).
//
// The native adapter is an independent authorisation path: it always asks for
// container_native.read, never for the ordinary CLI-based container actions,
// and it only ever talks to the configured local engine socket. It never
// falls back to the CLI and never dials a remote host; a missing or failing
// socket is reported as such.

func (c *Containers) nativeClient(runtimeName string) (*container.NativeClient, error) {
	cfg := c.a.Config()
	socket := strings.TrimSpace(cfg.Container.NativeSocket)
	if socket == "" {
		return nil, errcode.New(errcode.CodeCapabilityUnavailable, "local container native API is not configured")
	}
	return container.NewNativeClient(runtimeName, socket), nil
}

// authorizeNative enforces the local-only boundary and the independent policy
// action before any engine request is attempted.
func (c *Containers) authorizeNative(ctx context.Context, client policy.ClientInfo, action, hostName, resource string, detail map[string]string, approvalID string) error {
	if !localContainerHost(hostName) {
		return errcode.New(errcode.CodeInvalidArgument, "local container native API is only available on the local host")
	}
	d := map[string]string{"transport": "native"}
	for k, v := range detail {
		d[k] = v
	}
	_, err := c.authorize(ctx, client, action, "local", resource, d, approvalID)
	return err
}

func (c *Containers) nativeRead(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, resource string, detail map[string]string, approvalID string) (*container.NativeClient, error) {
	if err := c.authorizeNative(ctx, client, policy.ActionContainerNativeRead, hostName, resource, detail, approvalID); err != nil {
		return nil, err
	}
	return c.nativeClient(runtimeName)
}

// NativeProbe reports the local engine API version and privileges.
func (c *Containers) NativeProbe(ctx context.Context, client policy.ClientInfo, hostName string) ([]container.Probe, error) {
	nc, err := c.nativeRead(ctx, client, hostName, "", "runtime", map[string]string{"operation": "probe"}, "")
	if err != nil {
		return nil, err
	}
	p, err := nc.Probe(ctx)
	if err != nil {
		return nil, classifyContainerError(err)
	}
	return []container.Probe{p}, nil
}

// NativeContainerList lists containers through the local engine API.
func (c *Containers) NativeContainerList(ctx context.Context, client policy.ClientInfo, hostName, runtimeName string, all bool, approvalID string) ([]container.Summary, error) {
	nc, err := c.nativeRead(ctx, client, hostName, runtimeName, "containers", map[string]string{"operation": "list"}, approvalID)
	if err != nil {
		return nil, err
	}
	list, err := nc.ListContainers(ctx, all)
	if err != nil {
		return nil, classifyContainerError(err)
	}
	for i := range list {
		list[i].Host = "local"
		list[i].Labels = c.a.Redactor().Text(list[i].Labels)
		list[i].Command = c.a.Redactor().Text(list[i].Command)
	}
	return list, nil
}

// NativeContainerInspect returns the redacted snapshot of one container from
// the local engine API.
func (c *Containers) NativeContainerInspect(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, id, approvalID string) (container.Inspect, error) {
	nc, err := c.nativeRead(ctx, client, hostName, runtimeName, id, map[string]string{"operation": "inspect"}, approvalID)
	if err != nil {
		return container.Inspect{}, err
	}
	info, err := nc.InspectContainer(ctx, id)
	if err != nil {
		return container.Inspect{}, classifyContainerError(err)
	}
	info.Host = "local"
	info.Env = redactEnvList(info.Env)
	info.Labels = redactStringMap(info.Labels)
	for i := range info.Env {
		info.Env[i] = c.a.Redactor().Text(info.Env[i])
	}
	return info, nil
}

// NativeContainerLogs returns redacted container logs from the local engine API.
func (c *Containers) NativeContainerLogs(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, id string, tail int, timestamps bool, approvalID string) (string, error) {
	nc, err := c.nativeRead(ctx, client, hostName, runtimeName, id, map[string]string{"operation": "logs"}, approvalID)
	if err != nil {
		return "", err
	}
	out, err := nc.Logs(ctx, id, tail, timestamps)
	if err != nil {
		return "", classifyContainerError(err)
	}
	return c.a.Redactor().Text(out), nil
}

// NativeNetworks lists networks through the local engine API.
func (c *Containers) NativeNetworks(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, approvalID string) ([]container.NetworkInfo, error) {
	nc, err := c.nativeRead(ctx, client, hostName, runtimeName, "networks", map[string]string{"operation": "networks.list"}, approvalID)
	if err != nil {
		return nil, err
	}
	networks, err := nc.Networks(ctx)
	if err != nil {
		return nil, classifyContainerError(err)
	}
	for i := range networks {
		networks[i].Labels = c.a.Redactor().Text(networks[i].Labels)
	}
	return networks, nil
}

// NativeImages lists images through the local engine API.
func (c *Containers) NativeImages(ctx context.Context, client policy.ClientInfo, hostName, runtimeName string, all bool, approvalID string) ([]container.Image, error) {
	nc, err := c.nativeRead(ctx, client, hostName, runtimeName, "images", map[string]string{"operation": "list"}, approvalID)
	if err != nil {
		return nil, err
	}
	list, err := nc.Images(ctx, all)
	if err != nil {
		return nil, classifyContainerError(err)
	}
	return list, nil
}

// NativeImageInspect returns image metadata from the local engine API.
func (c *Containers) NativeImageInspect(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, ref, approvalID string) (container.ImageInspect, error) {
	nc, err := c.nativeRead(ctx, client, hostName, runtimeName, ref, map[string]string{"operation": "inspect"}, approvalID)
	if err != nil {
		return container.ImageInspect{}, err
	}
	img, err := nc.InspectImage(ctx, ref)
	if err != nil {
		return container.ImageInspect{}, classifyContainerError(err)
	}
	img.Env = redactEnvList(img.Env)
	return img, nil
}

// NativeImageHistory returns image build history rows from the local engine API.
func (c *Containers) NativeImageHistory(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, ref, approvalID string) ([]container.ImageHistoryEntry, error) {
	nc, err := c.nativeRead(ctx, client, hostName, runtimeName, ref, map[string]string{"operation": "history"}, approvalID)
	if err != nil {
		return nil, err
	}
	h, err := nc.ImageHistory(ctx, ref)
	if err != nil {
		return nil, classifyContainerError(err)
	}
	for i := range h {
		h[i].CreatedBy = c.a.Redactor().Text(h[i].CreatedBy)
	}
	return h, nil
}
