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
	"unicode"
)

// exitNotFound is the exit code of `security` when an item is missing.
const securityExitNotFound = 44

// execRunner runs a platform tool with stdin and captures both output
// streams. A context that ends while the tool runs kills the tool; the
// call then fails with the context error so callers can tell a
// cancellation from a crash.
func execRunner(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, []byte, int, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if len(stdin) > 0 {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, nil, -1, fmt.Errorf("vault: run %s: %w", name, ctxErr)
	}
	if err == nil {
		return out.Bytes(), errb.Bytes(), 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return out.Bytes(), errb.Bytes(), exitErr.ExitCode(), nil
	}
	return nil, nil, -1, fmt.Errorf("vault: run %s: %w (%s)", name, err, strings.TrimSpace(errb.String()))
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
	cmd, err := securityAddCommand(b.service, account, payload)
	if err != nil {
		return fmt.Errorf("vault: security add-generic-password: %w", err)
	}
	defer Wipe(cmd)
	// The payload never goes on argv, which every process on the machine
	// can read through ps: `security -i` reads the command from stdin
	// instead. Remaining exposure: the base64 payload passes through the
	// stdin pipe and the memory of the security process, which is the same
	// trust level as the keychain itself.
	_, stderr, code, err := b.run(ctx, cmd, "security", "-i")
	return checkRun("security add-generic-password", code, err, stderr)
}

func (b *securityBackend) get(ctx context.Context, account string) ([]byte, error) {
	out, stderr, code, err := b.run(ctx, nil, "security", "find-generic-password", "-s", b.service, "-a", account, "-w")
	if code == securityExitNotFound {
		return nil, ErrNotFound
	}
	if err := checkRun("security find-generic-password", code, err, stderr); err != nil {
		return nil, err
	}
	return bytes.TrimRight(out, "\r\n"), nil
}

func (b *securityBackend) delete(ctx context.Context, account string) error {
	_, stderr, code, err := b.run(ctx, nil, "security", "delete-generic-password", "-s", b.service, "-a", account)
	if code == securityExitNotFound {
		return ErrNotFound
	}
	return checkRun("security delete-generic-password", code, err, stderr)
}

// list parses `security dump-keychain -a` output for accounts of this
// service. The dump needs no user interaction when -a (no secrets) is used.
func (b *securityBackend) list(ctx context.Context) ([]string, error) {
	out, stderr, code, err := b.run(ctx, nil, "security", "dump-keychain", "-a")
	if err := checkRun("security dump-keychain", code, err, stderr); err != nil {
		return nil, err
	}
	return parseKeychainDump(bytes.NewReader(out), b.service)
}

// checkRun turns the outcome of a platform tool into an error. A non-zero
// exit code is checked first because fakes report the code together with
// the tool's stderr. The first line of stderr is quoted so the failure can
// be diagnosed from the error alone.
func checkRun(what string, code int, err error, stderr []byte) error {
	if code != 0 {
		if detail := toolMessage(stderr); detail != "" {
			return fmt.Errorf("%s failed with exit code %d: %s", what, code, detail)
		}
		return fmt.Errorf("%s failed with exit code %d", what, code)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// toolMessage returns the first line of a tool's stderr, trimmed and
// bounded, or "" when the tool said nothing.
func toolMessage(stderr []byte) string {
	line, _, _ := bytes.Cut(stderr, []byte("\n"))
	line = bytes.TrimSpace(line)
	if len(line) > maxToolMessage {
		line = line[:maxToolMessage]
	}
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, string(line)))
}

// maxToolMessage bounds the stderr excerpt quoted in an error.
const maxToolMessage = 200

// securityAddCommand builds the line securityBackend.put writes to the
// stdin of `security -i`. Every value is a double-quoted token with `\`
// and `"` escaped, which is how security -i reads a token, so spaces,
// quotes and shell metacharacters in an account arrive unchanged. A
// control character would end the line and run a second command, so it is
// refused (validateRef already rejects such refs). The result holds the
// encoded secret and must be wiped by the caller.
func securityAddCommand(service, account string, payload []byte) ([]byte, error) {
	cmd := make([]byte, 0, 64+len(service)+len(account)+len(payload))
	cmd = append(cmd, "add-generic-password -U"...)
	for _, token := range []struct {
		flag  string
		value []byte
	}{{"-s", []byte(service)}, {"-a", []byte(account)}, {"-w", payload}} {
		if bytes.IndexFunc(token.value, unicode.IsControl) >= 0 {
			return nil, fmt.Errorf("vault: security %s value must not contain control characters", token.flag)
		}
		cmd = append(cmd, ' ')
		cmd = append(cmd, token.flag...)
		cmd = append(cmd, ` "`...)
		for _, c := range token.value {
			if c == '\\' || c == '"' {
				cmd = append(cmd, '\\')
			}
			cmd = append(cmd, c)
		}
		cmd = append(cmd, '"')
	}
	return append(cmd, '\n'), nil
}

// splitSecurityCommand splits one line written by securityAddCommand into
// its tokens: whitespace separates bare tokens, a double-quoted token
// keeps whitespace and reads backslash escapes. An unterminated quote or a
// second line is an error.
func splitSecurityCommand(line []byte) ([]string, error) {
	if i := bytes.IndexByte(line, '\n'); i >= 0 && i < len(line)-1 {
		return nil, errors.New("security command must be a single line")
	}
	line = bytes.TrimSuffix(line, []byte("\n"))
	var tokens []string
	var cur strings.Builder
	started, quoted := false, false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case !quoted && (c == ' ' || c == '\t'):
			if started {
				tokens = append(tokens, cur.String())
				cur.Reset()
				started = false
			}
		case c == '"':
			started, quoted = true, !quoted
		case c == '\\' && quoted && i+1 < len(line):
			i++
			cur.WriteByte(line[i])
			started = true
		default:
			cur.WriteByte(c)
			started = true
		}
	}
	if quoted {
		return nil, errors.New("unterminated quoted token in security command")
	}
	if started {
		tokens = append(tokens, cur.String())
	}
	return tokens, nil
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
