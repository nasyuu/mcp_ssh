package mcpserver_test

import (
	"context"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mssh/internal/batch"
	"mssh/internal/mcpserver"
	"mssh/internal/wire"
	"mssh/internal/workflow"
)

type automationBackend struct {
	*featureBackend
	commandResp  wire.CommandRunResponse
	serviceResp  wire.ServiceResponse
	serviceBatch []wire.ServiceInfo
	batchPlan    wire.BatchPlan
	batchResp    batch.Result
	workflowPlan wire.WorkflowPlan
	workflowResp wire.WorkflowResult
	workflows    []wire.WorkflowInfo
	commands     []wire.CommandInfo

	commandReq      wire.CommandRunRequest
	serviceReq      wire.ServiceRequest
	batchReq        wire.BatchRequest
	batchPlanReq    wire.BatchRequest
	workflowReq     wire.WorkflowRequest
	workflowPlanReq wire.WorkflowPlanRequest
	err             error
}

func (b *automationBackend) CommandList(_ context.Context) ([]wire.CommandInfo, error) {
	return b.commands, b.err
}

func (b *automationBackend) CommandRun(_ context.Context, req wire.CommandRunRequest) (*wire.CommandRunResponse, error) {
	b.commandReq = req
	if b.err != nil {
		return nil, b.err
	}
	out := b.commandResp
	return &out, nil
}

func (b *automationBackend) ServiceList(_ context.Context) ([]wire.ServiceInfo, error) {
	return b.serviceBatch, b.err
}

func (b *automationBackend) ServiceExecute(_ context.Context, req wire.ServiceRequest) (*wire.ServiceResponse, error) {
	b.serviceReq = req
	if b.err != nil {
		return nil, b.err
	}
	out := b.serviceResp
	return &out, nil
}

func (b *automationBackend) BatchPlan(_ context.Context, req wire.BatchRequest) (*wire.BatchPlan, error) {
	b.batchPlanReq = req
	if b.err != nil {
		return nil, b.err
	}
	out := b.batchPlan
	return &out, nil
}

func (b *automationBackend) BatchExecute(_ context.Context, req wire.BatchRequest) (*batch.Result, error) {
	b.batchReq = req
	if b.err != nil {
		return nil, b.err
	}
	out := b.batchResp
	return &out, nil
}

func (b *automationBackend) WorkflowList(_ context.Context) ([]wire.WorkflowInfo, error) {
	return b.workflows, b.err
}

func (b *automationBackend) WorkflowPlan(_ context.Context, req wire.WorkflowPlanRequest) (*wire.WorkflowPlan, error) {
	b.workflowPlanReq = req
	if b.err != nil {
		return nil, b.err
	}
	out := b.workflowPlan
	return &out, nil
}

func (b *automationBackend) WorkflowRun(_ context.Context, req wire.WorkflowRequest) (*wire.WorkflowResult, error) {
	b.workflowReq = req
	if b.err != nil {
		return nil, b.err
	}
	out := b.workflowResp
	return &out, nil
}

func startAutomationFeature(t *testing.T, b *automationBackend) *featureHarness {
	t.Helper()
	srv, err := mcpserver.New(mcpserver.Options{Backend: b, Preset: "deployment", Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "automation-client", Version: "1"}, nil)
	ct, st := mcp.NewInMemoryTransports()
	if _, err := srv.SDKServer().Connect(t.Context(), st, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	cs, err := client.Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() {
		_ = cs.Close()
		srv.Close()
	})
	return &featureHarness{f: b.featureBackend, cs: cs, srv: srv, cli: client}
}

func newAutomationBackend() *automationBackend {
	return &automationBackend{featureBackend: newFeatureBackend()}
}

func TestAutomationToolsAreRegistered(t *testing.T) {
	b := newAutomationBackend()
	h := startAutomationFeature(t, b)
	tools := map[string]bool{}
	for _, name := range h.srv.Tools() {
		tools[name] = true
	}
	for _, name := range []string{"mssh_command", "mssh_service", "mssh_batch", "mssh_workflow"} {
		if !tools[name] {
			t.Fatalf("deployment preset is missing %s: %v", name, h.srv.Tools())
		}
	}
	// Discovery describes the new tools with their schemas.
	res, _ := h.callTool(t, "mssh_discover", map[string]any{"action": "describe", "query": "mssh_workflow"})
	if !res.OK {
		t.Fatalf("describe workflow: %+v", res)
	}
	var d struct {
		Name        string         `json:"name"`
		InputSchema map[string]any `json:"input_schema"`
	}
	decodeData(t, res, &d)
	if d.Name != "mssh_workflow" || d.InputSchema["additionalProperties"] != false {
		t.Fatalf("describe = %+v", d)
	}
}

