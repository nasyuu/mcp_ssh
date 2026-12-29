// Package workflow executes ordered automation steps from configuration:
// conditions, waits, bounded retries, result references, failure branches and
// pre-authorised rollbacks (Q54, Q131, Q236). The workflow package stays free
// of transport and policy concerns: the application supplies a Runner that
// executes each action through the task engine or a module facade.
package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/quickcmd"
)

// Action is the rendered, executable form of a workflow action.
type Action struct {
	Kind        string         `json:"kind"`
	Host        string         `json:"host,omitempty"`
	Command     string         `json:"command,omitempty"`
	User        string         `json:"user,omitempty"`
	Shell       string         `json:"shell,omitempty"`
	Service     string         `json:"service,omitempty"`
	Environment string         `json:"environment,omitempty"`
	Operation   string         `json:"operation,omitempty"`
	Request     map[string]any `json:"request,omitempty"`
	Timeout     time.Duration  `json:"timeout,omitempty"`
}

// Result is what a Runner reports for one action.
type Result struct {
	Status   string `json:"status"`
	TaskID   string `json:"task_id,omitempty"`
	ExitCode int    `json:"exit_code,omitempty"`
	Output   string `json:"output,omitempty"`
	Error    string `json:"error,omitempty"`
}

// Runner executes one rendered action. Rollback is true for compensating
// actions, which the application pre-authorises as part of the plan.
type Runner func(ctx context.Context, action Action, rollback bool) Result

// StepResult records one workflow step.
type StepResult struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Status   string `json:"status"` // succeeded | failed | skipped
	Attempts int    `json:"attempts,omitempty"`
	TaskID   string `json:"task_id,omitempty"`
	ExitCode int    `json:"exit_code,omitempty"`
	Output   string `json:"output,omitempty"`
	Error    string `json:"error,omitempty"`
}

// RollbackResult records one compensating action.
type RollbackResult struct {
	Step     string `json:"step"`
	Status   string `json:"status"`
	TaskID   string `json:"task_id,omitempty"`
	ExitCode int    `json:"exit_code,omitempty"`
	Output   string `json:"output,omitempty"`
	Error    string `json:"error,omitempty"`
}

// RunResult is the outcome of one workflow run.
type RunResult struct {
	Workflow  string           `json:"workflow"`
	Status    string           `json:"status"` // succeeded | failed | rolled_back
	Steps     []StepResult     `json:"steps"`
	Rollbacks []RollbackResult `json:"rollbacks,omitempty"`
	Error     string           `json:"error,omitempty"`
}

// Options configure execution.
type Options struct {
	// HostExists validates host-typed parameters.
	HostExists func(string) bool
}

