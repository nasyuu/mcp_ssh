package daemonclient

import (
	"context"

	"mssh/internal/wire"
)

// ContainerExecute implements wire.Backend.
func (c *Client) ContainerExecute(ctx context.Context, req wire.ContainerRequest) (*wire.ContainerResponse, error) {
	var out wire.ContainerResponse
	if err := c.call(ctx, "container.execute", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
