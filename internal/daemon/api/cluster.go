package api

import (
	"context"
	"encoding/json"

	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

// clusterRoutes registers the Phase 10 cluster and forwarding methods
// (Q92, Q108–Q121, Q204).
func (s *API) clusterRoutes() {
	s.route("cluster.execute", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		var req wire.ClusterRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "invalid cluster request", err)
		}
		cl := s.a.Cluster()
		if cl == nil {
			return nil, errcode.New(errcode.CodeUnavailable, "cluster services are not available")
		}
		return cl.Execute(ctx, who, req)
	})
	s.route("forward.execute", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		var req wire.ForwardRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "invalid forwarding request", err)
		}
		fw := s.a.Forward()
		if fw == nil {
			return nil, errcode.New(errcode.CodeUnavailable, "forwarding services are not available")
		}
		return fw.Execute(ctx, who, req)
	})
}
