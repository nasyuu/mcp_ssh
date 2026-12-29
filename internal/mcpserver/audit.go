package mcpserver

import (
	"context"
	"encoding/json"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

// ToolAudit is the scoped audit query tool (Q144, Q145, Q150).
const ToolAudit = "mssh_audit"

// auditCatalog contributes mssh_audit: a read-only paginated query over
// redacted audit records within the caller's authorization scope. It can
// filter by time, host, task and correlation ids, and never selects files
// or export formats, so the raw audit store cannot be downloaded.
func auditCatalog(c map[string]toolDef) {
	schema := NewSchema("Query redacted audit records (Q144, Q145, Q150). Results are limited to the caller's authorized scope: "+
		"a verified human may filter any client, other clients only see their own records. Filters by time (since inclusive, until exclusive, RFC 3339), "+
		"host, task, session, approval, plan and correlation ids combine; results are paginated with offset and limit. "+
		"The raw audit store (files, hashes, sequence numbers) is never exposed and sensitive values stay redacted.").
		Prop("since", "string", "records at or after this RFC 3339 time").
		Prop("until", "string", "records before this RFC 3339 time").
		Prop("class", "string", "ops or security", "ops", "security").
		Prop("client", "string", "actor client id (non-human callers may only pass their own)").
		Prop("action", "string", "audit action code to match, e.g. task.exec").
		Prop("host", "string", "host name matched against target or detail host").
		Prop("task_id", "string", "task id").
		Prop("session_id", "string", "session id").
		Prop("approval_id", "string", "approval id").
		Prop("plan_id", "string", "change plan id").
		Prop("correlation_id", "string", "correlation id").
		Prop("request_id", "string", "request id").
		Prop("decision", "string", "allow, ask or deny").
		Prop("result", "string", "ok, error or denied").
		Prop("offset", "integer", "number of matching records to skip").
		Prop("limit", "integer", "page size (default 50, maximum 200)").
		Build()
	c[ToolAudit] = toolDef{
		name:    ToolAudit,
		desc:    "Query redacted audit records within your authorization scope, with time, host, task and correlation filters and pagination.",
		schema:  schema,
		handler: (*Server).toolAudit,
	}
}

func (s *Server) toolAudit(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var req wire.AuditQueryRequest
	if err := parse(args, &req); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, "mssh_audit", err)
	}
	res, err := s.backend.AuditQuery(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	return res, nil, nil
}
