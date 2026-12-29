package mcpserver_test

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

func (f *fakeBackend) AuditQuery(_ context.Context, req wire.AuditQueryRequest) (*wire.AuditQueryResult, error) {
	f.record("audit.query", req)
	f.auditReq = req
	if f.auditErr != nil {
		return nil, f.auditErr
	}
	out := f.auditRes
	return &out, nil
}

func TestAuditToolPresetsAndScope(t *testing.T) {
	for _, preset := range []string{"deployment", "full"} {
		h := start(t, preset)
		if !slices.Contains(h.srv.Tools(), "mssh_audit") {
			t.Errorf("preset %s is missing mssh_audit", preset)
		}
	}
	debug := start(t, "debug")
	if slices.Contains(debug.srv.Tools(), "mssh_audit") {
		t.Fatal("debug preset must keep its 12 core tools without mssh_audit")
	}
	// Presets without the deployment extensions do not expose it either.
	minimal := start(t, "minimal")
	if slices.Contains(minimal.srv.Tools(), "mssh_audit") {
		t.Fatal("minimal preset exposed mssh_audit")
	}
}

func TestAuditToolFiltersPaginationAndRedaction(t *testing.T) {
	h := start(t, "deployment")
	at := time.Date(2026, 12, 29, 3, 0, 0, 0, time.UTC)
	h.f.auditRes = wire.AuditQueryResult{
		Total: 3, Offset: 1, Limit: 1,
		Records: []wire.AuditRecord{{
			Time: at, Class: "ops", ClientID: "agent-a", ClientKind: "mcp", Action: "task.exec",
			Target: "node", Result: "ok", TaskID: "task-1", ApprovalID: "ap-1",
			Detail: map[string]string{"host": "node", "plan_id": "plan_1"},
		}},
	}
	r, _ := h.call("mssh_audit", map[string]any{
		"since": "2026-12-29T02:00:00Z", "until": "2026-12-29T04:00:00Z", "class": "ops",
		"client": "agent-a", "action": "task.exec", "host": "node", "task_id": "task-1",
		"session_id": "s-1", "approval_id": "ap-1", "plan_id": "plan_1",
		"correlation_id": "c-1", "request_id": "r-1", "decision": "allow", "result": "ok",
		"offset": 1, "limit": 1,
	})
	var out wire.AuditQueryResult
	decodeData(t, r, &out)
	if out.Total != 3 || out.Offset != 1 || out.Limit != 1 || len(out.Records) != 1 || out.Records[0].Action != "task.exec" {
		t.Fatalf("audit result = %+v", out)
	}
	req := h.f.auditReq
	if req.Since != "2026-12-29T02:00:00Z" || req.Until != "2026-12-29T04:00:00Z" || req.Class != "ops" ||
		req.Client != "agent-a" || req.Action != "task.exec" || req.Host != "node" || req.TaskID != "task-1" ||
		req.SessionID != "s-1" || req.ApprovalID != "ap-1" || req.PlanID != "plan_1" ||
		req.CorrelationID != "c-1" || req.RequestID != "r-1" || req.Decision != "allow" || req.Result != "ok" ||
		req.Offset != 1 || req.Limit != 1 {
		t.Fatalf("backend request = %+v", req)
	}
	// The tool result only carries structured, redacted record fields; no
	// raw-store sequence, hash or file fields are present.
	for _, field := range []string{`"seq"`, `"prev"`, `"hash"`, `"file"`, `"path"`} {
		if strings.Contains(string(r.Data), field) {
			t.Fatalf("mssh_audit result exposes raw field %s: %s", field, r.Data)
		}
	}
}

func TestAuditToolRejectsExportAndInvalidArguments(t *testing.T) {
	h := start(t, "deployment")
	for _, args := range []map[string]any{
		{"export": true},
		{"format": "json"},
		{"path": "/tmp/audit-ops.jsonl"},
		{"limit": "many"},
	} {
		r, _ := h.call("mssh_audit", args)
		if r.OK || r.Error == nil || r.Error.Code != "INVALID_ARGUMENT" {
			t.Errorf("mssh_audit(%v) = %+v, want INVALID_ARGUMENT", args, r)
		}
	}
	if len(h.f.calls) != 0 {
		t.Fatalf("backend called for invalid args: %v", h.f.calls)
	}
	h.f.auditErr = errcode.New(errcode.CodePermissionDenied, "audit query is limited to the caller's own records")
	r, _ := h.call("mssh_audit", map[string]any{"client": "agent-b"})
	if r.OK || r.Error == nil || r.Error.Code != "PERMISSION_DENIED" {
		t.Fatalf("permission error passthrough = %+v", r)
	}
}
