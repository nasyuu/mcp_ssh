package vault

import "context"

// accountOperator accepts only a fresh OS logon for this process's account.
// The platform boundary returns canonical account IDs, never passwords.
type accountOperator struct {
	verify func(context.Context, OperatorAction) (current, authenticated string, err error)
}

func (v accountOperator) Verify(ctx context.Context, req OperatorRequest) error {
	if err := validateOperatorRequest(req); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if v.verify == nil {
		return ErrOperatorUnavailable
	}
	current, authenticated, err := v.verify(ctx, req.Action)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	if current == "" || current != authenticated {
		return ErrOperatorFailed
	}
	return nil
}
