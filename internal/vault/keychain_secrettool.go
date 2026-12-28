package vault

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
)

// secretToolBackend stores items in the freedesktop Secret Service through
// `secret-tool`. Items are keyed by the attribute mssh_account=<account>
// and labelled mssh:<account>.
type secretToolBackend struct {
	service string
	run     runner
}

const (
	secretToolAttribute    = "mssh_account"
	secretToolExitNotFound = 1 // secret-tool exits 1 when no item matches
)

func (b *secretToolBackend) available() bool {
	_, err := exec.LookPath("secret-tool")
	return err == nil
}

func (b *secretToolBackend) put(ctx context.Context, account string, payload []byte) error {
	_, code, err := b.run(ctx, payload, "secret-tool", "store", "--label=mssh:"+account, secretToolAttribute, account)
	return checkRun("secret-tool store", code, err)
}

func (b *secretToolBackend) get(ctx context.Context, account string) ([]byte, error) {
	out, code, err := b.run(ctx, nil, "secret-tool", "lookup", secretToolAttribute, account)
	if code == secretToolExitNotFound {
		return nil, ErrNotFound
	}
	if err := checkRun("secret-tool lookup", code, err); err != nil {
		return nil, err
	}
	return bytes.TrimRight(out, "\r\n"), nil
}

func (b *secretToolBackend) delete(ctx context.Context, account string) error {
	_, code, err := b.run(ctx, nil, "secret-tool", "clear", secretToolAttribute, account)
	if code == secretToolExitNotFound {
		return ErrNotFound
	}
	return checkRun("secret-tool clear", code, err)
}

// list is unsupported: secret-tool has no enumeration command. The Secret
// Service D-Bus API could be used instead; that is out of scope for the POC.
func (b *secretToolBackend) list(context.Context) ([]string, error) {
	return nil, fmt.Errorf("%w: secret-tool cannot enumerate items", ErrUnsupportedList)
}
