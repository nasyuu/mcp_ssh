//go:build linux

package vault

import (
	"context"
	"errors"
	"testing"
)

func TestPkexecOperatorPromptsAndRefuses(t *testing.T) {
	req := OperatorRequest{Action: OperatorRotate, Ref: testOperatorRef()}
	var gotName string
	var gotArgs []string
	v := &pkexecOperator{run: func(_ context.Context, stdin []byte, name string, args ...string) ([]byte, []byte, int, error) {
		gotName, gotArgs = name, args
		return nil, nil, 0, nil
	}}
	if err := v.Verify(context.Background(), req); err != nil {
		t.Fatalf("successful prompt: %v", err)
	}
	if gotName != "/usr/bin/pkexec" || len(gotArgs) != 2 || gotArgs[0] != "--disable-internal-agent" || gotArgs[1] != "/bin/true" {
		t.Fatalf("unexpected invocation %q %v", gotName, gotArgs)
	}
	v = &pkexecOperator{run: func(context.Context, []byte, string, ...string) ([]byte, []byte, int, error) {
		return nil, nil, 126, nil
	}}
	if err := v.Verify(context.Background(), req); !errors.Is(err, ErrOperatorCancelled) {
		t.Fatalf("dismissed prompt = %v, want ErrOperatorCancelled", err)
	}
	v = &pkexecOperator{run: func(context.Context, []byte, string, ...string) ([]byte, []byte, int, error) {
		return nil, []byte("Error executing command as another user: Not authorized"), 127, nil
	}}
	if err := v.Verify(context.Background(), req); !errors.Is(err, ErrOperatorFailed) {
		t.Fatalf("not authorized = %v, want ErrOperatorFailed", err)
	}
	v = &pkexecOperator{run: func(context.Context, []byte, string, ...string) ([]byte, []byte, int, error) {
		return nil, []byte("Error executing command as another user: No authentication agent found"), 127, nil
	}}
	if err := v.Verify(context.Background(), req); !errors.Is(err, ErrOperatorUnavailable) {
		t.Fatalf("no agent = %v, want ErrOperatorUnavailable", err)
	}
}
