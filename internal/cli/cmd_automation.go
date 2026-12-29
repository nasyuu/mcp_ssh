package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"mssh/internal/batch"
	"mssh/internal/errcode"
	"mssh/internal/wire"
)

func kvParams(list []string) (map[string]string, error) {
	out := map[string]string{}
	for _, p := range list {
		i := strings.Index(p, "=")
		if i <= 0 {
			return nil, errcode.New(errcode.CodeInvalidArgument, "invalid parameter "+p+": expected KEY=VALUE")
		}
		out[p[:i]] = p[i+1:]
	}
	return out, nil
}

func (e *env) newCommandCmd() *cobra.Command {
	c := &cobra.Command{Use: "command", Short: "Quick commands configured on the daemon"}
	c.AddCommand(&cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		var out []wire.CommandInfo
		if err := e.withBackend(func(b wire.Backend) error {
			var err error
			out, err = b.CommandList(cmd.Context())
			return err
		}); err != nil {
			return err
		}
		return e.render(out, "name", "description", "command", "targets")
	}})
	var host, approval string
	var params []string
	run := &cobra.Command{Use: "run <name>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		pm, err := kvParams(params)
		if err != nil {
			return err
		}
		var res *wire.CommandRunResponse
		if err := e.withBackend(func(b wire.Backend) error {
			var err error
			res, err = b.CommandRun(cmd.Context(), wire.CommandRunRequest{Name: args[0], Host: host, Params: pm, ApprovalID: approval})
			return err
		}); err != nil {
			return err
		}
		if isTextOutput(e.g.output) && res.Output != "" {
			_, _ = fmt.Fprint(e.stdout, res.Output)
			return nil
		}
		return e.render(res)
	}}
	run.Flags().StringVar(&host, "host", "", "target host")
	run.Flags().StringVar(&approval, "approval", "", "approval id")
	run.Flags().StringSliceVar(&params, "param", nil, "KEY=VALUE parameters")
	c.AddCommand(run)
	return c
}

func (e *env) newServiceCmd() *cobra.Command {
	c := &cobra.Command{Use: "service", Short: "Service profiles across SSH/systemd/Kubernetes/Compose"}
	c.AddCommand(&cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		var out []wire.ServiceInfo
		if err := e.withBackend(func(b wire.Backend) error {
			var err error
			out, err = b.ServiceList(cmd.Context())
			return err
		}); err != nil {
			return err
		}
		return e.render(out, "name", "description")
	}})
	for _, op := range []string{"status", "logs", "start", "stop", "restart", "deploy"} {
		operation := op
		var envName, approval string
		var tail int
		cmd := &cobra.Command{Use: operation + " <service>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			var res *wire.ServiceResponse
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				res, err = b.ServiceExecute(cmd.Context(), wire.ServiceRequest{Service: args[0], Environment: envName, Operation: operation, Tail: tail, ApprovalID: approval})
				return err
			}); err != nil {
				return err
			}
			if isTextOutput(e.g.output) {
				_, _ = fmt.Fprint(e.stdout, res.Output)
				return nil
			}
			return e.render(res)
		}}
		cmd.Flags().StringVar(&envName, "env", "", "environment")
		cmd.Flags().StringVar(&approval, "approval", "", "approval id")
		if operation == "logs" {
			cmd.Flags().IntVar(&tail, "tail", 0, "tail lines")
		}
		c.AddCommand(cmd)
	}
	return c
}

func (e *env) batchRequest(cmd *cobra.Command, args []string, f *batchFlags) (wire.BatchRequest, error) {
	tags, err := kvParams(f.tags)
	if err != nil {
		return wire.BatchRequest{}, err
	}
	attrs, err := kvParams(f.attrs)
	if err != nil {
		return wire.BatchRequest{}, err
	}
	req := wire.BatchRequest{
		Command: strings.Join(args, " "), Names: f.names, Groups: f.groups, Tags: tags, Attributes: attrs,
		Strategy: f.strategy, Concurrency: f.concurrency, BatchSize: f.batchSize, Canary: f.canary,
		Interval: f.interval, FailureThreshold: f.failureThreshold, FailureRatio: f.failureRatio, OnPolicy: f.onPolicy,
		ApprovalID: f.approval,
	}
	return req, nil
}

type batchFlags struct {
	names, groups, tags, attrs     []string
	strategy, onPolicy, approval   string
	concurrency, batchSize, canary int
	failureThreshold               int
	failureRatio                   float64
	interval                       time.Duration
}

