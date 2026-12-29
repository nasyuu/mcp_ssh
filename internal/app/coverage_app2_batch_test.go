package app_test

import (
	"context"
	"testing"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

func TestCovApp2BatchRejectsInvalidRequests(t *testing.T) {
	_, a := openAutomationApp(t)
	ctx := context.Background()
	cases := []struct {
		name string
		req  wire.BatchRequest
	}{
		{"empty command", wire.BatchRequest{Names: []string{"node"}}},
		{"blank command", wire.BatchRequest{Command: "   ", Names: []string{"node"}}},
		{"unknown strategy", wire.BatchRequest{Command: "echo hi", Names: []string{"node"}, Strategy: "bogus"}},
		{"negative concurrency", wire.BatchRequest{Command: "echo hi", Names: []string{"node"}, Concurrency: -1}},
		{"negative batch size", wire.BatchRequest{Command: "echo hi", Names: []string{"node"}, BatchSize: -2}},
		{"negative canary", wire.BatchRequest{Command: "echo hi", Names: []string{"node"}, Canary: -3}},
		{"negative interval", wire.BatchRequest{Command: "echo hi", Names: []string{"node"}, Interval: -1}},
		{"negative failure threshold", wire.BatchRequest{Command: "echo hi", Names: []string{"node"}, FailureThreshold: -1}},
		{"failure ratio above one", wire.BatchRequest{Command: "echo hi", Names: []string{"node"}, FailureRatio: 1.5}},
		{"unknown on_policy", wire.BatchRequest{Command: "echo hi", Names: []string{"node"}, OnPolicy: "bogus"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := a.BatchPlan(ctx, humanClient(), tc.req); errcode.Code(err) != errcode.CodeInvalidArgument {
				t.Fatalf("BatchPlan(%s) = %v, want invalid argument", tc.name, err)
			}
			if _, err := a.BatchExecute(ctx, humanClient(), tc.req); errcode.Code(err) != errcode.CodeInvalidArgument {
				t.Fatalf("BatchExecute(%s) = %v, want invalid argument", tc.name, err)
			}
		})
	}
}

func TestCovApp2BatchPlanRejectsEmptySelector(t *testing.T) {
	_, a := openAutomationApp(t)
	ctx := context.Background()
	if _, err := a.BatchPlan(ctx, humanClient(), wire.BatchRequest{Command: "echo hi"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("missing selector: %v", err)
	}
	if _, err := a.BatchExecute(ctx, humanClient(), wire.BatchRequest{Command: "echo hi"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("execute missing selector: %v", err)
	}
}
