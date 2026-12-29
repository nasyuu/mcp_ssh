package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"mssh/internal/audit"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

func TestQueryAuditScopingAndFilters(t *testing.T) {
	a := planApp(t, nil)
	ctx := context.Background()
	base := time.Date(2026, 12, 29, 2, 0, 0, 0, time.UTC)
	seed := []audit.Record{
		{Time: base, Class: audit.ClassOps, Actor: audit.Actor{ClientID: "agent-1", ClientKind: "mcp"}, Action: "task.exec", Target: "node", Result: "ok", TaskID: "task-1", ApprovalID: "ap-1"},
		{Time: base.Add(time.Minute), Class: audit.ClassOps, Actor: audit.Actor{ClientID: "agent-2", ClientKind: "mcp"}, Action: "task.exec", Target: "node2", Result: "ok", TaskID: "task-2"},
		{Time: base.Add(2 * time.Minute), Class: audit.ClassSecurity, Actor: audit.Actor{ClientID: "human", ClientKind: "cli"}, Action: "plan.apply", Target: "plan_1", Decision: "allow", Result: "ok", ApprovalID: "ap-2", Detail: map[string]string{"plan_id": "plan_1", "host": "node"}},
		{Time: base.Add(3 * time.Minute), Class: audit.ClassOps, Actor: audit.Actor{ClientID: "agent-1", ClientKind: "mcp"}, Action: "file.write", Target: "node", Result: "ok", Reason: "Authorization: Bearer SENTINEL-AUDIT-TOKEN-123", Detail: map[string]string{"token": "Authorization: Bearer SENTINEL-AUDIT-TOKEN-123"}},
	}
	for _, rec := range seed {
		if err := a.Audit().Log(ctx, rec); err != nil {
			t.Fatalf("seed audit: %v", err)
		}
	}
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-1"}
	human := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}

	own, err := a.QueryAudit(ctx, agent, AuditQuery{})
	if err != nil {
		t.Fatalf("agent query: %v", err)
	}
	if own.Total != 2 || len(own.Records) != 2 {
		t.Fatalf("agent sees %d records, want own 2: %+v", own.Total, own.Records)
	}
	for _, rec := range own.Records {
		if rec.Actor.ClientID != "agent-1" {
			t.Fatalf("agent saw foreign record %+v", rec)
		}
	}
	// Filters compose within the caller's scope.
	byTask, err := a.QueryAudit(ctx, agent, AuditQuery{TaskID: "task-1"})
	if err != nil || byTask.Total != 1 || byTask.Records[0].Action != "task.exec" {
		t.Fatalf("agent task filter: %+v err %v", byTask, err)
	}
	if byForeignTask, err := a.QueryAudit(ctx, agent, AuditQuery{TaskID: "task-2"}); err != nil || byForeignTask.Total != 0 {
		t.Fatalf("agent foreign task: %+v err %v", byForeignTask, err)
	}
	// Asking for another client's records is denied, not silently ignored.
	if _, err := a.QueryAudit(ctx, agent, AuditQuery{Client: "agent-2"}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("agent foreign client filter err = %v", err)
	}
	if _, err := a.QueryAudit(ctx, policy.ClientInfo{Kind: "mcp"}, AuditQuery{}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("unidentified agent err = %v", err)
	}
	// The human may see everything and filter by client.
	all, err := a.QueryAudit(ctx, human, AuditQuery{})
	// The two denied attempts above are audited and visible to the human.
	if err != nil || all.Total != 6 {
		t.Fatalf("human query total=%d err=%v", all.Total, err)
	}
	foreign, err := a.QueryAudit(ctx, human, AuditQuery{Client: "agent-2"})
	if err != nil || foreign.Total != 1 || foreign.Records[0].Actor.ClientID != "agent-2" {
		t.Fatalf("human client filter: %+v err %v", foreign, err)
	}
	byHost, err := a.QueryAudit(ctx, human, AuditQuery{Host: "node"})
	if err != nil || byHost.Total != 3 {
		t.Fatalf("human host filter: %+v err %v", byHost, err)
	}
	byTime, err := a.QueryAudit(ctx, human, AuditQuery{Since: base.Add(time.Minute), Until: base.Add(3 * time.Minute)})
	if err != nil || byTime.Total != 2 {
		t.Fatalf("human time filter: %+v err %v", byTime, err)
	}
	byApproval, err := a.QueryAudit(ctx, human, AuditQuery{ApprovalID: "ap-2"})
	if err != nil || byApproval.Total != 1 || byApproval.Records[0].Action != "plan.apply" {
		t.Fatalf("human approval filter: %+v err %v", byApproval, err)
	}
	byPlan, err := a.QueryAudit(ctx, human, AuditQuery{PlanID: "plan_1"})
	if err != nil || byPlan.Total != 1 {
		t.Fatalf("human plan filter: %+v err %v", byPlan, err)
	}
	page, err := a.QueryAudit(ctx, human, AuditQuery{Limit: 2, Offset: 1})
	if err != nil || page.Total != 6 || len(page.Records) != 2 || page.Offset != 1 || page.Limit != 2 {
		t.Fatalf("human page: %+v err %v", page, err)
	}
	if _, err := a.QueryAudit(ctx, human, AuditQuery{Class: "bogus"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("invalid class err = %v", err)
	}
	if _, err := a.QueryAudit(ctx, human, AuditQuery{Offset: -1}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("negative offset err = %v", err)
	}

	// Sensitive sentinels are not visible in query results, and the raw
	// chain fields of the audit store are never exposed.
	raw, err := json.Marshal(all)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "SENTINEL-AUDIT-TOKEN-123") {
		t.Fatalf("audit query leaked sentinel: %s", raw)
	}
	for _, field := range []string{`"seq"`, `"prev"`, `"hash"`} {
		if strings.Contains(string(raw), field) {
			t.Fatalf("audit query exposes raw field %s: %s", field, raw)
		}
	}
}
