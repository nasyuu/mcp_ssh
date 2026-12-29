package app

import (
	"context"
	"strings"

	"mssh/internal/approval"
	"mssh/internal/audit"
	"mssh/internal/config"
	"mssh/internal/connect"
	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/quickcmd"
	"mssh/internal/session"
	"mssh/internal/task"
	"mssh/internal/wire"
)

// Commands exposes parameterised quick commands (Q44, Q53).
type Commands struct{ a *App }

// Commands returns the quick-command facade.
func (a *App) Commands() *Commands { return &Commands{a: a} }

// List returns the configured quick commands without secret values.
func (c *Commands) List(_ context.Context) ([]wire.CommandInfo, error) {
	cfg := c.a.Config()
	out := make([]wire.CommandInfo, 0, len(cfg.Commands))
	for _, cmd := range cfg.Commands {
		out = append(out, wire.CommandInfo{
			Name:         cmd.Name,
			Description:  cmd.Description,
			Command:      cmd.Command,
			Params:       commandParams(cmd.Params),
			Targets:      append([]string(nil), cmd.Targets...),
			Groups:       append([]string(nil), cmd.Groups...),
			User:         cmd.User,
			Shell:        cmd.Shell,
			Confirm:      cmd.Confirm,
			Encoding:     cmd.Encoding,
			LoginProfile: cmd.LoginProfile,
		})
	}
	return out, nil
}

func commandParams(params []config.CommandParam) []wire.CommandParameter {
	if len(params) == 0 {
		return nil
	}
	out := make([]wire.CommandParameter, 0, len(params))
	for _, p := range params {
		out = append(out, wire.CommandParameter{
			Name: p.Name, Type: p.Type, Description: p.Description,
			Required: p.Required, Default: p.Default,
			Allowed: append([]string(nil), p.Allowed...), Pattern: p.Pattern,
		})
	}
	return out
}

// Run executes a quick command on one target. A shell command becomes a sync
// task; a login template becomes a session opened through the login engine.
// The command's confirmation requirement and the policy engine both bind to
// the resolved parameters and target (Q44, Q53).
func (c *Commands) Run(ctx context.Context, client policy.ClientInfo, req wire.CommandRunRequest) (*wire.CommandRunResponse, error) {
	cfg := c.a.Config()
	var cmd *config.QuickCommand
	for i := range cfg.Commands {
		if cfg.Commands[i].Name == req.Name {
			v := cfg.Commands[i]
			cmd = &v
			break
		}
	}
	if cmd == nil {
		return nil, errcode.New(errcode.CodeNotFound, "quick command "+req.Name+" not found")
	}
	hosts := c.a.Hosts()
	if hosts == nil {
		return nil, errcode.New(errcode.CodeUnavailable, "services not ready")
	}
	hostName := strings.TrimSpace(req.Host)
	if hostName == "" {
		if len(cmd.Targets) == 1 {
			hostName = cmd.Targets[0]
		} else {
			return nil, errcode.New(errcode.CodeInvalidArgument, "host is required for quick command "+cmd.Name)
		}
	}
	target, err := hosts.Resolve(hostName, host.Call{})
	if err != nil {
		return nil, connect.ClassifyTargetError(err)
	}
	if err := quickcmd.TargetAllowed(*cmd, target.Name, target.Groups); err != nil {
		return nil, err
	}
	hostExists := func(name string) bool { _, ok := hosts.Get(name); return ok }
	identity := target.Params.User
	if cmd.User != "" {
		identity = cmd.User
	}
	resp := &wire.CommandRunResponse{Name: cmd.Name, Host: target.Name}

	if cmd.LoginProfile != "" {
		var template *config.LoginProfile
		for i := range cfg.LoginProfiles {
			if cfg.LoginProfiles[i].Name == cmd.LoginProfile {
				v := cfg.LoginProfiles[i]
				template = &v
				break
			}
		}
		if template == nil {
			return nil, errcode.New(errcode.CodeNotFound, "unknown login profile "+cmd.LoginProfile)
		}
		profile, err := quickcmd.InstantiateProfile(*template, cmd.Params, req.Params, hostExists)
		if err != nil {
			return nil, err
		}
		if err := c.authorize(ctx, client, *cmd, target, identity, "", nil, req.ApprovalID); err != nil {
			return nil, err
		}
		resp.Interactive = true
		pctx := PlanGrantContext(ctx, client)
		s, err := c.a.NewSession(pctx, SessionRequest{
			Spec:    target.Name,
			Client:  client,
			Purpose: "quick command " + cmd.Name,
			Login:   &profile,
		})
		if err != nil {
			return nil, err
		}
		rec := s.Snapshot()
		resp.SessionID = string(rec.ID)
		resp.Status = string(rec.Status)
		return resp, nil
	}

	rendered, err := quickcmd.RenderCommand(*cmd, req.Params, hostExists)
	if err != nil {
		return nil, err
	}
	spec := task.Spec{
		Backend:  task.BackendExec,
		Target:   target.Name,
		Command:  rendered,
		User:     cmd.User,
		Shell:    cmd.Shell,
		Encoding: cmd.Encoding,
	}
	an := analyzeSpec(spec)
	if err := c.authorize(ctx, client, *cmd, target, identity, rendered, &an, req.ApprovalID); err != nil {
		return nil, err
	}
	resp.Command = c.a.Redactor().Text(rendered)
	pctx := PlanGrantContext(ctx, client)
	t, err := c.a.SubmitTask(pctx, client, TaskRequest{Request: task.Request{
		Spec:     spec,
		Schedule: task.ScheduleSync,
	}})
	if err != nil {
		return nil, err
	}
	resp.TaskID = string(t.ID)
	resp.Status = string(t.Status)
	if t.ExitCode != nil {
		resp.ExitCode = *t.ExitCode
	}
	if eng := c.a.Tasks(); eng != nil {
		if view, verr := eng.Output(t.ID, task.ViewSpec{Mode: task.ViewTail, Lines: task.DefaultViewLines}); verr == nil {
			resp.Output = c.a.Redactor().Text(string(view.Bytes))
		}
	}
	return resp, nil
}

