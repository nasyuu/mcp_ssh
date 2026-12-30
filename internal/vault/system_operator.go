package vault

import (
	"context"
)

// VerifySystemOperator asks the operating system to confirm a human operator
// before a daemon-level privileged management action is executed (SEC-5/Q143).
// It reuses fixed, non-interpolated platform prompts and fails closed on
// cancellation, unavailability, or any non-zero exit status.
func VerifySystemOperator(ctx context.Context) error {
	if ctx == nil {
		return ErrInvalidOperator
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return newSystemOperatorVerifier().Verify(ctx, OperatorRequest{
		Action: OperatorRotate,
		Ref: Ref{
			Name:   "daemon-management",
			Kind:   KindToken,
			Target: "local",
			User:   "operator",
			Stage:  "ssh",
		},
	})
}
