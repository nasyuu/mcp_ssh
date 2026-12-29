package app_test

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"mssh/internal/app"
	"mssh/internal/approval"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/wire"
)

const automationExtra = `
commands:
  - name: greet
    description: greet a host
    command: "echo hello {{who}}"
    targets: [node]
    params:
      - name: who
        type: string
        required: true
        default: world
  - name: careful
    command: "echo careful-{{who}}"
    confirm: true
    targets: [node]
    params:
      - name: who
        type: string
        default: yes
  - name: secret-cmd
    command: "echo {{token}}"
    targets: [node]
    params:
      - name: token
        type: secret
        required: true
  - name: login-app
    login_profile: app
    targets: [node]
services:
  - name: sleeper
    description: local test process
    environments:
      local:
        kind: process
        process: "sleep 57"
  - name: remote-unit
    environments:
      prod:
        kind: systemd
        host: node
        unit: demo
workflows:
  - name: rollout
    description: two-step rollout
    params:
      - name: who
        type: string
        default: world
    steps:
      - id: first
        action:
          kind: exec
          host: node
          command: "echo step-{{who}}"
      - id: second
        when: "steps.first.status == \"succeeded\""
        action:
          kind: exec
          host: node
          command: "echo second-{{who}}"
`

func openAutomationApp(t *testing.T) (*fixture, *app.App) {
	t.Helper()
	f := newFixture(t, automationExtra)
	a := openApp(t, f)
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	return f, a
}

func humanClient() policy.ClientInfo {
	return policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
}

func agentClient() policy.ClientInfo {
	return policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
}

func confirmHook(a *app.App, allow bool) {
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return allow, nil })
}

func TestQuickCommandListAndRun(t *testing.T) {
	_, a := openAutomationApp(t)
	ctx := context.Background()

	list, err := a.CommandList(ctx)
	if err != nil {
		t.Fatalf("CommandList: %v", err)
	}
	if len(list) != 4 {
		t.Fatalf("want 4 commands, got %d: %+v", len(list), list)
	}
	byName := map[string]wire.CommandInfo{}
	for _, c := range list {
		byName[c.Name] = c
	}
	if byName["greet"].Description != "greet a host" || len(byName["greet"].Params) != 1 || !byName["careful"].Confirm || byName["login-app"].LoginProfile != "app" {
		t.Fatalf("unexpected command list: %+v", list)
	}

	// Shell quick command by an agent: approval is requested and then consumed.
	_, err = a.Commands().Run(ctx, policy.ClientInfo{Kind: "mcp", Name: "agent-a"}, wire.CommandRunRequest{Name: "greet"})
	var need *app.ApprovalRequiredError
	if !errors.As(err, &need) || need.ApprovalID == "" {
		t.Fatalf("want approval required, got %v", err)
	}
	if need.Item.Action != policy.ActionCommandRun || need.Item.Requester != "agent-a" {
		t.Fatalf("unexpected approval item: %+v", need.Item)
	}
	if _, err := a.Approvals().Decide(ctx, need.ApprovalID, approval.Approver{ID: "boss", Human: true}, true, "ok"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	resp, err := a.Commands().Run(ctx, agentClient(), wire.CommandRunRequest{Name: "greet", ApprovalID: need.ApprovalID})
	if err != nil {
		t.Fatalf("run greet: %v", err)
	}
	if resp.TaskID == "" || resp.Status != "succeeded" || resp.ExitCode != 0 || !strings.Contains(resp.Output, "hello world") {
		t.Fatalf("unexpected greet response: %+v", resp)
	}
	if !strings.Contains(resp.Command, "echo hello") || !strings.Contains(resp.Command, "world") {
		t.Fatalf("rendered command missing: %q", resp.Command)
	}

	// Unknown command and missing required parameter.
	if _, err := a.Commands().Run(ctx, agentClient(), wire.CommandRunRequest{Name: "nope"}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("unknown command: %v", err)
	}

	// Secret parameters are never interpolated into shell commands.
	_, err = a.Commands().Run(ctx, agentClient(), wire.CommandRunRequest{Name: "secret-cmd", Params: map[string]string{"token": "sekrit"}})
	if errcode.Code(err) == "" || !strings.Contains(err.Error(), "secret parameters") {
		t.Fatalf("want secret rejection, got %v", err)
	}
	if strings.Contains(err.Error(), "sekrit") {
		t.Fatalf("secret leaked in error: %v", err)
	}
}

func TestQuickCommandConfirmationAndLoginTemplate(t *testing.T) {
	_, a := openAutomationApp(t)
	ctx := context.Background()

	// confirm:true commands require an inline human confirmation.
	confirmHook(a, false)
	_, err := a.Commands().Run(ctx, humanClient(), wire.CommandRunRequest{Name: "careful", Params: map[string]string{"who": "now"}})
	if errcode.Code(err) != errcode.CodePermissionDenied || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("want declined, got %v", err)
	}
	confirmHook(a, true)
	resp, err := a.Commands().Run(ctx, humanClient(), wire.CommandRunRequest{Name: "careful", Params: map[string]string{"who": "now"}})
	if err != nil {
		t.Fatalf("confirmed command: %v", err)
	}
	if resp.Status != "succeeded" || !strings.Contains(resp.Output, "careful-now") {
		t.Fatalf("unexpected response: %+v", resp)
	}

	// A login-template quick command opens an interactive session with the profile applied.
	resp, err = a.Commands().Run(ctx, humanClient(), wire.CommandRunRequest{Name: "login-app"})
	if err != nil {
		t.Fatalf("login command: %v", err)
	}
	if !resp.Interactive || resp.SessionID == "" || resp.Status != "ready" {
		t.Fatalf("expected interactive session, got %+v", resp)
	}
	s, err := a.Sessions().Get(session.ID(resp.SessionID))
	if err != nil {
		t.Fatalf("session get: %v", err)
	}
	defer func() { _ = s.Close() }()
	layers := s.Layers()
	if len(layers) != 2 || layers[1].User != "appuser" {
		t.Fatalf("login template not applied: %+v", layers)
	}
}

