package api

import (
	"context"
	"encoding/json"

	"mssh/internal/app"
	"mssh/internal/config"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

// hostChangeRoutes registers host catalog preview/apply (Q7–Q9, Q10, Q150).
// Both routes derive the caller from the IPC session; mutations require a
// human-approved, content-bound approval created by host.preview.
func (s *API) hostChangeRoutes() {
	s.route("host.preview", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		req, err := decode[wire.HostChangeRequest](raw)
		if err != nil {
			return nil, err
		}
		out, err := s.a.PreviewHostChange(ctx, who, hostChangeRequest(req))
		if err != nil {
			return nil, err
		}
		return hostChangePreviewToWire(out), nil
	})
	s.route("host.apply", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		req, err := decode[wire.HostChangeRequest](raw)
		if err != nil {
			return nil, err
		}
		out, err := s.a.ApplyHostChange(ctx, who, hostChangeRequest(req))
		if err != nil {
			return nil, err
		}
		return hostChangePreviewToWire(out), nil
	})
}

func hostChangeRequest(req wire.HostChangeRequest) app.HostChangeRequest {
	out := app.HostChangeRequest{Kind: req.Kind, Hosts: req.Hosts, Name: req.Name, ApprovalID: req.ApprovalID}
	if req.Host != nil {
		out.Host = *req.Host
	}
	return out
}

func hostChangePreviewToWire(p app.HostChangePreview) *wire.HostChangePreview {
	out := &wire.HostChangePreview{
		Kind: p.Kind, Revision: p.Revision, Hash: p.Hash, ApprovalID: p.ApprovalID,
		Added: p.Added, Updated: p.Updated, Unchanged: p.Unchanged, Deleted: p.Deleted, Applied: p.Applied,
	}
	for _, c := range p.Changes {
		var before, after *config.Host
		if c.Before != nil {
			v := *c.Before
			before = &v
		}
		if c.After != nil {
			v := *c.After
			after = &v
		}
		wc := wire.HostChange{Name: c.Name, Action: c.Action, Before: before, After: after}
		for _, f := range c.Fields {
			wc.Fields = append(wc.Fields, wire.HostFieldChange{Field: f.Field, Before: f.Before, After: f.After})
		}
		out.Changes = append(out.Changes, wc)
	}
	for _, c := range p.Conflicts {
		out.Conflicts = append(out.Conflicts, wire.HostConflict{Name: c.Name, Reason: c.Reason})
	}
	return out
}
