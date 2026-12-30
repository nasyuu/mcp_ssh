package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"mssh/internal/approval"
	"mssh/internal/audit"
	"mssh/internal/config"
	"mssh/internal/connect"
	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/event"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/redact"
	"mssh/internal/session"
	"mssh/internal/storage"
)

// ApprovalRequiredError reports that a human decision is needed before the
// requested action may proceed (Q124).
type ApprovalRequiredError struct {
	ApprovalID string
	Item       approval.Item
}

func (e *ApprovalRequiredError) Error() string {
	return fmt.Sprintf("%s: %s requires approval (%s)", errcode.CodeApprovalRequired, e.Item.Action, e.ApprovalID)
}

// Unwrap exposes the stable error code.
func (e *ApprovalRequiredError) Unwrap() error {
	return errcode.New(errcode.CodeApprovalRequired, e.Item.Action+" requires approval")
}

// Authorization is the outcome of a policy decision for one request.
type Authorization struct {
	Decision   policy.Decision
	ApprovalID string // approval consumed for this request ("" when none was needed)
}

// AuthorizeOptions carries the optional approval reference of a request.
type AuthorizeOptions struct {
	// ApprovalID references an approved item the caller presents to
	// proceed (scope once) or to attach to a task/session (other scopes).
	ApprovalID string
	// PlanHash binds a plan approval to the exact content (Q132).
	PlanHash string
	// Reason is shown to the human approver.
	Reason string
}

// Subject is the canonical description of what will be done; it is what the
// human approves, so it must name the target, the identity and the detail.
type Subject struct {
	Action string
	Target string
	User   string
	Detail map[string]string
}

// Encode serialises the subject for the approval queue.
func (s Subject) Encode() string {
	b, _ := json.Marshal(s)
	return string(b)
}

// Authorize evaluates a request against the policy engine and the approval
// queue (Q124): DENY is final, ALLOW proceeds, ASK requires an approval by
// a human other than the requester before the action may run.
func (a *App) Authorize(ctx context.Context, req policy.Request, subject Subject, opts AuthorizeOptions) (*Authorization, error) {
	a.mu.RLock()
	engine, approvals := a.engine, a.approvals
	a.mu.RUnlock()
	if engine == nil {
		return nil, errcode.New(errcode.CodeUnavailable, "configuration not loaded")
	}
	dec := engine.Decide(req)
	rec := audit.Record{
		Time:       a.now(),
		Class:      audit.ClassSecurity,
		Actor:      actorOf(req.Client),
		Action:     req.Action,
		Target:     subject.Target,
		RemoteUser: req.Identity,
		Decision:   string(dec.Effect),
		Reason:     dec.Reason,
	}
	switch dec.Effect {
	case policy.Deny:
		a.logRecord(ctx, rec)
		return nil, errcode.New(errcode.CodePermissionDenied, dec.Reason)
	case policy.Allow:
		if err := a.logSecurityRecord(ctx, rec); err != nil {
			return nil, err
		}
		return &Authorization{Decision: dec}, nil
	case policy.Ask:
	}
	if !dec.Approvable {
		a.logRecord(ctx, rec)
		return nil, errcode.New(errcode.CodePermissionDenied, dec.Reason+" (not approvable in this mode)")
	}
	if granted(ctx, req, subject.Target) {
		// The caller already obtained the decision for this exact action,
		// target and client (for example the source endpoint of a direct
		// transfer covers its destination endpoint). DENY above stays final
		// and the destination policy is still evaluated independently (Q89).
		rec.Result = "granted"
		a.logRecord(ctx, rec)
		return &Authorization{Decision: dec}, nil
	}
	if planGranted(ctx, req) {
		// The action is a declared step of a plan (workflow or batch) the
		// human already approved as a whole (Q131). Approvable ASK steps
		// proceed under that approval; DENY stays final.
		rec.Result = "plan_approved"
		a.logRecord(ctx, rec)
		return &Authorization{Decision: dec}, nil
	}
	if req.Client.Human {
		a.mu.RLock()
		confirm := a.confirmHuman
		a.mu.RUnlock()
		if confirm != nil {
			ok, err := confirm(ctx, req.Client, subject)
			if err != nil {
				rec.Result = "error"
				rec.Detail = map[string]string{"error": err.Error()}
				a.logRecord(ctx, rec)
				return nil, errcode.Wrap(errcode.CodePermissionDenied, "confirmation failed", err)
			}
			if ok {
				rec.Result = "confirmed"
				rec.Detail = map[string]string{"confirmed_by": req.Client.Name}
				a.logRecord(ctx, rec)
				return &Authorization{Decision: dec}, nil
			}
			rec.Result = "declined"
			a.logRecord(ctx, rec)
			return nil, errcode.New(errcode.CodePermissionDenied, "operator declined "+req.Action)
		}
	}
	if opts.ApprovalID != "" {
		if err := checkApprovalMatch(ctx, approvals, opts.ApprovalID, opts.PlanHash, req.Action, req.Client.Name, subject); err != nil {
			a.logRecord(ctx, rec)
			return nil, err
		}
		if err := a.checkAuditHealth(ctx, rec); err != nil {
			return nil, err
		}
		it, err := approvals.Consume(ctx, opts.ApprovalID, opts.PlanHash)
		if err != nil {
			a.logRecord(ctx, rec)
			return nil, classifyApprovalErr(err)
		}
		rec.ApprovalID = it.ID
		rec.Result = "approved"
		a.logRecord(ctx, rec)
		return &Authorization{Decision: dec, ApprovalID: it.ID}, nil
	}
	it, err := approvals.Request(ctx, approval.Request{
		Requester: req.Client.Name,
		Action:    req.Action,
		Subject:   subject.Encode(),
		Reason:    opts.Reason,
		Scope:     approval.ScopeOnce,
		PlanHash:  opts.PlanHash,
	})
	if err != nil {
		a.logRecord(ctx, rec)
		return nil, errcode.Wrap(errcode.CodePermissionDenied, "approval could not be queued", err)
	}
	rec.ApprovalID = it.ID
	rec.Result = "pending"
	a.logRecord(ctx, rec)
	return nil, &ApprovalRequiredError{ApprovalID: it.ID, Item: it}
}

