package daemonclient

import (
	"context"

	"mssh/internal/wire"
)

// PlanCreate implements wire.Backend.
func (c *Client) PlanCreate(ctx context.Context, req wire.PlanCreateRequest) (*wire.PlanInfo, error) {
	var out wire.PlanInfo
	if err := c.call(ctx, "plan.create", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) planAction(ctx context.Context, method, id string) (*wire.PlanInfo, error) {
	var out wire.PlanInfo
	if err := c.call(ctx, method, struct {
		ID string `json:"id"`
	}{ID: id}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PlanGet implements wire.Backend.
func (c *Client) PlanGet(ctx context.Context, id string) (*wire.PlanInfo, error) {
	return c.planAction(ctx, "plan.get", id)
}

// PlanList implements wire.Backend.
func (c *Client) PlanList(ctx context.Context) ([]wire.PlanInfo, error) {
	var out []wire.PlanInfo
	if err := c.call(ctx, "plan.list", nil, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []wire.PlanInfo{}
	}
	return out, nil
}

// PlanApply implements wire.Backend.
func (c *Client) PlanApply(ctx context.Context, id string) (*wire.PlanInfo, error) {
	return c.planAction(ctx, "plan.apply", id)
}

// PlanCancel implements wire.Backend.
func (c *Client) PlanCancel(ctx context.Context, id string) (*wire.PlanInfo, error) {
	return c.planAction(ctx, "plan.cancel", id)
}
