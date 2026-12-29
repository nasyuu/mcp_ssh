package vault

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"testing"
)

// covFaultyKeychain is an in-memory KeychainBackend with injectable failures.
// It never touches the operating system keychain.
type covFaultyKeychain struct {
	mu          sync.Mutex
	items       map[string][]byte
	accounts    []string
	hasAccounts bool
	listErr     error
	getHook     func(account string) error
	putHook     func(account string) error
	delHook     func(account string) error
	puts        int
	deletes     int
}

func newCovFaultyKeychain() *covFaultyKeychain {
	return &covFaultyKeychain{items: map[string][]byte{}}
}

func (b *covFaultyKeychain) Available() bool { return true }

func (b *covFaultyKeychain) Put(_ context.Context, account string, payload []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.putHook != nil {
		if err := b.putHook(account); err != nil {
			return err
		}
	}
	b.puts++
	b.items[account] = append([]byte(nil), payload...)
	return nil
}

func (b *covFaultyKeychain) Get(_ context.Context, account string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.getHook != nil {
		if err := b.getHook(account); err != nil {
			return nil, err
		}
	}
	payload, ok := b.items[account]
	if !ok {
		return nil, ErrNotFound
	}
	return append([]byte(nil), payload...), nil
}

func (b *covFaultyKeychain) Delete(_ context.Context, account string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.delHook != nil {
		if err := b.delHook(account); err != nil {
			return err
		}
	}
	if _, ok := b.items[account]; !ok {
		return ErrNotFound
	}
	b.deletes++
	delete(b.items, account)
	return nil
}

func (b *covFaultyKeychain) List(_ context.Context) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.listErr != nil {
		return nil, b.listErr
	}
	if b.hasAccounts {
		return append([]string(nil), b.accounts...), nil
	}
	out := make([]string, 0, len(b.items))
	for account := range b.items {
		out = append(out, account)
	}
	sort.Strings(out)
	return out, nil
}

func (b *covFaultyKeychain) seed(p Ref, secret string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.items[accountFor(p)] = encodePayload([]byte(secret))
}

func (b *covFaultyKeychain) putCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.puts
}

func newCovKeychain(t *testing.T, b KeychainBackend, op OperatorVerifier, logw *bytes.Buffer) *KeychainStore {
	t.Helper()
	opts := []KeychainOption{WithKeychainBackend(b), WithKeychainOperator(op)}
	if logw != nil {
		opts = append(opts, WithKeychainLogger(slog.New(slog.NewJSONHandler(logw, nil))))
	}
	s, err := OpenKeychainStore("mssh-cov", opts...)
	if err != nil {
		t.Fatalf("OpenKeychainStore: %v", err)
	}
	return s
}

func covBoundRef(name string) Ref {
	return ref(name, KindPassword, "h.example.com", "ops", "ssh")
}

