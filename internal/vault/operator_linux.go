//go:build linux

package vault

import (
	"context"
)

// pkexecOperator verifies the operator through the polkit authentication
// agent. pkexec runs a fixed no-op command; its exit status reflects only
// the authorization result, never the credential change itself.
type pkexecOperator struct {
	run runner
}

func newSystemOperatorVerifier() OperatorVerifier { return &pkexecOperator{run: execRunner} }

// Verify implements OperatorVerifier.
func (v *pkexecOperator) Verify(ctx context.Context, req OperatorRequest) error {
	if err := validateOperatorRequest(req); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, stderr, exitCode, err := v.run(ctx, nil, "/usr/bin/pkexec", "--disable-internal-agent", "/bin/true")
	return classifyPkexecFailure(ctx, stderr, exitCode, err)
}
