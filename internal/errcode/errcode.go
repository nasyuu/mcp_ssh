// Package errcode defines the stable error codes shared by the CLI, the
// daemon and the MCP server (docs/protocol/error-codes.md). Codes are
// English identifiers; user-facing text is produced elsewhere.
package errcode

import "errors"

// Stable error codes.
const (
	CodeInvalidArgument       = "INVALID_ARGUMENT"
	CodeConfigInvalid         = "CONFIG_INVALID"
	CodeHostNotFound          = "HOST_NOT_FOUND"
	CodeConnectionFailed      = "CONNECTION_FAILED"
	CodeSessionExpired        = "SESSION_EXPIRED"
	CodeAuthFailed            = "AUTH_FAILED"
	CodeHostKeyChanged        = "HOST_KEY_CHANGED"
	CodeCredentialLocked      = "CREDENTIAL_LOCKED"
	CodePermissionDenied      = "PERMISSION_DENIED"
	CodeSessionTakenOver      = "SESSION_TAKEN_OVER"
	CodeApprovalRequired      = "APPROVAL_REQUIRED"
	CodeHumanRequired         = "HUMAN_REQUIRED"
	CodeCommandTimeout        = "COMMAND_TIMEOUT"
	CodePartialFailure        = "PARTIAL_FAILURE"
	CodeResultUnknown         = "RESULT_UNKNOWN"
	CodeSessionBusy           = "SESSION_BUSY"
	CodeFileConflict          = "FILE_CONFLICT"
	CodePlanNotFound          = "PLAN_NOT_FOUND"
	CodePlanExpired           = "PLAN_EXPIRED"
	CodePlanConflict          = "PLAN_CONFLICT"
	CodeConfigConflict        = "CONFIG_CONFLICT"
	CodeCapabilityUnavailable = "CAPABILITY_UNAVAILABLE"
	CodeInternal              = "INTERNAL_ERROR"
	CodeNotFound              = "NOT_FOUND"
	CodeUnavailable           = "UNAVAILABLE"
)

// Error carries a stable code, a human-readable message and an optional cause.
// Use errors.Is with the package sentinels or errors.As to recover the code.
type Error struct {
	Code      string
	Message   string
	Retryable bool
	// RetryableHint reports whether the error is retryable when Retryable is
	// not set explicitly.
	Cause error
}

// Error implements error.
func (e *Error) Error() string {
	if e.Cause != nil {
		if e.Message == "" {
			return e.Code + ": " + e.Cause.Error()
		}
		return e.Code + ": " + e.Message + ": " + e.Cause.Error()
	}
	return e.Code + ": " + e.Message
}

// Unwrap exposes the cause.
func (e *Error) Unwrap() error { return e.Cause }

// Is lets errors.Is match an *Error against its sentinel *Error by code.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t.Code == e.Code && t.Message == ""
}

// RetryableHint reports the retry classification: the explicit flag when
// set, otherwise the code's default. Authentication, permission and host
// key errors are never retryable (Q14: no automatic retries with other
// credentials; Q137: host key changes block).
func (e *Error) RetryableHint() bool {
	if e.Retryable {
		return true
	}
	switch e.Code {
	case CodeConnectionFailed, CodeSessionExpired, CodeSessionBusy, CodeUnavailable, CodeInternal:
		return true
	}
	return false
}

// New builds a coded error.
func New(code, message string) *Error { return &Error{Code: code, Message: message} }

// Wrap builds a coded error around a cause.
func Wrap(code, message string, cause error) *Error {
	return &Error{Code: code, Message: message, Cause: cause}
}

// Sentinels: compare with errors.Is(err, errcode.ErrPermissionDenied).
var (
	ErrInvalidArgument       = &Error{Code: CodeInvalidArgument}
	ErrConfigInvalid         = &Error{Code: CodeConfigInvalid}
	ErrHostNotFound          = &Error{Code: CodeHostNotFound}
	ErrConnectionFailed      = &Error{Code: CodeConnectionFailed}
	ErrSessionExpired        = &Error{Code: CodeSessionExpired}
	ErrAuthFailed            = &Error{Code: CodeAuthFailed}
	ErrHostKeyChanged        = &Error{Code: CodeHostKeyChanged}
	ErrCredentialLocked      = &Error{Code: CodeCredentialLocked}
	ErrPermissionDenied      = &Error{Code: CodePermissionDenied}
	ErrSessionTakenOver      = &Error{Code: CodeSessionTakenOver}
	ErrApprovalRequired      = &Error{Code: CodeApprovalRequired}
	ErrHumanRequired         = &Error{Code: CodeHumanRequired}
	ErrCommandTimeout        = &Error{Code: CodeCommandTimeout}
	ErrPartialFailure        = &Error{Code: CodePartialFailure}
	ErrResultUnknown         = &Error{Code: CodeResultUnknown}
	ErrSessionBusy           = &Error{Code: CodeSessionBusy}
	ErrFileConflict          = &Error{Code: CodeFileConflict}
	ErrCapabilityUnavailable = &Error{Code: CodeCapabilityUnavailable}
	ErrPlanNotFound          = &Error{Code: CodePlanNotFound}
	ErrPlanExpired           = &Error{Code: CodePlanExpired}
	ErrPlanConflict          = &Error{Code: CodePlanConflict}
	ErrConfigConflict        = &Error{Code: CodeConfigConflict}
)

// Code extracts the stable code from err, or "" when uncategorised.
func Code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// IsRetryable reports whether the operation may be retried.
func IsRetryable(err error) bool {
	var e *Error
	if errors.As(err, &e) {
		return e.RetryableHint()
	}
	return false
}

// ExitCode maps an error onto the CLI exit status (docs/protocol/error-codes.md).
func ExitCode(err error) int {
	switch Code(err) {
	case "":
		if err == nil {
			return 0
		}
		return 1
	case CodeInvalidArgument:
		return 2
	case CodeConfigInvalid:
		return 3
	case CodeHostNotFound, CodeConnectionFailed, CodeSessionExpired:
		return 4
	case CodeAuthFailed, CodeHostKeyChanged, CodeCredentialLocked:
		return 5
	case CodePermissionDenied, CodeSessionTakenOver:
		return 6
	case CodeApprovalRequired, CodeHumanRequired:
		return 7
	case CodeCommandTimeout:
		return 8
	case CodePartialFailure:
		return 9
	case CodeResultUnknown:
		return 10
	}
	return 1
}
