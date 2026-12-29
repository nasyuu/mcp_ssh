package vault

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"unicode"
)

func TestCoverageSecurityBackendFailureBranches(t *testing.T) {
	ctx := context.Background()
	runErr := errors.New("runner-boom")
	// A control character in a token is refused before running the tool.
	b := &securityBackend{service: "svc", run: func(context.Context, []byte, string, ...string) ([]byte, []byte, int, error) {
		t.Fatal("run must not be called for an invalid command")
		return nil, nil, 0, nil
	}}
	if err := b.Put(ctx, "bad\x00account", []byte("secret")); err == nil || !strings.Contains(err.Error(), "control characters") {
		t.Fatalf("Put with control account = %v", err)
	}

	// Get: non-zero exit with stderr detail.
	bGet := &securityBackend{service: "svc", run: func(context.Context, []byte, string, ...string) ([]byte, []byte, int, error) {
		return nil, []byte("the specified item could not be found\n"), 36, nil
	}}
	if _, err := bGet.Get(ctx, "acct"); err == nil || !strings.Contains(err.Error(), "failed with exit code 36: the specified item could not be found") {
		t.Fatalf("Get failure = %v", err)
	}

	// Delete: non-zero exit without stderr detail.
	bDel := &securityBackend{service: "svc", run: func(context.Context, []byte, string, ...string) ([]byte, []byte, int, error) {
		return nil, nil, 7, nil
	}}
	if err := bDel.Delete(ctx, "acct"); err == nil || !strings.Contains(err.Error(), "failed with exit code 7") {
		t.Fatalf("Delete failure = %v", err)
	}

	// List: non-zero exit reports the tool failure.
	bList := &securityBackend{service: "svc", run: func(context.Context, []byte, string, ...string) ([]byte, []byte, int, error) {
		return nil, []byte("dump failed"), 1, nil
	}}
	if _, err := bList.List(ctx); err == nil || !strings.Contains(err.Error(), "security dump-keychain failed with exit code 1") {
		t.Fatalf("List failure = %v", err)
	}

	// checkRun with a non-zero code and a runner error prefers the code.
	if err := checkRun("tool", 3, runErr, nil); err == nil || !strings.Contains(err.Error(), "failed with exit code 3") {
		t.Fatalf("checkRun code+err = %v", err)
	}
	// checkRun with code zero and a runner error keeps the runner cause.
	if err := checkRun("tool", 0, runErr, nil); !errors.Is(err, runErr) {
		t.Fatalf("checkRun runner error = %v", err)
	}
}

