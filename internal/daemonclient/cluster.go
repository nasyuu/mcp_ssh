package daemonclient

import (
	"context"

	"mssh/internal/wire"
)

// ClusterExecute implements wire.Backend.
func (c *Client) ClusterExecute(ctx context.Context, req wire.ClusterRequest) (*wire.ClusterResponse, error) {
	var out wire.ClusterResponse
	if err := c.call(ctx, "cluster.execute", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ForwardExecute implements wire.Backend.
func (c *Client) ForwardExecute(ctx context.Context, req wire.ForwardRequest) (*wire.ForwardResponse, error) {
	var out wire.ForwardResponse
	if err := c.call(ctx, "forward.execute", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
