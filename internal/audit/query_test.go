package audit_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mssh/internal/audit"
)

func queryLogger(t *testing.T, redact func(string) string) *audit.Logger {
	t.Helper()
	if redact == nil {
		redact = func(s string) string { return s }
	}
	return openLogger(t, audit.Options{
		Dir:          t.TempDir(),
		Redact:       redact,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		VerifyOnOpen: true,
	})
}

func TestQueryFiltersAndPagination(t *testing.T) {
	l := queryLogger(t, nil)
	ctx := context.Background()
	base := time.Date(2026, 12, 29, 1, 0, 0, 0, time.UTC)
	seed := []audit.Record{
		{Time: base, Class: audit.ClassOps, Actor: audit.Actor{ClientID: "agent-a", ClientKind: "mcp"}, Action: "task.exec", Target: "node", Result: "ok", TaskID: "task-1", ApprovalID: "ap-1"},
		{Time: base.Add(time.Minute), Class: audit.ClassOps, Actor: audit.Actor{ClientID: "agent-b", ClientKind: "mcp"}, Action: "file.write", Target: "node2", Result: "ok", TaskID: "task-2"},
		{Time: base.Add(2 * time.Minute), Class: audit.ClassSecurity, Actor: audit.Actor{ClientID: "human", ClientKind: "cli"}, Action: "plan.apply", Target: "plan_1", Decision: "allow", Result: "ok", ApprovalID: "ap-2", Detail: map[string]string{"plan_id": "plan_1", "host": "node"}},
		{Time: base.Add(3 * time.Minute), Class: audit.ClassOps, Actor: audit.Actor{ClientID: "agent-a", ClientKind: "mcp"}, Action: "file.delete", Target: "node3", Decision: "deny", Result: "denied", TaskID: "task-1"},
	}
	for _, rec := range seed {
		logRecord(t, l, rec)
	}

	all, err := l.Query(ctx, audit.Query{})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if all.Total != 4 || len(all.Records) != 4 || all.Limit != audit.DefaultQueryLimit || all.Offset != 0 {
		t.Fatalf("unfiltered page = total %d len %d limit %d offset %d", all.Total, len(all.Records), all.Limit, all.Offset)
	}
	if !all.Records[0].Time.Equal(base) || !all.Records[3].Time.Equal(base.Add(3*time.Minute)) {
		t.Fatalf("records not chronological: %+v", all.Records)
	}

	byClient, err := l.Query(ctx, audit.Query{ClientID: "agent-a"})
	if err != nil {
		t.Fatalf("by client: %v", err)
	}
	if byClient.Total != 2 || byClient.Records[0].Action != "task.exec" || byClient.Records[1].Action != "file.delete" {
		t.Fatalf("client filter: %+v", byClient)
	}
	byAction, err := l.Query(ctx, audit.Query{Action: "plan.apply"})
	if err != nil || byAction.Total != 1 || byAction.Records[0].Class != audit.ClassSecurity {
		t.Fatalf("action filter: %+v err %v", byAction, err)
	}
	byClass, err := l.Query(ctx, audit.Query{Class: audit.ClassSecurity})
	if err != nil || byClass.Total != 1 {
		t.Fatalf("class filter: %+v err %v", byClass, err)
	}
	byTime, err := l.Query(ctx, audit.Query{Since: base.Add(time.Minute), Until: base.Add(3 * time.Minute)})
	if err != nil || byTime.Total != 2 || byTime.Records[0].Action != "file.write" || byTime.Records[1].Action != "plan.apply" {
		t.Fatalf("time filter (since inclusive, until exclusive): %+v err %v", byTime, err)
	}
	byTask, err := l.Query(ctx, audit.Query{TaskID: "task-1"})
	if err != nil || byTask.Total != 2 {
		t.Fatalf("task filter: %+v err %v", byTask, err)
	}
	byApproval, err := l.Query(ctx, audit.Query{ApprovalID: "ap-2"})
	if err != nil || byApproval.Total != 1 || byApproval.Records[0].Action != "plan.apply" {
		t.Fatalf("approval filter: %+v err %v", byApproval, err)
	}
	byPlan, err := l.Query(ctx, audit.Query{PlanID: "plan_1"})
	if err != nil || byPlan.Total != 1 || byPlan.Records[0].Action != "plan.apply" {
		t.Fatalf("plan filter: %+v err %v", byPlan, err)
	}
	// Host matches the Target of host-scoped records and detail["host"].
	byHost, err := l.Query(ctx, audit.Query{Host: "node"})
	if err != nil || byHost.Total != 2 || byHost.Records[0].Action != "task.exec" || byHost.Records[1].Action != "plan.apply" {
		t.Fatalf("host filter: %+v err %v", byHost, err)
	}
	byHost2, err := l.Query(ctx, audit.Query{Host: "node2"})
	if err != nil || byHost2.Total != 1 || byHost2.Records[0].Action != "file.write" {
		t.Fatalf("host2 filter: %+v err %v", byHost2, err)
	}
	byDecision, err := l.Query(ctx, audit.Query{Decision: "deny", Result: "denied"})
	if err != nil || byDecision.Total != 1 || byDecision.Records[0].Action != "file.delete" {
		t.Fatalf("decision filter: %+v err %v", byDecision, err)
	}
	// A plan id is not matched against unrelated targets.
	if got, err := l.Query(ctx, audit.Query{PlanID: "node"}); err != nil || got.Total != 0 {
		t.Fatalf("unknown plan filter: %+v err %v", got, err)
	}

	page1, err := l.Query(ctx, audit.Query{Limit: 2})
	if err != nil {
		t.Fatalf("page 1: %v", err)
	}
	if page1.Total != 4 || len(page1.Records) != 2 || page1.Records[0].Action != "task.exec" || page1.Limit != 2 {
		t.Fatalf("page1 = %+v", page1)
	}
	page2, err := l.Query(ctx, audit.Query{Limit: 2, Offset: 2})
	if err != nil {
		t.Fatalf("page 2: %v", err)
	}
	if page2.Total != 4 || len(page2.Records) != 2 || page2.Records[0].Action != "plan.apply" || page2.Offset != 2 {
		t.Fatalf("page2 = %+v", page2)
	}
	past, err := l.Query(ctx, audit.Query{Limit: 2, Offset: 4})
	if err != nil || past.Total != 4 || len(past.Records) != 0 || past.Offset != 4 {
		t.Fatalf("page past end: %+v err %v", past, err)
	}
	clamped, err := l.Query(ctx, audit.Query{Limit: 1000})
	if err != nil || clamped.Limit != audit.MaxQueryLimit {
		t.Fatalf("limit clamp: %+v err %v", clamped, err)
	}
}

