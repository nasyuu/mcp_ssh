package vault

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
)

// exitNotFound is the exit code of `security` when an item is missing.
const securityExitNotFound = 44

// execRunner runs a platform tool with stdin and captures stdout.
func execRunner(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if len(stdin) > 0 {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if err == nil {
		return out.Bytes(), 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return out.Bytes(), exitErr.ExitCode(), nil
	}
	return nil, -1, fmt.Errorf("vault: run %s: %w (%s)", name, err, strings.TrimSpace(errb.String()))
}

// securityBackend stores items as generic passwords through the macOS
// `security` tool. Each item is identified by the service name and an account
// of the form name|kind|target|user|stage.
type securityBackend struct {
	service string
	run     runner
}

func (b *securityBackend) available() bool {
	_, err := exec.LookPath("security")
	return err == nil
}

func (b *securityBackend) put(ctx context.Context, account string, payload []byte) error {
	_, code, err := b.run(ctx, nil, "security", "add-generic-password", "-U", "-s", b.service, "-a", account, "-w", string(payload))
	return checkRun("security add-generic-password", code, err)
}

func (b *securityBackend) get(ctx context.Context, account string) ([]byte, error) {
	out, code, err := b.run(ctx, nil, "security", "find-generic-password", "-s", b.service, "-a", account, "-w")
	if code == securityExitNotFound {
		return nil, ErrNotFound
	}
	if err := checkRun("security find-generic-password", code, err); err != nil {
		return nil, err
	}
	return bytes.TrimRight(out, "\r\n"), nil
}

func (b *securityBackend) delete(ctx context.Context, account string) error {
	_, code, err := b.run(ctx, nil, "security", "delete-generic-password", "-s", b.service, "-a", account)
	if code == securityExitNotFound {
		return ErrNotFound
	}
	return checkRun("security delete-generic-password", code, err)
}

// list parses `security dump-keychain -a` output for accounts of this
// service. The dump needs no user interaction when -a (no secrets) is used.
func (b *securityBackend) list(ctx context.Context) ([]string, error) {
	out, code, err := b.run(ctx, nil, "security", "dump-keychain", "-a")
	if err := checkRun("security dump-keychain", code, err); err != nil {
		return nil, err
	}
	return parseKeychainDump(bytes.NewReader(out), b.service)
}

// checkRun turns the outcome of a platform tool into an error. A non-zero
// exit code is checked first because fakes report the code together with
// the tool's stderr.
func checkRun(what string, code int, err error) error {
	if code != 0 {
		return fmt.Errorf("%s failed with exit code %d", what, code)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// parseKeychainDump extracts the accounts of every generic-password item
// whose svce attribute equals service from `security dump-keychain` output.
// Malformed items are skipped; enumeration must not fail because of an
// unrelated entry.
func parseKeychainDump(r io.Reader, service string) ([]string, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var (
		accounts []string
		acct     string
		svce     string
	)
	flush := func() {
		// Only accounts this package produced are returned; anything else
		// stored under the same service name is ignored.
		if acct != "" && svce == service {
			if _, err := refFromAccount(acct); err == nil {
				accounts = append(accounts, acct)
			}
		}
		acct, svce = "", ""
	}
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "keychain:"), strings.HasPrefix(line, "class:"):
			flush()
		case strings.HasPrefix(line, `"acct"`):
			if v, ok := dumpAttribute(line); ok {
				acct = v
			}
		case strings.HasPrefix(line, `"svce"`):
			if v, ok := dumpAttribute(line); ok {
				svce = v
			}
		}
	}
	flush()
	return accounts, sc.Err()
}

// dumpAttribute reads the value of an attribute line such as
//
//	"acct"<blob>="db|password|h.example.com|bob|ssh"
//
// which the tool writes with backslash escapes for `"` and `\`.
func dumpAttribute(line string) (string, bool) {
	const marker = `<blob>=`
	i := strings.Index(line, marker)
	if i < 0 {
		return "", false
	}
	v := line[i+len(marker):]
	if len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' {
		return "", false
	}
	var b strings.Builder
	for i := 1; i < len(v)-1; i++ {
		if v[i] == '\\' && i+1 < len(v)-1 {
			i++
		}
		b.WriteByte(v[i])
	}
	return b.String(), true
}
