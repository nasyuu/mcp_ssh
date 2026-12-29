package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/quickcmd"
	"mssh/internal/task"
	"mssh/internal/wire"
	"mssh/internal/workflow"
)

func (a *App) workflowDef(name string) (*config.Workflow, *config.Config, error) {
	cfg := a.Config()
	for i := range cfg.Workflows {
		if cfg.Workflows[i].Name == name {
			v := cfg.Workflows[i]
			return &v, &cfg, nil
		}
	}
	return nil, nil, errcode.New(errcode.CodeNotFound, "workflow "+name+" not found")
}

func workflowParams(params []config.CommandParam) []wire.CommandParameter {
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

func workflowSteps(steps []config.WorkflowStep) []wire.WorkflowStepInfo {
	out := make([]wire.WorkflowStepInfo, 0, len(steps))
	for _, st := range steps {
		info := wire.WorkflowStepInfo{ID: st.ID, Name: st.Name, When: st.When, Retries: st.Retries, OnFailure: st.OnFailure, HasRollback: st.Rollback != nil}
		if st.Action != nil {
			info.Kind = st.Action.Kind
			info.Service = st.Action.Service
			info.Operation = st.Action.Operation
		}
		out = append(out, info)
	}
	return out
}

// WorkflowList lists configured workflows with their step summaries.
func (a *App) WorkflowList(_ context.Context) ([]wire.WorkflowInfo, error) {
	cfg := a.Config()
	out := make([]wire.WorkflowInfo, 0, len(cfg.Workflows))
	for _, wf := range cfg.Workflows {
		out = append(out, wire.WorkflowInfo{
			Name: wf.Name, Description: wf.Description,
			Params: workflowParams(wf.Params), Steps: workflowSteps(wf.Steps),
		})
	}
	return out, nil
}

func (a *App) resolveWorkflowValues(def *config.Workflow, values map[string]string) (map[string]string, error) {
	hosts := a.Hosts()
	hostExists := func(name string) bool {
		if hosts == nil {
			return false
		}
		_, ok := hosts.Get(name)
		return ok
	}
	resolved, err := quickcmd.ResolveParams(def.Params, values, hostExists)
	if err != nil {
		return nil, err
	}
	if len(resolved) == 0 {
		resolved = map[string]string{}
	}
	return resolved, nil
}

// WorkflowPlan validates parameters and returns the workflow preview and the
// digest that binds an approval to the definition and parameter values.
func (a *App) WorkflowPlan(_ context.Context, _ policy.ClientInfo, req wire.WorkflowPlanRequest) (*wire.WorkflowPlan, error) {
	def, _, err := a.workflowDef(req.Workflow)
	if err != nil {
		return nil, err
	}
	values, err := a.resolveWorkflowValues(def, req.Params)
	if err != nil {
		return nil, err
	}
	digest := workflow.Digest(*def, values)
	return &wire.WorkflowPlan{
		Workflow: def.Name, Digest: digest,
		Params: workflowParams(def.Params), Steps: workflowSteps(def.Steps),
	}, nil
}

// WorkflowRun validates, authorizes and executes a workflow. The whole
// workflow is approved once (Q131); steps run under the plan grant so DENY
// decisions still block while approvable ASK decisions proceed.
func (a *App) WorkflowRun(ctx context.Context, client policy.ClientInfo, req wire.WorkflowRequest) (*wire.WorkflowResult, error) {
	def, _, err := a.workflowDef(req.Workflow)
	if err != nil {
		return nil, err
	}
	values, err := a.resolveWorkflowValues(def, req.Params)
	if err != nil {
		return nil, err
	}
	digest := workflow.Digest(*def, values)
	if req.PlanHash != "" && req.PlanHash != digest {
		return nil, errcode.New(errcode.CodeInvalidArgument, "plan hash does not match the current workflow plan; re-plan and approve again")
	}
	detail := map[string]string{
		"workflow": def.Name,
		"digest":   digest,
		"steps":    fmt.Sprintf("%d", len(def.Steps)),
	}
	for _, p := range def.Params {
		if p.Type == config.ParamSecret {
			continue
		}
		if v, ok := values[p.Name]; ok {
			detail["param."+p.Name] = a.Redactor().Text(v)
		}
	}
	if err := a.authorizePlan(ctx, client, policy.ActionWorkflowRun, "workflow", digest, "workflow: "+def.Name, req.ApprovalID, detail); err != nil {
		return nil, err
	}
	pctx := PlanGrantContext(ctx, client)
	runner := func(runCtx context.Context, action workflow.Action, rollback bool) workflow.Result {
		return a.runWorkflowAction(runCtx, client, action, rollback)
	}
	res, err := workflow.Execute(pctx, *def, values, workflow.Options{HostExists: func(name string) bool {
		hosts := a.Hosts()
		if hosts == nil {
			return false
		}
		_, ok := hosts.Get(name)
		return ok
	}}, runner)
	if err != nil {
		return nil, err
	}
	res.Workflow = def.Name
	return &wire.WorkflowResult{Result: &res}, nil
}

func (a *App) runWorkflowAction(ctx context.Context, client policy.ClientInfo, action workflow.Action, _ bool) workflow.Result {
	if action.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, action.Timeout)
		defer cancel()
	}
	switch action.Kind {
	case config.ActionKindExec:
		return a.runWorkflowExec(ctx, client, action)
	case config.ActionKindService:
		resp, err := a.ServiceExecute(ctx, client, wire.ServiceRequest{
			Service: action.Service, Environment: action.Environment, Operation: action.Operation,
		})
		if err != nil {
			return workflow.Result{Status: "failed", Error: a.Redactor().Text(err.Error())}
		}
		res := workflow.Result{Status: "succeeded", TaskID: resp.TaskID, ExitCode: resp.ExitCode, Output: resp.Output}
		if resp.ExitCode != 0 {
			res.Status = "failed"
			if res.Error == "" {
				res.Error = fmt.Sprintf("service %s %s exited with code %d", action.Service, action.Operation, resp.ExitCode)
			}
		}
		return res
	case config.ActionKindContainer:
		return a.runWorkflowContainer(ctx, client, action)
	case config.ActionKindCluster:
		return a.runWorkflowCluster(ctx, client, action)
	}
	return workflow.Result{Status: "failed", Error: "unsupported workflow action kind " + action.Kind}
}

