package daemonclient

import (
	"context"

	"mssh/internal/wire"
)

// AuditQuery implements wire.Backend.
func (c *Client) AuditQuery(ctx context.Context, req wire.AuditQueryRequest) (*wire.AuditQueryResult, error) {
	var out wire.AuditQueryResult
	if err := c.call(ctx, "audit.query", req, &out); err != nil {
		return nil, err
	}
	if out.Records == nil {
		out.Records = []wire.AuditRecord{}
	}
	return &out, nil
}
