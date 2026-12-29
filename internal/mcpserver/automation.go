package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

// Automation tool names (Phase 11: Q44, Q50, Q51, Q53, Q122, Q131).
const (
	ToolCommand  = "mssh_command"
	ToolService  = "mssh_service"
	ToolBatch    = "mssh_batch"
	ToolWorkflow = "mssh_workflow"
)

func automationCatalog(c map[string]toolDef) {
	c[ToolCommand] = toolDef{
		name: ToolCommand,
		desc: "Run configured quick commands (Q44, Q53). Parameters are typed and validated; secret parameters accept credential names, never values. Commands declared with confirm: require explicit approval.",
		schema: NewSchema("Quick commands.").
			Prop("action", "string", "list or run", "list", "run").
			Prop("name", "string", "run: command name").
			Prop("host", "string", "run: target host (optional when the command declares exactly one target)").
			Prop("params", "object", "run: parameter values by name").
			Prop("approval_id", "string", "run: approval id returned by a previous approval_required error").
			Require("action").Build(),
		handler: (*Server).toolCommand,
	}
	c[ToolService] = toolDef{
		name: ToolService,
		desc: "Operate a configured service profile across environments (Q122, Q123): status, logs, start, stop or restart through systemd, process, container or Kubernetes bindings.",
		schema: NewSchema("Service model operations.").
			Prop("action", "string", "list, status, logs, start, stop or restart", "list", "status", "logs", "start", "stop", "restart").
			Prop("service", "string", "service profile name (required except list)").
			Prop("environment", "string", "environment name within the profile").
			Prop("tail", "integer", "logs: trailing lines").
			Prop("approval_id", "string", "approval id for an ASK operation").
			Require("action").Build(),
		handler: (*Server).toolService,
	}
	c[ToolBatch] = toolDef{
		name: ToolBatch,
		desc: "Plan or execute one command over a frozen host set (Q50, Q51). Always plan first, then approve the whole plan and execute with its plan_hash. Strategies: parallel, serial, rolling, canary, group; on_policy: pause, skip, terminate.",
		schema: NewSchema("Batch operations over frozen targets.").
			Prop("action", "string", "plan or run", "plan", "run").
			Prop("command", "string", "command to run on every target").
			Prop("names", "array", "target host names").
			Prop("groups", "array", "target groups (hosts in any listed group)").
			Prop("tags", "object", "targets whose effective tags include every entry").
			Prop("attributes", "object", "targets whose attributes include every entry").
			Prop("strategy", "string", "parallel, serial, rolling, canary or group").
			Prop("concurrency", "integer", "parallel width").
			Prop("batch_size", "integer", "rolling batch size").
			Prop("canary", "integer", "number of leading canary targets").
			Prop("interval_seconds", "number", "wait between batches, canaries or groups").
			Prop("failure_threshold", "integer", "stop after this many failures").
			Prop("failure_ratio", "number", "stop once failed/total exceeds this ratio (0..1)").
			Prop("on_policy", "string", "pause, skip or terminate when a target is policy-blocked").
			Prop("plan_hash", "string", "run: digest returned by plan; required to match the frozen plan").
			Prop("approval_id", "string", "run: approval id for the plan").
			Require("action", "command").Build(),
		handler: (*Server).toolBatch,
	}
	c[ToolWorkflow] = toolDef{
		name: ToolWorkflow,
		desc: "List, plan or run configured workflows (Q131). A workflow is approved once as a plan bound to its definition and resolved parameters; steps execute under the plan grant and DENY stays final.",
		schema: NewSchema("Workflow automation.").
			Prop("action", "string", "list, plan or run", "list", "plan", "run").
			Prop("name", "string", "workflow name (required except list)").
			Prop("params", "object", "parameter values by name").
			Prop("plan_hash", "string", "run: digest returned by plan; required to match the resolved plan").
			Prop("approval_id", "string", "run: approval id for the plan").
			Require("action").Build(),
		handler: (*Server).toolWorkflow,
	}
}

