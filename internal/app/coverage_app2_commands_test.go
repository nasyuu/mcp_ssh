package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"mssh/internal/app"
	"mssh/internal/approval"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

const covApp2CommandsExtra = `
commands:
  - name: multi
    command: "echo multi"
    targets: [node, node]
  - name: careful2
    command: "echo careful2-{{who}}"
    confirm: true
    targets: [node]
    params:
      - name: who
        type: string
        default: yes
  - name: reqparam
    command: "echo {{who}}"
    targets: [node]
    params:
      - name: who
        type: string
        required: true
`

func covApp2CommandsApp(t *testing.T, mode string) *app.App {
	t.Helper()
	f := newFixtureWith(t, covApp2CommandsExtra, mode)
	a := openApp(t, f)
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	return a
}

func TestCovApp2CommandValidation(t *testing.T) {
	a := covApp2CommandsApp(t, "readonly")
	ctx := context.Background()
	human := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}

	// A command with several targets cannot pick one implicitly.
	if _, err := a.Commands().Run(ctx, human, wire.CommandRunRequest{Name: "multi"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("missing host for multi-target command: %v", err)
	}
	// Explicit host resolves; unknown host is classified by connect.
	if _, err := a.Commands().Run(ctx, policy.ClientInfo{Kind: "mcp", Name: "agent-a"}, wire.CommandRunRequest{Name: "multi", Host: "ghost"}); errcode.Code(err) == "" {
		t.Fatal("unknown quick-command host must fail")
	}
	// Missing required parameter surfaces from rendering.
	if _, err := a.Commands().Run(ctx, human, wire.CommandRunRequest{Name: "reqparam"}); errcode.Code(err) == "" {
		t.Fatal("missing required parameter must fail")
	}
	// Unknown parameters are rejected during rendering.
	if _, err := a.Commands().Run(ctx, human, wire.CommandRunRequest{Name: "reqparam", Params: map[string]string{"who": "x", "extra": "y"}}); errcode.Code(err) == "" {
		t.Fatal("unknown parameter must fail")
	}
	// An agent running a confirm command in readonly mode is denied by policy.
	if _, err := a.Commands().Run(ctx, policy.ClientInfo{Kind: "mcp", Name: "agent-a"}, wire.CommandRunRequest{Name: "careful2"}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("readonly-mode confirm command: %v", err)
	}
}

func TestCovApp2CommandConfirmationPaths(t *testing.T) {
	a := covApp2CommandsApp(t, "operations")
	ctx := context.Background()
	human := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}
	agentA := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	agentB := policy.ClientInfo{Kind: "mcp", Name: "agent-b"}

	// A failing inline confirmation hook is reported as permission denied.
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) {
		return false, errors.New("prompt unavailable")
	})
	_, err := a.Commands().Run(ctx, human, wire.CommandRunRequest{Name: "careful2"})
	if errcode.Code(err) != errcode.CodePermissionDenied || !strings.Contains(err.Error(), "confirmation failed") {
		t.Fatalf("confirmation hook error: %v", err)
	}

	// A non-human client queues an approval for a confirm command.
	_, err = a.Commands().Run(ctx, agentA, wire.CommandRunRequest{Name: "careful2"})
	var need *app.ApprovalRequiredError
	if !errors.As(err, &need) {
		t.Fatalf("want queued approval, got %v", err)
	}
	// The approval belongs to agent-a; another client cannot consume it.
	if _, err := a.Commands().Run(ctx, agentB, wire.CommandRunRequest{Name: "careful2", ApprovalID: need.ApprovalID}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("approval reuse by other client: %v", err)
	}
	// Decide as an approver and consume it for the original requester.
	if _, err := a.Approvals().Decide(ctx, need.ApprovalID, approval.Approver{ID: "boss", Human: true}, true, "ok"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	resp, err := a.Commands().Run(ctx, agentA, wire.CommandRunRequest{Name: "careful2", ApprovalID: need.ApprovalID})
	if err != nil {
		t.Fatalf("run with approval: %v", err)
	}
	if resp.Status != "succeeded" || !strings.Contains(resp.Output, "careful2-yes") {
		t.Fatalf("unexpected response: %+v", resp)
	}
	// Reusing a consumed approval is rejected.
	if _, err := a.Commands().Run(ctx, agentA, wire.CommandRunRequest{Name: "careful2", ApprovalID: need.ApprovalID}); err == nil {
		t.Fatal("consumed approval must be rejected")
	}
}
