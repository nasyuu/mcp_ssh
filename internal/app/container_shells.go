package app

import (
	"context"
	"sort"
	"strings"

	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

// containerShell keeps the authorising session and SSH hold alive for the
// lifetime of a persistent shell (Q103).
type containerShell struct {
	shell   *container.Shell
	session *containerSession
}

func (c *Containers) lookupShell(id string) (*containerShell, error) {
	c.shellMu.Lock()
	entry := c.shells[id]
	c.shellMu.Unlock()
	if entry == nil {
		return nil, errcode.New(errcode.CodeNotFound, "container shell "+id+" not found")
	}
	return entry, nil
}

func (c *Containers) redactShellInfo(info container.ShellInfo) container.ShellInfo {
	info.Owner = c.a.Redactor().Text(info.Owner)
	info.User = c.a.Redactor().Text(info.User)
	info.WorkDir = c.a.Redactor().Text(info.WorkDir)
	info.Shell = c.a.Redactor().Text(info.Shell)
	info.Env = redactEnvList(info.Env)
	for i := range info.Env {
		info.Env[i] = c.a.Redactor().Text(info.Env[i])
	}
	info.ExitError = c.a.Redactor().Text(info.ExitError)
	info.Screen = c.a.Redactor().Text(info.Screen)
	return info
}

// OpenContainerShell starts a persistent shell inside a container. The
// caller becomes its initial writer owner; the runtime session stays open
// until ContainerShellClose is called or the process exits and is closed
// (Q103).
func (c *Containers) OpenContainerShell(ctx context.Context, client policy.ClientInfo, hostName, runtimeName string, opt container.ShellOptions, approvalID string) (container.ShellInfo, error) {
	client = c.clientOf(ctx, client)
	if strings.TrimSpace(opt.Container) == "" {
		return container.ShellInfo{}, errcode.New(errcode.CodeInvalidArgument, "container id or name is required")
	}
	if opt.Owner == "" {
		opt.Owner = client.Name
	}
	if opt.Owner == "" {
		return container.ShellInfo{}, errcode.New(errcode.CodeInvalidArgument, "shell owner is required")
	}
	s, err := c.openRuntime(ctx, client, hostName, runtimeName, policy.ActionContainerExec, opt.Container, map[string]string{"operation": "shell.open"}, approvalID)
	if err != nil {
		return container.ShellInfo{}, err
	}
	sh, err := container.OpenShell(ctx, s.runtime, s.runner, opt)
	if err != nil {
		s.Close()
		return container.ShellInfo{}, classifyContainerError(err)
	}
	entry := &containerShell{shell: sh, session: s}
	c.shellMu.Lock()
	c.shells[sh.ID] = entry
	c.shellMu.Unlock()
	return c.redactShellInfo(sh.Info(0)), nil
}

// ContainerShellList lists persistent shells whose hosts this client may
// read. Terminal output and environment values are redacted.
func (c *Containers) ContainerShellList(ctx context.Context, client policy.ClientInfo, approvalID string) ([]container.ShellInfo, error) {
	client = c.clientOf(ctx, client)
	c.shellMu.Lock()
	entries := make([]*containerShell, 0, len(c.shells))
	for _, e := range c.shells {
		entries = append(entries, e)
	}
	c.shellMu.Unlock()
	hosts := map[string]bool{}
	for _, e := range entries {
		hosts[e.session.host] = true
	}
	for host := range hosts {
		if _, err := c.authorize(ctx, client, policy.ActionContainerRead, host, "container-shells", map[string]string{"operation": "shell.list"}, approvalID); err != nil {
			return nil, err
		}
	}
	out := make([]container.ShellInfo, 0, len(entries))
	for _, e := range entries {
		out = append(out, c.redactShellInfo(e.shell.Info(0)))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out, nil
}

// ContainerShellInfo returns the redacted state and bounded screen of one
// persistent shell.
func (c *Containers) ContainerShellInfo(ctx context.Context, client policy.ClientInfo, id, approvalID string) (container.ShellInfo, error) {
	client = c.clientOf(ctx, client)
	entry, err := c.lookupShell(id)
	if err != nil {
		return container.ShellInfo{}, err
	}
	if _, err := c.authorize(ctx, client, policy.ActionContainerRead, entry.session.host, id, map[string]string{"operation": "shell.info"}, approvalID); err != nil {
		return container.ShellInfo{}, err
	}
	return c.redactShellInfo(entry.shell.Info(0)), nil
}

// ContainerShellInput sends terminal input to a shell. Only its current
// owner may write.
func (c *Containers) ContainerShellInput(ctx context.Context, client policy.ClientInfo, id string, data []byte, approvalID string) error {
	client = c.clientOf(ctx, client)
	entry, err := c.lookupShell(id)
	if err != nil {
		return err
	}
	if _, err := c.authorize(ctx, client, policy.ActionContainerExec, entry.session.host, id, map[string]string{"operation": "shell.input"}, approvalID); err != nil {
		return err
	}
	return entry.shell.Write(client.Name, data)
}

// ContainerShellHandover transfers shell write ownership without restarting
// the container process. A verified human may force a takeover.
func (c *Containers) ContainerShellHandover(ctx context.Context, client policy.ClientInfo, id, to string, force bool, approvalID string) error {
	client = c.clientOf(ctx, client)
	if force && !client.Human {
		return errcode.New(errcode.CodePermissionDenied, "only a verified human may force a container shell handover")
	}
	entry, err := c.lookupShell(id)
	if err != nil {
		return err
	}
	if _, err := c.authorize(ctx, client, policy.ActionContainerExec, entry.session.host, id, map[string]string{"operation": "shell.handover"}, approvalID); err != nil {
		return err
	}
	if to == "" {
		to = client.Name
	}
	return entry.shell.Handover(client.Name, to, force)
}

// ContainerShellRelease gives up write ownership without closing the shell.
func (c *Containers) ContainerShellRelease(ctx context.Context, client policy.ClientInfo, id, approvalID string) error {
	client = c.clientOf(ctx, client)
	entry, err := c.lookupShell(id)
	if err != nil {
		return err
	}
	if _, err := c.authorize(ctx, client, policy.ActionContainerExec, entry.session.host, id, map[string]string{"operation": "shell.release"}, approvalID); err != nil {
		return err
	}
	return entry.shell.Release(client.Name)
}

// ContainerShellResize changes the terminal dimensions of a persistent
// container shell.
func (c *Containers) ContainerShellResize(ctx context.Context, client policy.ClientInfo, id string, rows, cols int, approvalID string) error {
	client = c.clientOf(ctx, client)
	entry, err := c.lookupShell(id)
	if err != nil {
		return err
	}
	if _, err := c.authorize(ctx, client, policy.ActionContainerExec, entry.session.host, id, map[string]string{"operation": "shell.resize"}, approvalID); err != nil {
		return err
	}
	return entry.shell.Resize(rows, cols)
}

// ContainerShellClose terminates and removes a persistent shell.
func (c *Containers) ContainerShellClose(ctx context.Context, client policy.ClientInfo, id, approvalID string) error {
	client = c.clientOf(ctx, client)
	entry, err := c.lookupShell(id)
	if err != nil {
		return err
	}
	if !client.Human && entry.shell.Owner() != client.Name {
		return errcode.New(errcode.CodePermissionDenied, "container shell "+id+" is owned by another client")
	}
	if _, err := c.authorize(ctx, client, policy.ActionContainerExec, entry.session.host, id, map[string]string{"operation": "shell.close"}, approvalID); err != nil {
		return err
	}
	c.shellMu.Lock()
	delete(c.shells, id)
	c.shellMu.Unlock()
	cerr := entry.shell.Close()
	entry.session.Close()
	return cerr
}

// CloseShells terminates every persistent container shell. App shutdown
// calls it before closing the connection pool and audit store.
func (c *Containers) CloseShells() {
	if c == nil {
		return
	}
	c.shellMu.Lock()
	entries := make([]*containerShell, 0, len(c.shells))
	for id, e := range c.shells {
		entries = append(entries, e)
		delete(c.shells, id)
	}
	c.shellMu.Unlock()
	for _, e := range entries {
		_ = e.shell.Close()
		e.session.Close()
	}
}
