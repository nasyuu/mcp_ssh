package workflow_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"mssh/internal/config"
	"mssh/internal/workflow"
)

func dur(d time.Duration) config.Duration { return config.Duration{Duration: d} }

func execAction(cmd string) *config.WorkflowAction {
	return &config.WorkflowAction{Kind: config.ActionKindExec, Host: "web", Command: cmd}
}

func TestValidateWorkflow(t *testing.T) {
	cases := []struct {
		name string
		def  config.Workflow
		want string
	}{
		{"secret params rejected", config.Workflow{Name: "wf", Params: []config.CommandParam{{Name: "pw", Type: config.ParamSecret}}, Steps: []config.WorkflowStep{{ID: "a", Action: execAction("true")}}}, "cannot be secret"},
		{"duplicate step id", config.Workflow{Name: "wf", Steps: []config.WorkflowStep{{ID: "a", Action: execAction("true")}, {ID: "a", Action: execAction("true")}}}, "duplicate workflow step id"},
		{"goto unknown", config.Workflow{Name: "wf", Steps: []config.WorkflowStep{{ID: "a", Action: execAction("true"), OnFailure: "goto:ghost"}}}, "not a step id"},
		{"no action or wait", config.Workflow{Name: "wf", Steps: []config.WorkflowStep{{ID: "a"}}}, "requires an action or a wait"},
		{"bad condition", config.Workflow{Name: "wf", Steps: []config.WorkflowStep{{ID: "a", When: "params.x ==", Action: execAction("true")}}}, "invalid condition"},
		{"bad action kind", config.Workflow{Name: "wf", Steps: []config.WorkflowStep{{ID: "a", Action: &config.WorkflowAction{Kind: "nope"}}}}, "unknown action kind"},
		{"exec without command", config.Workflow{Name: "wf", Steps: []config.WorkflowStep{{ID: "a", Action: &config.WorkflowAction{Kind: "exec"}}}}, "requires a command"},
		{"negative retries", config.Workflow{Name: "wf", Steps: []config.WorkflowStep{{ID: "a", Retries: -1, Action: execAction("true")}}}, "negative retries"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := workflow.Validate(tc.def)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate error = %v, want containing %q", err, tc.want)
			}
		})
	}
	valid := config.Workflow{Name: "wf", Params: []config.CommandParam{{Name: "env", Type: config.ParamEnum, Allowed: []string{"prod", "dev"}}}, Steps: []config.WorkflowStep{
		{ID: "a", Action: execAction("echo {{env}}"), OnFailure: "goto:b"},
		{ID: "b", Wait: dur(time.Millisecond), OnFailure: "rollback", Rollback: execAction("undo")},
	}}
	if err := workflow.Validate(valid); err != nil {
		t.Fatalf("valid workflow: %v", err)
	}
}