func (f *batchFlags) bind(cmd *cobra.Command) {
	fs := cmd.Flags()
	fs.StringSliceVar(&f.names, "host", nil, "target host names")
	fs.StringSliceVar(&f.groups, "group", nil, "target groups")
	fs.StringSliceVar(&f.tags, "tag", nil, "target tag KEY=VALUE")
	fs.StringSliceVar(&f.attrs, "attr", nil, "target attribute KEY=VALUE")
	fs.StringVar(&f.strategy, "strategy", "", "sequential, parallel, rolling or canary")
	fs.IntVar(&f.concurrency, "concurrency", 0, "maximum parallel hosts")
	fs.IntVar(&f.batchSize, "batch-size", 0, "hosts per batch")
	fs.IntVar(&f.canary, "canary", 0, "canary host count")
	fs.DurationVar(&f.interval, "interval", 0, "pause between batches")
	fs.IntVar(&f.failureThreshold, "failure-threshold", 0, "failed hosts that abort the batch")
	fs.Float64Var(&f.failureRatio, "failure-ratio", 0, "failure ratio that aborts the batch")
	fs.StringVar(&f.onPolicy, "on-policy", "", "policy for hosts without an explicit tool rule")
	fs.StringVar(&f.approval, "approval", "", "approval id")
}

func (e *env) newBatchCmd() *cobra.Command {
	c := &cobra.Command{Use: "batch", Short: "Batch operations over a frozen host selection"}
	for _, sub := range []struct {
		use  string
		plan bool
	}{{"plan <command...>", true}, {"run <command...>", false}} {
		f := &batchFlags{}
		planOnly := sub.plan
		cmd := &cobra.Command{Use: sub.use, Args: cobra.MinimumNArgs(1)}
		f.bind(cmd)
		e.registerUserCompletion(cmd)
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			req, err := e.batchRequest(cmd, args, f)
			if err != nil {
				return err
			}
			var plan *wire.BatchPlan
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				plan, err = b.BatchPlan(cmd.Context(), req)
				return err
			}); err != nil {
				return err
			}
			if planOnly {
				if isTextOutput(e.g.output) {
					return e.render(plan.Digest)
				}
				return e.render(plan)
			}
			req.PlanHash = plan.Digest
			var res *batch.Result
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				res, err = b.BatchExecute(cmd.Context(), req)
				return err
			}); err != nil {
				return err
			}
			if isTextOutput(e.g.output) {
				for _, h := range res.Targets {
					_, _ = fmt.Fprintf(e.stdout, "%s\t%s\n", h.Target, h.Status)
				}
				return nil
			}
			return e.render(res)
		}
		c.AddCommand(cmd)
	}
	return c
}

func (e *env) newWorkflowCmd() *cobra.Command {
	c := &cobra.Command{Use: "workflow", Short: "Multi-step workflows with rollback and human gates"}
	c.AddCommand(&cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		var out []wire.WorkflowInfo
		if err := e.withBackend(func(b wire.Backend) error {
			var err error
			out, err = b.WorkflowList(cmd.Context())
			return err
		}); err != nil {
			return err
		}
		return e.render(out, "name", "description")
	}})
	var params []string
	var approval string
	plan := &cobra.Command{Use: "plan <name>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		pm, err := kvParams(params)
		if err != nil {
			return err
		}
		var out *wire.WorkflowPlan
		if err := e.withBackend(func(b wire.Backend) error {
			var err error
			out, err = b.WorkflowPlan(cmd.Context(), wire.WorkflowPlanRequest{Workflow: args[0], Params: pm})
			return err
		}); err != nil {
			return err
		}
		return e.render(out)
	}}
	plan.Flags().StringSliceVar(&params, "param", nil, "KEY=VALUE parameters")
	c.AddCommand(plan)
	run := &cobra.Command{Use: "run <name>", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		pm, err := kvParams(params)
		if err != nil {
			return err
		}
		var resolved *wire.WorkflowPlan
		if err := e.withBackend(func(b wire.Backend) error {
			var err error
			resolved, err = b.WorkflowPlan(cmd.Context(), wire.WorkflowPlanRequest{Workflow: args[0], Params: pm})
			return err
		}); err != nil {
			return err
		}
		var out *wire.WorkflowResult
		if err := e.withBackend(func(b wire.Backend) error {
			var err error
			out, err = b.WorkflowRun(cmd.Context(), wire.WorkflowRequest{Workflow: args[0], Params: pm, ApprovalID: approval, PlanHash: resolved.Digest})
			return err
		}); err != nil {
			return err
		}
		return e.render(out)
	}}
	run.Flags().StringSliceVar(&params, "param", nil, "KEY=VALUE parameters")
	run.Flags().StringVar(&approval, "approval", "", "approval id")
	c.AddCommand(run)
	return c
}
