package ipc

import (
	"encoding/json"
	"errors"
	"fmt"
)

// ProtocolVersion is the major version of the local IPC protocol. A client
// whose Hello.Protocol differs is rejected with VERSION_MISMATCH.
const ProtocolVersion = 1

// Frame size limits. All MaxFrame values are clamped to this range.
const (
	DefaultMaxFrame = 4 << 20
	HardMaxFrame    = 64 << 20
)

// Frame types carried in Frame.Type.
const (
	TypeHello    = "hello"
	TypeWelcome  = "welcome"
	TypeRequest  = "request"
	TypeResponse = "response"
	TypeEvent    = "event"
)

// Stable error codes carried in Error.Code.
const (
	CodeVersionMismatch = "VERSION_MISMATCH"
	CodeUnauthorized    = "UNAUTHORIZED"
	CodePeerRejected    = "PEER_REJECTED"
	CodeInvalidFrame    = "INVALID_FRAME"
	CodeProtocol        = "PROTOCOL_ERROR"
	CodeMethodNotFound  = "METHOD_NOT_FOUND"
	CodeInvalidParams   = "INVALID_PARAMS"
	CodeCanceled        = "CANCELED"
	CodeTimeout         = "TIMEOUT"
	CodeInternal        = "INTERNAL_ERROR"
	CodeClosed          = "CONNECTION_CLOSED"
	CodeFrameTooLarge   = "FRAME_TOO_LARGE"
	// CodeBusy is returned when the daemon has no handler slot left for a
	// request; the request was not processed and may be retried.
	CodeBusy = "SERVER_BUSY"
)

// Sentinel errors returned by the transport. They are shared read-only
// values: the package never modifies them, and callers must treat them as
// constants (compare with errors.Is, never assign to their fields). Errors
// received from the wire or from Call and Dial are always fresh values and
// may be inspected freely. ErrClosed is an *Error with Retryable=true so
// callers can distinguish a lost connection from a protocol failure.
var (
	ErrFrameTooLarge  = errors.New("ipc: frame exceeds the maximum allowed size")
	ErrInvalidFrame   = errors.New("ipc: invalid frame")
	ErrAlreadyRunning = errors.New("ipc: another instance is already running")
	ErrServerClosed   = errors.New("ipc: server closed")
	ErrNotListening   = errors.New("ipc: server is not listening")
	// ErrWriteTimeout wraps the failure of a frame that could not be handed
	// to the connection within its write deadline. The connection stays
	// usable when nothing was written.
	ErrWriteTimeout = errors.New("ipc: write timed out")

	ErrClosed = &Error{Code: CodeClosed, Message: "connection closed", Retryable: true}
)

// Frame is the unit of exchange on a connection.
type Frame struct {
	ID     string          `json:"id,omitempty"`
	Type   string          `json:"type"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *Error          `json:"error,omitempty"`
}

// Error is the protocol-level error carried in a Frame and returned by Call
// and Dial. A nil *Error means success.
type Error struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
	Data      any    `json:"data,omitempty"`
}

// Error implements the error interface.
func (e *Error) Error() string {
	return e.Code + ": " + e.Message
}

// protocolError builds a non-retryable *Error describing a local failure.
func protocolError(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}