func TestCoverageKeychainOptionsAndState(t *testing.T) {
	ctx := context.Background()
	b := newCovFaultyKeychain()
	if _, err := newKeychainStore("bad/service", b); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("newKeychainStore invalid service = %v", err)
	}
	if _, err := newKeychainStore("svc", nil); !errors.Is(err, ErrBackendUnavailable) {
		t.Fatalf("newKeychainStore nil backend = %v", err)
	}
	s := newCovKeychain(t, b, &recordingOperator{}, nil)
	// nil options are ignored and do not clear an existing setting.
	op := s.operator
	logger := s.logger
	WithKeychainLogger(slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil)))(s)
	keptLogger := s.logger
	WithKeychainLogger(nil)(s)
	WithKeychainBackend(nil)(s)
	WithKeychainOperator(nil)(s)
	if s.logger != keptLogger || keptLogger == logger {
		t.Fatal("WithKeychainLogger(nil) changed the logger")
	}
	if s.backend != b {
		t.Fatal("WithKeychainBackend(nil) changed the backend")
	}
	if s.operator != op {
		t.Fatal("WithKeychainOperator(nil) changed the operator")
	}
	// verifyOperator refuses when no verifier is configured.
	saved := s.operator
	s.operator = nil
	if err := s.verifyOperator(ctx, OperatorAdd, covBoundRef("x")); !errors.Is(err, ErrOperatorUnavailable) {
		t.Fatalf("verifyOperator without operator = %v", err)
	}
	s.operator = saved

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Put(canceled, covBoundRef("x"), []byte("s")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Put canceled = %v", err)
	}
	if _, err := s.Get(canceled, covBoundRef("x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Get canceled = %v", err)
	}
	if err := s.Delete(canceled, covBoundRef("x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Delete canceled = %v", err)
	}
	if _, err := s.List(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("List canceled = %v", err)
	}

	if err := s.Put(ctx, Ref{Name: "unbound", Kind: KindPassword, User: "ops"}, []byte("s")); !errors.Is(err, ErrInvalidRef) {
		t.Fatalf("Put unbound = %v", err)
	}
	if err := s.Put(ctx, covBoundRef("x"), nil); !errors.Is(err, ErrEmptySecret) {
		t.Fatalf("Put empty = %v", err)
	}
	if _, err := s.Get(ctx, Ref{}); !errors.Is(err, ErrInvalidRef) {
		t.Fatalf("Get invalid = %v", err)
	}
	if err := s.Delete(ctx, Ref{}); !errors.Is(err, ErrInvalidRef) {
		t.Fatalf("Delete invalid = %v", err)
	}

	if err := s.Lock(); err != nil {
		t.Fatalf("Lock = %v", err)
	}
	if s.Locked() {
		t.Fatal("Locked after Lock on keychain")
	}
	if err := s.Unlock(canceled, []byte("any")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Unlock canceled = %v", err)
	}
	if err := s.Unlock(ctx, nil); !errors.Is(err, ErrEmptyPassphrase) {
		t.Fatalf("Unlock empty = %v", err)
	}
	if err := s.Unlock(ctx, []byte("any")); err != nil {
		t.Fatalf("Unlock = %v", err)
	}
	if got := s.String(); !strings.Contains(got, "mssh-cov") || !strings.Contains(got, "closed:false") {
		t.Fatalf("String = %q", got)
	}
	if s.GoString() != s.String() {
		t.Fatal("GoString differs from String")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if !s.Locked() {
		t.Fatal("Locked after Close = false")
	}
	if err := s.Lock(); !errors.Is(err, ErrClosed) {
		t.Fatalf("Lock after Close = %v", err)
	}
	if err := s.Unlock(ctx, []byte("any")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Unlock after Close = %v", err)
	}
	if err := s.Put(ctx, covBoundRef("x"), []byte("s")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Put after Close = %v", err)
	}
	if _, err := s.Get(ctx, covBoundRef("x")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Get after Close = %v", err)
	}
	if err := s.Delete(ctx, covBoundRef("x")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Delete after Close = %v", err)
	}
	if _, err := s.List(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("List after Close = %v", err)
	}
}

