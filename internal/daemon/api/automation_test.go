package api_test

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"mssh/internal/app"
	"mssh/internal/batch"
	"mssh/internal/config"
	"mssh/internal/daemon"
	"mssh/internal/daemon/api"
	"mssh/internal/errcode"
	"mssh/internal/ipc"
	"mssh/internal/policy"
	"mssh/internal/sshtest"
	"mssh/internal/wire"
)

const apiAutomationExtra = `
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
    command: "echo careful-now"
    confirm: true
    targets: [node]
services:
  - name: sleeper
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

func startAutomationHarness(t *testing.T) *harness {
	t.Helper()
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{
		Hostname: "node",
		Users:    []sshtest.User{{Name: "ops", Password: "ops-pass"}},
	})
	dataDir := shortDataDir(t)
	writeFile(t, dataDir, "config.yaml", fmt.Sprintf(`
version: 1
mode: operations
credential_store:
  backend: file
hosts:
  - name: node
    address: 127.0.0.1
    port: %d
    user: ops
    credentials:
      password: node-pw
`, srv.Port())+apiAutomationExtra)
	writeFile(t, dataDir, "known_hosts", strings.Join(env.KnownHostsLines(), "\n")+"\n")
	seedVault(t, dataDir)
	loader := config.NewLoader(config.LoaderOptions{DataDir: dataDir})
	cfg, err := config.NewManager(config.ManagerOptions{Loader: loader})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	ctx := context.Background()
	a, err := app.Open(ctx, app.Options{DataDir: dataDir, Config: cfg})
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	a.SetConfirmHuman(func(_ context.Context, c policy.ClientInfo, _ app.Subject) (bool, error) { return c.Human, nil })

	d, err := daemon.New(daemon.Options{VerifyHuman: func(context.Context, string, bool) bool { return true },
		DataDir:   dataDir,
		Version:   "test",
		Clients:   daemon.NewMemoryClientStore(),
		Approvals: a.Approvals(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{d: d, app: a, api: api.Register(d, a), root: env.Root()}
	t.Cleanup(h.api.Close)
	t.Cleanup(func() { _ = d.Stop(context.Background()) })
	if err := d.Start(ctx); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	h.cliID, h.cliTk = register(t, d.Addr(), "tester", "cli", true)
	h.mcpID, h.mcpTk = register(t, d.Addr(), "agent-a", "mcp", true)
	h.cli = mustDial(t, d.Addr(), h.cliID, h.cliTk)
	h.mcp = mustDial(t, d.Addr(), h.mcpID, h.mcpTk)
	return h
}

// approvalIDFrom extracts the approval id from an APPROVAL_REQUIRED error.
func approvalIDFrom(t *testing.T, err error) string {
	t.Helper()
	wantCode(t, err, errcode.CodeApprovalRequired)
	var ie *ipc.Error
	if !errors.As(err, &ie) {
		t.Fatalf("error type %T", err)
	}
	data, _ := ie.Data.(map[string]any)
	id, _ := data["approval_id"].(string)
	if id == "" {
		t.Fatalf("approval id missing from %v", ie.Data)
	}
	return id
}

//nolint:revive // test helpers keep *testing.T first.
func approve(t *testing.T, h *harness, ctx context.Context, id string) {
	t.Helper()
	var decided daemon.ApprovalItem
	mustCall(t, h.cli, ctx, "approval.decide", map[string]any{"id": id, "approve": true, "reason": "ok"}, &decided)
	if decided.Status != "approved" {
		t.Fatalf("approval not approved: %+v", decided)
	}
}

func TestCommandAndServiceAPIRoutes(t *testing.T) {
	h := startAutomationHarness(t)
	ctx := context.Background()

	var commands []wire.CommandInfo
	mustCall(t, h.cli, ctx, "command.list", nil, &commands)
	if len(commands) != 2 || commands[0].Name != "greet" || len(commands[0].Params) != 1 || !commands[1].Confirm {
		t.Fatalf("command.list = %+v", commands)
	}

	// Agent quick command: approval required, then consumed once.
	var run wire.CommandRunResponse
	err := call(t, h.mcp, ctx, "command.run", wire.CommandRunRequest{Name: "greet"}, &run)
	approvalID := approvalIDFrom(t, err)
	var approvals []wire.ApprovalInfo
	mustCall(t, h.cli, ctx, "approval.list", nil, &approvals)
	if len(approvals) != 1 || approvals[0].ID != approvalID || approvals[0].Action != policy.ActionCommandRun || approvals[0].Requester != "agent-a" {
		t.Fatalf("approvals = %+v", approvals)
	}
	approve(t, h, ctx, approvalID)
	mustCall(t, h.mcp, ctx, "command.run", wire.CommandRunRequest{Name: "greet", ApprovalID: approvalID}, &run)
	if run.TaskID == "" || run.Status != "succeeded" || run.ExitCode != 0 || !strings.Contains(run.Output, "hello world") || run.Host != "node" {
		t.Fatalf("command.run = %+v", run)
	}
	// A consumed approval cannot be replayed.
	err = call(t, h.mcp, ctx, "command.run", wire.CommandRunRequest{Name: "greet", ApprovalID: approvalID}, &run)
	if err == nil {
		t.Fatal("replayed approval must fail")
	}
	if err != nil && strings.Contains(err.Error(), "world-approval") {
		t.Fatalf("unexpected error: %v", err)
	}

	// Human inline confirmation works through the daemon API.
	var confirmed wire.CommandRunResponse
	mustCall(t, h.cli, ctx, "command.run", wire.CommandRunRequest{Name: "careful"}, &confirmed)
	if confirmed.Status != "succeeded" || !strings.Contains(confirmed.Output, "careful-now") {
		t.Fatalf("confirmed command = %+v", confirmed)
	}

	// Service listing and status via a local process binding.
	var services []wire.ServiceInfo
	mustCall(t, h.cli, ctx, "service.list", nil, &services)
	if len(services) != 2 {
		t.Fatalf("service.list = %+v", services)
	}
	proc := exec.Command("sleep", "57")
	if err := proc.Start(); err != nil {
		t.Fatalf("start process: %v", err)
	}
	defer func() { _ = proc.Process.Kill(); _, _ = proc.Process.Wait() }()
	var status wire.ServiceResponse
	mustCall(t, h.cli, ctx, "service.execute", wire.ServiceRequest{Service: "sleeper", Environment: "local", Operation: "status"}, &status)
	if status.Kind != "process" || status.Operation != "status" || status.ExitCode != 0 || strings.TrimSpace(status.Output) == "" {
		t.Fatalf("service status = %+v", status)
	}
	var remote wire.ServiceResponse
	mustCall(t, h.cli, ctx, "service.execute", wire.ServiceRequest{Service: "remote-unit", Environment: "prod", Operation: "status"}, &remote)
	if remote.Kind != "systemd" || remote.ExitCode == 0 {
		t.Fatalf("remote service status = %+v", remote)
	}
	err = call(t, h.cli, ctx, "service.execute", wire.ServiceRequest{Service: "ghost", Environment: "local", Operation: "status"}, &remote)
	wantCode(t, err, errcode.CodeNotFound)
}

func TestBatchAndWorkflowAPIRoutes(t *testing.T) {
	h := startAutomationHarness(t)
	ctx := context.Background()

	var plan wire.BatchPlan
	mustCall(t, h.cli, ctx, "batch.plan", wire.BatchRequest{Command: "echo batch-ok", Names: []string{"node"}, Strategy: "serial"}, &plan)
	if plan.Digest == "" || plan.Plan == nil || len(plan.Plan.Targets) != 1 || plan.Plan.Targets[0].Name != "node" {
		t.Fatalf("batch.plan = %+v", plan)
	}
	// Run without approval asks for plan.execute approval bound to the digest.
	var result batch.Result
	req := wire.BatchRequest{Command: "echo batch-ok", Names: []string{"node"}, Strategy: "serial", PlanHash: plan.Digest}
	err := call(t, h.mcp, ctx, "batch.execute", req, &result)
	approvalID := approvalIDFrom(t, err)
	approve(t, h, ctx, approvalID)
	req.ApprovalID = approvalID
	mustCall(t, h.mcp, ctx, "batch.execute", req, &result)
	if result.Status != "succeeded" || result.Succeeded != 1 || len(result.Targets) != 1 || !strings.Contains(result.Targets[0].Output, "batch-ok") {
		t.Fatalf("batch.execute = %+v", result)
	}
	// Plan hash mismatch is rejected.
	err = call(t, h.mcp, ctx, "batch.execute", wire.BatchRequest{Command: "echo batch-ok", Names: []string{"node"}, Strategy: "serial", PlanHash: "bogus"}, &result)
	wantCode(t, err, errcode.CodeInvalidArgument)

	var workflows []wire.WorkflowInfo
	mustCall(t, h.cli, ctx, "workflow.list", nil, &workflows)
	if len(workflows) != 1 || workflows[0].Name != "rollout" || len(workflows[0].Steps) != 2 {
		t.Fatalf("workflow.list = %+v", workflows)
	}
	var wfPlan wire.WorkflowPlan
	mustCall(t, h.mcp, ctx, "workflow.plan", wire.WorkflowPlanRequest{Workflow: "rollout", Params: map[string]string{"who": "pilot"}}, &wfPlan)
	if wfPlan.Digest == "" || len(wfPlan.Steps) != 2 {
		t.Fatalf("workflow.plan = %+v", wfPlan)
	}
	var wfRes wire.WorkflowResult
	wfReq := wire.WorkflowRequest{Workflow: "rollout", Params: map[string]string{"who": "pilot"}, PlanHash: wfPlan.Digest}
	err = call(t, h.mcp, ctx, "workflow.run", wfReq, &wfRes)
	wfApproval := approvalIDFrom(t, err)
	approve(t, h, ctx, wfApproval)
	wfReq.ApprovalID = wfApproval
	mustCall(t, h.mcp, ctx, "workflow.run", wfReq, &wfRes)
	if wfRes.Result == nil || wfRes.Result.Status != "succeeded" || len(wfRes.Result.Steps) != 2 || !strings.Contains(wfRes.Result.Steps[1].Output, "second-pilot") {
		t.Fatalf("workflow.run = %+v", wfRes.Result)
	}
	// Unknown workflow and actions surface stable code errors.
	err = call(t, h.mcp, ctx, "workflow.plan", wire.WorkflowPlanRequest{Workflow: "ghost"}, &wfPlan)
	wantCode(t, err, errcode.CodeNotFound)
	err = call(t, h.mcp, ctx, "command.run", wire.CommandRunRequest{Name: "ghost"}, &wire.CommandRunResponse{})
	wantCode(t, err, errcode.CodeNotFound)
}
