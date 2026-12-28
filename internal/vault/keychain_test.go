package vault

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// runner is the process-execution hook the keychain backends use. Tests
// replace it with an in-memory fake so the real keychain is never touched.
type call struct {
	name  string
	args  []string
	stdin []byte
}

type fakeKeychain struct {
	mu      sync.Mutex
	items   map[string]string // service|account -> payload
	calls   []call
	dumpOut string
	service string // service the secret-tool fake files items under
}

func (f *fakeKeychain) run(_ context.Context, stdin []byte, name string, args ...string) ([]byte, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{name: name, args: args, stdin: bytes.Clone(stdin)})
	switch name {
	case "security":
		return f.security(args)
	case "secret-tool":
		return f.secretTool(args, stdin)
	}
	return nil, 127, fmt.Errorf("unexpected executable %q", name)
}

func (f *fakeKeychain) security(args []string) ([]byte, int, error) {
	flag := func(name string) (string, bool) {
		for i, a := range args {
			if a == name && i+1 < len(args) {
				return args[i+1], true
			}
		}
		return "", false
	}
	svc, _ := flag("-s")
	acct, _ := flag("-a")
	key := svc + "|" + acct
	switch args[0] {
	case "add-generic-password":
		secret, ok := flag("-w")
		if !ok {
			return nil, 45, fmt.Errorf("missing -w")
		}
		f.items[key] = secret
		return nil, 0, nil
	case "find-generic-password":
		payload, ok := f.items[key]
		if !ok {
			return nil, 44, errors.New("the specified item could not be found in the keychain")
		}
		return []byte(payload + "\n"), 0, nil
	case "delete-generic-password":
		if _, ok := f.items[key]; !ok {
			return nil, 44, errors.New("the specified item could not be found in the keychain")
		}
		delete(f.items, key)
		return nil, 0, nil
	case "dump-keychain":
		if f.dumpOut != "" {
			return []byte(f.dumpOut), 0, nil
		}
		return []byte(f.dump()), 0, nil
	}
	return nil, 1, fmt.Errorf("unexpected security subcommand %v", args)
}

func (f *fakeKeychain) secretTool(args []string, stdin []byte) ([]byte, int, error) {
	// store --label=<label> mssh_account <account>  (secret on stdin)
	// lookup mssh_account <account>
	// clear mssh_account <account>
	if len(args) < 3 || args[len(args)-2] != "mssh_account" {
		return nil, 2, fmt.Errorf("usage error")
	}
	acct := args[len(args)-1]
	key := f.service + "|" + acct
	switch args[0] {
	case "store":
		f.items[key] = string(stdin)
		return nil, 0, nil
	case "lookup":
		payload, ok := f.items[key]
		if !ok {
			return nil, 1, nil
		}
		return []byte(payload + "\n"), 0, nil
	case "clear":
		if _, ok := f.items[key]; !ok {
			return nil, 1, nil
		}
		delete(f.items, key)
		return nil, 0, nil
	}
	return nil, 2, fmt.Errorf("unexpected secret-tool subcommand %v", args)
}

// dump renders the stored items in `security dump-keychain` format, with
// quotes escaped the way the tool does. Items of other services are kept so
// the parser must filter by svce.
func (f *fakeKeychain) dump() string {
	var b strings.Builder
	for key := range f.items {
		service, account, _ := strings.Cut(key, "|")
		b.WriteString("keychain: \"/Users/u/Library/Keychains/login.keychain-db\"\nversion: 512\nclass: \"genp\"\nattributes:\n")
		fmt.Fprintf(&b, "    \"acct\"<blob>=\"%s\"\n", strings.ReplaceAll(account, `"`, `\"`))
		fmt.Fprintf(&b, "    \"svce\"<blob>=\"%s\"\n", service)
	}
	return b.String()
}

func (f *fakeKeychain) has(callName string, args ...string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c.name != callName || len(c.args) != len(args) {
			continue
		}
		same := true
		for i := range args {
			if args[i] != "*" && args[i] != c.args[i] {
				same = false
			}
		}
		if same {
			return true
		}
	}
	return false
}

