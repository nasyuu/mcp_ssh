package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"mssh/internal/audit"
	"mssh/internal/errcode"
	"mssh/internal/ipc"
	"mssh/internal/wire"
)

func TestAuditQueryRouteScopeFiltersAndPagination(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 29, 5, 0, 0, 0, time.UTC)
	seeds := []audit.Record{
		{Time: base, Class: audit.ClassOps, Actor: audit.Actor{ClientID: "agent-a", ClientKind: "mcp"}, Action: "task.exec", Target: "node", Result: "ok", TaskID: "task-1", ApprovalID: "ap-1"},
		{Time: base.Add(time.Minute), Class: audit.ClassSecurity, Actor: audit.Actor{ClientID: "human", ClientKind: "cli"}, Action: "plan.apply", Target: "plan_1", Decision: "allow", Result: "ok", ApprovalID: "ap-2", Detail: map[string]string{"plan_id": "plan_1", "host": "node"}},
		{Time: base.Add(2 * time.Minute), Class: audit.ClassOps, Actor: audit.Actor{ClientID: "agent-b", ClientKind: "mcp"}, Action: "file.write", Target: "node2", Result: "ok", TaskID: "task-2"},
		{Time: base.Add(3 * time.Minute), Class: audit.ClassOps, Actor: audit.Actor{ClientID: "agent-a", ClientKind: "mcp"}, Action: "file.write", Target: "node", Result: "ok", Reason: "Authorization: Bearer SENTINEL-API-AUDIT-TOKEN-456", Detail: map[string]string{"token": "Authorization: Bearer SENTINEL-API-AUDIT-TOKEN-456"}},
	}
	for _, rec := range seeds {
		if err := h.app.Audit().Log(ctx, rec); err != nil {
			t.Fatalf("seed audit: %v", err)
		}
	}
	// The agent only sees its own records, even without filters.
	var own wire.AuditQueryResult
	mustCall(t, h.mcp, ctx, "audit.query", map[string]any{}, &own)
	if own.Total != 2 || len(own.Records) != 2 {
		t.Fatalf("agent sees total %d records %d, want own 2", own.Total, len(own.Records))
	}
	for _, rec := range own.Records {
		if rec.ClientID != "agent-a" {
			t.Fatalf("agent saw foreign audit record %+v", rec)
		}
	}
	// Filters by time, host, task, approval, plan, class, action, decision
	// and result all work through the IPC route.
	var got wire.AuditQueryResult
	mustCall(t, h.mcp, ctx, "audit.query", map[string]any{"task_id": "task-1"}, &got)
	if got.Total != 1 || got.Records[0].Action != "task.exec" || got.Records[0].ApprovalID != "ap-1" {
		t.Fatalf("task filter = %+v", got)
	}
	mustCall(t, h.mcp, ctx, "audit.query", map[string]any{
		"host": "node", "since": base.Format(time.RFC3339), "until": base.Add(3 * time.Minute).Format(time.RFC3339),
	}, &got)
	if got.Total != 1 || got.Records[0].Action != "task.exec" {
		t.Fatalf("host/time filter = %+v", got)
	}
	// Asking for another client's records is a permission error.
	err := call(t, h.mcp, ctx, "audit.query", map[string]any{"client": "agent-b"}, &got)
	wantCode(t, err, errcode.CodePermissionDenied)

	// The verified human sees every record, including the audited denial.
	var all wire.AuditQueryResult
	mustCall(t, h.cli, ctx, "audit.query", map[string]any{}, &all)
	if all.Total != 5 || len(all.Records) != 5 || all.Limit != audit.DefaultQueryLimit {
		t.Fatalf("human total=%d len=%d limit=%d", all.Total, len(all.Records), all.Limit)
	}
	var denied wire.AuditQueryResult
	mustCall(t, h.cli, ctx, "audit.query", map[string]any{"decision": "deny", "result": "denied"}, &denied)
	if denied.Total != 1 || denied.Records[0].Action != "audit.query" || denied.Records[0].ClientID != "agent-a" {
		t.Fatalf("denied attempts = %+v", denied)
	}
	mustCall(t, h.cli, ctx, "audit.query", map[string]any{"client": "agent-b"}, &got)
	if got.Total != 1 || got.Records[0].Action != "file.write" {
		t.Fatalf("human client filter = %+v", got)
	}
	mustCall(t, h.cli, ctx, "audit.query", map[string]any{"plan_id": "plan_1", "class": "security", "action": "plan.apply", "approval_id": "ap-2"}, &got)
	if got.Total != 1 || got.Records[0].Action != "plan.apply" || got.Records[0].Target != "plan_1" {
		t.Fatalf("plan filter = %+v", got)
	}
	// Pagination reports the unfiltered total and the requested window.
	var page wire.AuditQueryResult
	mustCall(t, h.cli, ctx, "audit.query", map[string]any{"offset": 1, "limit": 2}, &page)
	if page.Total != 5 || len(page.Records) != 2 || page.Offset != 1 || page.Limit != 2 {
		t.Fatalf("page = %+v", page)
	}
	// Invalid time and invalid class/pagination are rejected as arguments.
	err = call(t, h.cli, ctx, "audit.query", map[string]any{"since": "yesterday"}, &got)
	wantCode(t, err, errcode.CodeInvalidArgument)
	err = call(t, h.cli, ctx, "audit.query", map[string]any{"class": "bogus"}, &got)
	wantCode(t, err, errcode.CodeInvalidArgument)
	err = call(t, h.cli, ctx, "audit.query", map[string]any{"offset": -1}, &got)
	wantCode(t, err, errcode.CodeInvalidArgument)
	err = call(t, h.cli, ctx, "audit.query", map[string]any{"export": true}, &got)
	wantCode(t, err, ipc.CodeInvalidParams)

	// The query result never exposes the sentinel or raw audit-store fields.
	raw, marshalErr := json.Marshal(all)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	if strings.Contains(string(raw), "SENTINEL-API-AUDIT-TOKEN-456") {
		t.Fatalf("audit query leaked sentinel: %s", raw)
	}
	for _, field := range []string{`"seq"`, `"prev"`, `"hash"`, `"file"`} {
		if strings.Contains(string(raw), field) {
			t.Fatalf("audit query exposes raw field %s: %s", field, raw)
		}
	}
}
