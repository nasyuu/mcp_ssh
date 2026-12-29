package config

import (
	"regexp"
	"strings"
)

// Automation configuration: quick commands, service profiles and workflows
// (Phase 11: Q44, Q53, Q54, Q122, Q131, Q132, Q236). These declarations are
// data only; the application core executes them.

// Command parameter types accepted by quick commands and workflows.
const (
	ParamString = "string"
	ParamInt    = "int"
	ParamBool   = "bool"
	ParamEnum   = "enum"
	ParamPath   = "path"
	ParamHost   = "host"
	ParamSecret = "secret"
)

// CommandParam declares one parameter of a quick command or workflow (Q53).
type CommandParam struct {
	Name        string   `yaml:"name" json:"name"`
	Type        string   `yaml:"type" json:"type"`
	Description string   `yaml:"description" json:"description,omitempty"`
	Required    bool     `yaml:"required" json:"required,omitempty"`
	Default     string   `yaml:"default" json:"default,omitempty"`
	Allowed     []string `yaml:"allowed" json:"allowed,omitempty"`
	Pattern     string   `yaml:"pattern" json:"pattern,omitempty"`
}

// QuickCommand is a parameterised command with target constraints (Q44, Q53).
// A quick command either renders a shell command template or instantiates a
// login profile template (interactive steps) with validated parameters.
type QuickCommand struct {
	Name         string         `yaml:"name" json:"name"`
	Description  string         `yaml:"description" json:"description,omitempty"`
	Command      string         `yaml:"command" json:"command,omitempty"`
	Params       []CommandParam `yaml:"params" json:"params,omitempty"`
	Targets      []string       `yaml:"targets" json:"targets,omitempty"`
	Groups       []string       `yaml:"groups" json:"groups,omitempty"`
	User         string         `yaml:"user" json:"user,omitempty"`
	Shell        string         `yaml:"shell" json:"shell,omitempty"`
	Confirm      bool           `yaml:"confirm" json:"confirm,omitempty"`
	Encoding     string         `yaml:"encoding" json:"encoding,omitempty"`
	LoginProfile string         `yaml:"login_profile" json:"login_profile,omitempty"`
}

// ServiceProfile maps one logical service across environments (Q122).
type ServiceProfile struct {
	Name         string                        `yaml:"name" json:"name"`
	Description  string                        `yaml:"description" json:"description,omitempty"`
	Environments map[string]ServiceEnvironment `yaml:"environments" json:"environments"`
}

// Service environment kinds.
const (
	ServiceSystemd    = "systemd"
	ServiceProcess    = "process"
	ServiceContainer  = "container"
	ServiceKubernetes = "kubernetes"
)

// ServiceEnvironment is one environment binding of a service profile. Only
// the fields relevant to Kind are used; unused fields are ignored.
type ServiceEnvironment struct {
	Kind          string `yaml:"kind" json:"kind"`
	Host          string `yaml:"host" json:"host,omitempty"`       // empty or local = this machine
	Unit          string `yaml:"unit" json:"unit,omitempty"`       // systemd unit
	Process       string `yaml:"process" json:"process,omitempty"` // pgrep pattern
	Runtime       string `yaml:"runtime" json:"runtime,omitempty"` // container runtime
	Container     string `yaml:"container" json:"container,omitempty"`
	ContainerName string `yaml:"container_name" json:"container_name,omitempty"`
	Kubeconfig    string `yaml:"kubeconfig" json:"kubeconfig,omitempty"`
	Context       string `yaml:"context" json:"context,omitempty"`
	Namespace     string `yaml:"namespace" json:"namespace,omitempty"`
	WorkloadKind  string `yaml:"workload_kind" json:"workload_kind,omitempty"`
	WorkloadName  string `yaml:"workload_name" json:"workload_name,omitempty"`
	Pod           string `yaml:"pod" json:"pod,omitempty"`
	Tail          int    `yaml:"tail" json:"tail,omitempty"`
}

// Workflow is an ordered sequence of steps with conditions, waits, retries,
// branches and rollbacks (Q54, Q131, Q236).
type Workflow struct {
	Name        string         `yaml:"name" json:"name"`
	Description string         `yaml:"description" json:"description,omitempty"`
	Params      []CommandParam `yaml:"params" json:"params,omitempty"`
	Steps       []WorkflowStep `yaml:"steps" json:"steps"`
}

// WorkflowStep is one step of a workflow.
type WorkflowStep struct {
	ID         string   `yaml:"id" json:"id"`
	Name       string   `yaml:"name" json:"name,omitempty"`
	When       string   `yaml:"when" json:"when,omitempty"`
	Wait       Duration `yaml:"wait" json:"wait,omitempty"`
	Retries    int      `yaml:"retries" json:"retries,omitempty"`
	RetryDelay Duration `yaml:"retry_delay" json:"retry_delay,omitempty"`
	// OnFailure controls what happens when the step finally fails:
	// "stop" (default), "continue", "goto:<step-id>" or "rollback".
	OnFailure string          `yaml:"on_failure" json:"on_failure,omitempty"`
	Action    *WorkflowAction `yaml:"action" json:"action,omitempty"`
	Rollback  *WorkflowAction `yaml:"rollback" json:"rollback,omitempty"`
}

