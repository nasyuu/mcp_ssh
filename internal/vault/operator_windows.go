//go:build windows

package vault

import (
	"context"
	"fmt"
)

// windowsOperator is fail-closed: Windows credential changes through the
// system credential manager remain unverified until an operator prompt
// (CredUIPromptForWindowsCredentialsW + LogonUserW) is implemented and
// tested on a Windows host with an isolated credential store. Until then
// every system-keychain change is refused with ErrOperatorUnavailable.
type windowsOperator struct{}

func newSystemOperatorVerifier() OperatorVerifier { return windowsOperator{} }

// Verify implements OperatorVerifier.
func (windowsOperator) Verify(_ context.Context, req OperatorRequest) error {
	if err := validateOperatorRequest(req); err != nil {
		return err
	}
	return fmt.Errorf("%w: operator verification for the Windows Credential Manager is not implemented", ErrOperatorUnavailable)
}
