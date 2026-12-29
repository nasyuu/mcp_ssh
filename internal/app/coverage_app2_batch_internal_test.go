package app

import (
	"errors"
	"fmt"
	"testing"

	"mssh/internal/errcode"
)

func TestCovApp2BatchOutcomeStatus(t *testing.T) {
	for _, s := range []string{"succeeded", "failed", "unknown", "cancelled", "timed_out", "denied"} {
		if got := normalizeOutcomeStatus(s); got != s {
			t.Fatalf("normalizeOutcomeStatus(%q) = %q, want unchanged", s, got)
		}
	}
	for _, s := range []string{"", "running", "pending", "SUCCEEDED"} {
		if got := normalizeOutcomeStatus(s); got != "failed" {
			t.Fatalf("normalizeOutcomeStatus(%q) = %q, want failed", s, got)
		}
	}
}

func TestCovApp2BatchIsPolicyError(t *testing.T) {
	if isPolicyError(nil) {
		t.Fatal("nil error is not a policy error")
	}
	if isPolicyError(errors.New("plain")) {
		t.Fatal("plain error is not a policy error")
	}
	for _, code := range []string{errcode.CodePermissionDenied, errcode.CodeApprovalRequired, errcode.CodeHumanRequired} {
		if !isPolicyError(errcode.New(code, "denied")) {
			t.Fatalf("%s should be a policy error", code)
		}
	}
	if isPolicyError(errcode.New(errcode.CodeInvalidArgument, "bad")) {
		t.Fatal("invalid argument is not a policy error")
	}
	if !isPolicyError(fmt.Errorf("wrapped: %w", errcode.New(errcode.CodePermissionDenied, "denied"))) {
		t.Fatal("wrapped policy error should be detected")
	}
}
