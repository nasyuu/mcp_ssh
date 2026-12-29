//go:build darwin

package vault

import (
	"context"
	"errors"
	"testing"
)

// TestCoverageOsascriptOperatorCanceledContext checks Verify never launches
// osascript once the context is already canceled (the runner is a fake).
func TestCoverageOsascriptOperatorCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	v := &osascriptOperator{run: func(context.Context, []byte, string, ...string) ([]byte, []byte, int, error) {
		t.Fatal("runner must not be called with a canceled context")
		return nil, nil, 0, nil
	}}
	err := v.Verify(ctx, OperatorRequest{Action: OperatorAdd, Ref: testOperatorRef()})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Verify canceled = %v, want context.Canceled", err)
	}
}

// TestCoverageDarwinSystemBackend constructs the default macOS backend
// struct without running security or contacting the keychain.
func TestCoverageDarwinSystemBackend(t *testing.T) {
	b := newSystemBackend("mssh")
	if _, ok := b.(*securityBackend); !ok {
		t.Fatalf("newSystemBackend on darwin = %T, want *securityBackend", b)
	}
	if _, ok := b.(*securityBackend); ok && b.(*securityBackend).service != "mssh" {
		t.Fatalf("service = %q", b.(*securityBackend).service)
	}
}
