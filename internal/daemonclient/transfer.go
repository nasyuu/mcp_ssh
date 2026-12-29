package daemonclient

import (
	"context"

	"mssh/internal/mirror"
	"mssh/internal/transfer"
	"mssh/internal/wire"
)

// TransferCopy implements wire.Backend.
func (c *Client) TransferCopy(ctx context.Context, req wire.TransferCopyRequest) (*wire.TransferResult, error) {
	var out wire.TransferResult
	if err := c.call(ctx, "transfer.copy", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TransferBatch implements wire.Backend.
func (c *Client) TransferBatch(ctx context.Context, req wire.TransferBatchRequest) (*wire.TransferBatchResult, error) {
	var out wire.TransferBatchResult
	if err := c.call(ctx, "transfer.copy_batch", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TransferPack implements wire.Backend.
func (c *Client) TransferPack(ctx context.Context, req wire.TransferPackRequest) (*wire.TransferResult, error) {
	var out wire.TransferResult
	if err := c.call(ctx, "transfer.pack", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TransferExtract implements wire.Backend.
func (c *Client) TransferExtract(ctx context.Context, req wire.TransferExtractRequest) (*wire.TransferResult, error) {
	var out wire.TransferResult
	if err := c.call(ctx, "transfer.extract", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TransferJobs implements wire.Backend.
func (c *Client) TransferJobs(ctx context.Context, status string) ([]transfer.Job, error) {
	var out []transfer.Job
	if err := c.call(ctx, "transfer.jobs", struct {
		Status string `json:"status,omitempty"`
	}{Status: status}, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []transfer.Job{}
	}
	return out, nil
}

func (c *Client) jobAction(ctx context.Context, method, id string) (*transfer.Job, error) {
	var out transfer.Job
	if err := c.call(ctx, method, struct {
		ID string `json:"id"`
	}{ID: id}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TransferJob implements wire.Backend.
func (c *Client) TransferJob(ctx context.Context, id string) (*transfer.Job, error) {
	return c.jobAction(ctx, "transfer.job.get", id)
}

// TransferJobPause implements wire.Backend.
func (c *Client) TransferJobPause(ctx context.Context, id string) (*transfer.Job, error) {
	return c.jobAction(ctx, "transfer.job.pause", id)
}

// TransferJobResume implements wire.Backend.
func (c *Client) TransferJobResume(ctx context.Context, id string) (*transfer.Job, error) {
	return c.jobAction(ctx, "transfer.job.resume", id)
}

// TransferJobCancel implements wire.Backend.
func (c *Client) TransferJobCancel(ctx context.Context, id string) (*transfer.Job, error) {
	return c.jobAction(ctx, "transfer.job.cancel", id)
}

// SyncCompare implements wire.Backend.
func (c *Client) SyncCompare(ctx context.Context, req wire.SyncRequest) ([]mirror.Change, error) {
	var out []mirror.Change
	if err := c.call(ctx, "sync.compare", req, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []mirror.Change{}
	}
	return out, nil
}

// SyncApply implements wire.Backend.
func (c *Client) SyncApply(ctx context.Context, req wire.SyncRequest) (*mirror.Summary, error) {
	var out mirror.Summary
	if err := c.call(ctx, "sync.apply", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SyncPreview implements wire.Backend.
func (c *Client) SyncPreview(ctx context.Context, req wire.SyncRequest) (*wire.SyncPlan, error) {
	var out wire.SyncPlan
	if err := c.call(ctx, "sync.preview", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SyncExecute implements wire.Backend.
func (c *Client) SyncExecute(ctx context.Context, plan wire.SyncPlan) (*mirror.Summary, error) {
	var out mirror.Summary
	if err := c.call(ctx, "sync.execute", struct {
		Plan wire.SyncPlan `json:"plan"`
	}{Plan: plan}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
