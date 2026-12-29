package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"mssh/internal/approval"
	"mssh/internal/audit"
	"mssh/internal/changeplan"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

// PlanKindSync freezes a previewed file synchronisation. A plan freezes one
// previewed operation so it can be queried, approved, executed or cancelled
// as a single unit (Q97, Q131).
const PlanKindSync = "sync"

// planAuditAction is the approval action recorded for a plan and checked
// against policy before execution.
const planAuditAction = policy.ActionPlanExecute

// planStore adapts the shared storage key/value table to changeplan.Store.
type planStore struct {
	prefix string
	put    func(ctx context.Context, key string, value []byte) error
	list   func(ctx context.Context, prefix string) (map[string][]byte, error)
}

func (s *planStore) Load(ctx context.Context) ([]changeplan.Plan, error) {
	kv, err := s.list(ctx, s.prefix)
	if err != nil {
		return nil, err
	}
	out := make([]changeplan.Plan, 0, len(kv))
	for _, raw := range kv {
		var p changeplan.Plan
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, fmt.Errorf("app: decode stored change plan: %w", err)
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *planStore) Save(ctx context.Context, p changeplan.Plan) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return s.put(ctx, s.prefix+p.ID, b)
}

// planRequest is the frozen payload persisted with a plan. It records the
// operation kind and the exact arguments the preview was computed from.
type planFrozen struct {
	Kind string       `json:"kind"`
	Sync *SyncRequest `json:"sync,omitempty"`
	Plan *SyncPlan    `json:"plan,omitempty"`
}

// PlanCreateRequest asks the daemon to preview an operation, freeze it into
// a plan and queue its approval.
type PlanCreateRequest struct {
	Kind string       `json:"kind"`
	Sync *SyncRequest `json:"sync,omitempty"`
}

// planApprovalSubject is the human-readable summary attached to the approval
// item; the content hash in PlanHash binds the real bytes.
type planApprovalSubject struct {
	PlanHash    string `json:"plan_hash"`
	Kind        string `json:"kind"`
	Revision    string `json:"revision"`
	Source      string `json:"source,omitempty"`
	Destination string `json:"destination,omitempty"`
	Changes     int    `json:"changes"`
}

func planErr(err error) error {
	switch {
	case errors.Is(err, changeplan.ErrNotFound):
		return errcode.Wrap(errcode.CodePlanNotFound, "change plan not found", err)
	case errors.Is(err, changeplan.ErrExpired):
		return errcode.Wrap(errcode.CodePlanExpired, "change plan expired; create a new plan", err)
	case errors.Is(err, changeplan.ErrConflict):
		return errcode.Wrap(errcode.CodePlanConflict, "change plan is already running or finished", err)
	case errors.Is(err, changeplan.ErrTerminal):
		return errcode.Wrap(errcode.CodePlanConflict, "change plan already finished", err)
	case errors.Is(err, changeplan.ErrInvalid):
		return errcode.Wrap(errcode.CodeInvalidArgument, "invalid change plan", err)
	}
	return err
}

// revision returns the configuration revision the daemon is serving.
func (a *App) revision() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.snap == nil {
		return ""
	}
	return a.snap.Revision
}

