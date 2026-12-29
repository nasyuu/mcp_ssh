package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"mssh/internal/approval"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

func TestApprovalRequiredErrorAndSubject(t *testing.T) {
	e := &ApprovalRequiredError{ApprovalID: "ap-1", Item: approval.Item{Action: policy.ActionSessionOpen}}
	if got := e.Error(); !strings.Contains(got, "ap-1") || !strings.Contains(got, policy.ActionSessionOpen) {
		t.Fatalf("Error() = %q", got)
	}
	if errcode.Code(e) != errcode.CodeApprovalRequired {
		t.Fatal("ApprovalRequiredError must expose APPROVAL_REQUIRED")
	}
	if !errors.Is(e, errcode.ErrApprovalRequired) {
		t.Fatal("Unwrap must match the approval sentinel")
	}
	subj := Subject{Action: policy.ActionSessionOpen, Target: "node", User: "alice", Detail: map[string]string{"reason": "ops"}}
	enc := subj.Encode()
	if !strings.Contains(enc, `"Action":"session.open"`) || !strings.Contains(enc, `"Target":"node"`) || !strings.Contains(enc, `"reason":"ops"`) {
		t.Fatalf("encoded subject = %s", enc)
	}
}

func TestAuthorizeTransferRules(t *testing.T) {
	ctx := context.Background()
	from := policy.ClientInfo{Name: "agent-a", Kind: "mcp"}
	human := policy.ClientInfo{Name: "alice", Kind: "cli", Human: true}
	agent := policy.ClientInfo{Name: "agent-b", Kind: "mcp"}

	// A human recipient is always allowed.
	if err := (&App{}).authorizeTransfer(ctx, from, human); err != nil {
		t.Fatalf("human transfer: %v", err)
	}
	// No policy engine: cross-agent transfer is denied.
	if err := (&App{}).authorizeTransfer(ctx, from, agent); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("nil engine transfer = %v", err)
	}

	// Explicit allow rule for the recipient permits the transfer.
	allowEngine, err := policy.NewEngine(config.Config{Mode: "operations", Policies: []config.Policy{{
		Name: "allow-agent-takeover", Effect: "allow",
		Match: config.Match{Actions: []string{policy.ActionSessionTakeover}, Clients: []string{"agent-b"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := (&App{engine: allowEngine}).authorizeTransfer(ctx, from, agent); err != nil {
		t.Fatalf("allowed transfer: %v", err)
	}

	// Default policy (no matching allow) denies a non-human recipient.
	denyEngine, err := policy.NewEngine(config.Config{Mode: "operations", Policies: []config.Policy{{
		Name: "deny-takeover", Effect: "allow", Match: config.Match{Actions: []string{policy.ActionSessionOpen}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := (&App{engine: denyEngine}).authorizeTransfer(ctx, from, agent); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("default transfer = %v", err)
	}
}

func TestGrantContextHelpers(t *testing.T) {
	client := policy.ClientInfo{Name: "agent-a", Kind: "mcp"}
	req := policy.Request{Action: policy.ActionSessionOpen, Client: client}
	base := context.Background()
	if planGranted(base, req) {
		t.Fatal("empty context must not grant a plan")
	}
	if !planGranted(PlanGrantContext(base, client), req) {
		t.Fatal("plan grant must match the client")
	}
	if planGranted(PlanGrantContext(base, policy.ClientInfo{Name: "other"}), req) {
		t.Fatal("plan grant must not match a different client")
	}
	if planGranted(stringContext(base, planGrantKey{}, ""), req) {
		t.Fatal("empty plan grant must not authorize")
	}
	if granted(base, req, "node") {
		t.Fatal("empty context must not grant an action")
	}
	// Direct context values exercise action/target/client matching.
	gctx := context.WithValue(base, grantKey{}, grant{action: req.Action, target: "node", client: client.Name})
	if !granted(gctx, req, "node") {
		t.Fatal("matching grant must authorize")
	}
	if granted(gctx, req, "other") || granted(gctx, policy.Request{Action: policy.ActionHostRead, Client: client}, "node") {
		t.Fatal("mismatched grant must not authorize")
	}
}

func TestClassifyApprovalErr(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{approval.ErrNotFound, "approval not found"},
		{approval.ErrNotApproved, "approval was not granted"},
		{approval.ErrExpired, "approval expired"},
		{approval.ErrAlreadyUsed, "approval already used"},
		{approval.ErrPlanChanged, "plan changed since approval"},
		{fmt.Errorf("wrapped: %w", approval.ErrExpired), "approval expired"},
	}
	for _, tc := range cases {
		err := classifyApprovalErr(tc.err)
		if errcode.Code(err) != errcode.CodePermissionDenied || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("classify(%v) = %v", tc.err, err)
		}
	}
	generic := errors.New("boom")
	if got := classifyApprovalErr(generic); got != generic {
		t.Fatalf("generic error changed: %v", got)
	}
}

func TestApproveDecisionPaths(t *testing.T) {
	a := &App{}
	req := policy.Request{Action: policy.ActionSessionOpen, Client: policy.ClientInfo{Name: "agent-a", Kind: "mcp"}, Host: policy.HostInfo{Name: "node"}}
	ctx := context.Background()
	if err := a.approveDecision(ctx, policy.Decision{Effect: policy.Deny}, req); err != nil {
		t.Fatalf("deny bypass = %v", err)
	}
	if err := a.approveDecision(ctx, policy.Decision{Effect: policy.Allow}, req); err != nil {
		t.Fatalf("allow bypass = %v", err)
	}
	if err := a.approveDecision(PlanGrantContext(ctx, req.Client), policy.Decision{Effect: policy.Ask}, req); err != nil {
		t.Fatalf("plan grant bypass = %v", err)
	}
	if err := a.approveDecision(GrantContext(ctx, req, Subject{Target: "node"}), policy.Decision{Effect: policy.Ask}, req); err != nil {
		t.Fatalf("direct grant bypass = %v", err)
	}
	if err := a.approveDecision(ctx, policy.Decision{Effect: policy.Ask}, req); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("unconfigured ask = %v", err)
	}
}

func stringContext(ctx context.Context, key any, value string) context.Context {
	return context.WithValue(ctx, key, value)
}
