package api

import (
	"context"
	"encoding/json"
	"time"

	"mssh/internal/app"
	"mssh/internal/audit"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

// auditRoutes registers the scoped, read-only audit query (Q144, Q145,
// Q150). There is deliberately no route that exports the raw audit store.
func (s *API) auditRoutes() {
	s.route("audit.query", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		req, err := decode[wire.AuditQueryRequest](raw)
		if err != nil {
			return nil, err
		}
		q := app.AuditQuery{
			Class: req.Class, Client: req.Client, Action: req.Action, Host: req.Host,
			TaskID: req.TaskID, SessionID: req.SessionID, ApprovalID: req.ApprovalID,
			PlanID: req.PlanID, CorrelationID: req.CorrelationID, RequestID: req.RequestID,
			Decision: req.Decision, Result: req.Result, Offset: req.Offset, Limit: req.Limit,
		}
		if req.Since != "" {
			t, err := time.Parse(time.RFC3339Nano, req.Since)
			if err != nil {
				return nil, errcode.New(errcode.CodeInvalidArgument, "audit.query: since must be RFC 3339")
			}
			q.Since = t
		}
		if req.Until != "" {
			t, err := time.Parse(time.RFC3339Nano, req.Until)
			if err != nil {
				return nil, errcode.New(errcode.CodeInvalidArgument, "audit.query: until must be RFC 3339")
			}
			q.Until = t
		}
		page, err := s.a.QueryAudit(ctx, who, q)
		if err != nil {
			return nil, err
		}
		out := wire.AuditQueryResult{
			Records: make([]wire.AuditRecord, 0, len(page.Records)),
			Total:   page.Total, Offset: page.Offset, Limit: page.Limit,
		}
		for _, rec := range page.Records {
			out.Records = append(out.Records, auditRecordToWire(rec))
		}
		return out, nil
	})
}

func auditRecordToWire(rec audit.Record) wire.AuditRecord {
	return wire.AuditRecord{
		Time: rec.Time, Class: string(rec.Class),
		ClientID: rec.Actor.ClientID, ClientKind: rec.Actor.ClientKind,
		OSUser: rec.Actor.OSUser, Action: rec.Action, Target: rec.Target,
		RemoteUser: rec.RemoteUser, Decision: rec.Decision, Reason: rec.Reason,
		Result: rec.Result, Risk: rec.Risk, ApprovalID: rec.ApprovalID,
		CorrelationID: rec.CorrelationID, RequestID: rec.RequestID,
		SessionID: rec.SessionID, TaskID: rec.TaskID, DurationMS: rec.DurationMS,
		Detail: rec.Detail,
	}
}
