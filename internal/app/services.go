package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"mssh/internal/connect"
	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/service"
	"mssh/internal/wire"
)

// Services exposes the service model (Q122, Q123): one request shape across
// systemd units, process patterns, containers and Kubernetes workloads.
type Services struct{ a *App }

// Services returns the service facade.
func (a *App) Services() *Services { return &Services{a: a} }

// ServiceList lists configured service profiles and their environments.
func (a *App) ServiceList(_ context.Context) ([]wire.ServiceInfo, error) {
	cfg := a.Config()
	out := make([]wire.ServiceInfo, 0, len(cfg.Services))
	for _, info := range service.List(&cfg) {
		envs := make([]wire.ServiceEnvironmentInfo, 0, len(info.Environments))
		for _, e := range info.Environments {
			envs = append(envs, wire.ServiceEnvironmentInfo{
				Name: e.Name, Kind: e.Kind, Host: e.Host,
				Namespace: e.Namespace, Workload: e.Workload, Unit: e.Unit, Container: e.Container,
			})
		}
		out = append(out, wire.ServiceInfo{Name: info.Name, Description: info.Description, Environments: envs})
	}
	return out, nil
}

// ServiceExecute resolves a service operation, authorizes it and runs it
// through the binding's module. Output is redacted before returning.
func (a *App) ServiceExecute(ctx context.Context, client policy.ClientInfo, req wire.ServiceRequest) (*wire.ServiceResponse, error) {
	cfg := a.Config()
	plan, err := service.Resolve(&cfg, service.Request{
		Service: req.Service, Environment: req.Environment, Operation: req.Operation, Tail: req.Tail,
	})
	if err != nil {
		return nil, err
	}
	hostName, resolved, err := a.serviceTarget(plan)
	if err != nil {
		return nil, err
	}
	if err := a.authorizeService(ctx, client, plan, hostName, resolved, "", nil, Subject{}, req.ApprovalID); err != nil {
		return nil, err
	}
	// Everything inside the operation runs under the approved plan grant so
	// nested module authorizations do not ask a second time.
	pctx := PlanGrantContext(ctx, client)
	resp := &wire.ServiceResponse{
		Service: plan.Service, Environment: plan.Environment, Operation: plan.Operation, Kind: plan.Kind,
	}
	switch plan.Kind {
	case "container":
		return a.executeContainerService(pctx, client, plan, hostName, req.ApprovalID, resp)
	case "kubernetes":
		return a.executeKubernetesService(pctx, client, plan, hostName, resp)
	}
	output, exitCode, err := a.runServiceCommand(pctx, client, hostName, resolved, plan.Command)
	if err != nil {
		return nil, err
	}
	resp.Output = a.Redactor().Text(output)
	resp.ExitCode = exitCode
	return resp, nil
}

// serviceTarget resolves the host the service binding runs on. Local
// bindings use the pseudo host "local" so policy rules can address them.
func (a *App) serviceTarget(plan *service.Plan) (string, *host.Target, error) {
	hostName := plan.Host
	if hostName == "" || strings.EqualFold(hostName, "local") || hostName == "localhost" {
		return "local", &host.Target{Name: "local"}, nil
	}
	hosts := a.Hosts()
	if hosts == nil {
		return "", nil, errcode.New(errcode.CodeUnavailable, "services not ready")
	}
	t, err := hosts.Resolve(hostName, host.Call{})
	if err != nil {
		return "", nil, connect.ClassifyTargetError(err)
	}
	return t.Name, t, nil
}

func (a *App) authorizeService(ctx context.Context, client policy.ClientInfo, plan *service.Plan, hostName string, resolved *host.Target, resource string, detail map[string]string, _ Subject, approvalID string) error {
	action := policy.ActionServiceRestart
	if plan.Read() {
		action = policy.ActionServiceRead
	}
	if resource == "" {
		resource = plan.Service + "/" + plan.Environment
	}
	if detail == nil {
		detail = map[string]string{}
	}
	detail["service"] = plan.Service
	detail["environment"] = plan.Environment
	detail["operation"] = plan.Operation
	detail["kind"] = plan.Kind
	detail["host"] = hostName
	detail["reason"] = "service " + plan.Service + " " + plan.Operation
	h := policy.HostInfo{Name: hostName, Address: resolvedAddress(resolved)}
	if resolved != nil {
		h.Groups = resolved.Groups
	}
	req := policy.Request{Action: action, Client: client, Host: h, Resource: resource, Identity: resolvedIdentity(resolved)}
	subject := Subject{Action: action, Target: hostName + ":" + resource, Detail: detail}
	_, err := a.Authorize(ctx, req, subject, AuthorizeOptions{ApprovalID: approvalID, Reason: detail["reason"]})
	return err
}

