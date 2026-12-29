package daemonclient_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/approval"
	"mssh/internal/config"
	"mssh/internal/daemon"
	"mssh/internal/daemon/api"
	"mssh/internal/daemonclient"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/sshtest"
	"mssh/internal/wire"
)

const dcAutomationExtra = `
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
services:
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
`

func startAutomationHarness(t *testing.T) *harness {
	t.Helper()
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{
		Hostname: "node",
		Users:    []sshtest.User{{Name: "ops", Password: "ops-pass"}},
	})
	dataDir, err := os.MkdirTemp("/tmp", "mssh-dcauto-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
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
`, srv.Port())+dcAutomationExtra)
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
	h := &harness{dataDir: dataDir, d: d, app: a, api: api.Register(d, a)}
	t.Cleanup(h.api.Close)
	t.Cleanup(func() { _ = d.Stop(context.Background()) })
	if err := d.Start(ctx); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	return h
}

func TestDaemonClientAutomationMethods(t *testing.T) {
	h := startAutomationHarness(t)
	ctx := context.Background()
	agent, err := daemonclient.New(ctx, daemonclient.Options{DataDir: h.dataDir, Name: "agent-auto", Kind: "mcp", Version: "test", Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("agent client: %v", err)
	}
	t.Cleanup(func() { _ = agent.Close() })
	human, err := daemonclient.New(ctx, daemonclient.Options{DataDir: h.dataDir, Name: "boss-human", Kind: "cli", Human: true, Version: "test", Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("human client: %v", err)
	}
	t.Cleanup(func() { _ = human.Close() })

	commands, err := human.CommandList(ctx)
	if err != nil || len(commands) != 1 || commands[0].Name != "greet" {
		t.Fatalf("CommandList = %+v, err = %v", commands, err)
	}
	// Approval-required errors travel with the approval id.
	_, err = agent.CommandRun(ctx, wire.CommandRunRequest{Name: "greet"})
	if errcode.Code(err) != errcode.CodeApprovalRequired {
		t.Fatalf("CommandRun agent = %v", err)
	}
	var aid *daemonclient.ApprovalIDError
	if !errors.As(err, &aid) || aid.ID == "" {
		t.Fatalf("want ApprovalIDError, got %v", err)
	}
	if _, err := h.app.Approvals().Decide(ctx, aid.ID, approval.Approver{ID: "boss-human", Human: true}, true, "ok"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	run, err := agent.CommandRun(ctx, wire.CommandRunRequest{Name: "greet", ApprovalID: aid.ID})
	if err != nil || run.Status != "succeeded" || !strings.Contains(run.Output, "hello world") {
		t.Fatalf("CommandRun = %+v, err = %v", run, err)
	}

	services, err := human.ServiceList(ctx)
	if err != nil || len(services) != 1 || services[0].Name != "remote-unit" {
		t.Fatalf("ServiceList = %+v, err = %v", services, err)
	}
	svc, err := human.ServiceExecute(ctx, wire.ServiceRequest{Service: "remote-unit", Environment: "prod", Operation: "status"})
	if err != nil || svc.Kind != "systemd" || svc.Operation != "status" {
		t.Fatalf("ServiceExecute = %+v, err = %v", svc, err)
	}

	batchReq := wire.BatchRequest{Command: "echo batch-ok", Names: []string{"node"}, Strategy: "serial"}
	plan, err := human.BatchPlan(ctx, batchReq)
	if err != nil || plan.Digest == "" || plan.Plan == nil || len(plan.Plan.Targets) != 1 {
		t.Fatalf("BatchPlan = %+v, err = %v", plan, err)
	}
	batchReq.PlanHash = plan.Digest
	_, err = agent.BatchExecute(ctx, batchReq)
	if errcode.Code(err) != errcode.CodeApprovalRequired {
		t.Fatalf("agent BatchExecute = %v", err)
	}
	humanResult, err := human.BatchExecute(ctx, batchReq)
	if err != nil || humanResult.Status != "succeeded" || humanResult.Succeeded != 1 || !strings.Contains(humanResult.Targets[0].Output, "batch-ok") {
		t.Fatalf("BatchExecute = %+v, err = %v", humanResult, err)
	}

	workflows, err := human.WorkflowList(ctx)
	if err != nil || len(workflows) != 1 || workflows[0].Name != "rollout" {
		t.Fatalf("WorkflowList = %+v, err = %v", workflows, err)
	}
	wfPlan, err := human.WorkflowPlan(ctx, wire.WorkflowPlanRequest{Workflow: "rollout"})
	if err != nil || wfPlan.Digest == "" || len(wfPlan.Steps) != 1 {
		t.Fatalf("WorkflowPlan = %+v, err = %v", wfPlan, err)
	}
	wf, err := human.WorkflowRun(ctx, wire.WorkflowRequest{Workflow: "rollout", PlanHash: wfPlan.Digest})
	if err != nil || wf.Result == nil || wf.Result.Status != "succeeded" || !strings.Contains(wf.Result.Steps[0].Output, "step-world") {
		t.Fatalf("WorkflowRun = %+v, err = %v", wf, err)
	}
}