func TestCommandAndServiceTools(t *testing.T) {
	b := newAutomationBackend()
	h := startAutomationFeature(t, b)
	b.commands = []wire.CommandInfo{{Name: "greet", Description: "greet"}}
	b.commandResp = wire.CommandRunResponse{Name: "greet", Host: "node", TaskID: "t-1", Status: "succeeded", Output: "hello world"}
	res, _ := h.callTool(t, "mssh_command", map[string]any{"action": "list"})
	if !res.OK || len(b.commands) != 1 {
		t.Fatalf("command list: %+v", res)
	}
	res, _ = h.callTool(t, "mssh_command", map[string]any{"action": "run", "name": "greet", "host": "node", "params": map[string]any{"who": "world"}, "approval_id": "ap-1"})
	if !res.OK {
		t.Fatalf("command run: %+v", res)
	}
	if b.commandReq.Name != "greet" || b.commandReq.Host != "node" || b.commandReq.Params["who"] != "world" || b.commandReq.ApprovalID != "ap-1" {
		t.Fatalf("command request = %+v", b.commandReq)
	}
	res, raw := h.callTool(t, "mssh_command", map[string]any{"action": "run"})
	if res.OK || raw == nil || !raw.IsError {
		t.Fatalf("run without name must fail: %+v", res)
	}

	b.serviceBatch = []wire.ServiceInfo{{Name: "web", Environments: []wire.ServiceEnvironmentInfo{{Name: "prod", Kind: "systemd", Host: "node"}}}}
	b.serviceResp = wire.ServiceResponse{Service: "web", Environment: "prod", Operation: "status", Kind: "systemd", Output: "active"}
	res, _ = h.callTool(t, "mssh_service", map[string]any{"action": "list"})
	if !res.OK {
		t.Fatalf("service list: %+v", res)
	}
	res, _ = h.callTool(t, "mssh_service", map[string]any{"action": "status", "service": "web", "environment": "prod"})
	if !res.OK || b.serviceReq.Service != "web" || b.serviceReq.Environment != "prod" || b.serviceReq.Operation != "status" {
		t.Fatalf("service status: %+v req=%+v", res, b.serviceReq)
	}
	res, _ = h.callTool(t, "mssh_service", map[string]any{"action": "logs", "service": "web", "environment": "prod", "tail": 20})
	if !res.OK || b.serviceReq.Operation != "logs" {
		t.Fatalf("service logs: %+v", res)
	}
	res, _ = h.callTool(t, "mssh_service", map[string]any{"action": "status"})
	if res.OK {
		t.Fatalf("service status without service must fail")
	}
	res, _ = h.callTool(t, "mssh_service", map[string]any{"action": "explode", "service": "web", "environment": "prod"})
	if res.OK {
		t.Fatalf("unknown service action must fail")
	}
	// Backend errors surface as isError results.
	b.err = context.DeadlineExceeded
	res, raw = h.callTool(t, "mssh_service", map[string]any{"action": "restart", "service": "web", "environment": "prod"})
	if res.OK || raw == nil || !raw.IsError {
		t.Fatalf("backend error must surface: %+v", res)
	}
	b.err = nil
}