func classifyApprovalErr(err error) error {
	switch {
	case errors.Is(err, approval.ErrNotFound):
		return errcode.Wrap(errcode.CodePermissionDenied, "approval not found", err)
	case errors.Is(err, approval.ErrNotApproved):
		return errcode.Wrap(errcode.CodePermissionDenied, "approval was not granted", err)
	case errors.Is(err, approval.ErrExpired):
		return errcode.Wrap(errcode.CodePermissionDenied, "approval expired", err)
	case errors.Is(err, approval.ErrAlreadyUsed):
		return errcode.Wrap(errcode.CodePermissionDenied, "approval already used", err)
	case errors.Is(err, approval.ErrPlanChanged):
		return errcode.Wrap(errcode.CodePermissionDenied, "plan changed since approval", err)
	default:
		return err
	}
}

// Approvals exposes the queue for human decisions.
func (a *App) Approvals() *approval.Service {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.approvals
}

// Policy returns the active engine.
func (a *App) Policy() *policy.Engine {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.engine
}

// Hosts returns the active host registry.
func (a *App) Hosts() *host.Registry {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.hosts
}

// Redactor returns the shared redactor.
func (a *App) Redactor() *redact.Redactor { return a.redact }

func actorOf(c policy.ClientInfo) audit.Actor {
	return audit.Actor{ClientID: c.Name, ClientKind: c.Kind}
}

func (a *App) logRecord(ctx context.Context, rec audit.Record) {
	if a.audit == nil {
		return
	}
	if err := a.audit.Log(ctx, rec); err != nil {
		a.log.Warn("app: audit write failed", "action", rec.Action, "err", err)
		a.publishAuditDegraded(ctx, rec.Action, err)
	}
}

func (a *App) logSecurityRecord(ctx context.Context, rec audit.Record) error {
	if a.audit == nil {
		return nil
	}
	if err := a.audit.Log(ctx, rec); err != nil {
		a.log.Warn("app: audit write failed", "action", rec.Action, "err", err)
		a.publishAuditDegraded(ctx, rec.Action, err)
		if isHighRiskAuditAction(rec.Action) && errors.Is(err, audit.ErrDegraded) {
			return errcode.Wrap(errcode.CodeUnavailable, "audit store is degraded; high-risk changes are paused", err)
		}
	}
	return nil
}

func (a *App) checkAuditHealth(ctx context.Context, rec audit.Record) error {
	if a.audit == nil || !isHighRiskAuditAction(rec.Action) {
		return nil
	}
	if err := a.audit.Log(ctx, rec); err != nil {
		a.log.Warn("app: audit write failed", "action", rec.Action, "err", err)
		a.publishAuditDegraded(ctx, rec.Action, err)
		if errors.Is(err, audit.ErrDegraded) {
			return errcode.Wrap(errcode.CodeUnavailable, "audit store is degraded; high-risk changes are paused", err)
		}
	}
	return nil
}

