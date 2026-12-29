package errcode

import (
	"errors"
	"fmt"
	"testing"
)

func TestErrorFormattingAndWrapping(t *testing.T) {
	plain := New(CodeInvalidArgument, "bad input")
	if got := plain.Error(); got != "INVALID_ARGUMENT: bad input" {
		t.Fatalf("Error() = %q", got)
	}
	cause := errors.New("disk full")
	wrapped := Wrap(CodeUnavailable, "write failed", cause)
	if got := wrapped.Error(); got != "UNAVAILABLE: write failed: disk full" {
		t.Fatalf("wrapped Error() = %q", got)
	}
	if !errors.Is(wrapped, cause) {
		t.Fatal("Wrap must expose the cause to errors.Is")
	}
	if wrapped.Unwrap() != cause {
		t.Fatal("Unwrap must return the cause")
	}
	noMessage := Wrap(CodeInternal, "", cause)
	if got := noMessage.Error(); got != "INTERNAL_ERROR: disk full" {
		t.Fatalf("no-message Error() = %q", got)
	}
	if Code(wrapped) != CodeUnavailable {
		t.Fatal("Code must see through the error value")
	}
	if Code(nil) != "" || Code(errors.New("plain")) != "" || Code(fmt.Errorf("outer: %w", errors.New("inner"))) != "" {
		t.Fatal("uncategorised errors must produce an empty code")
	}
	if Code(fmt.Errorf("outer: %w", wrapped)) != CodeUnavailable {
		t.Fatal("Code must find a wrapped coded error")
	}
	if IsRetryable(nil) || IsRetryable(errors.New("plain")) || !IsRetryable(fmt.Errorf("outer: %w", wrapped)) {
		t.Fatal("IsRetryable classification")
	}
}

func TestErrorIdentityAndRetryableHints(t *testing.T) {
	e := New(CodePermissionDenied, "denied")
	if !errors.Is(e, ErrPermissionDenied) {
		t.Fatal("message-bearing error must match same-code sentinel")
	}
	if errors.Is(e, ErrAuthFailed) {
		t.Fatal("different code must not match")
	}
	if errors.Is(e, errors.New("other")) {
		t.Fatal("non-coded target must not match")
	}
	if e.Is(&Error{Code: CodePermissionDenied, Message: "specific"}) {
		t.Fatal("target with message must not match")
	}
	if errors.Is(nil, ErrPermissionDenied) {
		t.Fatal("nil error must not match a sentinel")
	}

	// Explicit Retryable wins regardless of the code default.
	if !(&Error{Code: CodePermissionDenied, Retryable: true}).RetryableHint() {
		t.Fatal("explicit retryable must override the code default")
	}
	for _, code := range []string{CodeConnectionFailed, CodeSessionExpired, CodeSessionBusy, CodeUnavailable, CodeInternal} {
		if !(&Error{Code: code}).RetryableHint() {
			t.Errorf("%s should be retryable by default", code)
		}
	}
	for _, code := range []string{CodeInvalidArgument, CodeAuthFailed, CodeHostKeyChanged, CodeCredentialLocked, CodePermissionDenied, CodeApprovalRequired, CodeResultUnknown, ""} {
		if (&Error{Code: code}).RetryableHint() {
			t.Errorf("%s should not be retryable by default", code)
		}
	}
}

func TestExitCodeAllCodedErrors(t *testing.T) {
	// Remaining codes not covered by the historical mapping test.
	for _, code := range []string{CodeNotFound, CodeUnavailable, CodeInternal, "SOMETHING_ELSE"} {
		if got := ExitCode(&Error{Code: code, Message: "x"}); got != 1 {
			t.Errorf("%s exit = %d, want 1", code, got)
		}
	}
	if got := ExitCode(Wrap(CodeCommandTimeout, "timed out", errors.New("ctx"))); got != 8 {
		t.Fatalf("wrapped timeout exit = %d", got)
	}
	if got := ExitCode(fmt.Errorf("outer: %w", &Error{Code: CodePartialFailure})); got != 9 {
		t.Fatalf("wrapped partial failure exit = %d", got)
	}
}