// Workflow action kinds (Q236: workflow coordinates, tasks execute).
const (
	ActionKindExec      = "exec"
	ActionKindService   = "service"
	ActionKindContainer = "container"
	ActionKindCluster   = "cluster"
)

// WorkflowAction is one executable action of a workflow step or rollback.
type WorkflowAction struct {
	Kind        string         `yaml:"kind" json:"kind"`
	Host        string         `yaml:"host" json:"host,omitempty"`
	Command     string         `yaml:"command" json:"command,omitempty"`
	User        string         `yaml:"user" json:"user,omitempty"`
	Shell       string         `yaml:"shell" json:"shell,omitempty"`
	Service     string         `yaml:"service" json:"service,omitempty"`
	Environment string         `yaml:"environment" json:"environment,omitempty"`
	Operation   string         `yaml:"operation" json:"operation,omitempty"`
	Request     map[string]any `yaml:"request" json:"request,omitempty"`
	Timeout     Duration       `yaml:"timeout" json:"timeout,omitempty"`
}

// ValidParamType reports whether t is a known parameter type.
func ValidParamType(t string) bool {
	switch t {
	case ParamString, ParamInt, ParamBool, ParamEnum, ParamPath, ParamHost, ParamSecret:
		return true
	}
	return false
}

// validAutomationName matches declared command/service/workflow names.
func validAutomationName(s string) bool {
	return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`).MatchString(s)
}

// validateParams checks parameter declarations shared by quick commands and
// workflows (Q53).
func (v *validator) validateParams(p string, params []CommandParam) {
	seen := map[string]bool{}
	for i, param := range params {
		pp := p + ".params[" + itoa(i) + "]"
		if param.Name == "" {
			v.addf(pp+".name", "parameter name is required")
		} else if seen[param.Name] {
			v.addf(pp+".name", "duplicate parameter %q", param.Name)
		}
		seen[param.Name] = true
		if !validAutomationName(param.Name) {
			v.addf(pp+".name", "invalid parameter name %q", param.Name)
		}
		typ := param.Type
		if typ == "" {
			typ = ParamString
		}
		if !ValidParamType(typ) {
			v.addf(pp+".type", "unknown parameter type %q", param.Type)
		}
		if typ == ParamEnum && len(param.Allowed) == 0 {
			v.addf(pp+".allowed", "enum parameter requires allowed values")
		}
		if typ != ParamEnum && len(param.Allowed) > 0 {
			v.addf(pp+".allowed", "allowed values are only valid for enum parameters")
		}
		if param.Pattern != "" {
			if _, err := regexp.Compile(param.Pattern); err != nil {
				v.addf(pp+".pattern", "invalid regular expression: %v", err)
			}
		}
	}
}

func (v *validator) validateWorkflowAction(p string, a *WorkflowAction, services map[string]bool) {
	if a == nil {
		return
	}
	switch a.Kind {
	case ActionKindExec:
		if strings.TrimSpace(a.Command) == "" {
			v.addf(p+".command", "exec action requires a command")
		}
	case ActionKindService:
		if a.Service == "" {
			v.addf(p+".service", "service action requires a service profile")
		} else if !services[a.Service] {
			v.addf(p+".service", "unknown service profile %q", a.Service)
		}
		if a.Environment == "" {
			v.addf(p+".environment", "service action requires an environment")
		}
	case ActionKindContainer, ActionKindCluster:
		if a.Operation == "" {
			v.addf(p+".operation", "%s action requires an operation", a.Kind)
		}
	case "":
		v.addf(p+".kind", "action kind is required")
	default:
		v.addf(p+".kind", "unknown action kind %q", a.Kind)
	}
	if a.Timeout.Duration < 0 {
		v.addf(p+".timeout", "must not be negative")
	}
}

func (v *validator) commands(cfg Config, hosts, groups, profiles map[string]int) {
	seen := map[string]bool{}
	for i, c := range cfg.Commands {
		p := "commands[" + itoa(i) + "]"
		if !validAutomationName(c.Name) {
			v.addf(p+".name", "invalid command name %q", c.Name)
		}
		if seen[c.Name] {
			v.addf(p+".name", "duplicate quick command %q", c.Name)
		}
		seen[c.Name] = true
		if c.Command == "" && c.LoginProfile == "" {
			v.addf(p, "quick command requires a command or a login_profile template")
		}
		if c.LoginProfile != "" {
			if _, ok := profiles[c.LoginProfile]; !ok {
				v.addf(p+".login_profile", "unknown login profile %q", c.LoginProfile)
			}
		}
		for j, t := range c.Targets {
			if _, ok := hosts[t]; !ok {
				v.addf(p+".targets["+itoa(j)+"]", "unknown host %q", t)
			}
		}
		for j, g := range c.Groups {
			if _, ok := groups[g]; !ok {
				v.addf(p+".groups["+itoa(j)+"]", "unknown group %q", g)
			}
		}
		if c.LoginProfile != "" && c.Command != "" {
			v.addf(p, "quick command cannot declare both command and login_profile")
		}
		v.validateParams(p, c.Params)
	}
}

func (v *validator) services(cfg Config, hosts map[string]int) {
	seen := map[string]bool{}
	for i, s := range cfg.Services {
		p := "services[" + itoa(i) + "]"
		if !validAutomationName(s.Name) {
			v.addf(p+".name", "invalid service name %q", s.Name)
		}
		if seen[s.Name] {
			v.addf(p+".name", "duplicate service profile %q", s.Name)
		}
		seen[s.Name] = true
		if len(s.Environments) == 0 {
			v.addf(p+".environments", "at least one environment is required")
		}
		envs := make([]string, 0, len(s.Environments))
		for name := range s.Environments {
			envs = append(envs, name)
		}
		sortStrings(envs)
		for _, name := range envs {
			e := s.Environments[name]
			ep := p + ".environments." + name
			if name == "" {
				v.addf(ep, "environment name is required")
			}
			if e.Host != "" && e.Host != "local" && e.Host != "localhost" {
				if _, ok := hosts[e.Host]; !ok {
					v.addf(ep+".host", "unknown host %q", e.Host)
				}
			}
			switch e.Kind {
			case ServiceSystemd:
				if e.Unit == "" {
					v.addf(ep+".unit", "systemd environment requires a unit")
				}
			case ServiceProcess:
				if e.Process == "" {
					v.addf(ep+".process", "process environment requires a pattern")
				}
			case ServiceContainer:
				if e.Container == "" && e.ContainerName == "" {
					v.addf(ep+".container", "container environment requires a container name")
				}
			case ServiceKubernetes:
				if e.WorkloadName == "" && e.Pod == "" {
					v.addf(ep+".workload_name", "kubernetes environment requires a workload or pod")
				}
				if e.Pod == "" && e.WorkloadKind == "" {
					v.addf(ep+".workload_kind", "kubernetes environment requires a workload kind")
				}
			case "":
				v.addf(ep+".kind", "environment kind is required")
			default:
				v.addf(ep+".kind", "unknown environment kind %q", e.Kind)
			}
			if e.Tail < 0 {
				v.addf(ep+".tail", "must not be negative")
			}
		}
	}
}

func (v *validator) workflows(cfg Config, services map[string]bool) {
	seen := map[string]bool{}
	for i, w := range cfg.Workflows {
		p := "workflows[" + itoa(i) + "]"
		if !validAutomationName(w.Name) {
			v.addf(p+".name", "invalid workflow name %q", w.Name)
		}
		if seen[w.Name] {
			v.addf(p+".name", "duplicate workflow %q", w.Name)
		}
		seen[w.Name] = true
		v.validateParams(p, w.Params)
		if len(w.Steps) == 0 {
			v.addf(p+".steps", "workflow requires at least one step")
		}
		ids := map[string]bool{}
		for j, st := range w.Steps {
			sp := p + ".steps[" + itoa(j) + "]"
			if st.ID == "" {
				v.addf(sp+".id", "step id is required")
			} else if ids[st.ID] {
				v.addf(sp+".id", "duplicate step id %q", st.ID)
			}
			ids[st.ID] = true
			if st.Action == nil && st.Wait.Duration <= 0 {
				v.addf(sp, "step requires an action or a wait duration")
			}
			if st.Wait.Duration < 0 {
				v.addf(sp+".wait", "must not be negative")
			}
			if st.Retries < 0 {
				v.addf(sp+".retries", "must not be negative")
			}
			if st.RetryDelay.Duration < 0 {
				v.addf(sp+".retry_delay", "must not be negative")
			}
			v.validateWorkflowAction(sp+".action", st.Action, services)
			v.validateWorkflowAction(sp+".rollback", st.Rollback, services)
			if strings.HasPrefix(st.OnFailure, "goto:") && len(st.OnFailure) > len("goto:") {
				// Target existence is checked in a second pass.
			} else if st.OnFailure != "" && st.OnFailure != "stop" && st.OnFailure != "continue" && st.OnFailure != "rollback" {
				v.addf(sp+".on_failure", "must be stop, continue, rollback or goto:<step-id>")
			}
		}
		for j, st := range w.Steps {
			if strings.HasPrefix(st.OnFailure, "goto:") {
				target := strings.TrimPrefix(st.OnFailure, "goto:")
				if !ids[target] {
					v.addf(p+".steps["+itoa(j)+"].on_failure", "goto target %q is not a step id", target)
				}
			}
		}
	}
}

// itoa is a tiny integer formatter for validation paths.
func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var buf [20]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}

// sortStrings sorts a small slice in place (insertion sort; used for
// deterministic validation issue ordering).
func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