func (a *App) runWorkflowExec(ctx context.Context, client policy.ClientInfo, action workflow.Action) workflow.Result {
	t, err := a.SubmitTask(ctx, client, TaskRequest{Request: task.Request{
		Spec: task.Spec{
			Backend: task.BackendExec, Command: action.Command,
			User: action.User, Shell: action.Shell, Target: action.Host,
		},
		Schedule: task.ScheduleSync,
	}})
	if err != nil {
		return workflow.Result{Status: "failed", Error: a.Redactor().Text(err.Error())}
	}
	res := workflow.Result{TaskID: string(t.ID)}
	if t.ExitCode != nil {
		res.ExitCode = *t.ExitCode
	}
	if eng := a.Tasks(); eng != nil {
		if view, verr := eng.Output(t.ID, task.ViewSpec{Mode: task.ViewTail, Lines: task.DefaultViewLines}); verr == nil {
			res.Output = a.Redactor().Text(string(view.Bytes))
		}
	}
	if t.Status == task.StatusSucceeded {
		res.Status = "succeeded"
	} else {
		res.Status = "failed"
		res.Error = a.Redactor().Text(t.Error)
		if res.Error == "" {
			res.Error = "task " + string(t.Status)
		}
	}
	return res
}

// containerActionRequest is the request map shape of a container workflow
// action: host, runtime, operation, container (or id), args and tail.
type containerActionRequest struct {
	Host       string         `json:"host"`
	Runtime    string         `json:"runtime"`
	Operation  string         `json:"operation"`
	Container  string         `json:"container"`
	ID         string         `json:"id"`
	Tail       int            `json:"tail"`
	Timestamps bool           `json:"timestamps"`
	Args       map[string]any `json:"args"`
}

func (a *App) runWorkflowContainer(ctx context.Context, client policy.ClientInfo, action workflow.Action) workflow.Result {
	raw, _ := json.Marshal(action.Request)
	var req containerActionRequest
	if len(raw) > 0 && string(raw) != "null" {
		_ = json.Unmarshal(raw, &req)
	}
	if action.Operation != "" {
		req.Operation = action.Operation
	}
	if req.Host == "" {
		req.Host = action.Host
	}
	if req.Container == "" {
		req.Container = req.ID
	}
	id := req.Container
	if id == "" || req.Operation == "" {
		return workflow.Result{Status: "failed", Error: "container action requires operation and container"}
	}
	c := a.Containers()
	switch req.Operation {
	case "inspect":
		info, err := c.ContainerInspect(ctx, client, req.Host, req.Runtime, id, "")
		if err != nil {
			return workflow.Result{Status: "failed", Error: a.Redactor().Text(err.Error())}
		}
		data, _ := json.Marshal(info)
		return workflow.Result{Status: "succeeded", Output: a.Redactor().Text(string(data))}
	case "logs":
		out, err := c.ContainerLogs(ctx, client, req.Host, req.Runtime, id, req.Tail, req.Timestamps, "")
		if err != nil {
			return workflow.Result{Status: "failed", Error: a.Redactor().Text(err.Error())}
		}
		return workflow.Result{Status: "succeeded", Output: a.Redactor().Text(out)}
	default:
		if err := c.ContainerAction(ctx, client, req.Host, req.Runtime, req.Operation, id, req.Args, ""); err != nil {
			return workflow.Result{Status: "failed", Error: a.Redactor().Text(err.Error())}
		}
		return workflow.Result{Status: "succeeded", Output: req.Operation + " " + id + " ok"}
	}
}

func (a *App) runWorkflowCluster(ctx context.Context, client policy.ClientInfo, action workflow.Action) workflow.Result {
	raw, err := json.Marshal(action.Request)
	if err != nil {
		return workflow.Result{Status: "failed", Error: "invalid cluster action request"}
	}
	var req wire.ClusterRequest
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &req); err != nil {
			return workflow.Result{Status: "failed", Error: a.Redactor().Text(err.Error())}
		}
	}
	if action.Operation != "" {
		req.Action = action.Operation
	}
	if req.Host == "" {
		req.Host = action.Host
	}
	if req.Action == "" {
		return workflow.Result{Status: "failed", Error: "cluster action requires an operation"}
	}
	res, err := a.Cluster().Execute(ctx, client, req)
	if err != nil {
		return workflow.Result{Status: "failed", Error: a.Redactor().Text(err.Error())}
	}
	var out strings.Builder
	if res.Text != "" {
		out.WriteString(res.Text)
	}
	if res.Logs != "" {
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(res.Logs)
	}
	if res.Exec != nil {
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(res.Exec.Stdout)
		if res.Exec.Stderr != "" {
			if res.Exec.Stdout != "" {
				out.WriteByte('\n')
			}
			out.WriteString(res.Exec.Stderr)
		}
	}
	return workflow.Result{Status: "succeeded", Output: a.Redactor().Text(out.String())}
}