// authorize applies the quick-command policy for one resolved invocation.
// Confirm commands always need an explicit approval even when the policy
// would allow them outright.
func (c *Commands) authorize(ctx context.Context, client policy.ClientInfo, cmd config.QuickCommand, target *host.Target, identity, _ string, an *commandAnalysis, approvalID string) error {
	detail := map[string]string{"host": target.Name, "command": cmd.Name}
	req := policy.Request{
		Action:   policy.ActionCommandRun,
		Client:   client,
		Host:     policy.HostInfo{Name: target.Name, Groups: target.Groups, Address: target.Address},
		Identity: identity,
	}
	subject := Subject{Action: policy.ActionCommandRun, Target: target.Name, User: identity, Detail: detail}
	if cmd.LoginProfile != "" {
		detail["interactive"] = "true"
	} else {
		detail["command_line"] = an.Summary
		req.Shell = an.Level
		req.Privilege = an.Priv
		req.HighRisk = an.HighRisk
	}
	if cmd.Confirm {
		detail["confirm"] = "true"
		return c.a.authorizeConfirmed(ctx, client, req, subject, approvalID, "quick command "+cmd.Name)
	}
	_, err := c.a.Authorize(ctx, req, subject, AuthorizeOptions{ApprovalID: approvalID, Reason: "quick command " + cmd.Name})
	return err
}

// authorizeConfirmed requires an explicit human decision for a command that
// declares confirm: regardless of whether the policy baseline would allow
// it. With the interactive hook installed a human confirms inline;
// otherwise an approval is queued for another client to decide.
func (a *App) authorizeConfirmed(ctx context.Context, client policy.ClientInfo, req policy.Request, subject Subject, approvalID, reason string) error {
	dec := a.Policy().Decide(req)
	if dec.Effect == policy.Deny {
		return errcode.New(errcode.CodePermissionDenied, dec.Reason)
	}
	if dec.Effect == policy.Ask && !dec.Approvable {
		return errcode.New(errcode.CodePermissionDenied, dec.Reason+" (not approvable in this mode)")
	}
	if req.Client.Human {
		a.mu.RLock()
		confirm := a.confirmHuman
		a.mu.RUnlock()
		if confirm != nil {
			ok, err := confirm(ctx, req.Client, subject)
			if err != nil {
				return errcode.Wrap(errcode.CodePermissionDenied, "confirmation failed", err)
			}
			if ok {
				return nil
			}
			return errcode.New(errcode.CodePermissionDenied, "operator declined "+req.Action)
		}
	}
	approvals := a.Approvals()
	if approvalID != "" {
		if err := checkApprovalMatch(ctx, approvals, approvalID, "", req.Action, client.Name, subject); err != nil {
			return err
		}
		if err := a.checkAuditHealth(ctx, audit.Record{
			Time: a.now(), Class: audit.ClassSecurity, Actor: actorOf(client),
			Action: req.Action, Target: subject.Target, RemoteUser: req.Identity,
			Decision: string(dec.Effect), Reason: dec.Reason, Result: "checking",
		}); err != nil {
			return err
		}
		if _, err := approvals.Consume(ctx, approvalID, ""); err != nil {
			return classifyApprovalErr(err)
		}
		return nil
	}
	it, err := approvals.Request(ctx, approval.Request{
		Requester: client.Name,
		Action:    req.Action,
		Subject:   subject.Encode(),
		Reason:    reason,
		Scope:     approval.ScopeOnce,
	})
	if err != nil {
		return errcode.Wrap(errcode.CodePermissionDenied, "approval could not be queued", err)
	}
	return &ApprovalRequiredError{ApprovalID: it.ID, Item: it}
}

// sessionStatus is a tiny helper used by tests to report the opened session.
func sessionStatus(s *session.Session) string {
	if s == nil {
		return ""
	}
	return string(s.Snapshot().Status)
}

var _ = sessionStatus