func newFakeSecurityBackend(service string, fake *fakeKeychain) *securityBackend {
	fake.service = service
	return &securityBackend{service: service, run: fake.run}
}

func newFakeSecretToolBackend(service string, fake *fakeKeychain) *secretToolBackend {
	fake.service = service
	return &secretToolBackend{service: service, run: fake.run}
}

// dumpTemplate mirrors `security dump-keychain` output: an item for the
// mssh service, the same account under another service (must be ignored), a
// mssh item whose account contains an escaped quote (must be unescaped) and
// a mssh item whose account is malformed (must be skipped).
const dumpTemplate = `keychain: "/Users/u/Library/Keychains/login.keychain-db"
version: 512
class: "genp"
attributes:
    0x00000007 <blob>="mssh"
    0x00000008 <blob>=<NULL>
    "acct"<blob>="%[1]s"
    "cdat"<timedate>=0x3230323631323238313132333034355A00
    "crtr"<uint32>=<NULL>
    "svce"<blob>="mssh"
    "type"<uint32>=<NULL>
keychain: "/Users/u/Library/Keychains/login.keychain-db"
version: 512
class: "genp"
attributes:
    0x00000007 <blob>="other"
    "acct"<blob>="%[1]s"
    "svce"<blob>="other-service"
keychain: "/Users/u/Library/Keychains/login.keychain-db"
version: 512
class: "genp"
attributes:
    "acct"<blob>="%[2]s"
    "svce"<blob>="mssh"
keychain: "/Users/u/Library/Keychains/login.keychain-db"
version: 512
class: "genp"
attributes:
    "acct"<blob>="not|a|ref"
    "svce"<blob>="mssh"
`

func TestPOC10_AccountEncoding(t *testing.T) {
	r := ref("prod-db", KindPassword, "db.example.com", "deploy", "ssh")
	if got, want := accountFor(r), "prod-db|password|db.example.com|deploy|ssh"; got != want {
		t.Errorf("accountFor = %q, want %q", got, want)
	}
	// The fields of an account must round-trip into the Ref it was built from.
	back, err := refFromAccount(accountFor(r))
	if err != nil {
		t.Fatalf("refFromAccount: %v", err)
	}
	if back != r {
		t.Errorf("round trip = %+v, want %+v", back, r)
	}
	if _, err := refFromAccount("only|three|fields"); err == nil {
		t.Error("refFromAccount must reject malformed accounts")
	}
}

func TestPOC10_Keychain_SecurityBackendRoundTrip(t *testing.T) {
	fake := &fakeKeychain{items: map[string]string{}}
	s, err := newKeychainStore("mssh", newFakeSecurityBackend("mssh", fake))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if s.Locked() {
		t.Error("keychain store is never locked")
	}
	if err := s.Lock(); err != nil {
		t.Errorf("Lock must be a no-op: %v", err)
	}
	if err := s.Unlock(ctx, []byte("anything")); err != nil {
		t.Errorf("Unlock accepts any passphrase: %v", err)
	}
	r := ref("db", KindPassword, "h.example.com", "bob", "ssh")
	if err := s.Put(ctx, r, []byte(sentinel)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if !fake.has("security", "add-generic-password", "-U", "-s", "mssh", "-a", "db|password|h.example.com|bob|ssh", "-w", "*") {
		t.Errorf("unexpected security argv: %+v", fake.calls)
	}
	for _, c := range fake.calls {
		if bytes.Contains(c.stdin, []byte(sentinel)) || hasArg(c.args, sentinel) {
			t.Errorf("the raw secret must not be passed to the security tool: %+v", c)
		}
	}
	got, err := s.Get(ctx, r)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(got) != sentinel {
		t.Fatalf("Get = %q", got)
	}
	list, err := s.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != 1 || list[0].Ref != r || list[0].Length != len(sentinel) {
		t.Fatalf("List = %+v", list)
	}
	if err := s.Delete(ctx, r); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Get(ctx, r); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
	}
	if err := s.Delete(ctx, r); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Delete = %v, want ErrNotFound", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := s.Get(ctx, r); !errors.Is(err, ErrClosed) {
		t.Fatalf("Get after Close = %v, want ErrClosed", err)
	}
}