func (a *App) publishAuditDegraded(ctx context.Context, action string, err error) {
	if a.events == nil || !errors.Is(err, audit.ErrDegraded) {
		return
	}
	_, _ = a.events.Publish(ctx, "audit", event.Kind("audit.degraded"), event.Origin{}, map[string]any{
		"action": action,
		"error":  err.Error(),
	})
}

func isHighRiskAuditAction(action string) bool {
	switch action {
	case policy.ActionHostRead,
		policy.ActionSessionObserve,
		policy.ActionFileRead,
		policy.ActionServiceRead,
		policy.ActionLogRead,
		policy.ActionContainerRead,
		policy.ActionContainerNativeRead,
		policy.ActionImageRead,
		policy.ActionComposeRead,
		policy.ActionK8sRead,
		policy.ActionAuditQuery,
		policy.ActionAuditExport:
		return false
	default:
		return true
	}
}

func checkApprovalMatch(ctx context.Context, approvals *approval.Service, id, planHash, action, requester string, subject Subject) error {
	it, err := approvals.Get(ctx, id)
	if err != nil {
		return classifyApprovalErr(err)
	}
	if it.Action != action || it.Requester != requester {
		return errcode.New(errcode.CodePermissionDenied, "approval does not match this request")
	}
	if it.PlanHash != "" && it.PlanHash != planHash {
		return classifyApprovalErr(approval.ErrPlanChanged)
	}
	if it.Subject != subject.Encode() {
		return errcode.New(errcode.CodePermissionDenied, "approval does not match this request")
	}
	return nil
}

// approveDecision is the hook the connection service calls for ASK
// decisions: it queues an approval and returns APPROVAL_REQUIRED.
// grantKey marks a context as carrying an authorization for one action,
// target and client. Services that re-check the policy on the way to the
// resource (connection dial) honour the grant instead of asking again.
type grantKey struct{}

type grant struct {
	action, target, client string
}

// GrantContext returns a context that carries an authorization made by
// Authorize for the given request and subject.
func GrantContext(ctx context.Context, req policy.Request, subject Subject) context.Context {
	return context.WithValue(ctx, grantKey{}, grant{action: req.Action, target: subject.Target, client: req.Client.Principal()})
}

func granted(ctx context.Context, req policy.Request, target string) bool {
	g, ok := ctx.Value(grantKey{}).(grant)
	return ok && g.action == req.Action && g.target == target && g.client == req.Client.Principal()
}

// planGrantKey marks a context in which the actions declared by an approved
// plan (workflow, quick command) run without asking again for each step
// (Q131). Only approvable ASK steps are covered; DENY still fails.
type planGrantKey struct{}

// PlanGrantContext returns a context carrying the approval of a whole plan
// for one client.
func PlanGrantContext(ctx context.Context, client policy.ClientInfo) context.Context {
	return context.WithValue(ctx, planGrantKey{}, client.Principal())
}

func planGranted(ctx context.Context, req policy.Request) bool {
	id, ok := ctx.Value(planGrantKey{}).(string)
	return ok && id != "" && id == req.Client.Principal()
}

// ConfirmHuman lets a trusted human approve an ASK decision of their own
// request interactively. Q124 requires a trusted human for every ASK; the
// no-self-approval rule of the queue (Q129) governs agent requests, which
// never reach this hook. A nil hook sends every ASK to the queue.
type ConfirmHuman func(ctx context.Context, client policy.ClientInfo, subject Subject) (bool, error)

// SetConfirmHuman installs the interactive confirmation hook.
func (a *App) SetConfirmHuman(fn ConfirmHuman) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.confirmHuman = fn
}

func (a *App) approveDecision(ctx context.Context, d policy.Decision, req policy.Request) error {
	if d.Effect != policy.Ask || granted(ctx, req, req.Host.Name) || planGranted(ctx, req) {
		return nil
	}
	_, err := a.Authorize(ctx, req, Subject{Action: req.Action, Target: req.Host.Name, User: req.Identity}, AuthorizeOptions{})
	return err
}

