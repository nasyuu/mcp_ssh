package vault

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// OperatorAction is the credential change an operator is asked to confirm.
type OperatorAction string

const (
	// OperatorAdd authorises storing a new credential.
	OperatorAdd OperatorAction = "add"
	// OperatorRotate authorises replacing an existing secret.
	OperatorRotate OperatorAction = "rotate"
	// OperatorRemove authorises deleting a credential.
	OperatorRemove OperatorAction = "remove"
)

// OperatorRequest carries the change an operator verifies. It contains only
// the reference metadata, never the secret or a passphrase.
type OperatorRequest struct {
	Action OperatorAction
	Ref    Ref
}

// OperatorVerifier proves that a human operator authorises a credential
// change through a system-owned interaction (macOS administrator prompt,
// Linux polkit prompt, Windows credential prompt).
type OperatorVerifier interface {
	// Verify returns nil only when the operator completed the platform
	// verification. Cancellation, an unavailable API and any failure must
	// return a non-nil error.
	Verify(ctx context.Context, req OperatorRequest) error
}

// OperatorVerifierFunc adapts a function to OperatorVerifier. A nil function
// refuses every request.
type OperatorVerifierFunc func(ctx context.Context, req OperatorRequest) error

// Verify implements OperatorVerifier.
func (f OperatorVerifierFunc) Verify(ctx context.Context, req OperatorRequest) error {
	if f == nil {
		return fmt.Errorf("%w: no operator verifier configured", ErrOperatorUnavailable)
	}
	return f(ctx, req)
}

// Operator verification errors. Cancellation and unavailable verification
// are refusals: the caller must not treat any non-nil error as consent.
var (
	ErrOperatorCancelled   = errors.New("vault: operator verification cancelled")
	ErrOperatorUnavailable = errors.New("vault: operator verification unavailable")
	ErrOperatorFailed      = errors.New("vault: operator verification failed")
	ErrInvalidOperator     = errors.New("vault: invalid operator verification request")
)

// WithKeychainOperator substitutes the operator verifier of a KeychainStore.
// It exists for isolated tests and embedders that supply their own
// system-backed verification.
func WithKeychainOperator(verifier OperatorVerifier) KeychainOption {
	return func(s *KeychainStore) {
		if verifier != nil {
			s.operator = verifier
		}
	}
}

func validateOperatorRequest(req OperatorRequest) error {
	switch req.Action {
	case OperatorAdd, OperatorRotate, OperatorRemove:
	default:
		return fmt.Errorf("%w: unknown action %q", ErrInvalidOperator, req.Action)
	}
	return validateBoundRef(req.Ref)
}

// operatorFailure classifies the outcome of a platform verification tool.
// cancelled lists message fragments that mean the operator dismissed the
// prompt; unavailable lists fragments that mean no verification could be
// performed at all. A zero exit code is the only success. Anything else is a
// failed verification, so an unexpected response never grants consent.
func operatorFailure(ctx context.Context, stderr []byte, exitCode int, runErr error, cancelled, unavailable []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if runErr != nil {
		if errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) {
			return runErr
		}
		if errors.Is(runErr, exec.ErrNotFound) {
			return fmt.Errorf("%w: %v", ErrOperatorUnavailable, runErr)
		}
		return fmt.Errorf("%w: %v", ErrOperatorFailed, runErr)
	}
	if exitCode == 0 {
		return nil
	}
	message := strings.TrimSpace(string(stderr))
	for _, marker := range cancelled {
		if strings.Contains(message, marker) {
			return fmt.Errorf("%w: %s", ErrOperatorCancelled, nonEmptyMessage(message, "authentication was dismissed"))
		}
	}
	for _, marker := range unavailable {
		if strings.Contains(message, marker) {
			return fmt.Errorf("%w: %s", ErrOperatorUnavailable, message)
		}
	}
	if message == "" {
		return fmt.Errorf("%w: verification tool exited with status %d", ErrOperatorFailed, exitCode)
	}
	return fmt.Errorf("%w: %s", ErrOperatorFailed, message)
}

func nonEmptyMessage(message, fallback string) string {
	if message == "" {
		return fallback
	}
	return message
}

// classifyPkexecFailure maps pkexec's exit status: 126 means the operator
// dismissed the polkit prompt; 127 means authorization failed, unless the
// message shows that no polkit agent or session exists.
func classifyPkexecFailure(ctx context.Context, stderr []byte, exitCode int, runErr error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if runErr == nil && exitCode == 126 {
		return fmt.Errorf("%w: %s", ErrOperatorCancelled, nonEmptyMessage(strings.TrimSpace(string(stderr)), "authentication was dismissed"))
	}
	return operatorFailure(ctx, stderr, exitCode, runErr,
		[]string{"Request dismissed", "dismissed"},
		[]string{"No authentication agent", "No session for cookie", "Cannot open session"})
}
