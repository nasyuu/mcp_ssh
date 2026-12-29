package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"mssh/internal/batch"
	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/task"
	"mssh/internal/wire"
)

// resolveBatchTargets freezes the selector of a batch request into the
// deterministic target list. A request without any selector is rejected
// rather than expanded to every configured host (Q50).
func (a *App) resolveBatchTargets(req wire.BatchRequest) ([]batch.Target, error) {
	if len(req.Names) == 0 && len(req.Groups) == 0 && len(req.Tags) == 0 && len(req.Attributes) == 0 {
		return nil, errcode.New(errcode.CodeInvalidArgument, "batch requires a target selector (names, groups, tags or attributes)")
	}
	hosts := a.Hosts()
	if hosts == nil {
		return nil, errcode.New(errcode.CodeUnavailable, "services not ready")
	}
	found := hosts.Find(host.Query{Names: req.Names, Groups: req.Groups, Tags: req.Tags, Attributes: req.Attributes})
	if len(found) == 0 {
		return nil, errcode.New(errcode.CodeNotFound, "no hosts matched the batch selector")
	}
	targets := make([]batch.Target, 0, len(found))
	for _, h := range found {
		targets = append(targets, batch.Target{Name: h.Name, Groups: h.Groups, Tags: h.Tags})
	}
	return batch.Freeze(targets), nil
}

func (a *App) buildBatchPlan(req wire.BatchRequest) (*wire.BatchPlan, string, error) {
	if strings.TrimSpace(req.Command) == "" {
		return nil, "", errcode.New(errcode.CodeInvalidArgument, "batch command is required")
	}
	targets, err := a.resolveBatchTargets(req)
	if err != nil {
		return nil, "", err
	}
	opts, err := batch.Normalize(batch.Options{
		Strategy: req.Strategy, Concurrency: req.Concurrency, BatchSize: req.BatchSize, Canary: req.Canary,
		Interval: req.Interval, FailureThreshold: req.FailureThreshold, FailureRatio: req.FailureRatio, OnPolicy: req.OnPolicy,
	})
	if err != nil {
		return nil, "", err
	}
	digest := batch.Digest(targets, "command="+req.Command, "strategy="+opts.Strategy,
		fmt.Sprintf("concurrency=%d", opts.Concurrency), fmt.Sprintf("batch_size=%d", opts.BatchSize),
		fmt.Sprintf("canary=%d", opts.Canary), "interval="+opts.Interval.String(),
		fmt.Sprintf("failure_threshold=%d", opts.FailureThreshold), fmt.Sprintf("failure_ratio=%g", opts.FailureRatio),
		"on_policy="+opts.OnPolicy)
	return &wire.BatchPlan{Plan: &batch.Plan{Targets: targets, Options: opts, Digest: digest}, Digest: digest}, digest, nil
}

// BatchPlan resolves and freezes a batch target set and computes the digest
// that binds a later approval to this exact plan.
func (a *App) BatchPlan(_ context.Context, _ policy.ClientInfo, req wire.BatchRequest) (*wire.BatchPlan, error) {
	plan, _, err := a.buildBatchPlan(req)
	return plan, err
}

func (a *App) authorizePlan(ctx context.Context, client policy.ClientInfo, action, target, digest, reason, approvalID string, detail map[string]string) error {
	req := policy.Request{Action: action, Client: client, Host: policy.HostInfo{Name: target}, Resource: digest}
	subject := Subject{Action: action, Target: target, Detail: detail}
	_, err := a.Authorize(ctx, req, subject, AuthorizeOptions{ApprovalID: approvalID, Reason: reason, PlanHash: digest})
	return err
}

// BatchExecute runs the frozen batch. The plan digest is checked against the
// caller's plan hash, the whole plan is approved once (Q131), and each target
// runs as an independent task under the plan grant; DENY decisions still
// block the target and are reported as policy_blocked.
func (a *App) BatchExecute(ctx context.Context, client policy.ClientInfo, req wire.BatchRequest) (*batch.Result, error) {
	wp, digest, err := a.buildBatchPlan(req)
	if err != nil {
		return nil, err
	}
	if req.PlanHash != "" && req.PlanHash != digest {
		return nil, errcode.New(errcode.CodeInvalidArgument, "plan hash does not match the current batch plan; re-plan and approve again")
	}
	names := make([]string, 0, len(wp.Plan.Targets))
	for _, t := range wp.Plan.Targets {
		names = append(names, t.Name)
	}
	detail := map[string]string{
		"command": a.Redactor().Text(req.Command),
		"hosts":   strings.Join(names, ","),
		"digest":  digest,
	}
	if err := a.authorizePlan(ctx, client, policy.ActionPlanExecute, "batch", digest, "batch: "+req.Command, req.ApprovalID, detail); err != nil {
		return nil, err
	}
	pctx := PlanGrantContext(ctx, client)
	runner := func(runCtx context.Context, target batch.Target) batch.Outcome {
		out := batch.Outcome{Target: target.Name}
		t, err := a.SubmitTask(PlanGrantContext(runCtx, client), client, TaskRequest{Request: task.Request{
			Spec:     task.Spec{Backend: task.BackendExec, Command: req.Command, Target: target.Name},
			Schedule: task.ScheduleSync,
		}})
		if err != nil {
			out.Status = "failed"
			out.Error = a.Redactor().Text(err.Error())
			if isPolicyError(err) {
				out.PolicyBlocked = true
			}
			return out
		}
		out.TaskID = string(t.ID)
		out.Status = normalizeOutcomeStatus(string(t.Status))
		if t.ExitCode != nil {
			out.ExitCode = *t.ExitCode
		}
		if t.Error != "" {
			out.Error = a.Redactor().Text(t.Error)
		}
		if eng := a.Tasks(); eng != nil {
			if view, verr := eng.Output(t.ID, task.ViewSpec{Mode: task.ViewTail, Lines: task.DefaultViewLines}); verr == nil {
				out.Output = a.Redactor().Text(string(view.Bytes))
			}
		}
		return out
	}
	res := batch.Execute(pctx, *wp.Plan, wp.Plan.Options, runner)
	return &res, nil
}

func normalizeOutcomeStatus(s string) string {
	switch s {
	case "succeeded", "failed", "unknown", "cancelled", "timed_out", "denied":
		return s
	default:
		return "failed"
	}
}

func isPolicyError(err error) bool {
	if err == nil {
		return false
	}
	var code *errcode.Error
	if errors.As(err, &code) {
		switch code.Code {
		case errcode.CodePermissionDenied, errcode.CodeApprovalRequired, errcode.CodeHumanRequired:
			return true
		}
	}
	return false
}

// CommandList lists quick commands.
func (a *App) CommandList(ctx context.Context) ([]wire.CommandInfo, error) {
	return a.Commands().List(ctx)
}

// CommandRun runs one quick command.
func (a *App) CommandRun(ctx context.Context, client policy.ClientInfo, req wire.CommandRunRequest) (*wire.CommandRunResponse, error) {
	return a.Commands().Run(ctx, client, req)
}
