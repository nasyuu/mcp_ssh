package app

import (
	"context"

	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

// Local container native API change operations (Q100, Q140).
//
// Change operations use an independent container_native.write grant. Like the
// read adapter they only ever talk to the configured local engine socket and
// never fall back to the CLI. Privileged containers, sensitive mounts and
// secret-like environment variables still require the separate
// container.privileged grant, mirroring the CLI container path.

func nativeLocalHost(hostName string) error {
	if !localContainerHost(hostName) {
		return errcode.New(errcode.CodeInvalidArgument, "local container native API is only available on the local host")
	}
	return nil
}

func (c *Containers) checkNativePrivileged(ctx context.Context, client policy.ClientInfo, resource string, req container.RunRequest, operation, approvalID string) error {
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
	_, err := c.authorize(ctx, client, policy.ActionContainerPrivileged, "local", resource,
		map[string]string{"reason": reason, "operation": operation, "transport": "native"}, approvalID)
	if err != nil {
		return errcode.Wrap(errcode.CodePermissionDenied, "container requires container.privileged policy: "+reason, err)
	}
	return nil
}

// Authorize a native write and return the engine client. The caller checks
// privileged requirements first so the independent write grant is only
// evaluated after any privilege grant has been satisfied.
func (c *Containers) openNativeWrite(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, resource string, detail map[string]string, approvalID string) (*container.NativeClient, error) {
	if err := nativeLocalHost(hostName); err != nil {
		return nil, err
	}
	if err := c.authorizeNative(ctx, client, policy.ActionContainerNativeWrite, hostName, resource, detail, approvalID); err != nil {
		return nil, err
	}
	return c.nativeClient(runtimeName)
}

// NativeContainerRun creates and starts a container through the local engine
// API.
func (c *Containers) NativeContainerRun(ctx context.Context, client policy.ClientInfo, hostName, runtimeName string, req container.RunRequest, approvalID string) (string, error) {
	if err := nativeLocalHost(hostName); err != nil {
		return "", err
	}
	resource := req.Name + ":" + req.Image
	if err := c.checkNativePrivileged(ctx, client, resource, req, "run", approvalID); err != nil {
		return "", err
	}
	nc, err := c.openNativeWrite(ctx, client, hostName, runtimeName, resource,
		map[string]string{"operation": "run", "image": req.Image}, approvalID)
	if err != nil {
		return "", err
	}
	id, err := nc.Run(ctx, req)
	if err != nil {
		return "", classifyContainerError(err)
	}
	return id, nil
}

// NativeContainerCreate creates a container without starting it through the
// local engine API.
func (c *Containers) NativeContainerCreate(ctx context.Context, client policy.ClientInfo, hostName, runtimeName string, req container.RunRequest, approvalID string) (string, error) {
	if err := nativeLocalHost(hostName); err != nil {
		return "", err
	}
	resource := req.Name + ":" + req.Image
	if err := c.checkNativePrivileged(ctx, client, resource, req, "create", approvalID); err != nil {
		return "", err
	}
	nc, err := c.openNativeWrite(ctx, client, hostName, runtimeName, resource,
		map[string]string{"operation": "create", "image": req.Image}, approvalID)
	if err != nil {
		return "", err
	}
	id, err := nc.Create(ctx, req)
	if err != nil {
		return "", classifyContainerError(err)
	}
	return id, nil
}

// NativeContainerAction performs one lifecycle operation through the local
// engine API. Each operation is authorised on its own resource.
func (c *Containers) NativeContainerAction(ctx context.Context, client policy.ClientInfo, hostName, runtimeName, op, id string, args map[string]any, approvalID string) error {
	if err := nativeLocalHost(hostName); err != nil {
		return err
	}
	resource := id
	if op == "rename" {
		resource = id + "->" + toString(args["name"])
	}
	nc, err := c.openNativeWrite(ctx, client, hostName, runtimeName, resource, map[string]string{"operation": op}, approvalID)
	if err != nil {
		return err
	}
	var opErr error
	switch op {
	case "start":
		opErr = nc.Start(ctx, id)
	case "stop":
		opErr = nc.Stop(ctx, id, toInt(args["timeout"]))
	case "kill":
		opErr = nc.Kill(ctx, id, toString(args["signal"]))
	case "pause":
		opErr = nc.Pause(ctx, id)
	case "unpause":
		opErr = nc.Unpause(ctx, id)
	case "restart":
		opErr = nc.Restart(ctx, id, toInt(args["timeout"]))
	case "rename":
		opErr = nc.Rename(ctx, id, toString(args["name"]))
	case "remove":
		opErr = nc.Remove(ctx, id, toBool(args["force"]), toBool(args["volumes"]))
	default:
		return errcode.New(errcode.CodeInvalidArgument, "unsupported container action "+op)
	}
	if opErr != nil {
		return classifyContainerError(opErr)
	}
	return nil
}