func TestCoverageKeychainBackendErrorsAndUnbound(t *testing.T) {
	ctx := context.Background()
	r := covBoundRef("db")
	other := ref("db", KindPassword, "other.example.com", "ops", "ssh")

	b := newCovFaultyKeychain()
	b.putHook = func(string) error { return errors.New("put-boom") }
	s := newCovKeychain(t, b, &recordingOperator{}, nil)
	if err := s.Put(ctx, r, []byte("secret")); err == nil || !strings.Contains(err.Error(), "keychain put") {
		t.Fatalf("Put backend error = %v", err)
	}

	b2 := newCovFaultyKeychain()
	b2.getHook = func(string) error { return errors.New("get-boom") }
	b2.hasAccounts = true
	b2.accounts = []string{accountFor(r)}
	s2 := newCovKeychain(t, b2, &recordingOperator{}, nil)
	if _, err := s2.Get(ctx, r); err == nil || !strings.Contains(err.Error(), "keychain get") {
		t.Fatalf("Get backend error = %v", err)
	}
	if _, err := s2.List(ctx); err == nil || !strings.Contains(err.Error(), "keychain get") {
		t.Fatalf("List metadata backend error = %v", err)
	}

	// Missing entry while the backend cannot enumerate -> ErrNotFound.
	b3 := newCovFaultyKeychain()
	b3.listErr = errors.New("no list")
	s3 := newCovKeychain(t, b3, &recordingOperator{}, nil)
	if _, err := s3.Get(ctx, r); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get missing (list error) = %v, want ErrNotFound", err)
	}
	// Missing entry with the same Name/Kind bound elsewhere -> ErrUnbound.
	b3.listErr = nil
	b3.seed(other, "elsewhere")
	b3.items["bad-account"] = []byte("eA==")
	if _, err := s3.Get(ctx, r); !errors.Is(err, ErrUnbound) {
		t.Fatalf("Get unbound = %v, want ErrUnbound", err)
	}
	// Missing entry with only unrelated accounts -> ErrNotFound.
	if _, err := s3.Get(ctx, covBoundRef("other-name")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get missing unrelated = %v, want ErrNotFound", err)
	}
	// Payload that is not base64 is reported as a decode error.
	b4 := newCovFaultyKeychain()
	b4.items[accountFor(r)] = []byte("%%%")
	s4 := newCovKeychain(t, b4, &recordingOperator{}, nil)
	if _, err := s4.Get(ctx, r); err == nil || !strings.Contains(err.Error(), "keychain get") {
		t.Fatalf("Get malformed payload = %v", err)
	}
	if _, err := s4.List(ctx); err == nil || !strings.Contains(err.Error(), "keychain get") {
		t.Fatalf("List malformed payload = %v", err)
	}

	b5 := newCovFaultyKeychain()
	b5.delHook = func(string) error { return errors.New("delete-boom") }
	s5 := newCovKeychain(t, b5, &recordingOperator{}, nil)
	b5.seed(r, "x")
	if err := s5.Delete(ctx, r); err == nil || !strings.Contains(err.Error(), "keychain delete") {
		t.Fatalf("Delete backend error = %v", err)
	}
	b6 := newCovFaultyKeychain()
	b6.listErr = errors.New("no list")
	s6 := newCovKeychain(t, b6, &recordingOperator{}, nil)
	if err := s6.Delete(ctx, r); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete missing (list error) = %v, want ErrNotFound", err)
	}
}

