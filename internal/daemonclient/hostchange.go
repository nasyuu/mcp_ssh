package daemonclient

import (
	"context"

	"mssh/internal/wire"
)

// HostChangePreview implements wire.Backend.
func (c *Client) HostChangePreview(ctx context.Context, req wire.HostChangeRequest) (*wire.HostChangePreview, error) {
	var out wire.HostChangePreview
	if err := c.call(ctx, "host.preview", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// HostChangeApply implements wire.Backend.
func (c *Client) HostChangeApply(ctx context.Context, req wire.HostChangeRequest) (*wire.HostChangePreview, error) {
	var out wire.HostChangePreview
	if err := c.call(ctx, "host.apply", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
