//go:build darwin

package vault

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func TestOsascriptOperatorPromptsAndRefuses(t *testing.T) {
	req := OperatorRequest{Action: OperatorAdd, Ref: testOperatorRef()}
	var gotName string
	var gotArgs []string
	v := &osascriptOperator{run: func(_ context.Context, _ []byte, name string, args ...string) ([]byte, []byte, int, error) {
		gotName, gotArgs = name, args
		return nil, nil, 0, nil
	}}
	if err := v.Verify(context.Background(), req); err != nil {
		t.Fatalf("successful prompt: %v", err)
	}
	if gotName != "/usr/bin/osascript" || len(gotArgs) != 2 || gotArgs[0] != "-e" {
		t.Fatalf("unexpected invocation %q %v", gotName, gotArgs)
	}
	if !strings.Contains(gotArgs[1], "with administrator privileges") {
		t.Fatalf("script does not request administrator authorization: %q", gotArgs[1])
	}
	for _, field := range []string{"deploy", "node", "ops"} {
		if strings.Contains(gotArgs[1], field) {
			t.Fatalf("script interpolates reference data %q", field)
		}
	}
	v = &osascriptOperator{run: func(context.Context, []byte, string, ...string) ([]byte, []byte, int, error) {
		return nil, []byte("execution error: User canceled. (-128)"), 1, nil
	}}
	if err := v.Verify(context.Background(), req); !errors.Is(err, ErrOperatorCancelled) {
		t.Fatalf("dismissed prompt = %v, want ErrOperatorCancelled", err)
	}
	v = &osascriptOperator{run: func(context.Context, []byte, string, ...string) ([]byte, []byte, int, error) {
		return nil, []byte("execution error: boom"), 1, nil
	}}
	if err := v.Verify(context.Background(), req); !errors.Is(err, ErrOperatorFailed) {
		t.Fatalf("failed prompt = %v, want ErrOperatorFailed", err)
	}
	v = &osascriptOperator{run: func(context.Context, []byte, string, ...string) ([]byte, []byte, int, error) {
		return nil, nil, -1, exec.ErrNotFound
	}}
	if err := v.Verify(context.Background(), req); !errors.Is(err, ErrOperatorUnavailable) {
		t.Fatalf("missing tool = %v, want ErrOperatorUnavailable", err)
	}
	called := false
	v = &osascriptOperator{run: func(context.Context, []byte, string, ...string) ([]byte, []byte, int, error) {
		called = true
		return nil, nil, 0, nil
	}}
	if err := v.Verify(context.Background(), OperatorRequest{Action: "destroy", Ref: testOperatorRef()}); !errors.Is(err, ErrInvalidOperator) {
		t.Fatalf("invalid action = %v, want ErrInvalidOperator", err)
	}
	if called {
		t.Fatal("verification tool ran for an invalid request")
	}
}