func TestCoverageKeychainAddBranches(t *testing.T) {
	ctx := context.Background()
	r := covBoundRef("add-key")
	other := ref("add-key", KindPassword, "other.example.com", "ops", "ssh")

	// Validation and cancellation.
	b := newCovFaultyKeychain()
	s := newCovKeychain(t, b, &recordingOperator{}, nil)
	if err := s.Add(ctx, Ref{Name: "unbound", Kind: KindPassword}, []byte("s")); !errors.Is(err, ErrInvalidRef) {
		t.Fatalf("Add unbound = %v", err)
	}
	if err := s.Add(ctx, r, nil); !errors.Is(err, ErrEmptySecret) {
		t.Fatalf("Add empty = %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Add(canceled, r, []byte("s")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Add canceled = %v", err)
	}
	// Operator refusal.
	refusing := newCovKeychain(t, b, &recordingOperator{err: ErrOperatorCancelled}, nil)
	if err := refusing.Add(ctx, r, []byte("s")); !errors.Is(err, ErrOperatorCancelled) {
		t.Fatalf("Add operator refusal = %v", err)
	}
	if b.putCount() != 0 {
		t.Fatal("Add wrote after operator refusal")
	}
	// Existence check backend failure is surfaced.
	bGetErr := newCovFaultyKeychain()
	bGetErr.getHook = func(string) error { return errors.New("get-boom") }
	if err := newCovKeychain(t, bGetErr, &recordingOperator{}, nil).Add(ctx, r, []byte("s")); err == nil || !strings.Contains(err.Error(), "keychain check") {
		t.Fatalf("Add check error = %v", err)
	}
	// A backend that cannot list still allows Add.
	bNoList := newCovFaultyKeychain()
	bNoList.listErr = errors.New("unsupported")
	if err := newCovKeychain(t, bNoList, &recordingOperator{}, nil).Add(ctx, r, []byte("secret")); err != nil {
		t.Fatalf("Add with list error: %v", err)
	}
	// Same Name/Kind under another binding is refused.
	bBound := newCovFaultyKeychain()
	bBound.seed(other, "old")
	bBound.items["malformed-account"] = []byte("eA==")
	if err := newCovKeychain(t, bBound, &recordingOperator{}, nil).Add(ctx, r, []byte("new")); !errors.Is(err, ErrExists) {
		t.Fatalf("Add rebind = %v, want ErrExists", err)
	}
	if bBound.putCount() != 0 {
		t.Fatal("Add overwrote a differently bound entry")
	}
	// Unrelated and malformed accounts do not block Add.
	bOther := newCovFaultyKeychain()
	bOther.items["malformed-account"] = []byte("eA==")
	bOther.seed(ref("unrelated", KindToken, "h.example.com", "ops", "ssh"), "x")
	bOther.seed(ref("add-key", KindToken, "h.example.com", "ops", "ssh"), "x")
	if err := newCovKeychain(t, bOther, &recordingOperator{}, nil).Add(ctx, r, []byte("new")); err != nil {
		t.Fatalf("Add with unrelated entries: %v", err)
	}
	// Backend Put failure during Add.
	bPutErr := newCovFaultyKeychain()
	bPutErr.putHook = func(string) error { return errors.New("put-boom") }
	if err := newCovKeychain(t, bPutErr, &recordingOperator{}, nil).Add(ctx, r, []byte("s")); err == nil || !strings.Contains(err.Error(), "keychain add") {
		t.Fatalf("Add backend error = %v", err)
	}
	// Closed store refuses Add.
	closed := newCovKeychain(t, newCovFaultyKeychain(), &recordingOperator{}, nil)
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := closed.Add(ctx, r, []byte("s")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Add closed = %v", err)
	}
	// Happy path stores the secret and logs metadata only.
	var logs bytes.Buffer
	ok := newCovKeychain(t, newCovFaultyKeychain(), &recordingOperator{}, &logs)
	if err := ok.Add(ctx, r, []byte("add-secret")); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if got, err := ok.Get(ctx, r); err != nil || string(got) != "add-secret" {
		t.Fatalf("Get after Add = %q, %v", got, err)
	}
	if strings.Contains(logs.String(), "add-secret") {
		t.Fatal("Add log contains the secret")
	}
}

