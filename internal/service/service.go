// Package service resolves Service Profiles across environments into concrete
// operations for systemd units, processes, containers and Kubernetes
// workloads (Q122). Callers use one request shape regardless of binding; the
// application facade executes the resolved plan through the matching module.
package service

import (
	"fmt"
	"strconv"
	"strings"

	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/quickcmd"
)

// Operations supported by service profiles.
const (
	OpStatus  = "status"
	OpStart   = "start"
	OpStop    = "stop"
	OpRestart = "restart"
	OpLogs    = "logs"
)

// Operations lists every supported lifecycle operation.
func Operations() []string { return []string{OpStatus, OpStart, OpStop, OpRestart, OpLogs} }

// Request addresses one service environment.
type Request struct {
	Service     string `json:"service"`
	Environment string `json:"environment"`
	Operation   string `json:"operation"`
	Tail        int    `json:"tail,omitempty"`
}

// ClusterRequest is the Kubernetes binding resolved from a service profile.
// The application maps it to the cluster module's request type.
type ClusterRequest struct {
	Action       string
	Kubeconfig   string
	Context      string
	Namespace    string
	Kind         string // for get status
	Name         string // for get status
	Pod          string
	WorkloadKind string
	WorkloadName string
	Tail         int
	Replicas     int
}

// Plan is a resolved service operation.
type Plan struct {
	Service     string
	Environment string
	Operation   string
	Kind        string
	Host        string
	Detail      map[string]string

	// Command is the shell command for systemd and process bindings.
	Command string
	// Container bindings: runtime (may be empty for auto-detect) and name.
	Runtime   string
	Container string
	// Kubernetes bindings.
	Cluster *ClusterRequest
}

// Read reports whether the operation only observes state.
func (p *Plan) Read() bool { return p.Operation == OpStatus || p.Operation == OpLogs }

// Info describes one service profile for listing tools.
type Info struct {
	Name         string
	Description  string
	Environments []EnvironmentInfo
}

// EnvironmentInfo describes one environment binding without internal details.
type EnvironmentInfo struct {
	Name      string
	Kind      string
	Host      string
	Namespace string
	Workload  string
	Unit      string
	Container string
}

// List returns the service profiles in configuration order.
func List(cfg *config.Config) []Info {
	if cfg == nil {
		return nil
	}
	out := make([]Info, 0, len(cfg.Services))
	for _, p := range cfg.Services {
		info := Info{Name: p.Name, Description: p.Description}
		for _, name := range sortedKeys(p.Environments) {
			e := p.Environments[name]
			workload := ""
			if e.WorkloadKind != "" || e.WorkloadName != "" {
				workload = e.WorkloadKind + "/" + e.WorkloadName
			}
			info.Environments = append(info.Environments, EnvironmentInfo{
				Name: name, Kind: e.Kind, Host: e.Host, Namespace: e.Namespace,
				Workload: workload, Unit: e.Unit, Container: e.ContainerName,
			})
		}
		out = append(out, info)
	}
	return out
}

func sortedKeys(m map[string]config.ServiceEnvironment) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}