func (s *Server) toolCommand(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in struct {
		Action     string            `json:"action"`
		Name       string            `json:"name"`
		Host       string            `json:"host"`
		Params     map[string]string `json:"params"`
		ApprovalID string            `json:"approval_id"`
	}
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolCommand, err)
	}
	switch in.Action {
	case "list":
		return toolResult(s.backend.CommandList(ctx))
	case "run":
		if strings.TrimSpace(in.Name) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "name is required for command run")
		}
		return toolResult(s.backend.CommandRun(ctx, wire.CommandRunRequest{
			Name: in.Name, Host: in.Host, Params: in.Params, ApprovalID: in.ApprovalID,
		}))
	default:
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "unknown command action "+in.Action)
	}
}

func (s *Server) toolService(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in struct {
		Action      string `json:"action"`
		Service     string `json:"service"`
		Environment string `json:"environment"`
		Tail        int    `json:"tail"`
		ApprovalID  string `json:"approval_id"`
	}
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolService, err)
	}
	if in.Action == "list" {
		return toolResult(s.backend.ServiceList(ctx))
	}
	if strings.TrimSpace(in.Service) == "" || strings.TrimSpace(in.Environment) == "" {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "service and environment are required")
	}
	switch in.Action {
	case "status", "logs", "start", "stop", "restart":
	default:
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "unknown service action "+in.Action)
	}
	return toolResult(s.backend.ServiceExecute(ctx, wire.ServiceRequest{
		Service: in.Service, Environment: in.Environment, Operation: in.Action,
		Tail: in.Tail, ApprovalID: in.ApprovalID,
	}))
}

func (s *Server) toolBatch(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in struct {
		Action           string            `json:"action"`
		Command          string            `json:"command"`
		Names            []string          `json:"names"`
		Groups           []string          `json:"groups"`
		Tags             map[string]string `json:"tags"`
		Attributes       map[string]string `json:"attributes"`
		Strategy         string            `json:"strategy"`
		Concurrency      int               `json:"concurrency"`
		BatchSize        int               `json:"batch_size"`
		Canary           int               `json:"canary"`
		IntervalSeconds  float64           `json:"interval_seconds"`
		FailureThreshold int               `json:"failure_threshold"`
		FailureRatio     float64           `json:"failure_ratio"`
		OnPolicy         string            `json:"on_policy"`
		PlanHash         string            `json:"plan_hash"`
		ApprovalID       string            `json:"approval_id"`
	}
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolBatch, err)
	}
	if strings.TrimSpace(in.Command) == "" {
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "command is required")
	}
	req := wire.BatchRequest{
		Command: in.Command, Names: in.Names, Groups: in.Groups, Tags: in.Tags, Attributes: in.Attributes,
		Strategy: in.Strategy, Concurrency: in.Concurrency, BatchSize: in.BatchSize, Canary: in.Canary,
		Interval:         time.Duration(in.IntervalSeconds * float64(time.Second)),
		FailureThreshold: in.FailureThreshold, FailureRatio: in.FailureRatio, OnPolicy: in.OnPolicy,
		ApprovalID: in.ApprovalID, PlanHash: in.PlanHash,
	}
	switch in.Action {
	case "plan":
		return toolResult(s.backend.BatchPlan(ctx, req))
	case "run":
		if strings.TrimSpace(in.PlanHash) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "batch run requires plan_hash from batch plan")
		}
		return toolResult(s.backend.BatchExecute(ctx, req))
	default:
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "unknown batch action "+in.Action)
	}
}

func (s *Server) toolWorkflow(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in struct {
		Action     string            `json:"action"`
		Name       string            `json:"name"`
		Params     map[string]string `json:"params"`
		PlanHash   string            `json:"plan_hash"`
		ApprovalID string            `json:"approval_id"`
	}
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolWorkflow, err)
	}
	switch in.Action {
	case "list":
		return toolResult(s.backend.WorkflowList(ctx))
	case "plan":
		if strings.TrimSpace(in.Name) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "name is required for workflow plan")
		}
		return toolResult(s.backend.WorkflowPlan(ctx, wire.WorkflowPlanRequest{Workflow: in.Name, Params: in.Params}))
	case "run":
		if strings.TrimSpace(in.Name) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "name is required for workflow run")
		}
		if strings.TrimSpace(in.PlanHash) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "workflow run requires plan_hash from workflow plan")
		}
		return toolResult(s.backend.WorkflowRun(ctx, wire.WorkflowRequest{Workflow: in.Name, Params: in.Params, PlanHash: in.PlanHash, ApprovalID: in.ApprovalID}))
	default:
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "unknown workflow action "+in.Action)
	}
}