func TestCoverageKeychainRotateBranches(t *testing.T) {
	ctx := context.Background()
	r := covBoundRef("rot-key")
	other := ref("rot-key", KindPassword, "other.example.com", "ops", "ssh")
	operator := &recordingOperator{}

	b := newCovFaultyKeychain()
	s := newCovKeychain(t, b, operator, nil)
	if err := s.Rotate(ctx, Ref{Name: "unbound", Kind: KindPassword}, []byte("s")); !errors.Is(err, ErrInvalidRef) {
		t.Fatalf("Rotate unbound = %v", err)
	}
	if err := s.Rotate(ctx, r, nil); !errors.Is(err, ErrEmptySecret) {
		t.Fatalf("Rotate empty = %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Rotate(canceled, r, []byte("s")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Rotate canceled = %v", err)
	}
	if err := s.Rotate(ctx, r, []byte("s")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Rotate missing = %v, want ErrNotFound", err)
	}
	b.seed(other, "old")
	if err := s.Rotate(ctx, r, []byte("s")); !errors.Is(err, ErrUnbound) {
		t.Fatalf("Rotate unbound = %v, want ErrUnbound", err)
	}
	if err := newCovKeychain(t, b, &recordingOperator{err: ErrOperatorCancelled}, nil).Rotate(ctx, r, []byte("s")); !errors.Is(err, ErrOperatorCancelled) {
		t.Fatalf("Rotate operator refusal = %v", err)
	}
	closed := newCovKeychain(t, b, operator, nil)
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := closed.Rotate(ctx, r, []byte("s")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Rotate closed = %v", err)
	}

	// Get error before Put is surfaced.
	bGetErr := newCovFaultyKeychain()
	bGetErr.getHook = func(string) error { return errors.New("get-boom") }
	if err := newCovKeychain(t, bGetErr, &recordingOperator{}, nil).Rotate(ctx, r, []byte("s")); err == nil || !strings.Contains(err.Error(), "keychain rotate") {
		t.Fatalf("Rotate get error = %v", err)
	}
	// Put error after Get is surfaced.
	bPutErr := newCovFaultyKeychain()
	bPutErr.seed(r, "old")
	bPutErr.putHook = func(string) error { return errors.New("put-boom") }
	if err := newCovKeychain(t, bPutErr, &recordingOperator{}, nil).Rotate(ctx, r, []byte("new")); err == nil || !strings.Contains(err.Error(), "keychain rotate") {
		t.Fatalf("Rotate put error = %v", err)
	}
	// Successful rotation replaces the secret and records the request.
	bOK := newCovFaultyKeychain()
	bOK.seed(r, "old")
	op := &recordingOperator{}
	sOK := newCovKeychain(t, bOK, op, nil)
	if err := sOK.Rotate(ctx, r, []byte("new")); err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	if got, err := sOK.Get(ctx, r); err != nil || string(got) != "new" {
		t.Fatalf("Get after Rotate = %q, %v", got, err)
	}
	reqs := op.snapshot()
	if len(reqs) != 1 || reqs[0].Action != OperatorRotate || reqs[0].Ref != r {
		t.Fatalf("operator requests = %+v", reqs)
	}
}

