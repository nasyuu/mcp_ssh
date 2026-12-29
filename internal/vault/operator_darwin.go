//go:build darwin

package vault

import (
	"context"
)

// operatorAppleScript is fixed text: no reference field is interpolated into
// the script, so a credential name can never change the executed command.
// osascript displays the system administrator prompt and returns exit status
// 0 only after the operator authenticated.
const operatorAppleScript = `do shell script "/usr/bin/true" with administrator privileges`

// osascriptOperator verifies the operator through the macOS administrator
// authorization dialog. It never reads a keychain item.
type osascriptOperator struct {
	run runner
}

func newSystemOperatorVerifier() OperatorVerifier { return &osascriptOperator{run: execRunner} }

// Verify implements OperatorVerifier.
func (v *osascriptOperator) Verify(ctx context.Context, req OperatorRequest) error {
	if err := validateOperatorRequest(req); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, stderr, exitCode, err := v.run(ctx, nil, "/usr/bin/osascript", "-e", operatorAppleScript)
	return operatorFailure(ctx, stderr, exitCode, err, []string{"User canceled", "User cancelled"}, nil)
}
