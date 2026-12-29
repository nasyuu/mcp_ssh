package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"mssh/internal/wire"
)

type auditCLIBackend struct {
	wire.Backend
	req   wire.AuditQueryRequest
	calls int
}

func (b *auditCLIBackend) AuditQuery(_ context.Context, req wire.AuditQueryRequest) (*wire.AuditQueryResult, error) {
	b.calls++
	b.req = req
	return &wire.AuditQueryResult{
		Total: 2, Offset: req.Offset, Limit: 25,
		Records: []wire.AuditRecord{{
			Time: time.Date(2026, 12, 29, 4, 0, 0, 0, time.UTC), Class: "ops", ClientID: "agent-a",
			Action: "task.exec", Target: "node", Decision: "allow", Result: "ok", TaskID: "task-1",
		}},
	}, nil
}

func runAuditQueryCLI(t *testing.T, be *auditCLIBackend, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	e := newEnv(&globalFlags{output: "json"}, strings.NewReader(""), &out, &errOut, be)
	cmd := e.newAuditQueryCmd()
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := cmd.Execute()
	return out.String(), err
}

func TestAuditQueryCLI(t *testing.T) {
	be := &auditCLIBackend{}
	out, err := runAuditQueryCLI(t, be,
		"--since", "2026-12-29T02:00:00Z", "--until", "2026-12-29T05:00:00Z",
		"--class", "ops", "--client", "agent-a", "--action", "task.exec", "--host", "node",
		"--task", "task-1", "--session", "s-1", "--approval", "ap-1", "--plan", "plan_1",
		"--correlation", "c-1", "--request", "r-1", "--decision", "allow", "--result", "ok",
		"--offset", "10", "--limit", "25")
	if err != nil {
		t.Fatalf("audit query: %v", err)
	}
	var got wire.AuditQueryResult
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("audit query output %q: %v", out, err)
	}
	if got.Total != 2 || got.Offset != 10 || got.Limit != 25 || len(got.Records) != 1 || got.Records[0].Action != "task.exec" {
		t.Fatalf("audit query result = %+v", got)
	}
	req := be.req
	if req.Since != "2026-12-29T02:00:00Z" || req.Until != "2026-12-29T05:00:00Z" || req.Class != "ops" ||
		req.Client != "agent-a" || req.Action != "task.exec" || req.Host != "node" || req.TaskID != "task-1" ||
		req.SessionID != "s-1" || req.ApprovalID != "ap-1" || req.PlanID != "plan_1" ||
		req.CorrelationID != "c-1" || req.RequestID != "r-1" || req.Decision != "allow" || req.Result != "ok" ||
		req.Offset != 10 || req.Limit != 25 {
		t.Fatalf("backend request = %+v", req)
	}
	// The command has no flags to select files, formats or the raw store.
	cmd := newEnv(&globalFlags{output: "json"}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{}, be).newAuditQueryCmd()
	for _, raw := range []string{"path", "file", "dir", "export", "format", "raw"} {
		if cmd.Flags().Lookup(raw) != nil {
			t.Errorf("audit query exposes raw-store flag --%s", raw)
		}
	}
	// Invalid time input never reaches the backend.
	before := be.calls
	if _, err := runAuditQueryCLI(t, be, "--since", "not-a-time"); err == nil {
		t.Fatal("invalid --since accepted")
	}
	if be.calls != before {
		t.Fatal("backend called with invalid --since")
	}
}