func TestCoverageKeychainRemoveBranches(t *testing.T) {
	ctx := context.Background()
	r := covBoundRef("rem-key")
	other := ref("rem-key", KindPassword, "other.example.com", "ops", "ssh")
	operator := &recordingOperator{}

	b := newCovFaultyKeychain()
	s := newCovKeychain(t, b, operator, nil)
	if err := s.Remove(ctx, Ref{}, false); !errors.Is(err, ErrInvalidRef) {
		t.Fatalf("Remove invalid = %v", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := s.Remove(canceled, r, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("Remove canceled = %v", err)
	}
	if err := s.Remove(ctx, r, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Remove missing = %v, want ErrNotFound", err)
	}
	b.seed(other, "old")
	if err := s.Remove(ctx, r, false); !errors.Is(err, ErrUnbound) {
		t.Fatalf("Remove unbound = %v, want ErrUnbound", err)
	}
	if err := newCovKeychain(t, b, &recordingOperator{err: ErrOperatorCancelled}, nil).Remove(ctx, r, false); !errors.Is(err, ErrOperatorCancelled) {
		t.Fatalf("Remove operator refusal = %v", err)
	}
	closed := newCovKeychain(t, b, operator, nil)
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	if err := closed.Remove(ctx, r, false); !errors.Is(err, ErrClosed) {
		t.Fatalf("Remove closed = %v", err)
	}

	bGetErr := newCovFaultyKeychain()
	bGetErr.getHook = func(string) error { return errors.New("get-boom") }
	if err := newCovKeychain(t, bGetErr, &recordingOperator{}, nil).Remove(ctx, r, false); err == nil || !strings.Contains(err.Error(), "keychain remove") {
		t.Fatalf("Remove get error = %v", err)
	}
	// In-use entries are reported without deleting them.
	bUse := newCovFaultyKeychain()
	bUse.seed(r, "keep")
	if err := newCovKeychain(t, bUse, &recordingOperator{}, nil).Remove(ctx, r, true); !errors.Is(err, ErrReferenced) {
		t.Fatalf("Remove in use = %v, want ErrReferenced", err)
	}
	if _, err := bUse.Get(ctx, accountFor(r)); err != nil {
		t.Fatalf("in-use entry was deleted: %v", err)
	}
	// Backend delete failure (including ErrNotFound) is surfaced.
	bDelErr := newCovFaultyKeychain()
	bDelErr.seed(r, "x")
	bDelErr.delHook = func(string) error { return ErrNotFound }
	if err := newCovKeychain(t, bDelErr, &recordingOperator{}, nil).Remove(ctx, r, false); err == nil || !strings.Contains(err.Error(), "keychain remove") {
		t.Fatalf("Remove delete error = %v", err)
	}
	// Successful removal.
	bOK := newCovFaultyKeychain()
	bOK.seed(r, "x")
	if err := newCovKeychain(t, bOK, &recordingOperator{}, nil).Remove(ctx, r, false); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := bOK.Get(ctx, accountFor(r)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("entry remained after Remove: %v", err)
	}
}

func TestCoverageKeychainListBranches(t *testing.T) {
	ctx := context.Background()
	alphaPass := ref("alpha", KindPassword, "h.example.com", "ops", "ssh")
	alphaToken := ref("alpha", KindToken, "h.example.com", "ops", "ssh")
	beta := ref("beta", KindKeyPassphrase, "h.example.com", "ops", "ssh")
	betaToken := ref("beta", KindToken, "h.example.com", "ops", "ssh")

	b := newCovFaultyKeychain()
	b.seed(alphaPass, "päss")
	b.seed(alphaToken, "tok")
	b.seed(beta, "b")
	b.seed(betaToken, "bt")
	b.hasAccounts = true
	b.accounts = []string{
		"bad",
		accountFor(alphaPass),
		accountFor(alphaToken),
		accountFor(beta),
		accountFor(betaToken),
		accountFor(covBoundRef("vanished")),
	}
	s := newCovKeychain(t, b, &recordingOperator{}, nil)
	meta, err := s.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(meta) != 4 {
		t.Fatalf("List returned %d entries, want 4: %+v", len(meta), meta)
	}
	if meta[0].Ref != alphaPass || meta[1].Ref != alphaToken || meta[2].Ref != beta || meta[3].Ref != betaToken {
		t.Fatalf("List not sorted by name then kind: %+v", meta)
	}
	if meta[0].Length != 4 || meta[1].Length != 3 || meta[2].Length != 1 {
		t.Fatalf("List lengths = %+v", meta)
	}
	if strings.Contains(s.String(), "päss") {
		t.Fatal("String leaks secret")
	}

	// Backend list error is returned.
	bListErr := newCovFaultyKeychain()
	bListErr.listErr = errors.New("list-boom")
	if _, err := newCovKeychain(t, bListErr, &recordingOperator{}, nil).List(ctx); err == nil || err.Error() != "list-boom" {
		t.Fatalf("List backend error = %v", err)
	}

	// A metadata read error that is not ErrNotFound aborts List.
	bGetErr := newCovFaultyKeychain()
	bGetErr.hasAccounts = true
	bGetErr.accounts = []string{accountFor(alphaPass)}
	bGetErr.getHook = func(string) error { return errors.New("get-boom") }
	if _, err := newCovKeychain(t, bGetErr, &recordingOperator{}, nil).List(ctx); err == nil || !strings.Contains(err.Error(), "keychain get") {
		t.Fatalf("List get error = %v", err)
	}

	// Closed store refuses List.
	closed := newCovKeychain(t, b, &recordingOperator{}, nil)
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := closed.List(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("List closed = %v", err)
	}
}