// Digest binds an approval to the exact workflow definition and parameters
// (Q131). It includes every action and rollback because they are part of the
// definition.
func Digest(def config.Workflow, params map[string]string) string {
	b, _ := json.Marshal(struct {
		Definition config.Workflow   `json:"definition"`
		Params     map[string]string `json:"params"`
	}{def, params})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Validate checks workflow structure, conditions and references.
func Validate(def config.Workflow) error {
	if strings.TrimSpace(def.Name) == "" {
		return errcode.New(errcode.CodeInvalidArgument, "workflow name is required")
	}
	if len(def.Steps) == 0 {
		return errcode.New(errcode.CodeInvalidArgument, "workflow requires at least one step")
	}
	seenParam := map[string]bool{}
	for _, p := range def.Params {
		if p.Name == "" || seenParam[p.Name] {
			return errcode.New(errcode.CodeInvalidArgument, "invalid or duplicate workflow parameter "+p.Name)
		}
		seenParam[p.Name] = true
		if p.Type == config.ParamSecret {
			return errcode.New(errcode.CodeInvalidArgument, "workflow parameters cannot be secret")
		}
		typ := p.Type
		if typ == "" {
			typ = config.ParamString
		}
		if !config.ValidParamType(typ) {
			return errcode.New(errcode.CodeInvalidArgument, "unsupported parameter type "+p.Type)
		}
		if p.Pattern != "" {
			if _, err := regexp.Compile(p.Pattern); err != nil {
				return errcode.Wrap(errcode.CodeInvalidArgument, "invalid parameter pattern for "+p.Name, err)
			}
		}
	}
	ids := map[string]bool{}
	for _, st := range def.Steps {
		if st.ID == "" {
			return errcode.New(errcode.CodeInvalidArgument, "workflow step id is required")
		}
		if ids[st.ID] {
			return errcode.New(errcode.CodeInvalidArgument, "duplicate workflow step id "+st.ID)
		}
		ids[st.ID] = true
	}
	for _, st := range def.Steps {
		if _, err := ParseCondition(st.When); err != nil {
			return errcode.Wrap(errcode.CodeInvalidArgument, "invalid condition in step "+st.ID, err)
		}
		if st.Action == nil && st.Wait.Duration <= 0 {
			return errcode.New(errcode.CodeInvalidArgument, "step "+st.ID+" requires an action or a wait duration")
		}
		if st.Retries < 0 {
			return errcode.New(errcode.CodeInvalidArgument, "step "+st.ID+" has negative retries")
		}
		if st.Wait.Duration < 0 || st.RetryDelay.Duration < 0 {
			return errcode.New(errcode.CodeInvalidArgument, "step "+st.ID+" has a negative duration")
		}
		if err := validateAction(st.Action); err != nil {
			return errcode.Wrap(errcode.CodeInvalidArgument, "step "+st.ID+": "+err.Error(), err)
		}
		if err := validateAction(st.Rollback); err != nil {
			return errcode.Wrap(errcode.CodeInvalidArgument, "rollback of step "+st.ID+": "+err.Error(), err)
		}
		on := st.OnFailure
		switch {
		case on == "" || on == "stop" || on == "continue" || on == "rollback":
		case strings.HasPrefix(on, "goto:"):
			target := strings.TrimPrefix(on, "goto:")
			if !ids[target] {
				return errcode.New(errcode.CodeInvalidArgument, "step "+st.ID+" goto target "+target+" is not a step id")
			}
		default:
			return errcode.New(errcode.CodeInvalidArgument, "step "+st.ID+" has invalid on_failure "+on)
		}
	}
	return nil
}

func validateAction(a *config.WorkflowAction) error {
	if a == nil {
		return nil
	}
	switch a.Kind {
	case config.ActionKindExec:
		if strings.TrimSpace(a.Command) == "" {
			return fmt.Errorf("exec action requires a command")
		}
	case config.ActionKindService:
		if a.Service == "" || a.Environment == "" {
			return fmt.Errorf("service action requires service and environment")
		}
	case config.ActionKindContainer, config.ActionKindCluster:
		if a.Operation == "" {
			return fmt.Errorf("%s action requires an operation", a.Kind)
		}
	default:
		return fmt.Errorf("unknown action kind %q", a.Kind)
	}
	return nil
}

// Execute runs the workflow to completion (or a terminal failure branch).
func Execute(ctx context.Context, def config.Workflow, values map[string]string, opts Options, runner Runner) (RunResult, error) {
	if err := Validate(def); err != nil {
		return RunResult{}, err
	}
	resolved, err := quickcmd.ResolveParams(def.Params, values, opts.HostExists)
	if err != nil {
		return RunResult{}, err
	}
	conds := make(map[string]Expr, len(def.Steps))
	for _, st := range def.Steps {
		e, err := ParseCondition(st.When)
		if err != nil {
			return RunResult{}, errcode.Wrap(errcode.CodeInvalidArgument, "invalid condition in step "+st.ID, err)
		}
		conds[st.ID] = e
	}
	index := make(map[string]int, len(def.Steps))
	for i, st := range def.Steps {
		index[st.ID] = i
	}
	out := RunResult{Workflow: def.Name, Status: "succeeded"}
	firstFailure := ""
	steps := map[string]StepResult{}
	executed := make([]bool, len(def.Steps))
	skipped := make([]bool, len(def.Steps))
	record := func(sr StepResult) {
		out.Steps = append(out.Steps, sr)
		steps[sr.ID] = sr
	}
	skipRemaining := func(from int, reason string) {
		for j := from; j < len(def.Steps); j++ {
			if executed[j] || skipped[j] {
				continue
			}
			skipped[j] = true
			record(StepResult{ID: def.Steps[j].ID, Name: def.Steps[j].Name, Status: "skipped", Error: reason})
		}
	}
	for i := 0; i < len(def.Steps); i++ {
		st := def.Steps[i]
		if executed[i] {
			out.Status, out.Error = "failed", "workflow loop detected at step "+st.ID
			skipRemaining(i+1, "workflow loop detected")
			return out, nil
		}
		executed[i] = true
		ec := &evalContext{params: resolved, steps: steps}
		ok, err := EvaluateCondition(conds[st.ID], resolved, steps)
		if err != nil {
			record(StepResult{ID: st.ID, Name: st.Name, Status: "failed", Error: "condition: " + err.Error()})
			out.Status, out.Error = "failed", "step "+st.ID+": condition: "+err.Error()
			skipRemaining(i+1, "not run after failure")
			return out, nil
		}
		if !ok {
			skipped[i] = true
			record(StepResult{ID: st.ID, Name: st.Name, Status: "skipped", Error: "condition not met"})
			continue
		}
		if st.Wait.Duration > 0 {
			t := time.NewTimer(st.Wait.Duration)
			select {
			case <-t.C:
			case <-ctx.Done():
				t.Stop()
				record(StepResult{ID: st.ID, Name: st.Name, Status: "failed", Error: "cancelled"})
				out.Status, out.Error = "failed", "step "+st.ID+": cancelled"
				skipRemaining(i+1, "cancelled")
				return out, nil
			}
		}
		var action Action
		if st.Action != nil {
			action, err = renderAction(*st.Action, ec)
			if err != nil {
				record(StepResult{ID: st.ID, Name: st.Name, Status: "failed", Error: "render: " + err.Error()})
				out.Status, out.Error = "failed", "step "+st.ID+": render: "+err.Error()
				skipRemaining(i+1, "not run after failure")
				return out, nil
			}
		}
		sr := StepResult{ID: st.ID, Name: st.Name, Status: "succeeded"}
		var last Result
		if st.Action != nil {
			for attempt := 1; ; attempt++ {
				sr.Attempts = attempt
				last = runner(ctx, action, false)
				if last.Status == "succeeded" {
					sr.Status = "succeeded"
					break
				}
				if attempt > st.Retries || ctx.Err() != nil {
					sr.Status = "failed"
					if last.Error == "" && ctx.Err() != nil {
						last.Error = "cancelled"
					}
					break
				}
				if st.RetryDelay.Duration > 0 {
					t := time.NewTimer(st.RetryDelay.Duration)
					select {
					case <-t.C:
					case <-ctx.Done():
						t.Stop()
					}
				}
			}
			sr.TaskID, sr.ExitCode, sr.Output = last.TaskID, last.ExitCode, last.Output
		}
		if sr.Status == "failed" {
			sr.Error = last.Error
			if sr.Error == "" {
				sr.Error = "step failed"
			}
		}
		record(sr)
		if sr.Status == "succeeded" {
			continue
		}
		switch {
		case st.OnFailure == "" || st.OnFailure == "stop":
			out.Status, out.Error = "failed", "step "+st.ID+": "+sr.Error
			skipRemaining(i+1, "not run after failure")
			return out, nil
		case st.OnFailure == "continue":
			if firstFailure == "" {
				firstFailure = "step " + st.ID + ": " + sr.Error
			}
			continue
		case strings.HasPrefix(st.OnFailure, "goto:"):
			target := strings.TrimPrefix(st.OnFailure, "goto:")
			ti, ok := index[target]
			if !ok {
				out.Status, out.Error = "failed", "step "+st.ID+": unknown goto target "+target
				skipRemaining(i+1, "not run after failure")
				return out, nil
			}
			if executed[ti] {
				out.Status, out.Error = "failed", "workflow loop detected: step "+st.ID+" jumps back to "+target
				skipRemaining(i+1, "workflow loop detected")
				return out, nil
			}
			for j := i + 1; j < ti; j++ {
				if !executed[j] && !skipped[j] {
					skipped[j] = true
					record(StepResult{ID: def.Steps[j].ID, Name: def.Steps[j].Name, Status: "skipped", Error: "skipped by branch to " + target})
				}
			}
			i = ti - 1 // the loop increment moves to ti
		case st.OnFailure == "rollback":
			rollStatus, rollErr := rollback(ctx, def, i, steps, resolved, runner, &out)
			out.Status = rollStatus
			if rollErr != nil {
				out.Error = rollErr.Error()
			} else {
				out.Error = "step " + st.ID + ": " + sr.Error
			}
			skipRemaining(i+1, "not run after failure")
			return out, nil
		}
	}
	if firstFailure != "" {
		out.Status = "failed"
		out.Error = firstFailure
	}
	return out, nil
}

// rollback runs the failed step's rollback and then the rollbacks of earlier
// succeeded steps in reverse order (Q131).
func rollback(ctx context.Context, def config.Workflow, failedAt int, steps map[string]StepResult, params map[string]string, runner Runner, out *RunResult) (string, error) {
	type item struct {
		stepID string
		action *config.WorkflowAction
	}
	var items []item
	if rb := def.Steps[failedAt].Rollback; rb != nil {
		items = append(items, item{stepID: def.Steps[failedAt].ID, action: rb})
	}
	for j := failedAt - 1; j >= 0; j-- {
		st := def.Steps[j]
		if st.Rollback == nil {
			continue
		}
		if steps[st.ID].Status != "succeeded" {
			continue
		}
		items = append(items, item{stepID: st.ID, action: st.Rollback})
	}
	var firstErr error
	for _, it := range items {
		ec := &evalContext{params: params, steps: steps}
		act, err := renderAction(*it.action, ec)
		rr := RollbackResult{Step: it.stepID, Status: "succeeded"}
		if err != nil {
			rr.Status, rr.Error = "failed", "render: "+err.Error()
		} else {
			res := runner(ctx, act, true)
			rr.Status, rr.TaskID, rr.ExitCode, rr.Output = res.Status, res.TaskID, res.ExitCode, res.Output
			if rr.Status == "" {
				rr.Status = "failed"
			}
			rr.Error = res.Error
			if rr.Status != "succeeded" && rr.Error == "" {
				rr.Error = "rollback failed"
			}
		}
		out.Rollbacks = append(out.Rollbacks, rr)
		if rr.Status != "succeeded" && firstErr == nil {
			firstErr = fmt.Errorf("rollback failed at step %s: %s", it.stepID, rr.Error)
		}
	}
	if firstErr != nil {
		return "failed", firstErr
	}
	return "rolled_back", nil
}

var refPattern = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.-]+)\s*\}\}`)

func substitute(text string, ec *evalContext, shellQuote bool) (string, error) {
	var firstErr error
	out := refPattern.ReplaceAllStringFunc(text, func(m string) string {
		name := refPattern.FindStringSubmatch(m)[1]
		v, err := ec.lookup(name)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			return m
		}
		if shellQuote {
			return quickcmd.ShellQuote(v.s)
		}
		return v.s
	})
	if firstErr != nil {
		return "", firstErr
	}
	return out, nil
}

func renderAction(a config.WorkflowAction, ec *evalContext) (Action, error) {
	out := Action{Kind: a.Kind, Timeout: a.Timeout.Duration}
	var err error
	if out.Host, err = substitute(a.Host, ec, false); err != nil {
		return Action{}, err
	}
	if out.Command, err = substitute(a.Command, ec, true); err != nil {
		return Action{}, err
	}
	if out.User, err = substitute(a.User, ec, false); err != nil {
		return Action{}, err
	}
	if out.Shell, err = substitute(a.Shell, ec, false); err != nil {
		return Action{}, err
	}
	if out.Service, err = substitute(a.Service, ec, false); err != nil {
		return Action{}, err
	}
	if out.Environment, err = substitute(a.Environment, ec, false); err != nil {
		return Action{}, err
	}
	if out.Operation, err = substitute(a.Operation, ec, false); err != nil {
		return Action{}, err
	}
	if len(a.Request) > 0 {
		req, err := substituteMap(a.Request, ec)
		if err != nil {
			return Action{}, err
		}
		out.Request = req
	}
	return out, nil
}

func substituteMap(in map[string]any, ec *evalContext) (map[string]any, error) {
	out := make(map[string]any, len(in))
	for k, v := range in {
		switch tv := v.(type) {
		case string:
			s, err := substitute(tv, ec, false)
			if err != nil {
				return nil, err
			}
			out[k] = s
		case map[string]any:
			m, err := substituteMap(tv, ec)
			if err != nil {
				return nil, err
			}
			out[k] = m
		case []any:
			arr := make([]any, len(tv))
			for i, el := range tv {
				if s, ok := el.(string); ok {
					sub, err := substitute(s, ec, false)
					if err != nil {
						return nil, err
					}
					arr[i] = sub
				} else {
					arr[i] = el
				}
			}
			out[k] = arr
		default:
			out[k] = v
		}
	}
	return out, nil
}
