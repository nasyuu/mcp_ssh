package errcode

import (
	"errors"
	"testing"
)

func TestExitCodeMapping(t *testing.T) {
	cases := map[string]int{
		CodeInvalidArgument:       2,
		CodeConfigInvalid:         3,
		CodeHostNotFound:          4,
		CodeConnectionFailed:      4,
		CodeSessionExpired:        4,
		CodeAuthFailed:            5,
		CodeHostKeyChanged:        5,
		CodeCredentialLocked:      5,
		CodePermissionDenied:      6,
		CodeSessionTakenOver:      6,
		CodeApprovalRequired:      7,
		CodeHumanRequired:         7,
		CodeCommandTimeout:        8,
		CodePartialFailure:        9,
		CodeResultUnknown:         10,
		CodeSessionBusy:           1,
		CodeFileConflict:          1,
		CodeCapabilityUnavailable: 1,
	}
	for code, want := range cases {
		err := &Error{Code: code, Message: "x"}
		if got := ExitCode(err); got != want {
			t.Errorf("%s: exit %d, want %d", code, got, want)
		}
		if !errors.Is(err, err) {
			t.Error("error must satisfy errors.Is with itself")
		}
	}
	if ExitCode(nil) != 0 {
		t.Error("nil error is success")
	}
	if ExitCode(errors.New("boom")) != 1 {
		t.Error("uncategorised errors exit 1")
	}
	var e *Error
	if !errors.As(wrap(ErrPermissionDenied), &e) || e.Code != CodePermissionDenied {
		t.Error("errors.As must find the coded error through wrapping")
	}
	if !errors.Is(wrap(ErrPermissionDenied), ErrPermissionDenied) {
		t.Error("sentinel comparison must work through wrapping")
	}
	if !IsRetryable(&Error{Code: CodeConnectionFailed, Retryable: true}) {
		t.Error("explicit retryable flag")
	}
	if IsRetryable(&Error{Code: CodePermissionDenied}) {
		t.Error("permission denied is never retryable by default")
	}
}

func wrap(err error) error { return errors.Join(errors.New("outer"), err) }

func TestRetryableDefaults(t *testing.T) {
	if (&Error{Code: CodeConnectionFailed}).RetryableHint() != true {
		t.Error("connection failures are retryable by default")
	}
	if (&Error{Code: CodeHostKeyChanged}).RetryableHint() {
		t.Error("host key changes must never be retried automatically")
	}
	if (&Error{Code: CodeAuthFailed}).RetryableHint() {
		t.Error("authentication failures must not be retried automatically")
	}
}