func TestServiceFacade(t *testing.T) {
	_, a := openAutomationApp(t)
	ctx := context.Background()

	list, err := a.ServiceList(ctx)
	if err != nil {
		t.Fatalf("ServiceList: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("want 2 services, got %+v", list)
	}
	byName := map[string]wire.ServiceInfo{}
	for _, s := range list {
		byName[s.Name] = s
	}
	if len(byName["sleeper"].Environments) != 1 || byName["sleeper"].Environments[0].Kind != "process" || byName["remote-unit"].Environments[0].Kind != "systemd" || byName["remote-unit"].Environments[0].Host != "node" {
		t.Fatalf("unexpected service list: %+v", list)
	}

	// Local process status only observes (service.read is allowed).
	proc := exec.Command("sleep", "57")
	if err := proc.Start(); err != nil {
		t.Fatalf("start process: %v", err)
	}
	defer func() { _ = proc.Process.Kill(); _, _ = proc.Process.Wait() }()
	resp, err := a.ServiceExecute(ctx, humanClient(), wire.ServiceRequest{Service: "sleeper", Environment: "local", Operation: "status"})
	if err != nil {
		t.Fatalf("service status: %v", err)
	}
	if resp.Operation != "status" || resp.Kind != "process" || resp.ExitCode != 0 || strings.TrimSpace(resp.Output) == "" {
		t.Fatalf("unexpected service status: %+v", resp)
	}
	if _, err := a.ServiceExecute(ctx, humanClient(), wire.ServiceRequest{Service: "sleeper", Environment: "local", Operation: "logs"}); errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("want capability unavailable for process logs, got %v", err)
	}

	// Remote systemd status runs through the SSH fixture host.
	resp, err = a.ServiceExecute(ctx, humanClient(), wire.ServiceRequest{Service: "remote-unit", Environment: "prod", Operation: "status"})
	if err != nil {
		t.Fatalf("remote service status: %v", err)
	}
	if resp.Kind != "systemd" || resp.ExitCode == 0 {
		t.Fatalf("expected non-zero systemd status on fixture host, got %+v", resp)
	}

	// Restart is allowed for agents in operations mode by baseline policy.
	resp, err = a.ServiceExecute(ctx, agentClient(), wire.ServiceRequest{Service: "remote-unit", Environment: "prod", Operation: "restart"})
	if err != nil {
		t.Fatalf("service restart: %v", err)
	}
	if resp.Operation != "restart" {
		t.Fatalf("unexpected restart response: %+v", resp)
	}

	// Unknown service and environment.
	if _, err := a.ServiceExecute(ctx, humanClient(), wire.ServiceRequest{Service: "ghost", Environment: "local", Operation: "status"}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("unknown service: %v", err)
	}
	if _, err := a.ServiceExecute(ctx, humanClient(), wire.ServiceRequest{Service: "sleeper", Environment: "ghost", Operation: "status"}); errcode.Code(err) == "" {
		t.Fatalf("unknown environment must fail")
	}
}

