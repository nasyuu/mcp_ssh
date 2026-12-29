package vault

import (
	"context"
	"errors"
	"os/exec"
	"testing"
)

func testOperatorRef() Ref {
	return Ref{Name: "deploy", Kind: KindPassword, Target: "node", User: "ops", Stage: "ssh"}
}

func TestOperatorRequestValidation(t *testing.T) {
	for _, action := range []OperatorAction{OperatorAdd, OperatorRotate, OperatorRemove} {
		if err := validateOperatorRequest(OperatorRequest{Action: action, Ref: testOperatorRef()}); err != nil {
			t.Errorf("action %q: %v", action, err)
		}
	}
	if err := validateOperatorRequest(OperatorRequest{Action: "destroy", Ref: testOperatorRef()}); !errors.Is(err, ErrInvalidOperator) {
		t.Errorf("unknown action = %v, want ErrInvalidOperator", err)
	}
	unbound := testOperatorRef()
	unbound.Target = ""
	if err := validateOperatorRequest(OperatorRequest{Action: OperatorAdd, Ref: unbound}); !errors.Is(err, ErrInvalidRef) {
		t.Errorf("unbound ref = %v, want ErrInvalidRef", err)
	}
}

func TestOperatorFailureClassification(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		stderr   string
		exitCode int
		runErr   error
		want     error
	}{
		{"success", "", 0, nil, nil},
		{"cancel", "execution error: User canceled. (-128)", 1, nil, ErrOperatorCancelled},
		{"failed", "execution error: something broke", 1, nil, ErrOperatorFailed},
		{"missing tool", "", -1, exec.ErrNotFound, ErrOperatorUnavailable},
		{"broken process", "", -1, errors.New("broken pipe"), ErrOperatorFailed},
	}
	for _, tc := range cases {
		err := operatorFailure(ctx, []byte(tc.stderr), tc.exitCode, tc.runErr, []string{"User canceled"}, nil)
		if tc.want == nil {
			if err != nil {
				t.Errorf("%s: %v, want success", tc.name, err)
			}
			continue
		}
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	// An unavailable-API message is classified as unavailable when listed.
	err := operatorFailure(ctx, []byte("No authentication agent found."), 127, nil, nil, []string{"No authentication agent"})
	if !errors.Is(err, ErrOperatorUnavailable) {
		t.Errorf("unavailable marker = %v, want ErrOperatorUnavailable", err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := operatorFailure(cancelled, nil, -1, nil, nil, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled context = %v, want context.Canceled", err)
	}
}

// classifyPkexecFailure is shared so the Linux exit-code rules can be
// verified on every platform.
func TestPkexecFailureClassification(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name     string
		stderr   string
		exitCode int
		runErr   error
		want     error
	}{
		{"success", "", 0, nil, nil},
		{"dismissed by exit code", "", 126, nil, ErrOperatorCancelled},
		{"dismissed by message", "Error executing command as another user: Request dismissed", 127, nil, ErrOperatorCancelled},
		{"no agent", "Error executing command as another user: No authentication agent found", 127, nil, ErrOperatorUnavailable},
		{"not authorized", "Error executing command as another user: Not authorized", 127, nil, ErrOperatorFailed},
		{"missing pkexec", "", -1, exec.ErrNotFound, ErrOperatorUnavailable},
		{"broken process", "", -1, errors.New("broken pipe"), ErrOperatorFailed},
	}
	for _, tc := range cases {
		err := classifyPkexecFailure(ctx, []byte(tc.stderr), tc.exitCode, tc.runErr)
		if tc.want == nil {
			if err != nil {
				t.Errorf("%s: %v, want success", tc.name, err)
			}
			continue
		}
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestNilOperatorVerifierFuncRefuses(t *testing.T) {
	var verifier OperatorVerifierFunc
	err := verifier.Verify(context.Background(), OperatorRequest{Action: OperatorAdd, Ref: testOperatorRef()})
	if !errors.Is(err, ErrOperatorUnavailable) {
		t.Errorf("nil verifier = %v, want ErrOperatorUnavailable", err)
	}
}