func hasArg(args []string, needle string) bool {
	for _, a := range args {
		if a == needle {
			return true
		}
	}
	return false
}

func TestPOC10_Keychain_SecretToolBackendRoundTrip(t *testing.T) {
	fake := &fakeKeychain{items: map[string]string{}}
	s, err := newKeychainStore("mssh", newFakeSecretToolBackend("mssh", fake))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r := ref("db", KindToken, "h.example.com", "bob", "ssh")
	if err := s.Put(ctx, r, []byte(sentinel)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if !fake.has("secret-tool", "store", "--label=mssh:db|token|h.example.com|bob|ssh", "mssh_account", "db|token|h.example.com|bob|ssh") {
		t.Errorf("unexpected secret-tool argv: %+v", fake.calls)
	}
	wantStdin := base64.StdEncoding.EncodeToString([]byte(sentinel))
	if len(fake.calls) != 1 || string(fake.calls[0].stdin) != wantStdin {
		t.Errorf("secret-tool must receive the base64 payload on stdin: %q", fake.calls[0].stdin)
	}
	got, err := s.Get(ctx, r)
	if err != nil || string(got) != sentinel {
		t.Fatalf("Get = %q, %v", got, err)
	}
	if _, err := s.List(ctx); err == nil {
		t.Error("secret-tool cannot enumerate items; List must report that")
	}
	if err := s.Delete(ctx, r); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Get(ctx, r); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPOC10_Keychain_ErrUnbound(t *testing.T) {
	fake := &fakeKeychain{items: map[string]string{}}
	s, err := newKeychainStore("mssh", newFakeSecurityBackend("mssh", fake))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	stored := ref("db", KindPassword, "h.example.com", "bob", "ssh")
	if err := s.Put(ctx, stored, []byte(sentinel)); err != nil {
		t.Fatal(err)
	}
	fake.dumpOut = fmt.Sprintf(dumpTemplate, accountFor(stored), accountFor(stored))
	for name, r := range map[string]Ref{
		"target": ref("db", KindPassword, "staging.example.com", "bob", "ssh"),
		"user":   ref("db", KindPassword, "h.example.com", "root", "ssh"),
		"stage":  ref("db", KindPassword, "h.example.com", "bob", "sudo"),
	} {
		if _, err := s.Get(ctx, r); !errors.Is(err, ErrUnbound) {
			t.Errorf("Get with %s mismatch = %v, want ErrUnbound", name, err)
		} else if strings.Contains(err.Error(), sentinel) {
			t.Errorf("ErrUnbound message leaks the secret: %q", err)
		}
	}
	if _, err := s.Get(ctx, ref("other", KindPassword, "h.example.com", "bob", "ssh")); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get with another name = %v, want ErrNotFound", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPOC10_Keychain_ParseDump(t *testing.T) {
	quoted := `weird\"quote|password|h|u|ssh`
	dump := fmt.Sprintf(dumpTemplate, "db|password|h.example.com|bob|ssh", quoted)
	got, err := parseKeychainDump(strings.NewReader(dump), "mssh")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"db|password|h.example.com|bob|ssh", `weird"quote|password|h|u|ssh`}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("parseKeychainDump = %q, want %q", got, want)
	}
	for _, acct := range got {
		r, err := refFromAccount(acct)
		if err != nil {
			t.Errorf("refFromAccount(%q): %v", acct, err)
		} else if r.Kind == "" || r.Name == "" {
			t.Errorf("bad ref from %q: %+v", acct, r)
		}
	}
}