func TestBatchToolPlanAndExecute(t *testing.T) {
	b := newAutomationBackend()
	h := startAutomationFeature(t, b)
	b.batchPlan = wire.BatchPlan{Digest: "abc123", Plan: &batch.Plan{Targets: []batch.Target{{Name: "node"}}}}
	b.batchResp = batch.Result{Status: "succeeded", Succeeded: 1, Targets: []batch.Outcome{{Target: "node", Status: "succeeded"}}}

	res, _ := h.callTool(t, "mssh_batch", map[string]any{
		"action": "plan", "command": "echo hi", "groups": []string{"web"}, "tags": map[string]any{"env": "prod"},
		"strategy": "canary", "concurrency": 2, "batch_size": 1, "canary": 1, "interval_seconds": 1.5,
		"failure_threshold": 1, "failure_ratio": 0.5, "on_policy": "pause",
	})
	if !res.OK {
		t.Fatalf("batch plan: %+v", res)
	}
	req := b.batchPlanReq
	if req.Command != "echo hi" || len(req.Groups) != 1 || req.Tags["env"] != "prod" || req.Strategy != "canary" || req.Concurrency != 2 || req.BatchSize != 1 || req.Canary != 1 || req.Interval != 1500*time.Millisecond || req.FailureThreshold != 1 || req.FailureRatio != 0.5 || req.OnPolicy != "pause" {
		t.Fatalf("batch plan request = %+v", req)
	}

	res, _ = h.callTool(t, "mssh_batch", map[string]any{"action": "run", "command": "echo hi", "names": []string{"node"}, "plan_hash": "abc123", "approval_id": "ap-2"})
	if !res.OK || b.batchReq.Command != "echo hi" || b.batchReq.PlanHash != "abc123" || b.batchReq.ApprovalID != "ap-2" || len(b.batchReq.Names) != 1 {
		t.Fatalf("batch run: %+v req=%+v", res, b.batchReq)
	}
	// Run without a plan hash is rejected: approvals bind to a digest.
	res, raw := h.callTool(t, "mssh_batch", map[string]any{"action": "run", "command": "echo hi", "names": []string{"node"}})
	if res.OK || raw == nil || !raw.IsError {
		t.Fatalf("batch run without plan_hash must fail")
	}
	res, raw = h.callTool(t, "mssh_batch", map[string]any{"action": "plan"})
	if res.OK || raw == nil || !raw.IsError {
		t.Fatalf("batch plan without command must fail")
	}
	res, raw = h.callTool(t, "mssh_batch", map[string]any{"action": "plan", "command": "echo hi", "surprise": true})
	if res.OK || raw == nil || !raw.IsError {
		t.Fatalf("unknown fields must be rejected")
	}
}

func TestWorkflowToolListPlanRun(t *testing.T) {
	b := newAutomationBackend()
	h := startAutomationFeature(t, b)
	b.workflows = []wire.WorkflowInfo{{Name: "rollout", Steps: []wire.WorkflowStepInfo{{ID: "a", Kind: "exec"}}}}
	b.workflowPlan = wire.WorkflowPlan{Workflow: "rollout", Digest: "wf-digest", Steps: []wire.WorkflowStepInfo{{ID: "a", Kind: "exec"}}}
	b.workflowResp = wire.WorkflowResult{Result: &workflow.RunResult{Workflow: "rollout", Status: "succeeded", Steps: []workflow.StepResult{{ID: "a", Status: "succeeded"}}}}

	res, _ := h.callTool(t, "mssh_workflow", map[string]any{"action": "list"})
	if !res.OK {
		t.Fatalf("workflow list: %+v", res)
	}
	res, _ = h.callTool(t, "mssh_workflow", map[string]any{"action": "plan", "name": "rollout", "params": map[string]any{"who": "pilot"}})
	if !res.OK || b.workflowPlanReq.Workflow != "rollout" || b.workflowPlanReq.Params["who"] != "pilot" {
		t.Fatalf("workflow plan: %+v req=%+v", res, b.workflowPlanReq)
	}
	res, _ = h.callTool(t, "mssh_workflow", map[string]any{"action": "run", "name": "rollout", "params": map[string]any{"who": "pilot"}, "plan_hash": "wf-digest", "approval_id": "ap-3"})
	if !res.OK || b.workflowReq.Workflow != "rollout" || b.workflowReq.PlanHash != "wf-digest" || b.workflowReq.ApprovalID != "ap-3" || b.workflowReq.Params["who"] != "pilot" {
		t.Fatalf("workflow run: %+v req=%+v", res, b.workflowReq)
	}
	res, raw := h.callTool(t, "mssh_workflow", map[string]any{"action": "run", "name": "rollout"})
	if res.OK || raw == nil || !raw.IsError {
		t.Fatalf("workflow run without plan_hash must fail")
	}
	res, raw = h.callTool(t, "mssh_workflow", map[string]any{"action": "plan"})
	if res.OK || raw == nil || !raw.IsError {
		t.Fatalf("workflow plan without workflow must fail")
	}
}
