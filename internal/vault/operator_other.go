//go:build !darwin && !linux && !windows

package vault

import (
	"context"
	"fmt"
	"runtime"
)

// unsupportedOperator refuses verification on platforms without a system
// verification integration.
type unsupportedOperator struct{}

func newSystemOperatorVerifier() OperatorVerifier { return unsupportedOperator{} }

// Verify implements OperatorVerifier.
func (unsupportedOperator) Verify(_ context.Context, req OperatorRequest) error {
	if err := validateOperatorRequest(req); err != nil {
		return err
	}
	return fmt.Errorf("%w: no system operator verification on %s", ErrOperatorUnavailable, runtime.GOOS)
}
