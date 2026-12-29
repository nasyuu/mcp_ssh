package api

import (
	"context"
	"encoding/json"

	"mssh/internal/app"
	"mssh/internal/mirror"
	"mssh/internal/policy"
	"mssh/internal/transfer"
	"mssh/internal/wire"
)

// transferRoutes registers Phase 08b/08c transfer and synchronisation
// methods (Q85–Q95, Q97).
func (s *API) transferRoutes() {
	s.route("transfer.copy", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.TransferCopyRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.a.Files().TransferCopy(ctx, who, app.TransferCopyRequest{
			Source: fileTarget(p.Source), Destination: fileTarget(p.Destination),
			Overwrite: p.Overwrite, PreserveMode: p.PreserveMode, PreserveTime: p.PreserveTime,
			MaxBytes: p.MaxBytes, RateLimit: p.RateLimit, Resume: p.Resume, Retry: p.Retry,
			Async: p.Async, Label: p.Label, ApprovalID: p.ApprovalID,
		})
	})
	s.route("transfer.copy_batch", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.TransferBatchRequest](raw)
		if err != nil {
			return nil, err
		}
		req := app.TransferBatchRequest{
			Overwrite: p.Overwrite, PreserveMode: p.PreserveMode, PreserveTime: p.PreserveTime,
			MaxBytes: p.MaxBytes, RateLimit: p.RateLimit, Resume: p.Resume, Retry: p.Retry,
			Async: p.Async, Label: p.Label, ApprovalID: p.ApprovalID,
		}
		for _, src := range p.Sources {
			req.Sources = append(req.Sources, fileTarget(src))
		}
		for _, dst := range p.Destinations {
			req.Destinations = append(req.Destinations, fileTarget(dst))
		}
		return s.a.Files().TransferBatch(ctx, who, req)
	})
	s.route("transfer.pack", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.TransferPackRequest](raw)
		if err != nil {
			return nil, err
		}
		req := app.TransferPackRequest{Archive: fileTarget(p.Archive), Format: p.Format, Overwrite: p.Overwrite, Async: p.Async, Label: p.Label, ApprovalID: p.ApprovalID}
		for _, src := range p.Sources {
			req.Sources = append(req.Sources, fileTarget(src))
		}
		return s.a.Files().TransferPack(ctx, who, req)
	})
	s.route("transfer.extract", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.TransferExtractRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.a.Files().TransferExtract(ctx, who, app.TransferExtractRequest{
			Archive: fileTarget(p.Archive), Destination: fileTarget(p.Destination), Overwrite: p.Overwrite,
			Strip: p.Strip, MaxBytes: p.MaxBytes, Async: p.Async, Label: p.Label, ApprovalID: p.ApprovalID,
		})
	})
	s.route("transfer.jobs", false, func(_ context.Context, _ policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			Status string `json:"status,omitempty"`
		}](raw)
		if err != nil {
			return nil, err
		}
		jobs := s.a.TransferJobs(p.Status)
		if jobs == nil {
			jobs = []transfer.Job{}
		}
		return jobs, nil
	})
	s.route("transfer.job.get", false, func(_ context.Context, _ policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			ID string `json:"id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return s.a.TransferJob(p.ID)
	})
	s.route("transfer.job.pause", false, func(_ context.Context, _ policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			ID string `json:"id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return s.a.PauseTransferJob(p.ID)
	})
	s.route("transfer.job.resume", false, func(_ context.Context, _ policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			ID string `json:"id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return s.a.ResumeTransferJob(p.ID)
	})
	s.route("transfer.job.cancel", false, func(_ context.Context, _ policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			ID string `json:"id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return s.a.CancelTransferJob(p.ID)
	})
	s.route("sync.compare", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.SyncRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.a.Files().SyncCompare(ctx, who, syncRequest(p))
	})
	s.route("sync.apply", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.SyncRequest](raw)
		if err != nil {
			return nil, err
		}
		sum, err := s.a.Files().SyncApply(ctx, who, syncRequest(p))
		if err != nil {
			return nil, err
		}
		return &sum, nil
	})
	s.route("sync.preview", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.SyncRequest](raw)
		if err != nil {
			return nil, err
		}
		plan, err := s.a.Files().SyncPreview(ctx, who, syncRequest(p))
		if err != nil {
			return nil, err
		}
		return &wire.SyncPlan{Source: p.Source, Destination: p.Destination, Changes: plan.Changes, Options: plan.Options}, nil
	})
	s.route("sync.execute", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			Plan       wire.SyncPlan `json:"plan"`
			ApprovalID string        `json:"approval_id,omitempty"`
		}](raw)
		if err != nil {
			return nil, err
		}
		plan := app.SyncPlan{
			Source: fileTarget(p.Plan.Source), Destination: fileTarget(p.Plan.Destination),
			Changes: p.Plan.Changes, Options: p.Plan.Options,
		}
		sum, err := s.a.Files().SyncExecute(ctx, who, plan, p.ApprovalID)
		if err != nil {
			return nil, err
		}
		return &sum, nil
	})
}

func syncRequest(p wire.SyncRequest) app.SyncRequest {
	return app.SyncRequest{
		Source: fileTarget(p.Source), Destination: fileTarget(p.Destination),
		Include: p.Include, Exclude: p.Exclude, Recursive: p.Recursive, Delete: p.Delete,
		DryRun: p.DryRun, PreserveMode: p.PreserveMode, PreserveTime: p.PreserveTime,
		MaxBytes: p.MaxBytes, Symlinks: p.Symlinks, ApprovalID: p.ApprovalID,
	}
}

var _ = mirror.Change{}