// Resolve validates a request and translates it into a concrete plan.
func Resolve(cfg *config.Config, req Request) (*Plan, error) {
	if cfg == nil {
		return nil, errcode.New(errcode.CodeInvalidArgument, "no configuration loaded")
	}
	op := strings.ToLower(strings.TrimSpace(req.Operation))
	switch op {
	case OpStatus, OpStart, OpStop, OpRestart, OpLogs:
	default:
		return nil, errcode.New(errcode.CodeInvalidArgument, "unsupported service operation "+req.Operation)
	}
	var profile *config.ServiceProfile
	for i := range cfg.Services {
		if cfg.Services[i].Name == req.Service {
			profile = &cfg.Services[i]
			break
		}
	}
	if profile == nil {
		return nil, errcode.New(errcode.CodeNotFound, "service profile "+req.Service+" not found")
	}
	env, ok := profile.Environments[req.Environment]
	if !ok {
		return nil, errcode.New(errcode.CodeNotFound, "environment "+req.Environment+" not found for service "+req.Service)
	}
	host := env.Host
	if host == "" {
		host = "local"
	}
	tail := req.Tail
	if tail <= 0 {
		tail = env.Tail
	}
	if tail <= 0 {
		tail = 100
	}
	plan := &Plan{Service: req.Service, Environment: req.Environment, Operation: op, Kind: env.Kind, Host: host, Detail: map[string]string{}}
	switch env.Kind {
	case config.ServiceSystemd:
		if env.Unit == "" {
			return nil, errcode.New(errcode.CodeInvalidArgument, "systemd environment "+req.Environment+" has no unit")
		}
		unit := quickcmd.ShellQuote(env.Unit)
		plan.Detail["unit"] = env.Unit
		switch op {
		case OpStatus:
			plan.Command = "systemctl status --no-pager -- " + unit
		case OpStart, OpStop, OpRestart:
			plan.Command = "systemctl " + op + " -- " + unit
		case OpLogs:
			plan.Command = fmt.Sprintf("journalctl -u %s -n %d --no-pager", unit, tail)
		}
	case config.ServiceProcess:
		if env.Process == "" {
			return nil, errcode.New(errcode.CodeInvalidArgument, "process environment "+req.Environment+" has no process pattern")
		}
		pattern := quickcmd.ShellQuote(env.Process)
		plan.Detail["process"] = env.Process
		start := "nohup sh -c " + pattern + " >/dev/null 2>&1 &"
		switch op {
		case OpStatus:
			plan.Command = "pgrep -af -- " + pattern
		case OpStart:
			plan.Command = start
		case OpStop:
			plan.Command = "pkill -f -- " + pattern
		case OpRestart:
			plan.Command = "pkill -f -- " + pattern + " || true; " + start
		case OpLogs:
			return nil, errcode.New(errcode.CodeCapabilityUnavailable, "process environment does not support logs")
		}
	case config.ServiceContainer:
		if env.ContainerName == "" {
			return nil, errcode.New(errcode.CodeInvalidArgument, "container environment "+req.Environment+" has no container")
		}
		plan.Runtime = env.Runtime
		plan.Container = env.ContainerName
		plan.Detail["runtime"] = env.Runtime
		plan.Detail["container"] = env.ContainerName
		if op == OpLogs {
			plan.Detail["tail"] = strconv.Itoa(tail)
		}
	case config.ServiceKubernetes:
		cr := &ClusterRequest{
			Kubeconfig: env.Kubeconfig, Context: env.Context, Namespace: env.Namespace,
			Pod: env.Pod, WorkloadKind: env.WorkloadKind, WorkloadName: env.WorkloadName, Tail: tail,
		}
		if cr.Namespace == "" {
			cr.Namespace = "default"
		}
		hasWorkload := env.WorkloadKind != "" && env.WorkloadName != ""
		switch op {
		case OpStatus:
			if hasWorkload {
				cr.Action = "rollout.status"
			} else if env.Pod != "" {
				cr.Action, cr.Kind, cr.Name = "get", "pod", env.Pod
			} else {
				return nil, errcode.New(errcode.CodeInvalidArgument, "kubernetes environment "+req.Environment+" needs a workload or pod for status")
			}
		case OpLogs:
			if env.Pod == "" && !hasWorkload {
				return nil, errcode.New(errcode.CodeInvalidArgument, "kubernetes environment "+req.Environment+" needs a workload or pod for logs")
			}
			cr.Action = "logs"
		case OpRestart:
			if !hasWorkload {
				return nil, errcode.New(errcode.CodeInvalidArgument, "kubernetes environment "+req.Environment+" needs workload_kind and workload_name for restart")
			}
			cr.Action = "restart"
		case OpStart, OpStop:
			if !hasWorkload {
				return nil, errcode.New(errcode.CodeInvalidArgument, "kubernetes environment "+req.Environment+" needs workload_kind and workload_name for "+op)
			}
			cr.Action = "scale"
			if op == OpStart {
				cr.Replicas = 1
			} else {
				cr.Replicas = 0
			}
			plan.Detail["replicas"] = strconv.Itoa(cr.Replicas)
		}
		plan.Cluster = cr
		plan.Detail["namespace"] = cr.Namespace
		plan.Detail["workload"] = env.WorkloadKind + "/" + env.WorkloadName
	default:
		return nil, errcode.New(errcode.CodeInvalidArgument, "unknown service environment kind "+env.Kind)
	}
	return plan, nil
}