func TestPOC10_Keychain_NoSecretInLogsOrFormatting(t *testing.T) {
	fake := &fakeKeychain{items: map[string]string{}}
	h := &captureHandler{}
	s, err := newKeychainStore("mssh", newFakeSecurityBackend("mssh", fake), WithKeychainLogger(slog.New(h)))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r := ref("db", KindPassword, "h.example.com", "bob", "ssh")
	if err := s.Put(ctx, r, []byte(sentinel)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := s.List(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, ref("db", KindPassword, "x", "bob", "ssh")); err == nil {
		t.Fatal("expected ErrUnbound")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if len(h.records) == 0 {
		t.Error("expected keychain operations to be logged")
	}
	if where := h.leak(sentinel); where != "" {
		t.Errorf("log output contains the secret (%s)", where)
	}
	for _, repr := range []string{fmt.Sprintf("%v", s), fmt.Sprintf("%v", *s), fmt.Sprintf("%+v", s), fmt.Sprintf("%#v", s)} {
		if strings.Contains(repr, sentinel) {
			t.Errorf("formatting the keychain store leaks a secret: %q", repr)
		}
	}
}

func TestPOC10_Keychain_InvalidRefsRejected(t *testing.T) {
	fake := &fakeKeychain{items: map[string]string{}}
	s, err := newKeychainStore("mssh", newFakeSecurityBackend("mssh", fake))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.Put(ctx, ref("a|b", KindPassword, "h", "u", "ssh"), []byte(sentinel)); !errors.Is(err, ErrInvalidRef) {
		t.Errorf("Put with pipe in name = %v, want ErrInvalidRef", err)
	}
	if err := s.Put(ctx, ref("ok", KindPassword, "h", "u", "ssh"), []byte("")); !errors.Is(err, ErrEmptySecret) {
		t.Errorf("Put with empty secret = %v, want ErrEmptySecret", err)
	}
	if len(fake.calls) != 0 {
		t.Errorf("invalid calls must not reach the keychain: %+v", fake.calls)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPOC10_Keychain_OpenRejectsInvalidService(t *testing.T) {
	if _, err := OpenKeychainStore(""); err == nil {
		t.Error("empty service name must be rejected")
	}
	if _, err := OpenKeychainStore("a/b"); err == nil {
		t.Error("service name with a slash must be rejected")
	}
	// Construction must not contact the keychain: safe to call anywhere.
	s, err := OpenKeychainStore(DefaultService)
	if err != nil {
		t.Fatalf("OpenKeychainStore(%q): %v", DefaultService, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPOC10_Keychain_RealKeychainRoundTrip(t *testing.T) {
	if os.Getenv("MSSH_TEST_KEYCHAIN") != "1" {
		t.Skip("set MSSH_TEST_KEYCHAIN=1 to exercise the real system keychain; skipped to avoid touching it")
	}
	service := DefaultService + "-selftest"
	s, err := OpenKeychainStore(service)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	r := ref("poc10-selftest", KindPassword, "selftest.invalid", "bob", "ssh")
	t.Cleanup(func() {
		_ = s.Delete(context.Background(), r)
		_ = s.Close()
	})
	if err := s.Put(ctx, r, []byte(sentinel)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, err := s.Get(ctx, r)
	if err != nil || string(got) != sentinel {
		t.Fatalf("Get = %q, %v", got, err)
	}
	if _, err := s.Get(ctx, ref("poc10-selftest", KindPassword, "other.invalid", "bob", "ssh")); !errors.Is(err, ErrUnbound) && !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get with mismatched binding = %v", err)
	}
	if err := s.Delete(ctx, r); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Get(ctx, r); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
	}
}

func TestPOC10_WindowsCredentialRecord(t *testing.T) {
	rec, err := newCredentialRecord("mssh", "db|password|h|u|ssh", []byte(sentinel))
	if err != nil {
		t.Fatal(err)
	}
	if rec.TargetName != "mssh/db|password|h|u|ssh" {
		t.Errorf("TargetName = %q", rec.TargetName)
	}
	if rec.Type != credentialTypeGeneric || rec.Persist != credentialPersistLocalMachine {
		t.Errorf("Type/Persist = %d/%d", rec.Type, rec.Persist)
	}
	if !bytes.Equal(rec.Blob, []byte(sentinel)) {
		t.Errorf("Blob must hold the raw secret bytes: %q", rec.Blob)
	}
	if _, err := newCredentialRecord("mssh", "acct", bytes.Repeat([]byte("x"), 2561)); err == nil {
		t.Error("oversized blob must be rejected")
	}
}

func TestPOC10_IsAvailable_MatchesPlatformTool(t *testing.T) {
	got := IsAvailable()
	var want bool
	switch runtime.GOOS {
	case "darwin":
		_, err := exec.LookPath("security")
		want = err == nil
	case "linux":
		_, err := exec.LookPath("secret-tool")
		want = err == nil
	case "windows":
		want = true
	default:
		want = false
	}
	if got != want {
		t.Errorf("IsAvailable() = %v on %s, want %v", got, runtime.GOOS, want)
	}
}

func TestPOC10_Open_BackendSelection(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()

	// File backend never touches the system keychain.
	fs, err := Open(ctx, dir, BackendFile)
	if err != nil {
		t.Fatalf("Open(BackendFile): %v", err)
	}
	if _, ok := fs.(*FileStore); !ok {
		t.Fatalf("BackendFile returned %T", fs)
	}
	mustUnlock(t, fs, storePass)
	if err := fs.Put(ctx, ref("db", KindPassword, "h", "u", "ssh"), []byte(sentinel)); err != nil {
		t.Fatal(err)
	}
	if err := fs.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "vault.enc"))
	if err != nil || !bytes.HasPrefix(raw, []byte("MSHV1\n")) {
		t.Fatalf("BackendFile must store at <dataDir>/vault.enc: %v", err)
	}

	ks, err := Open(ctx, dir, BackendSystem)
	if IsAvailable() {
		if err != nil {
			t.Fatalf("Open(BackendSystem): %v", err)
		}
		if _, ok := ks.(*KeychainStore); !ok {
			t.Fatalf("BackendSystem returned %T", ks)
		}
		if err := ks.Close(); err != nil {
			t.Fatal(err)
		}
	} else if !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("Open(BackendSystem) without a system store = %v, want ErrBackendUnavailable", err)
	}

	auto, err := Open(ctx, dir, BackendAuto)
	if err != nil {
		t.Fatalf("Open(BackendAuto): %v", err)
	}
	var autoIsKeychain bool
	if _, ok := auto.(*KeychainStore); ok {
		autoIsKeychain = true
	}
	if autoIsKeychain != IsAvailable() {
		t.Errorf("BackendAuto picked keychain=%v but IsAvailable=%v", autoIsKeychain, IsAvailable())
	}
	if err := auto.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := Open(ctx, dir, Backend("bogus")); !errors.Is(err, ErrInvalidBackend) {
		t.Errorf("Open with unknown backend = %v, want ErrInvalidBackend", err)
	}
	if _, err := Open(ctx, "", BackendFile); err == nil {
		t.Error("empty data dir must be rejected")
	}
}

func TestPOC10_PayloadEncodingRoundTrip(t *testing.T) {
	// darwin/linux backends store an encoded payload so trailing newlines
	// printed by the tools never corrupt a secret.
	for _, secret := range []string{"", "a", sentinel, "line\n", "line\r\n", string([]byte{0, 1, 2, 255})} {
		payload := encodePayload([]byte(secret))
		if payload == secret && secret != "" {
			t.Errorf("payload for %q must not be the raw secret", secret)
		}
		back, err := decodePayload([]byte(payload + "\n"))
		if err != nil {
			t.Fatalf("decodePayload(%q): %v", secret, err)
		}
		if !bytes.Equal(back, []byte(secret)) {
			t.Errorf("round trip of %q gave %q", secret, back)
		}
	}
	if _, err := decodePayload([]byte("not base64!")); err == nil {
		t.Error("invalid payload must be rejected")
	}
	if !strings.HasPrefix(encodePayload([]byte(sentinel)), base64.StdEncoding.EncodeToString([]byte(sentinel))) {
		t.Error("payload must be base64")
	}
}
