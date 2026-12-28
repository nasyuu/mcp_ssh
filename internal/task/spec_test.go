package task

import (
	"errors"
	"strings"
	"testing"
	"time"

	"mssh/internal/errcode"
)

func TestSpecValidateRejectsInvalid(t *testing.T) {
	tests := []struct {
		name string
		spec Spec
	}{
		{"empty", Spec{}},
		{"unknown backend", Spec{Backend: "carrier-pigeon", Command: "ls"}},
		{"unknown kind", Spec{Kind: "lambda", Command: "ls"}},
		{"shell kind without command", Spec{Kind: "shell"}},
		{"program kind without argv", Spec{Kind: "program"}},
		{"program kind with empty argv0", Spec{Kind: "program", Argv: []string{""}}},
		{"transfer without target", Spec{Backend: BackendTransfer}},
		{"negative timeout", Spec{Command: "ls", Timeout: -time.Second}},
		{"env without separator", Spec{Command: "ls", Env: []string{"HOME"}}},
		{"env with empty key", Spec{Command: "ls", Env: []string{"=x"}}},
		{"env with NUL", Spec{Command: "ls", Env: []string{"A=x\x00y"}}},
		{"command with NUL", Spec{Command: "ls\x00"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.spec.Validate()
			if !errors.Is(err, ErrInvalidSpec) {
				t.Fatalf("Validate() = %v, want ErrInvalidSpec", err)
			}
			if errcode.Code(err) != "INVALID_ARGUMENT" {
				t.Errorf("code = %q, want INVALID_ARGUMENT", errcode.Code(err))
			}
		})
	}
}

func TestSpecValidateAcceptsAndFillsDefaults(t *testing.T) {
	spec := Spec{Command: "ls -l", Argv: nil, Env: []string{"B=2", "A=1"}}
	if err := spec.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
	norm := spec.Normalized()
	if norm.Kind != "shell" {
		t.Errorf("Kind = %q, want shell (inferred)", norm.Kind)
	}
	if norm.Backend != BackendExec {
		t.Errorf("Backend = %q, want exec (default)", norm.Backend)
	}
	// Validate is pure: the receiver keeps its zero Kind.
	if spec.Kind != "" {
		t.Errorf("Validate mutated the receiver: Kind = %q", spec.Kind)
	}
	got := spec.Canonical()
	if strings.Contains(got, "null") {
		t.Errorf("Canonical() = %s, want no null for nil slices", got)
	}
	if !strings.Contains(got, `["A=1","B=2"]`) {
		t.Errorf("Canonical() = %s, want sorted env", got)
	}

	prog := Spec{Argv: []string{"sh", "-c", "true"}, Backend: BackendShell, Session: "s-1"}
	if err := prog.Validate(); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
	if prog.Normalized().Kind != "program" {
		t.Errorf("Kind = %q, want program (inferred)", prog.Normalized().Kind)
	}

	transfer := Spec{Backend: BackendTransfer, Kind: "upload", Target: "h1"}
	if err := transfer.Validate(); err != nil {
		t.Fatalf("transfer Validate() = %v", err)
	}
}

func TestSpecCanonicalIgnoresCosmeticDifferences(t *testing.T) {
	a := Spec{Command: "echo hi", Env: []string{"A=1", "B=2"}}
	b := Spec{Kind: "shell", Backend: BackendExec, Command: "echo hi", Env: []string{"B=2", "A=1"}}
	c := Spec{Command: "echo hi", Env: []string{"A=1", "B=3"}}
	if a.Canonical() != b.Canonical() {
		t.Errorf("canonically equal specs differ:\n%s\n%s", a.Canonical(), b.Canonical())
	}
	if a.Canonical() == c.Canonical() {
		t.Errorf("specs with different env canonicalised identically")
	}
	if !a.Equal(b) {
		t.Errorf("Equal() = false for equivalent specs")
	}
	if a.Equal(c) {
		t.Errorf("Equal() = true for different specs")
	}
	// Canonical never mutates the receiver's slices.
	if strings.Join(a.Env, ",") != "A=1,B=2" {
		t.Errorf("Canonical mutated Env: %v", a.Env)
	}
}

func TestStatusTerminal(t *testing.T) {
	terminal := []Status{StatusSucceeded, StatusFailed, StatusUnknown, StatusTimedOut, StatusCancelled, StatusDenied}
	for _, s := range terminal {
		if !s.Terminal() {
			t.Errorf("%s.Terminal() = false", s)
		}
	}
	live := []Status{StatusPending, StatusWaitingApproval, StatusQueued, StatusRunning, StatusWaitingInput, StatusWaitingHuman, StatusPaused}
	for _, s := range live {
		if s.Terminal() {
			t.Errorf("%s.Terminal() = true", s)
		}
	}
	if Status("bogus").Terminal() {
		t.Errorf("unknown status reported as terminal")
	}
}

func TestRemoteStateConstants(t *testing.T) {
	// RemoteUnknown is the documented initial value of Task.RemoteState.
	if RemoteUnknown != "unknown" {
		t.Errorf("RemoteUnknown = %q", RemoteUnknown)
	}
}