func resolvedIdentity(t *host.Target) string {
	if t == nil {
		return ""
	}
	return t.Params.User
}

func resolvedAddress(t *host.Target) string {
	if t == nil {
		return ""
	}
	return t.Address
}

func (a *App) executeContainerService(ctx context.Context, client policy.ClientInfo, plan *service.Plan, hostName string, approvalID string, resp *wire.ServiceResponse) (*wire.ServiceResponse, error) {
	c := a.Containers()
	containerName := plan.Container
	switch plan.Operation {
	case service.OpStatus:
		info, err := c.ContainerInspect(ctx, client, hostName, plan.Runtime, containerName, approvalID)
		if err != nil {
			return nil, err
		}
		data, _ := json.Marshal(info)
		resp.Output = a.Redactor().Text(string(data))
	case service.OpLogs:
		tail := 100
		if v, ok := plan.Detail["tail"]; ok {
			_, _ = fmt.Sscanf(v, "%d", &tail)
		}
		if tail <= 0 {
			tail = 100
		}
		out, err := c.ContainerLogs(ctx, client, hostName, plan.Runtime, containerName, tail, false, approvalID)
		if err != nil {
			return nil, err
		}
		resp.Output = out
	case service.OpStart, service.OpStop, service.OpRestart:
		if err := c.ContainerAction(ctx, client, hostName, plan.Runtime, plan.Operation, containerName, nil, approvalID); err != nil {
			return nil, err
		}
		resp.Output = plan.Operation + " " + containerName + " ok"
	}
	return resp, nil
}

func (a *App) executeKubernetesService(ctx context.Context, client policy.ClientInfo, plan *service.Plan, hostName string, resp *wire.ServiceResponse) (*wire.ServiceResponse, error) {
	if plan.Cluster == nil {
		return nil, errcode.New(errcode.CodeInvalidArgument, "kubernetes environment has no cluster binding")
	}
	cr := plan.Cluster
	req := wire.ClusterRequest{
		Action: cr.Action, Host: hostName, Kubeconfig: cr.Kubeconfig, Context: cr.Context, Namespace: cr.Namespace,
		Kind: cr.Kind, Name: cr.Name, Pod: cr.Pod, WorkloadKind: cr.WorkloadKind, WorkloadName: cr.WorkloadName,
		Tail: int64(cr.Tail),
	}
	if cr.Action == "scale" {
		req.Kind = cr.WorkloadKind
		req.Name = cr.WorkloadName
		replicas := cr.Replicas
		req.Replicas = &replicas
	}
	// Rollout status and restart address the workload itself; the cluster
	// module reads the resource from Kind/Name rather than workload_*.
	if cr.Action == "restart" || cr.Action == "rollout.status" {
		req.Kind = cr.WorkloadKind
		req.Name = cr.WorkloadName
	}
	res, err := a.Cluster().Execute(ctx, client, req)
	if err != nil {
		return nil, err
	}
	switch {
	case res.Text != "":
		resp.Output = res.Text
	case strings.TrimSpace(res.Logs) != "":
		resp.Output = strings.TrimSpace(res.Logs)
	case len(res.PodLogs) > 0:
		if data, err := json.Marshal(res.PodLogs); err == nil {
			resp.Output = a.Redactor().Text(string(data))
		}
	case res.List != nil:
		if data, err := json.Marshal(res.List); err == nil {
			resp.Output = a.Redactor().Text(string(data))
		}
	}
	return resp, nil
}

func (a *App) runServiceCommand(ctx context.Context, client policy.ClientInfo, hostName string, resolved *host.Target, command string) (string, int, error) {
	if hostName == "local" || resolved == nil {
		cmd := exec.CommandContext(ctx, "sh", "-c", command)
		out, err := cmd.CombinedOutput()
		code := 0
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
			} else if ctx.Err() != nil {
				code := errcode.CodeUnavailable
				if ctx.Err() == context.DeadlineExceeded {
					code = errcode.CodeCommandTimeout
				}
				return "", 0, errcode.Wrap(code, "service command cancelled", ctx.Err())
			} else {
				return "", 0, errcode.Wrap(errcode.CodeUnavailable, "service command could not start", err)
			}
		}
		return string(out), code, nil
	}
	conn, err := a.Connect().Dial(ctx, resolved.Name, host.Call{}, client)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = conn.Release() }()
	res, err := conn.Exec(ctx, command, nil)
	if err != nil {
		return "", 0, err
	}
	code := 0
	if res.ExitCode != nil {
		code = *res.ExitCode
	} else if res.Signaled {
		code = -1
	}
	return res.Stdout + res.Stderr, code, nil
}