func TestBatchFacade(t *testing.T) {
	_, a := openAutomationApp(t)
	ctx := context.Background()

	// Selection is required; an unknown name is rejected.
	if _, err := a.BatchPlan(ctx, humanClient(), wire.BatchRequest{Command: "echo x"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("missing selector: %v", err)
	}
	if _, err := a.BatchPlan(ctx, humanClient(), wire.BatchRequest{Command: "echo x", Names: []string{"ghost"}}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("unknown selector target: %v", err)
	}
	plan, err := a.BatchPlan(ctx, humanClient(), wire.BatchRequest{Command: "echo batch-{{nope}}", Names: []string{"node"}, Strategy: "serial"})
	if err != nil {
		t.Fatalf("batch plan: %v", err)
	}
	if plan.Digest == "" || plan.Plan == nil || len(plan.Plan.Targets) != 1 || plan.Plan.Targets[0].Name != "node" {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if plan.Plan.Options.Strategy != "serial" || plan.Plan.Options.Concurrency != 1 {
		t.Fatalf("unexpected plan options: %+v", plan.Plan.Options)
	}

	req := wire.BatchRequest{Command: "echo batch-{{nope}}", Names: []string{"node"}, Strategy: "serial"}
	// Plan hash mismatch is rejected before authorization.
	if _, err := a.BatchExecute(ctx, humanClient(), wire.BatchRequest{Command: req.Command, Names: req.Names, Strategy: req.Strategy, PlanHash: "deadbeef"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("plan hash mismatch: %v", err)
	}

	// Agent execution asks for plan.execute approval bound to the digest.
	_, err = a.BatchExecute(ctx, agentClient(), wire.BatchRequest{Command: req.Command, Names: req.Names, Strategy: req.Strategy, PlanHash: plan.Digest})
	var need *app.ApprovalRequiredError
	if !errors.As(err, &need) || need.Item.Action != policy.ActionPlanExecute {
		t.Fatalf("want plan approval, got %v", err)
	}
	if need.Item.PlanHash != plan.Digest {
		t.Fatalf("approval not bound to digest: %+v", need.Item)
	}
	if _, err := a.Approvals().Decide(ctx, need.ApprovalID, approval.Approver{ID: "boss", Human: true}, true, "ok"); err != nil {
		t.Fatalf("approve batch: %v", err)
	}
	result, err := a.BatchExecute(ctx, agentClient(), wire.BatchRequest{Command: req.Command, Names: req.Names, Strategy: req.Strategy, PlanHash: plan.Digest, ApprovalID: need.ApprovalID})
	if err != nil {
		t.Fatalf("batch execute: %v", err)
	}
	if result.Status != "succeeded" || result.Succeeded != 1 || result.Failed != 0 || len(result.Targets) != 1 {
		t.Fatalf("unexpected batch result: %+v", result)
	}
	if result.Targets[0].Target != "node" || result.Targets[0].Status != "succeeded" || result.Targets[0].ExitCode != 0 || !strings.Contains(result.Targets[0].Output, "batch-{{nope}}") || result.Targets[0].TaskID == "" {
		t.Fatalf("unexpected target outcome: %+v", result.Targets[0])
	}
}

func TestWorkflowFacade(t *testing.T) {
	_, a := openAutomationApp(t)
	ctx := context.Background()

	list, err := a.WorkflowList(ctx)
	if err != nil {
		t.Fatalf("WorkflowList: %v", err)
	}
	if len(list) != 1 || list[0].Name != "rollout" || len(list[0].Steps) != 2 || list[0].Steps[1].Kind != "exec" {
		t.Fatalf("unexpected workflow list: %+v", list)
	}
	plan, err := a.WorkflowPlan(ctx, humanClient(), wire.WorkflowPlanRequest{Workflow: "rollout", Params: map[string]string{"who": "pilot"}})
	if err != nil {
		t.Fatalf("workflow plan: %v", err)
	}
	if plan.Digest == "" || plan.Workflow != "rollout" || len(plan.Steps) != 2 {
		t.Fatalf("unexpected workflow plan: %+v", plan)
	}
	if _, err := a.WorkflowPlan(ctx, humanClient(), wire.WorkflowPlanRequest{Workflow: "ghost"}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("unknown workflow: %v", err)
	}

	// Plan hash mismatch is rejected.
	if _, err := a.WorkflowRun(ctx, humanClient(), wire.WorkflowRequest{Workflow: "rollout", Params: map[string]string{"who": "pilot"}, PlanHash: "bogus"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("workflow plan mismatch: %v", err)
	}

	// Agent run: workflow.run approval required, bound to the plan digest.
	_, err = a.WorkflowRun(ctx, agentClient(), wire.WorkflowRequest{Workflow: "rollout", Params: map[string]string{"who": "pilot"}, PlanHash: plan.Digest})
	var need *app.ApprovalRequiredError
	if !errors.As(err, &need) || need.Item.Action != policy.ActionWorkflowRun {
		t.Fatalf("want workflow approval, got %v", err)
	}
	if need.Item.PlanHash != plan.Digest {
		t.Fatalf("workflow approval not bound to digest: %+v", need.Item)
	}
	if _, err := a.Approvals().Decide(ctx, need.ApprovalID, approval.Approver{ID: "boss", Human: true}, true, "ok"); err != nil {
		t.Fatalf("approve workflow: %v", err)
	}
	res, err := a.WorkflowRun(ctx, agentClient(), wire.WorkflowRequest{Workflow: "rollout", Params: map[string]string{"who": "pilot"}, PlanHash: plan.Digest, ApprovalID: need.ApprovalID})
	if err != nil {
		t.Fatalf("workflow run: %v", err)
	}
	if res.Result == nil || res.Result.Status != "succeeded" || len(res.Result.Steps) != 2 {
		t.Fatalf("unexpected workflow result: %+v", res.Result)
	}
	if res.Result.Steps[0].Status != "succeeded" || !strings.Contains(res.Result.Steps[0].Output, "step-pilot") || res.Result.Steps[0].TaskID == "" {
		t.Fatalf("unexpected first step: %+v", res.Result.Steps[0])
	}
	if res.Result.Steps[1].Status != "succeeded" || !strings.Contains(res.Result.Steps[1].Output, "second-pilot") {
		t.Fatalf("unexpected second step: %+v", res.Result.Steps[1])
	}

	// Human inline confirmation executes without queued approvals; defaults are
	// resolved before the digest is computed.
	humanPlan, err := a.WorkflowPlan(ctx, humanClient(), wire.WorkflowPlanRequest{Workflow: "rollout"})
	if err != nil {
		t.Fatalf("human workflow plan: %v", err)
	}
	confirmHook(a, true)
	res, err = a.WorkflowRun(ctx, humanClient(), wire.WorkflowRequest{Workflow: "rollout", PlanHash: humanPlan.Digest})
	if err != nil {
		t.Fatalf("human workflow: %v", err)
	}
	if res.Result == nil || res.Result.Status != "succeeded" || !strings.Contains(res.Result.Steps[0].Output, "step-world") {
		t.Fatalf("unexpected human workflow result: %+v", res.Result)
	}
}

func TestServiceRestartRequiresApprovalInDebugMode(t *testing.T) {
	f := newFixtureWith(t, automationExtra, "debug")
	a := openApp(t, f)
	ctx := context.Background()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	_, err := a.ServiceExecute(ctx, agentClient(), wire.ServiceRequest{Service: "remote-unit", Environment: "prod", Operation: "restart"})
	var need *app.ApprovalRequiredError
	if !errors.As(err, &need) || need.Item.Action != policy.ActionServiceRestart {
		t.Fatalf("want service restart approval, got %v", err)
	}
	if _, err := a.Approvals().Decide(ctx, need.ApprovalID, approval.Approver{ID: "boss", Human: true}, true, "ok"); err != nil {
		t.Fatalf("approve restart: %v", err)
	}
	resp, err := a.ServiceExecute(ctx, agentClient(), wire.ServiceRequest{Service: "remote-unit", Environment: "prod", Operation: "restart", ApprovalID: need.ApprovalID})
	if err != nil {
		t.Fatalf("approved service restart: %v", err)
	}
	if resp.Operation != "restart" || resp.Kind != "systemd" {
		t.Fatalf("unexpected restart response: %+v", resp)
	}
}
