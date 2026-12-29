package app

import (
	"context"
	"errors"
	"time"

	"mssh/internal/audit"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

// AuditQuery asks the daemon for a page of redacted audit records within
// the calling client's authorized scope. Since is inclusive and Until is
// exclusive.
type AuditQuery struct {
	Since         time.Time
	Until         time.Time
	Class         string
	Client        string
	Action        string
	Host          string
	TaskID        string
	SessionID     string
	ApprovalID    string
	PlanID        string
	CorrelationID string
	RequestID     string
	Decision      string
	Result        string
	Offset        int
	Limit         int
}

// QueryAudit authorizes the request with the audit.query policy action and
// scopes the result to the caller. A verified human may query every record
// and filter by any client id; any other client may only query records it
// produced itself, and asking for another client's records is denied. The
// audit logger re-applies redaction and returns structured copies without
// chain fields or file paths, so this is not a raw-store export.
func (a *App) QueryAudit(ctx context.Context, client policy.ClientInfo, q AuditQuery) (audit.QueryPage, error) {
	a.mu.RLock()
	engine, al := a.engine, a.audit
	a.mu.RUnlock()
	if engine == nil || al == nil {
		return audit.QueryPage{}, errcode.New(errcode.CodeUnavailable, "audit query is not available")
	}
	deny := func(reason, message string) (audit.QueryPage, error) {
		a.logRecord(ctx, audit.Record{
			Class: audit.ClassSecurity, Actor: actorOf(client), Action: policy.ActionAuditQuery,
			Decision: "deny", Reason: reason, Result: "denied",
		})
		return audit.QueryPage{}, errcode.New(errcode.CodePermissionDenied, message)
	}
	if !client.Human {
		if client.Name == "" {
			return deny("unidentified client", "audit query requires an identified client")
		}
		if q.Client != "" && q.Client != client.Name {
			return deny("foreign client filter "+q.Client, "audit query is limited to the caller's own records")
		}
		q.Client = client.Name
	}
	if dec := engine.Decide(policy.Request{Action: policy.ActionAuditQuery, Client: client}); dec.Effect == policy.Deny {
		return deny(dec.Reason, "audit query is denied by policy")
	}
	page, err := al.Query(ctx, audit.Query{
		Class: audit.Class(q.Class), Since: q.Since, Until: q.Until,
		ClientID: q.Client, Action: q.Action, Host: q.Host,
		TaskID: q.TaskID, SessionID: q.SessionID, ApprovalID: q.ApprovalID,
		PlanID: q.PlanID, CorrelationID: q.CorrelationID, RequestID: q.RequestID,
		Decision: q.Decision, Result: q.Result, Offset: q.Offset, Limit: q.Limit,
	})
	if err != nil {
		if errors.Is(err, audit.ErrInvalidQuery) {
			return audit.QueryPage{}, errcode.Wrap(errcode.CodeInvalidArgument, "audit query", err)
		}
		return audit.QueryPage{}, errcode.Wrap(errcode.CodeInternal, "audit query", err)
	}
	return page, nil
}