// CreatePlan previews the requested operation, freezes its arguments and
// preview result under a content hash and queues a human approval bound to
// that hash (Q97, Q131). No target is modified.
func (a *App) CreatePlan(ctx context.Context, client policy.ClientInfo, req PlanCreateRequest) (changeplan.Plan, error) {
	if strings.TrimSpace(client.Name) == "" {
		return changeplan.Plan{}, errcode.New(errcode.CodeInvalidArgument, "a registered client is required to create a plan")
	}
	if a.plans == nil {
		return changeplan.Plan{}, errcode.New(errcode.CodeUnavailable, "change plans are not available")
	}
	var frozen planFrozen
	var subject planApprovalSubject
	switch req.Kind {
	case PlanKindSync:
		if req.Sync == nil {
			return changeplan.Plan{}, errcode.New(errcode.CodeInvalidArgument, "sync plan requires a sync request")
		}
		r := *req.Sync
		r.ApprovalID = ""
		plan, err := a.Files().SyncPreview(PlanGrantContext(ctx, client), client, r)
		if err != nil {
			return changeplan.Plan{}, err
		}
		frozen = planFrozen{Kind: PlanKindSync, Sync: &r, Plan: &plan}
		subject = planApprovalSubject{Kind: PlanKindSync, Source: targetLabel(plan.Source), Destination: targetLabel(plan.Destination), Changes: len(plan.Changes)}
	default:
		return changeplan.Plan{}, errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("unknown plan kind %q", req.Kind))
	}
	revision := a.revision()
	hash, err := json.Marshal(frozen)
	if err != nil {
		return changeplan.Plan{}, err
	}
	diff, err := json.Marshal(frozen.Diff())
	if err != nil {
		return changeplan.Plan{}, err
	}
	sum := changeplan.ComputeHash(req.Kind, revision, hash, diff)
	subject.PlanHash = sum
	subject.Revision = revision
	subjectJSON, err := json.Marshal(subject)
	if err != nil {
		return changeplan.Plan{}, err
	}
	a.mu.RLock()
	approvals := a.approvals
	a.mu.RUnlock()
	if approvals == nil {
		return changeplan.Plan{}, errcode.New(errcode.CodeUnavailable, "approvals are not available")
	}
	item, err := approvals.Request(ctx, approval.Request{
		Requester: client.Name,
		Action:    planAuditAction,
		Subject:   string(subjectJSON),
		Reason:    "change plan " + req.Kind,
		Scope:     approval.ScopePlan,
		PlanHash:  sum,
		TTL:       changeplan.DefaultTTL,
	})
	if err != nil {
		return changeplan.Plan{}, err
	}
	p, err := a.plans.Create(ctx, changeplan.Spec{
		Owner:      client.Name,
		Kind:       req.Kind,
		Revision:   revision,
		Hash:       sum,
		ApprovalID: item.ID,
		Frozen:     hash,
		Diff:       diff,
	})
	if err != nil {
		return changeplan.Plan{}, planErr(err)
	}
	a.auditPlan(ctx, client, "plan.create", p.ID, string(policy.Ask), "ok", map[string]string{
		"kind": p.Kind, "hash": p.Hash, "revision": p.Revision, "status": string(p.Status),
	}, p.ApprovalID)
	return p, nil
}

// Diff returns the previewed changes stored in a frozen plan payload.
func (f planFrozen) Diff() any {
	switch f.Kind {
	case PlanKindSync:
		if f.Plan != nil {
			return f.Plan.Changes
		}
	}
	return nil
}

func targetLabel(t Target) string {
	if t.Host == "" {
		return t.Path
	}
	return t.Host + ":" + t.Path
}

// GetPlan returns one plan owned by client, settling expiry.
func (a *App) GetPlan(ctx context.Context, client policy.ClientInfo, id string) (changeplan.Plan, error) {
	if a.plans == nil {
		return changeplan.Plan{}, errcode.New(errcode.CodeUnavailable, "change plans are not available")
	}
	p, err := a.plans.Get(ctx, id, client.Name)
	if err != nil {
		return changeplan.Plan{}, planErr(err)
	}
	return p, nil
}

// ListPlans lists the plans owned by client.
func (a *App) ListPlans(ctx context.Context, client policy.ClientInfo) ([]changeplan.Plan, error) {
	if a.plans == nil {
		return nil, errcode.New(errcode.CodeUnavailable, "change plans are not available")
	}
	plans, err := a.plans.List(ctx, client.Name)
	if err != nil {
		return nil, planErr(err)
	}
	return plans, nil
}