func TestQueryRejectsInvalidQueries(t *testing.T) {
	l := queryLogger(t, nil)
	ctx := context.Background()
	now := time.Now()
	cases := []audit.Query{
		{Offset: -1},
		{Limit: -1},
		{Class: "nope"},
		{Since: now, Until: now.Add(-time.Second)},
	}
	for _, q := range cases {
		if _, err := l.Query(ctx, q); err == nil {
			t.Errorf("Query(%+v) accepted", q)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := l.Query(cancelled, audit.Query{}); err == nil {
		t.Fatal("cancelled context accepted")
	}
}

func TestQueryReappliesRedactionAndHidesChainFields(t *testing.T) {
	var armed atomic.Bool
	l := queryLogger(t, func(s string) string {
		if armed.Load() {
			return strings.ReplaceAll(s, "SENTINEL-VALUE", "[redacted]")
		}
		return s
	})
	ctx := context.Background()
	if err := l.Log(ctx, audit.Record{
		Action: "task.exec", Target: "node", Reason: "SENTINEL-VALUE", Result: "ok",
		Detail: map[string]string{"token": "SENTINEL-VALUE", "host": "node"},
	}); err != nil {
		t.Fatalf("Log: %v", err)
	}
	armed.Store(true)
	page, err := l.Query(ctx, audit.Query{})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if page.Total != 1 {
		t.Fatalf("total = %d", page.Total)
	}
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), "SENTINEL-VALUE") {
		t.Fatalf("query leaked sentinel: %s", raw)
	}
	for _, field := range []string{`"seq"`, `"prev"`, `"hash"`, `"path"`, `"file"`} {
		if strings.Contains(string(raw), field) {
			t.Fatalf("query result exposes raw-store field %s: %s", field, raw)
		}
	}
	if !strings.Contains(string(raw), "[redacted]") {
		t.Fatalf("expected redaction replacement in %s", raw)
	}
}