func TestCoverageToolMessageAndSecurityParsing(t *testing.T) {
	// Long first line with a control character: truncated and stripped.
	msg := toolMessage([]byte("\x07" + strings.Repeat("a", maxToolMessage+100) + "\nsecond line"))
	if len(msg) > maxToolMessage {
		t.Fatalf("toolMessage length = %d, want <= %d", len(msg), maxToolMessage)
	}
	if strings.IndexFunc(msg, unicode.IsControl) >= 0 {
		t.Fatalf("toolMessage kept control characters: %q", msg)
	}

	if _, err := splitSecurityCommand([]byte("add-generic-password\nsecond command\n")); err == nil || !strings.Contains(err.Error(), "single line") {
		t.Fatalf("splitSecurityCommand multi-line = %v", err)
	}
	if _, err := splitSecurityCommand([]byte(`add-generic-password -s "unterminated`)); err == nil || !strings.Contains(err.Error(), "unterminated") {
		t.Fatalf("splitSecurityCommand unterminated = %v", err)
	}
	if _, err := splitSecurityCommand([]byte("bare token\tand-tab\n")); err != nil {
		t.Fatalf("splitSecurityCommand bare tokens = %v", err)
	}

	if _, ok := dumpAttribute(`"acct"`); ok {
		t.Fatal("dumpAttribute accepted a line without <blob>=")
	}
	if _, ok := dumpAttribute(`"acct"<blob>=unquoted`); ok {
		t.Fatal("dumpAttribute accepted an unquoted value")
	}
	if _, ok := dumpAttribute(`"acct"<blob>=`); ok {
		t.Fatal("dumpAttribute accepted an empty value")
	}
	if got, ok := dumpAttribute(`"acct"<blob>="a\"b\\c"`); !ok || got != `a"b\c` {
		t.Fatalf("dumpAttribute escaped = %q, %v", got, ok)
	}
	if got, ok := dumpAttribute(`"acct"<blob>="trailing\"`); !ok || got != `trailing\` {
		// A trailing backslash directly before the closing quote is kept
		// literally because there is no following character to escape.
		t.Fatalf("dumpAttribute trailing backslash = %q, %v", got, ok)
	}
}

func TestCoverageSecretToolAvailable(t *testing.T) {
	want := false
	if _, err := exec.LookPath("secret-tool"); err == nil {
		want = true
	}
	if got := (&secretToolBackend{}).Available(); got != want {
		t.Fatalf("secretToolBackend.Available() = %v, want %v", got, want)
	}
}

func TestCoverageOperatorFuncAndClassification(t *testing.T) {
	ctx := context.Background()
	called := false
	ok := OperatorVerifierFunc(func(_ context.Context, req OperatorRequest) error {
		called = true
		if req.Action != OperatorAdd {
			t.Fatalf("action = %q", req.Action)
		}
		return nil
	})
	if err := ok.Verify(ctx, OperatorRequest{Action: OperatorAdd, Ref: testOperatorRef()}); err != nil || !called {
		t.Fatalf("OperatorVerifierFunc success = %v, called=%v", err, called)
	}
	refused := OperatorVerifierFunc(func(context.Context, OperatorRequest) error { return ErrOperatorCancelled })
	if err := refused.Verify(ctx, OperatorRequest{Action: OperatorRemove, Ref: testOperatorRef()}); !errors.Is(err, ErrOperatorCancelled) {
		t.Fatalf("OperatorVerifierFunc refusal = %v", err)
	}

	// A run error that is context cancellation or deadline is returned as-is.
	if err := operatorFailure(ctx, nil, -1, context.Canceled, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("operatorFailure run canceled = %v", err)
	}
	if err := operatorFailure(ctx, nil, -1, context.DeadlineExceeded, nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("operatorFailure run deadline = %v", err)
	}
	// Non-zero exit without any stderr message still names the status.
	if err := operatorFailure(ctx, nil, 42, nil, nil, nil); !errors.Is(err, ErrOperatorFailed) || !strings.Contains(err.Error(), "exited with status 42") {
		t.Fatalf("operatorFailure empty stderr = %v", err)
	}
	// Cancelled marker is classified before the generic failure.
	if err := operatorFailure(ctx, []byte("Request dismissed"), 127, nil, []string{"Request dismissed"}, nil); !errors.Is(err, ErrOperatorCancelled) {
		t.Fatalf("operatorFailure cancelled marker = %v", err)
	}
	// classifier checks the context first.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := classifyPkexecFailure(canceled, nil, 0, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("classifyPkexecFailure canceled ctx = %v", err)
	}
}

func TestCoverageVaultOpenAndAccountParsing(t *testing.T) {
	ctx := context.Background()
	if _, err := refFromAccount("name|not-a-kind|h.example.com|ops|ssh"); !errors.Is(err, ErrInvalidRef) {
		t.Fatalf("refFromAccount invalid kind = %v, want ErrInvalidRef", err)
	}
	if _, err := refFromAccount("too|few|fields"); err == nil {
		t.Fatal("refFromAccount accepted a malformed account")
	}
	r := ref("decode", KindPassword, "h.example.com", "ops", "ssh")
	if got, err := refFromAccount(accountFor(r)); err != nil || got != r {
		t.Fatalf("refFromAccount round trip = %v, %v", got, err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	dir := t.TempDir()
	if _, err := Open(canceled, dir, BackendFile); !errors.Is(err, context.Canceled) {
		t.Fatalf("Open canceled = %v", err)
	}
	if _, err := Open(ctx, dir, Backend("bogus")); !errors.Is(err, ErrInvalidBackend) {
		t.Fatalf("Open unknown backend = %v", err)
	}
	if _, err := openAuto(ctx, "", false); err == nil || !strings.Contains(err.Error(), "data directory") {
		t.Fatalf("openAuto empty dir = %v", err)
	}
	// An empty backend defaults to auto; a canceled context still refuses
	// before any backend is constructed, so no real keychain is touched.
	if _, err := Open(canceled, dir, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("Open empty backend canceled = %v", err)
	}
	// Service validation covers the length and control-character rules.
	if err := validateService(strings.Repeat("s", maxFieldLen+1)); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("validateService too long = %v", err)
	}
	if err := validateService("svc\x00name"); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("validateService control char = %v", err)
	}
	if err := validateService(""); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("validateService empty = %v", err)
	}
	if err := validateService("svc/name"); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("validateService separator = %v", err)
	}
	if err := validateService("mssh"); err != nil {
		t.Fatalf("validateService valid = %v", err)
	}
	// Auto without a system keychain falls back to a file store.
	st, err := openAuto(ctx, dir, false)
	if err != nil {
		t.Fatalf("openAuto file fallback: %v", err)
	}
	if _, ok := st.(*FileStore); !ok {
		t.Fatalf("openAuto returned %T, want *FileStore", st)
	}
}
