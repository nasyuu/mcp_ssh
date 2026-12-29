package api

import (
	"context"
	"encoding/json"

	"mssh/internal/policy"
	"mssh/internal/wire"
)

func (s *API) diagnosticRoutes() {
	s.route("host.inspect", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.InspectRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.a.Diagnostics().Inspect(ctx, who, p)
	})
	s.route("log.query", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.LogQueryRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.a.Diagnostics().LogQuery(ctx, who, p)
	})
	s.route("log.watch", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.LogWatchRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.a.Diagnostics().LogWatch(ctx, who, p)
	})
	s.route("capture", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.CaptureRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.a.Diagnostics().Capture(ctx, who, p)
	})
	s.route("diagnose", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.DiagnoseRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.a.Diagnostics().Diagnose(ctx, who, p)
	})
}
