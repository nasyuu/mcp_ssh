package wire

import (
	"time"

	"mssh/internal/batch"
	"mssh/internal/workflow"
)

// --- automation (Phase 11: Q44, Q50, Q51, Q53, Q54, Q122, Q131, Q132) -----

// CommandParameter declares one parameter of a quick command or workflow.
type CommandParameter struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Default     string   `json:"default,omitempty"`
	Allowed     []string `json:"allowed,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
}

// CommandInfo describes a configured quick command.
type CommandInfo struct {
	Name         string             `json:"name"`
	Description  string             `json:"description,omitempty"`
	Command      string             `json:"command,omitempty"`
	Params       []CommandParameter `json:"params,omitempty"`
	Targets      []string           `json:"targets,omitempty"`
	Groups       []string           `json:"groups,omitempty"`
	User         string             `json:"user,omitempty"`
	Shell        string             `json:"shell,omitempty"`
	Confirm      bool               `json:"confirm,omitempty"`
	Encoding     string             `json:"encoding,omitempty"`
	LoginProfile string             `json:"login_profile,omitempty"`
}

// CommandRunRequest runs a quick command against one host.
type CommandRunRequest struct {
	Name       string            `json:"name"`
	Params     map[string]string `json:"params,omitempty"`
	Host       string            `json:"host,omitempty"`
	ApprovalID string            `json:"approval_id,omitempty"`
}

// CommandRunResponse reports the rendered command and the task or session
// started for it. Secret parameter values never appear in Command.
type CommandRunResponse struct {
	Name        string `json:"name"`
	Host        string `json:"host,omitempty"`
	Command     string `json:"command,omitempty"`
	Interactive bool   `json:"interactive,omitempty"`
	TaskID      string `json:"task_id,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	Status      string `json:"status,omitempty"`
	ExitCode    int    `json:"exit_code,omitempty"`
	Output      string `json:"output,omitempty"`
}

// ServiceEnvironmentInfo describes one service environment binding.
type ServiceEnvironmentInfo struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Host      string `json:"host,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Workload  string `json:"workload,omitempty"`
	Unit      string `json:"unit,omitempty"`
	Container string `json:"container,omitempty"`
}

// ServiceInfo describes a configured service profile.
type ServiceInfo struct {
	Name         string                   `json:"name"`
	Description  string                   `json:"description,omitempty"`
	Environments []ServiceEnvironmentInfo `json:"environments"`
}

// ServiceRequest addresses one service operation.
type ServiceRequest struct {
	Service     string `json:"service"`
	Environment string `json:"environment,omitempty"`
	Operation   string `json:"operation,omitempty"`
	Tail        int    `json:"tail,omitempty"`
	ApprovalID  string `json:"approval_id,omitempty"`
}

// ServiceResponse is the outcome of a service operation.
type ServiceResponse struct {
	Service     string `json:"service"`
	Environment string `json:"environment,omitempty"`
	Operation   string `json:"operation,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Output      string `json:"output,omitempty"`
	ExitCode    int    `json:"exit_code,omitempty"`
	TaskID      string `json:"task_id,omitempty"`
}

// BatchRequest runs one command over a frozen target set (Q50, Q51, Q131,
// Q132). Names, Groups, Tags and Attributes select hosts; without a selection
// the request is rejected rather than guessed.
type BatchRequest struct {
	Command          string            `json:"command"`
	Names            []string          `json:"names,omitempty"`
	Groups           []string          `json:"groups,omitempty"`
	Tags             map[string]string `json:"tags,omitempty"`
	Attributes       map[string]string `json:"attributes,omitempty"`
	Strategy         string            `json:"strategy,omitempty"`
	Concurrency      int               `json:"concurrency,omitempty"`
	BatchSize        int               `json:"batch_size,omitempty"`
	Canary           int               `json:"canary,omitempty"`
	Interval         time.Duration     `json:"interval,omitempty"`
	FailureThreshold int               `json:"failure_threshold,omitempty"`
	FailureRatio     float64           `json:"failure_ratio,omitempty"`
	OnPolicy         string            `json:"on_policy,omitempty"`
	ApprovalID       string            `json:"approval_id,omitempty"`
	PlanHash         string            `json:"plan_hash,omitempty"`
}

// BatchPlan is the frozen plan returned before execution. Digest binds the
// approval to exactly these targets and options.
type BatchPlan struct {
	Plan   *batch.Plan `json:"plan"`
	Digest string      `json:"digest"`
}

// WorkflowStepInfo summarises one workflow step.
type WorkflowStepInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	When        string `json:"when,omitempty"`
	Retries     int    `json:"retries,omitempty"`
	OnFailure   string `json:"on_failure,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Service     string `json:"service,omitempty"`
	Operation   string `json:"operation,omitempty"`
	HasRollback bool   `json:"has_rollback,omitempty"`
}

// WorkflowInfo describes a configured workflow.
type WorkflowInfo struct {
	Name        string             `json:"name"`
	Description string             `json:"description,omitempty"`
	Params      []CommandParameter `json:"params,omitempty"`
	Steps       []WorkflowStepInfo `json:"steps"`
}

// WorkflowPlan is the resolved workflow preview; Digest binds an approval to
// the definition and parameter values.
type WorkflowPlan struct {
	Workflow string             `json:"workflow"`
	Digest   string             `json:"digest"`
	Params   []CommandParameter `json:"params,omitempty"`
	Steps    []WorkflowStepInfo `json:"steps"`
}

// WorkflowRequest runs a configured workflow.
type WorkflowRequest struct {
	Workflow   string            `json:"workflow"`
	Params     map[string]string `json:"params,omitempty"`
	ApprovalID string            `json:"approval_id,omitempty"`
	PlanHash   string            `json:"plan_hash,omitempty"`
}

// WorkflowResult wraps a workflow run so the wire stays explicit.
type WorkflowResult struct {
	Result *workflow.RunResult `json:"result"`
}

// WorkflowPlanRequest previews a workflow with validated parameters.
type WorkflowPlanRequest struct {
	Workflow string            `json:"workflow"`
	Params   map[string]string `json:"params,omitempty"`
}
