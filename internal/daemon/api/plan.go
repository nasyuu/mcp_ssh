package api

import (
	"context"
	"encoding/json"

	"mssh/internal/app"
	"mssh/internal/changeplan"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

// planRoutes registers the change plan lifecycle methods (Q97, Q131, Q150).
func (s *API) planRoutes() {
	s.route("plan.create", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.PlanCreateRequest](raw)
		if err != nil {
			return nil, err
		}
		req := app.PlanCreateRequest{Kind: p.Kind}
		if p.Sync != nil {
			sr := syncRequest(*p.Sync)
			req.Sync = &sr
		}
		plan, err := s.a.CreatePlan(ctx, who, req)
		if err != nil {
			return nil, err
		}
		return planToWire(plan), nil
	})
	s.route("plan.get", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		id, err := planIDFromRaw(raw)
		if err != nil {
			return nil, err
		}
		plan, err := s.a.GetPlan(ctx, who, id)
		if err != nil {
			return nil, err
		}
		return planToWire(plan), nil
	})
	s.route("plan.list", false, func(ctx context.Context, who policy.ClientInfo, _ json.RawMessage) (any, error) {
		plans, err := s.a.ListPlans(ctx, who)
		if err != nil {
			return nil, err
		}
		out := make([]*wire.PlanInfo, 0, len(plans))
		for _, plan := range plans {
			out = append(out, planToWire(plan))
		}
		return out, nil
	})
	s.route("plan.apply", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		id, err := planIDFromRaw(raw)
		if err != nil {
			return nil, err
		}
		plan, err := s.a.ApplyPlan(ctx, who, id)
		if err != nil {
			return nil, err
		}
		return planToWire(plan), nil
	})
	s.route("plan.cancel", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		id, err := planIDFromRaw(raw)
		if err != nil {
			return nil, err
		}
		plan, err := s.a.CancelPlan(ctx, who, id)
		if err != nil {
			return nil, err
		}
		return planToWire(plan), nil
	})
}

type planID struct {
	ID string `json:"id"`
}

func planToWire(p changeplan.Plan) *wire.PlanInfo {
	return &wire.PlanInfo{
		ID:              p.ID,
		Kind:            p.Kind,
		Owner:           p.Owner,
		Status:          string(p.Status),
		Hash:            p.Hash,
		Revision:        p.Revision,
		ApprovalID:      p.ApprovalID,
		CreatedAt:       p.CreatedAt,
		UpdatedAt:       p.UpdatedAt,
		ExpiresAt:       p.ExpiresAt,
		StartedAt:       p.StartedAt,
		FinishedAt:      p.FinishedAt,
		CancelRequested: p.CancelRequested,
		Diff:            p.Diff,
		Result:          p.Result,
		Error:           p.Error,
	}
}

// planIDFromRaw returns the plan id from already-decoded parameters or an
// INVALID_ARGUMENT error when it is blank.
func planIDFromRaw(raw json.RawMessage) (string, error) {
	p, err := decode[planID](raw)
	if err != nil {
		return "", err
	}
	if p.ID == "" {
		return "", errcode.New(errcode.CodeInvalidArgument, "plan id is required")
	}
	return p.ID, nil
}