// CancelPlan cancels a pending plan or requests cancellation of a running
// one. Repeating cancellation is idempotent.
func (a *App) CancelPlan(ctx context.Context, client policy.ClientInfo, id string) (changeplan.Plan, error) {
	if a.plans == nil {
		return changeplan.Plan{}, errcode.New(errcode.CodeUnavailable, "change plans are not available")
	}
	p, err := a.plans.Cancel(ctx, id, client.Name)
	if err != nil {
		mapped := planErr(err)
		if errcode.Code(mapped) == errcode.CodePlanConflict {
			a.auditPlan(ctx, client, "plan.cancel", id, "", "denied", map[string]string{"reason": "already finished"}, "")
		}
		return changeplan.Plan{}, mapped
	}
	a.auditPlan(ctx, client, "plan.cancel", p.ID, "", "ok", map[string]string{
		"kind": p.Kind, "hash": p.Hash, "status": string(p.Status), "cancel_requested": fmt.Sprint(p.CancelRequested),
	}, p.ApprovalID)
	return p, nil
}

// ApplyPlan executes a frozen plan after re-checking configuration revision,
// policy and the human approval bound to the plan hash (Q97, Q131). Only one
// execution can start; a concurrent cancel wins and both report cancelled.
// Frozen arguments are executed, never client-supplied ones.
func (a *App) ApplyPlan(ctx context.Context, client policy.ClientInfo, id string) (changeplan.Plan, error) {
	if a.plans == nil {
		return changeplan.Plan{}, errcode.New(errcode.CodeUnavailable, "change plans are not available")
	}
	p, err := a.plans.Get(ctx, id, client.Name)
	if err != nil {
		return changeplan.Plan{}, planErr(err)
	}
	switch p.Status {
	case changeplan.Pending:
	case changeplan.Expired:
		return p, planErr(changeplan.ErrExpired)
	default:
		return p, planErr(changeplan.ErrTerminal)
	}
	if p.CancelRequested {
		return p, planErr(changeplan.ErrConflict)
	}
	if p.Revision != "" && p.Revision != a.revision() {
		a.auditPlan(ctx, client, "plan.apply", p.ID, "", "denied", map[string]string{
			"kind": p.Kind, "hash": p.Hash, "reason": "configuration changed since plan creation",
		}, p.ApprovalID)
		return p, errcode.New(errcode.CodePlanConflict, "configuration changed since the plan was created; create a new plan")
	}
	a.mu.RLock()
	engine := a.engine
	approvals := a.approvals
	a.mu.RUnlock()
	if engine == nil || approvals == nil {
		return p, errcode.New(errcode.CodeUnavailable, "policy or approvals are not available")
	}
	dec := engine.Decide(policy.Request{Action: policy.ActionPlanExecute, Client: client})
	if dec.Effect == policy.Deny {
		a.auditPlan(ctx, client, "plan.apply", p.ID, "deny", "denied", map[string]string{
			"kind": p.Kind, "hash": p.Hash, "reason": dec.Reason,
		}, p.ApprovalID)
		return p, errcode.New(errcode.CodePermissionDenied, "plan execution is denied by policy")
	}
	item, err := approvals.Get(ctx, p.ApprovalID)
	if err != nil {
		return p, errcode.New(errcode.CodePermissionDenied, "the approval for this plan is not available")
	}
	if item.Status == approval.StatusPending {
		if !item.ExpiresAt.IsZero() && !a.now().Before(item.ExpiresAt) {
			return p, errcode.New(errcode.CodePermissionDenied, "the approval for this plan expired")
		}
		a.auditPlan(ctx, client, "plan.apply", p.ID, "ask", "denied", map[string]string{
			"kind": p.Kind, "hash": p.Hash, "reason": "waiting for approval",
		}, p.ApprovalID)
		return p, &ApprovalRequiredError{ApprovalID: item.ID, Item: item}
	}
	if item.Status != approval.StatusApproved {
		a.auditPlan(ctx, client, "plan.apply", p.ID, "ask", "denied", map[string]string{
			"kind": p.Kind, "hash": p.Hash, "reason": "approval not granted", "approval_status": string(item.Status),
		}, p.ApprovalID)
		return p, errcode.New(errcode.CodePermissionDenied, "plan approval was not granted")
	}
	if item.PlanHash != p.Hash {
		a.auditPlan(ctx, client, "plan.apply", p.ID, "ask", "denied", map[string]string{
			"kind": p.Kind, "hash": p.Hash, "reason": "approval does not match plan content",
		}, p.ApprovalID)
		return p, errcode.New(errcode.CodePermissionDenied, "plan approval does not match the frozen plan")
	}
	if err := a.checkAuditHealth(ctx, audit.Record{
		Time: a.now(), Class: audit.ClassSecurity, Actor: actorOf(client),
		Action: "plan.apply", Target: p.ID, Decision: "allow", Result: "checking",
		ApprovalID: p.ApprovalID, Detail: map[string]string{"kind": p.Kind, "hash": p.Hash},
	}); err != nil {
		return p, err
	}
	if _, err := approvals.Consume(ctx, p.ApprovalID, p.Hash); err != nil && !errors.Is(err, approval.ErrAlreadyUsed) {
		if errors.Is(err, approval.ErrExpired) || errors.Is(err, approval.ErrNotApproved) || errors.Is(err, approval.ErrPlanChanged) {
			a.auditPlan(ctx, client, "plan.apply", p.ID, "ask", "denied", map[string]string{
				"kind": p.Kind, "hash": p.Hash, "reason": err.Error(),
			}, p.ApprovalID)
			return p, classifyApprovalErr(err)
		}
		return p, err
	}
	runCtx, running, err := a.plans.Begin(ctx, id, client.Name)
	if err != nil {
		return p, planErr(err)
	}
	pctx := PlanGrantContext(runCtx, client)
	var result json.RawMessage
	var execErr error
	switch running.Kind {
	case PlanKindSync:
		var frozen planFrozen
		if err := json.Unmarshal(running.Frozen, &frozen); err != nil || frozen.Plan == nil {
			execErr = errcode.New(errcode.CodeInvalidArgument, "stored plan payload is invalid")
		} else {
			var summary any
			summary, execErr = a.Files().SyncExecute(pctx, client, *frozen.Plan, "")
			if execErr == nil {
				result, err = json.Marshal(summary)
				if err != nil {
					execErr = err
				}
			}
		}
	default:
		execErr = errcode.New(errcode.CodeInvalidArgument, "unsupported plan kind")
	}
	status := changeplan.Applied
	errMsg := ""
	if execErr != nil {
		status = changeplan.Failed
		errMsg = a.redact.Text(execErr.Error())
	}
	final, ferr := a.plans.Finish(context.WithoutCancel(ctx), running.ID, status, result, errMsg)
	if ferr != nil {
		return running, planErr(ferr)
	}
	auditResult := "ok"
	if final.Status == changeplan.Failed {
		auditResult = "error"
	}
	if final.Status != changeplan.Cancelled {
		a.auditPlan(ctx, client, "plan.apply", final.ID, string(dec.Effect), auditResult, map[string]string{
			"kind": final.Kind, "hash": final.Hash, "status": string(final.Status), "revision": final.Revision,
		}, final.ApprovalID)
	}
	if final.Status == changeplan.Cancelled {
		return final, nil
	}
	if execErr != nil {
		return final, execErr
	}
	return final, nil
}

func (a *App) auditPlan(ctx context.Context, client policy.ClientInfo, action, target, decision, result string, detail map[string]string, approvalID string) {
	d := make(map[string]string, len(detail)+1)
	for k, v := range detail {
		d[k] = v
	}
	d["plan_id"] = target
	a.logRecord(ctx, audit.Record{
		Time:       a.now(),
		Class:      audit.ClassSecurity,
		Actor:      actorOf(client),
		Action:     action,
		Target:     target,
		Decision:   decision,
		Result:     result,
		ApprovalID: approvalID,
		Detail:     d,
	})
}
