package vault

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// secretToolBackend stores items in the freedesktop Secret Service through
// `secret-tool`. Items are keyed by the attribute mssh_account=<account>
// and labelled mssh:<account>.
type secretToolBackend struct {
	service string
	run     runner
}

const (
	secretToolAttribute = "mssh_account"
	// secretToolExitNotFound is the exit status of secret-tool both when
	// lookup finds no item (it prints nothing) and when an operation fails
	// (it prints "<program>: <message>" to stderr). stderr tells them
	// apart; see classifySecretToolFailure.
	secretToolExitNotFound = 1
)

func (b *secretToolBackend) Available() bool {
	_, err := exec.LookPath("secret-tool")
	return err == nil
}

func (b *secretToolBackend) Put(ctx context.Context, account string, payload []byte) error {
	_, stderr, code, err := b.run(ctx, payload, "secret-tool", "store", "--label=mssh:"+account, secretToolAttribute, account)
	if code == secretToolExitNotFound {
		// store never means "not found": a dismissed or locked prompt is
		// reported as such instead.
		return classifySecretToolFailure(stderr)
	}
	return checkRun("secret-tool store", code, err, stderr)
}

func (b *secretToolBackend) Get(ctx context.Context, account string) ([]byte, error) {
	out, stderr, code, err := b.run(ctx, nil, "secret-tool", "lookup", secretToolAttribute, account)
	if code == secretToolExitNotFound {
		return nil, classifySecretToolFailure(stderr)
	}
	if err := checkRun("secret-tool lookup", code, err, stderr); err != nil {
		return nil, err
	}
	return bytes.TrimRight(out, "\r\n"), nil
}

func (b *secretToolBackend) Delete(ctx context.Context, account string) error {
	_, stderr, code, err := b.run(ctx, nil, "secret-tool", "clear", secretToolAttribute, account)
	if code == secretToolExitNotFound {
		return classifySecretToolFailure(stderr)
	}
	// secret-password-clearv_sync reports success even when no item
	// matched, so a missing entry may surface as a successful clear here
	// instead of ErrNotFound. Deleting is idempotent, so that is harmless;
	// not verified against a running Secret Service.
	return checkRun("secret-tool clear", code, err, stderr)
}

// classifySecretToolFailure turns the stderr of a secret-tool exit 1 into
// an error. secret-tool prints "<program>: <message>" for every failure
// except a lookup that finds no item, which exits 1 silently. The
// messages come from libsecret and the Secret Service daemon and are not
// localised, so a small set of substrings decides between a locked or
// dismissed prompt (ErrLocked), a missing or unreachable daemon
// (ErrBackendUnavailable) and an unknown failure that keeps the
// tool's message. ErrNotFound is returned only for the silent case.
func classifySecretToolFailure(stderr []byte) error {
	msg := strings.ToLower(toolMessage(stderr))
	if msg == "" {
		return ErrNotFound
	}
	switch {
	case containsAny(msg, "dismiss", "cancel", "locked", "timed out", "timeout"):
		return ErrLocked
	case containsAny(msg, "org.freedesktop.secrets", "not provided by", "dbus", "d-bus", "autolaunch", "connect", "spawn"):
		return ErrBackendUnavailable
	}
	return fmt.Errorf("vault: secret-tool: %s", toolMessage(stderr))
}

// containsAny reports whether s contains any of the substrings.
func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// list is unsupported: secret-tool has no enumeration command. The Secret
// Service D-Bus API could be used instead; that is out of scope for the POC.
func (b *secretToolBackend) List(context.Context) ([]string, error) {
	return nil, fmt.Errorf("%w: secret-tool cannot enumerate items", ErrUnsupportedList)
}