func TestExecuteRunsStepsWithConditionsAndReferences(t *testing.T) {
	def := config.Workflow{
		Name:   "deploy",
		Params: []config.CommandParam{{Name: "env", Type: config.ParamEnum, Allowed: []string{"prod", "dev"}}, {Name: "msg", Type: config.ParamString}},
		Steps: []config.WorkflowStep{
			{ID: "first", Action: execAction("echo {{msg}}")},
			{ID: "prod-only", When: `params.env == "prod"`, Action: execAction("deploy {{env}}")},
			{ID: "after", When: `steps.first.status == "succeeded" && steps.first.exit_code == 0`, Action: execAction("echo {{steps.first.output}}")},
			{ID: "wait", Wait: dur(5 * time.Millisecond)},
		},
	}
	var calls []workflow.Action
	res, err := workflow.Execute(context.Background(), def, map[string]string{"env": "prod", "msg": "a; rm -rf /"}, workflow.Options{}, func(_ context.Context, a workflow.Action, rollback bool) workflow.Result {
		if rollback {
			t.Fatal("unexpected rollback")
		}
		calls = append(calls, a)
		return workflow.Result{Status: "succeeded", TaskID: "t-" + a.Command, ExitCode: 0, Output: "out {{literal}}"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "succeeded" || res.Error != "" {
		t.Fatalf("result = %+v", res)
	}
	if len(calls) != 3 {
		t.Fatalf("calls = %d, want 3: %+v", len(calls), calls)
	}
	// Metacharacters in parameters are shell-quoted when rendering commands.
	if calls[0].Command != "echo 'a; rm -rf /'" {
		t.Fatalf("first command = %q", calls[0].Command)
	}
	if calls[1].Command != "deploy 'prod'" {
		t.Fatalf("second command = %q", calls[1].Command)
	}
	// Output is substituted raw and is not interpreted as a template again.
	if calls[2].Command != "echo 'out {{literal}}'" {
		t.Fatalf("third command = %q", calls[2].Command)
	}
	if len(res.Steps) != 4 || res.Steps[3].Status != "succeeded" {
		t.Fatalf("steps = %+v", res.Steps)
	}

	// Condition false skips the step without calling the runner.
	var devCalls []string
	dev, err := workflow.Execute(context.Background(), def, map[string]string{"env": "dev", "msg": "x"}, workflow.Options{}, func(_ context.Context, a workflow.Action, _ bool) workflow.Result {
		devCalls = append(devCalls, a.Command)
		return workflow.Result{Status: "succeeded"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(devCalls) != 2 || strings.Contains(strings.Join(devCalls, "|"), "deploy") {
		t.Fatalf("dev calls = %v", devCalls)
	}
	for _, sr := range dev.Steps {
		if sr.ID == "prod-only" && (sr.Status != "skipped" || sr.Error != "condition not met") {
			t.Fatalf("prod-only = %+v", sr)
		}
	}
}

func TestExecuteRetriesAndReportsAttempts(t *testing.T) {
	def := config.Workflow{Name: "retry", Steps: []config.WorkflowStep{{ID: "a", Retries: 2, RetryDelay: dur(time.Millisecond), Action: execAction("flaky")}}}
	attempts := 0
	res, err := workflow.Execute(context.Background(), def, nil, workflow.Options{}, func(context.Context, workflow.Action, bool) workflow.Result {
		attempts++
		if attempts < 3 {
			return workflow.Result{Status: "failed", Error: "boom"}
		}
		return workflow.Result{Status: "succeeded", TaskID: "t3"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "succeeded" || attempts != 3 || res.Steps[0].Attempts != 3 || res.Steps[0].TaskID != "t3" {
		t.Fatalf("res = %+v attempts=%d", res, attempts)
	}

	// Exhausted retries fail the workflow and mark remaining steps skipped.
	def2 := config.Workflow{Name: "fail", Steps: []config.WorkflowStep{
		{ID: "a", Retries: 1, Action: execAction("bad")},
		{ID: "b", Action: execAction("never")},
	}}
	attempts = 0
	res, err = workflow.Execute(context.Background(), def2, nil, workflow.Options{}, func(context.Context, workflow.Action, bool) workflow.Result {
		attempts++
		return workflow.Result{Status: "failed", Error: "nope", TaskID: "t"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || res.Status != "failed" || !strings.Contains(res.Error, "step a: nope") {
		t.Fatalf("res = %+v attempts=%d", res, attempts)
	}
	if len(res.Steps) != 2 || res.Steps[1].Status != "skipped" {
		t.Fatalf("steps = %+v", res.Steps)
	}
}

func TestExecuteFailureBranches(t *testing.T) {
	// continue runs cleanup steps but the run still reports the failure.
	def := config.Workflow{Name: "cont", Steps: []config.WorkflowStep{
		{ID: "a", Action: execAction("bad"), OnFailure: "continue"},
		{ID: "b", Action: execAction("cleanup")},
	}}
	ran := map[string]bool{}
	res, err := workflow.Execute(context.Background(), def, nil, workflow.Options{}, func(_ context.Context, a workflow.Action, _ bool) workflow.Result {
		ran[a.Command] = true
		if a.Command == "bad" {
			return workflow.Result{Status: "failed", Error: "bad thing"}
		}
		return workflow.Result{Status: "succeeded"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "failed" || !ran["cleanup"] || !strings.Contains(res.Error, "bad thing") {
		t.Fatalf("res = %+v ran=%v", res, ran)
	}

	// Forward goto skips intermediate steps.
	gotoDef := config.Workflow{Name: "goto", Steps: []config.WorkflowStep{
		{ID: "a", Action: execAction("check"), OnFailure: "goto:c"},
		{ID: "b", Action: execAction("between")},
		{ID: "c", Action: execAction("recover")},
	}}
	ran = map[string]bool{}
	res, err = workflow.Execute(context.Background(), gotoDef, nil, workflow.Options{}, func(_ context.Context, a workflow.Action, _ bool) workflow.Result {
		ran[a.Command] = true
		if a.Command == "check" {
			return workflow.Result{Status: "failed", Error: "check failed"}
		}
		return workflow.Result{Status: "succeeded"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "succeeded" || ran["between"] || !ran["recover"] {
		t.Fatalf("res = %+v ran=%v", res, ran)
	}
	if res.Steps[1].Status != "skipped" {
		t.Fatalf("between = %+v", res.Steps[1])
	}

	// A backward goto would loop and is rejected at runtime.
	loopDef := config.Workflow{Name: "loop", Steps: []config.WorkflowStep{
		{ID: "a", Action: execAction("one")},
		{ID: "b", Action: execAction("two"), OnFailure: "goto:a"},
	}}
	res, err = workflow.Execute(context.Background(), loopDef, nil, workflow.Options{}, func(_ context.Context, a workflow.Action, _ bool) workflow.Result {
		if a.Command == "two" {
			return workflow.Result{Status: "failed", Error: "two failed"}
		}
		return workflow.Result{Status: "succeeded"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "failed" || !strings.Contains(res.Error, "loop detected") {
		t.Fatalf("res = %+v", res)
	}
}

func TestExecuteRollbackReverseOrder(t *testing.T) {
	def := config.Workflow{Name: "roll", Steps: []config.WorkflowStep{
		{ID: "a", Action: execAction("create a"), Rollback: execAction("delete-a {{steps.a.task_id}}")},
		{ID: "b", Action: execAction("create b"), Rollback: execAction("delete-b")},
		{ID: "c", Action: execAction("create c"), Rollback: execAction("delete-c"), OnFailure: "rollback"},
		{ID: "d", Action: execAction("never")},
	}}
	var order []string
	res, err := workflow.Execute(context.Background(), def, nil, workflow.Options{}, func(_ context.Context, a workflow.Action, rb bool) workflow.Result {
		order = append(order, a.Command)
		if a.Command == "create c" {
			return workflow.Result{Status: "failed", Error: "c broke"}
		}
		if rb && a.Command == "delete-b" {
			return workflow.Result{Status: "failed", Error: "b rollback broke"}
		}
		return workflow.Result{Status: "succeeded", TaskID: "t-" + strings.ReplaceAll(a.Command, " ", "-")}
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(order) != 6 {
		t.Fatalf("order = %v", order)
	}
	// Failing step's rollback first, then successful steps in reverse order.
	want := []string{"create a", "create b", "create c", "delete-c", "delete-b", "delete-a 't-create-a'"}
	for i, w := range want {
		if order[i] != w {
			t.Fatalf("order[%d] = %q, want %q (all %v)", i, order[i], w, order)
		}
	}
	if res.Status != "failed" || !strings.Contains(res.Error, "rollback failed at step b") {
		t.Fatalf("res = %+v", res)
	}
	if len(res.Rollbacks) != 3 || res.Rollbacks[0].Step != "c" || res.Rollbacks[1].Step != "b" || res.Rollbacks[2].Step != "a" {
		t.Fatalf("rollbacks = %+v", res.Rollbacks)
	}
	if res.Steps[len(res.Steps)-1].ID != "d" || res.Steps[len(res.Steps)-1].Status != "skipped" {
		t.Fatalf("steps = %+v", res.Steps)
	}

	// All rollbacks succeeding yields rolled_back.
	order = nil
	res, err = workflow.Execute(context.Background(), def, nil, workflow.Options{}, func(_ context.Context, a workflow.Action, rb bool) workflow.Result {
		order = append(order, a.Command)
		if a.Command == "create c" {
			return workflow.Result{Status: "failed", Error: "c broke"}
		}
		return workflow.Result{Status: "succeeded", TaskID: "t-" + strings.ReplaceAll(a.Command, " ", "-")}
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "rolled_back" {
		t.Fatalf("status = %q error=%q rollbacks=%+v", res.Status, res.Error, res.Rollbacks)
	}
	if order[len(order)-1] != "delete-a 't-create-a'" || order[len(order)-2] != "delete-b" {
		t.Fatalf("rollback order = %v", order)
	}
}

func TestExecuteCancellationAndDigest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	def := config.Workflow{Name: "wait", Steps: []config.WorkflowStep{{ID: "w", Wait: dur(time.Hour), Action: execAction("never")}}}
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	res, err := workflow.Execute(ctx, def, nil, workflow.Options{}, func(context.Context, workflow.Action, bool) workflow.Result {
		t.Fatal("runner should not be called after cancellation")
		return workflow.Result{}
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "failed" || !strings.Contains(res.Error, "cancelled") {
		t.Fatalf("res = %+v", res)
	}

	d1 := workflow.Digest(config.Workflow{Name: "x", Steps: []config.WorkflowStep{{ID: "a", Action: execAction("one")}}}, map[string]string{"p": "1"})
	d2 := workflow.Digest(config.Workflow{Name: "x", Steps: []config.WorkflowStep{{ID: "a", Action: execAction("one")}}}, map[string]string{"p": "2"})
	d3 := workflow.Digest(config.Workflow{Name: "x", Steps: []config.WorkflowStep{{ID: "a", Action: execAction("one")}}}, map[string]string{"p": "1"})
	if d1 == d2 || d1 != d3 || len(d1) != 64 {
		t.Fatalf("digests %q %q %q", d1, d2, d3)
	}
}