// approvePrivilege is called before a session changes the remote user
// (Q128): the privilege action is authorised against the policy and the
// approval queue before any su/sudo line is sent.
func (a *App) approvePrivilege(ctx context.Context, s *session.Session, req session.EnterRequest) error {
	kind := policy.PrivilegeSu
	action := policy.ActionPrivilegeSu
	switch req.Kind {
	case "sudo":
		kind, action = policy.PrivilegeSudo, policy.ActionPrivilegeSudo
	case "root":
		kind, action = policy.PrivilegeRoot, policy.ActionPrivilegeRoot
	}
	hostName := s.Snapshot().Host
	hostInfo := policy.HostInfo{Name: hostName}
	if a.hosts != nil {
		if h, err := a.hosts.Resolve(hostName, host.Call{}); err == nil && h != nil {
			hostInfo.Groups = append([]string(nil), h.Groups...)
			hostInfo.Address = h.Address
		}
	}
	pr := policy.Request{
		Action:    action,
		Privilege: kind,
		Identity:  req.User,
		Client:    s.Client(),
		Host:      hostInfo,
		Shell:     policy.L2,
	}
	dec := a.engine.Decide(pr)
	switch dec.Effect {
	case policy.Deny:
		return errcode.New(errcode.CodePermissionDenied, dec.Reason)
	case policy.Allow:
		return nil
	case policy.Ask:
		_, err := a.Authorize(ctx, pr, Subject{Action: action, Target: hostName, User: req.User}, AuthorizeOptions{Reason: "enter " + req.Kind + " layer as " + req.User})
		return err
	}
	return nil
}

// authorizeTransfer decides whether a session may be handed to another
// agent (Q34): the recipient must be a human, or the transfer must be
// explicitly allowed by policy.
func (a *App) authorizeTransfer(_ context.Context, _, to policy.ClientInfo) error {
	if to.Human {
		return nil
	}
	a.mu.RLock()
	engine := a.engine
	a.mu.RUnlock()
	if engine == nil {
		return errcode.New(errcode.CodePermissionDenied, "cross-agent transfer not permitted")
	}
	// The recipient is the one gaining access, so the rule is evaluated
	// for the recipient.
	dec := engine.Decide(policy.Request{Action: policy.ActionSessionTakeover, Client: to, Shell: policy.L1})
	if dec.Effect == policy.Allow {
		return nil
	}
	return errcode.New(errcode.CodePermissionDenied, "cross-agent transfer requires a human or an explicit allow rule")
}

// Unlock opens the credential store.
func (a *App) Unlock(ctx context.Context, passphrase []byte, human bool) error {
	return a.creds.Unlock(ctx, passphrase, human)
}

// Lock seals the credential store immediately; reason is one of the
// cred.ReasonXXX constants.
func (a *App) Lock(reason string) error { return a.creds.Lock(reason) }

// Locked reports whether the credential store is sealed.
func (a *App) Locked() bool { return a.creds.Locked() }

// Credentials exposes the credential service (metadata only; secrets are
// resolved through the app's use cases).
func (a *App) Credentials() *cred.Service { return a.creds }

// Config returns a copy of the active configuration.
func (a *App) Config() config.Config {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.snap == nil || a.snap.Config == nil {
		return config.Config{}
	}
	return *a.snap.Config
}

// Events exposes the in-process event bus.
func (a *App) Events() *event.Bus { return a.events }

// Sessions exposes the session manager.
func (a *App) Sessions() *session.Manager { return a.sessions }

// Connect exposes the connection service.
func (a *App) Connect() *connect.Service { return a.connect }

// Store exposes the SQLite store.
func (a *App) Store() *storage.Store { return a.store }

// Audit exposes the audit logger.
func (a *App) Audit() *audit.Logger { return a.audit }

// Reload re-reads the configuration and rebinds the derived services.
func (a *App) Reload(ctx context.Context) error {
	if err := a.cfg.Reload(ctx); err != nil {
		return err
	}
	return a.rebind(a.cfg.Snapshot())
}

// Close stops sessions, the credential store, audit and storage.
func (a *App) Close() error {
	a.closeOnce.Do(func() {
		if a.diag != nil {
			a.diag.close()
		}
		if a.history != nil {
			a.history.stop()
		}
		if a.tasks != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			a.tasks.Shutdown(ctx)
			cancel()
		}
		if a.forward != nil {
			a.forward.CloseTunnels()
		}
		if a.containers != nil {
			a.containers.CloseShells()
		}
		if a.sessions != nil {
			_ = a.sessions.Close()
		}
		if a.audit != nil {
			if err := a.audit.Close(); err != nil {
				a.closeErr = err
			}
		}
		if a.vault != nil {
			_ = a.vault.Close()
		}
		if a.store != nil {
			if err := a.store.Close(); err != nil && a.closeErr == nil {
				a.closeErr = err
			}
		}
	})
	return a.closeErr
}

// InventoryPolicy returns a matching registry and engine from one configuration snapshot.
func (a *App) InventoryPolicy() (*host.Registry, *policy.Engine) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.hosts, a.engine
}
