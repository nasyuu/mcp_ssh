package daemonclient

import (
	"context"

	"mssh/internal/inspect"
	"mssh/internal/logsource"
	"mssh/internal/wire"
)

// Inspect implements wire.Backend over the daemon IPC.
func (c *Client) Inspect(ctx context.Context, req wire.InspectRequest) (*inspect.Snapshot, error) {
	var out inspect.Snapshot
	if err := c.call(ctx, "host.inspect", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LogQuery implements wire.Backend over the daemon IPC.
func (c *Client) LogQuery(ctx context.Context, req wire.LogQueryRequest) (*wire.LogQueryResult, error) {
	var out wire.LogQueryResult
	if err := c.call(ctx, "log.query", req, &out); err != nil {
		return nil, err
	}
	if out.Events == nil {
		out.Events = []logsource.Event{}
	}
	if out.Sources == nil {
		out.Sources = []string{}
	}
	return &out, nil
}

// LogWatch implements wire.Backend over the daemon IPC.
func (c *Client) LogWatch(ctx context.Context, req wire.LogWatchRequest) (*wire.LogWatchResult, error) {
	var out wire.LogWatchResult
	if err := c.call(ctx, "log.watch", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Capture implements wire.Backend over the daemon IPC.
func (c *Client) Capture(ctx context.Context, req wire.CaptureRequest) (*wire.CaptureResult, error) {
	var out wire.CaptureResult
	if err := c.call(ctx, "capture", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Diagnose implements wire.Backend over the daemon IPC.
func (c *Client) Diagnose(ctx context.Context, req wire.DiagnoseRequest) (*wire.DiagnoseResult, error) {
	var out wire.DiagnoseResult
	if err := c.call(ctx, "diagnose", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
