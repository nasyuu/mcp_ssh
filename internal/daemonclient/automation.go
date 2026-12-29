package daemonclient

import (
	"context"

	"mssh/internal/batch"
	"mssh/internal/wire"
)

// CommandList implements wire.Backend.
func (c *Client) CommandList(ctx context.Context) ([]wire.CommandInfo, error) {
	var out []wire.CommandInfo
	if err := c.call(ctx, "command.list", nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []wire.CommandInfo{}
	}
	return out, nil
}

// CommandRun implements wire.Backend.
func (c *Client) CommandRun(ctx context.Context, req wire.CommandRunRequest) (*wire.CommandRunResponse, error) {
	var out wire.CommandRunResponse
	if err := c.call(ctx, "command.run", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ServiceList implements wire.Backend.
func (c *Client) ServiceList(ctx context.Context) ([]wire.ServiceInfo, error) {
	var out []wire.ServiceInfo
	if err := c.call(ctx, "service.list", nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []wire.ServiceInfo{}
	}
	return out, nil
}

// ServiceExecute implements wire.Backend.
func (c *Client) ServiceExecute(ctx context.Context, req wire.ServiceRequest) (*wire.ServiceResponse, error) {
	var out wire.ServiceResponse
	if err := c.call(ctx, "service.execute", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// BatchPlan implements wire.Backend.
func (c *Client) BatchPlan(ctx context.Context, req wire.BatchRequest) (*wire.BatchPlan, error) {
	var out wire.BatchPlan
	if err := c.call(ctx, "batch.plan", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// BatchExecute implements wire.Backend.
func (c *Client) BatchExecute(ctx context.Context, req wire.BatchRequest) (*batch.Result, error) {
	var out batch.Result
	if err := c.call(ctx, "batch.execute", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// WorkflowList implements wire.Backend.
func (c *Client) WorkflowList(ctx context.Context) ([]wire.WorkflowInfo, error) {
	var out []wire.WorkflowInfo
	if err := c.call(ctx, "workflow.list", nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []wire.WorkflowInfo{}
	}
	return out, nil
}

// WorkflowPlan implements wire.Backend.
func (c *Client) WorkflowPlan(ctx context.Context, req wire.WorkflowPlanRequest) (*wire.WorkflowPlan, error) {
	var out wire.WorkflowPlan
	if err := c.call(ctx, "workflow.plan", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// WorkflowRun implements wire.Backend.
func (c *Client) WorkflowRun(ctx context.Context, req wire.WorkflowRequest) (*wire.WorkflowResult, error) {
	var out wire.WorkflowResult
	if err := c.call(ctx, "workflow.run", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
