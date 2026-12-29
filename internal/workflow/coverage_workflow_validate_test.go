package workflow_test

import (
	"strings"
	"testing"
	"time"

	"mssh/internal/config"
	"mssh/internal/workflow"
)

func TestCovMid2WorkflowValidateEdges(t *testing.T) {
	exec := func() *config.WorkflowAction {
		return &config.WorkflowAction{Kind: config.ActionKindExec, Command: "true"}
	}
	base := func() config.Workflow {
		return config.Workflow{
			Name:  "wf",
			Steps: []config.WorkflowStep{{ID: "one", Action: exec()}},
		}
	}

	cases := []struct {
		name string
		def  func() config.Workflow
		want string
	}{
		{"empty name", func() config.Workflow {
			d := base()
			d.Name = "  "
			return d
		}, "name is required"},
		{"no steps", func() config.Workflow {
			d := base()
			d.Steps = nil
			return d
		}, "at least one step"},
		{"empty param name", func() config.Workflow {
			d := base()
			d.Params = []config.CommandParam{{Name: ""}}
			return d
		}, "invalid or duplicate workflow parameter"},
		{"duplicate param", func() config.Workflow {
			d := base()
			d.Params = []config.CommandParam{{Name: "p", Type: config.ParamString}, {Name: "p", Type: config.ParamString}}
			return d
		}, "invalid or duplicate workflow parameter"},
		{"unsupported param type", func() config.Workflow {
			d := base()
			d.Params = []config.CommandParam{{Name: "p", Type: "nonsense"}}
			return d
		}, "unsupported parameter type"},
		{"invalid param pattern", func() config.Workflow {
			d := base()
			d.Params = []config.CommandParam{{Name: "p", Pattern: "[unterminated"}}
			return d
		}, "invalid parameter pattern"},
		{"empty step id", func() config.Workflow {
			d := base()
			d.Steps[0].ID = ""
			return d
		}, "step id is required"},
		{"negative retry delay", func() config.Workflow {
			d := base()
			d.Steps[0].RetryDelay = dur(-time.Second)
			return d
		}, "negative duration"},
		{"invalid rollback", func() config.Workflow {
			d := base()
			d.Steps[0].Rollback = &config.WorkflowAction{Kind: "bogus"}
			return d
		}, "rollback of step one"},
		{"invalid on failure", func() config.Workflow {
			d := base()
			d.Steps[0].OnFailure = "explode"
			return d
		}, "invalid on_failure"},
		{"service missing fields", func() config.Workflow {
			d := base()
			d.Steps[0].Action = &config.WorkflowAction{Kind: config.ActionKindService, Service: "nginx"}
			return d
		}, "service action requires service and environment"},
		{"container missing operation", func() config.Workflow {
			d := base()
			d.Steps[0].Action = &config.WorkflowAction{Kind: config.ActionKindContainer}
			return d
		}, "requires an operation"},
		{"unknown action kind", func() config.Workflow {
			d := base()
			d.Steps[0].Action = &config.WorkflowAction{Kind: "bogus"}
			return d
		}, "unknown action kind"},
		{"goto unknown target", func() config.Workflow {
			d := base()
			d.Steps[0].OnFailure = "goto:missing"
			return d
		}, "goto target missing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := workflow.Validate(tc.def())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() error = %v, want substring %q", err, tc.want)
			}
		})
	}

	// Default parameter type is accepted.
	d := base()
	d.Params = []config.CommandParam{{Name: "p"}}
	if err := workflow.Validate(d); err != nil {
		t.Fatalf("default param type rejected: %v", err)
	}
	// Valid goto target and valid service action pass.
	d = base()
	d.Steps[0].OnFailure = "goto:one"
	d.Steps[0].Action = &config.WorkflowAction{Kind: config.ActionKindService, Service: "nginx", Environment: "prod"}
	if err := workflow.Validate(d); err != nil {
		t.Fatalf("valid goto/service rejected: %v", err)
	}
}
