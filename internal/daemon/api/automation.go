package api

import (
	"context"
	"encoding/json"

	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

// automationRoutes registers quick commands, the service model, batches and
// workflows (Q44, Q50, Q51, Q53, Q122, Q131).
func (s *API) automationRoutes() {
	s.route("command.list", false, func(ctx context.Context, _ policy.ClientInfo, _ json.RawMessage) (any, error) {
		return s.a.CommandList(ctx)
	})
	s.route("command.run", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		var req wire.CommandRunRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "invalid command request", err)
		}
		return s.a.CommandRun(ctx, who, req)
	})
	s.route("service.list", false, func(ctx context.Context, _ policy.ClientInfo, _ json.RawMessage) (any, error) {
		return s.a.ServiceList(ctx)
	})
	s.route("service.execute", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		var req wire.ServiceRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "invalid service request", err)
		}
		return s.a.ServiceExecute(ctx, who, req)
	})
	s.route("batch.plan", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		var req wire.BatchRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "invalid batch request", err)
		}
		return s.a.BatchPlan(ctx, who, req)
	})
	s.route("batch.execute", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		var req wire.BatchRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "invalid batch request", err)
		}
		return s.a.BatchExecute(ctx, who, req)
	})
	s.route("workflow.list", false, func(ctx context.Context, _ policy.ClientInfo, _ json.RawMessage) (any, error) {
		return s.a.WorkflowList(ctx)
	})
	s.route("workflow.plan", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		var req wire.WorkflowPlanRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "invalid workflow request", err)
		}
		return s.a.WorkflowPlan(ctx, who, req)
	})
	s.route("workflow.run", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		var req wire.WorkflowRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "invalid workflow request", err)
		}
		return s.a.WorkflowRun(ctx, who, req)
	})
}
