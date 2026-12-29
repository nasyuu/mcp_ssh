package vault

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
)

// recordingOperator is an isolated operator verifier: it records every
// request and returns a preset outcome. No system dialog or keychain is used.
type recordingOperator struct {
	mu       sync.Mutex
	requests []OperatorRequest
	err      error
}

func (r *recordingOperator) Verify(ctx context.Context, req OperatorRequest) error {
	r.mu.Lock()
	r.requests = append(r.requests, req)
	r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.err
}

func (r *recordingOperator) snapshot() []OperatorRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]OperatorRequest, len(r.requests))
	copy(out, r.requests)
	return out
}

func newChangeStore(t *testing.T, service string, fake *fakeKeychain, operator OperatorVerifier, logw *bytes.Buffer) *KeychainStore {
	t.Helper()
	fake.mu.Lock()
	if fake.items == nil {
		fake.items = map[string]string{}
	}
	fake.mu.Unlock()
	opts := []KeychainOption{WithKeychainOperator(operator)}
	if logw != nil {
		opts = append(opts, WithKeychainLogger(slog.New(slog.NewJSONHandler(logw, nil))))
	}
	s, err := newKeychainStore(service, newFakeSecurityBackend(service, fake), opts...)
	if err != nil {
		t.Fatalf("keychain store: %v", err)
	}
	return s
}

func seedKeychainItem(t *testing.T, fake *fakeKeychain, service string, ref Ref, secret string) {
	t.Helper()
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if fake.items == nil {
		fake.items = map[string]string{}
	}
	payload := encodePayload([]byte(secret))
	fake.items[service+"|"+accountFor(ref)] = string(payload)
	Wipe(payload)
}

func keychainItemCount(fake *fakeKeychain) int {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return len(fake.items)
}

func keychainCallCount(fake *fakeKeychain) int {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return len(fake.calls)
}

func TestKeychainChangeRefusedWhenOperatorDoesNotConfirm(t *testing.T) {
	ctx := context.Background()
	ref := testOperatorRef()
	for name, opErr := range map[string]error{
		"cancelled":   ErrOperatorCancelled,
		"unavailable": ErrOperatorUnavailable,
		"failed":      ErrOperatorFailed,
	} {
		t.Run(name, func(t *testing.T) {
			operator := &recordingOperator{err: opErr}
			var store *KeychainStore

			for _, attempt := range []struct {
				action OperatorAction
				call   func() error
				pre    bool
			}{
				{OperatorAdd, func() error { return store.Add(ctx, ref, []byte("new-secret")) }, false},
				{OperatorRotate, func() error { return store.Rotate(ctx, ref, []byte("new-secret")) }, true},
				{OperatorRemove, func() error { return store.Remove(ctx, ref, false) }, true},
			} {
				fake2 := &fakeKeychain{}
				if attempt.pre {
					seedKeychainItem(t, fake2, "mssh", ref, "old-secret")
					// Re-point the store at a fresh fake carrying the item.
					store = newChangeStore(t, "mssh", fake2, operator, nil)
				} else {
					store = newChangeStore(t, "mssh", fake2, operator, nil)
				}
				err := attempt.call()
				if !errors.Is(err, opErr) {
					t.Fatalf("%s: got %v, want %v", attempt.action, err, opErr)
				}
				if got := keychainCallCount(fake2); got != 0 {
					t.Fatalf("%s: %d backend calls after refused verification, want 0", attempt.action, got)
				}
				if attempt.pre {
					got, err := store.Get(ctx, ref)
					if err != nil || string(got) != "old-secret" {
						t.Fatalf("%s: secret changed after refused verification", attempt.action)
					}
					Wipe(got)
				} else if keychainItemCount(fake2) != 0 {
					t.Fatalf("%s: entry written after refused verification", attempt.action)
				}
			}
			reqs := operator.snapshot()
			if len(reqs) < 3 {
				t.Fatalf("operator was not asked for every action: %d requests", len(reqs))
			}
			actions := map[OperatorAction]bool{}
			for _, req := range reqs {
				actions[req.Action] = true
				if req.Ref != ref {
					t.Fatalf("operator saw ref %+v, want %+v", req.Ref, ref)
				}
			}
			for _, want := range []OperatorAction{OperatorAdd, OperatorRotate, OperatorRemove} {
				if !actions[want] {
					t.Fatalf("operator was not asked about %s", want)
				}
			}
		})
	}
}

func TestKeychainRemoveRefusedBeforeConflictReport(t *testing.T) {
	ctx := context.Background()
	ref := testOperatorRef()
	fake := &fakeKeychain{}
	seedKeychainItem(t, fake, "mssh", ref, "old-secret")
	operator := &recordingOperator{err: ErrOperatorCancelled}
	store := newChangeStore(t, "mssh", fake, operator, nil)
	err := store.Remove(ctx, ref, true)
	if !errors.Is(err, ErrOperatorCancelled) || errors.Is(err, ErrReferenced) {
		t.Fatalf("got %v, want operator refusal before the reference conflict", err)
	}
	if keychainCallCount(fake) != 0 || keychainItemCount(fake) != 1 {
		t.Fatal("refused verification touched the backend")
	}
}

func TestKeychainAddRotateRemoveWithConfirmation(t *testing.T) {
	ctx := context.Background()
	ref := testOperatorRef()
	fake := &fakeKeychain{}
	operator := &recordingOperator{}
	var logs bytes.Buffer
	store := newChangeStore(t, "mssh", fake, operator, &logs)

	// Add: refused duplicate and refused unbound keep the existing value.
	seedKeychainItem(t, fake, "mssh", ref, "old-secret")
	if err := store.Add(ctx, ref, []byte("new-secret")); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate add = %v, want ErrExists", err)
	}
	other := ref
	other.Target = "other-node"
	if err := store.Add(ctx, other, []byte("other-secret")); !errors.Is(err, ErrExists) {
		t.Fatalf("add with same name and kind, other target = %v, want ErrExists", err)
	}
	got, err := store.Get(ctx, ref)
	if err != nil || string(got) != "old-secret" {
		t.Fatal("duplicate add overwrote the existing secret")
	}
	Wipe(got)
	if keychainItemCount(fake) != 1 {
		t.Fatalf("duplicate add created extra items: %d", keychainItemCount(fake))
	}

	// Rotate only an exact existing binding.
	missing := ref
	missing.User = "someone-else"
	if err := store.Rotate(ctx, missing, []byte("x")); !errors.Is(err, ErrUnbound) {
		t.Fatalf("rotate of another binding = %v, want ErrUnbound", err)
	}
	absent := testOperatorRef()
	absent.Name = "absent"
	if err := store.Rotate(ctx, absent, []byte("x")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rotate of absent binding = %v, want ErrNotFound", err)
	}
	if err := store.Rotate(ctx, ref, []byte("rotated-secret")); err != nil {
		t.Fatalf("rotate: %v", err)
	}
	got, err = store.Get(ctx, ref)
	if err != nil || string(got) != "rotated-secret" {
		t.Fatal("rotate did not replace the secret")
	}
	Wipe(got)

	// Remove reports active references without deleting.
	if err := store.Remove(ctx, ref, true); !errors.Is(err, ErrReferenced) {
		t.Fatalf("remove in use = %v, want ErrReferenced", err)
	}
	if keychainItemCount(fake) != 1 {
		t.Fatal("remove in use deleted the secret")
	}
	if err := store.Remove(ctx, absent, false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove of absent binding = %v, want ErrNotFound", err)
	}
	if err := store.Remove(ctx, ref, false); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := store.Get(ctx, ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed entry still readable: %v", err)
	}

	reqs := operator.snapshot()
	if len(reqs) == 0 {
		t.Fatal("operator was never asked")
	}
	actions := map[OperatorAction]int{}
	for _, req := range reqs {
		actions[req.Action]++
		if req.Ref.Name == "" || req.Ref.Target == "" || req.Ref.User == "" {
			t.Fatalf("operator request lost its binding: %+v", req.Ref)
		}
	}
	for _, want := range []OperatorAction{OperatorAdd, OperatorRotate, OperatorRemove} {
		if actions[want] == 0 {
			t.Fatalf("operator was not asked about %s", want)
		}
	}
	for _, secret := range []string{"old-secret", "new-secret", "other-secret", "rotated-secret"} {
		if bytes.Contains(logs.Bytes(), []byte(secret)) {
			t.Fatalf("log leaked %q", secret)
		}
	}
}

func TestKeychainChangeChecksBeforePrompting(t *testing.T) {
	ctx := context.Background()
	fake := &fakeKeychain{}
	operator := &recordingOperator{err: ErrOperatorCancelled}
	store := newChangeStore(t, "mssh", fake, operator, nil)

	unbound := testOperatorRef()
	unbound.Target = ""
	if err := store.Add(ctx, unbound, []byte("s")); !errors.Is(err, ErrInvalidRef) {
		t.Fatalf("add unbound = %v, want ErrInvalidRef", err)
	}
	if err := store.Add(ctx, testOperatorRef(), nil); !errors.Is(err, ErrEmptySecret) {
		t.Fatalf("add empty secret = %v, want ErrEmptySecret", err)
	}
	if err := store.Rotate(ctx, unbound, []byte("s")); !errors.Is(err, ErrInvalidRef) {
		t.Fatalf("rotate unbound = %v, want ErrInvalidRef", err)
	}
	invalidName := Ref{Name: "", Kind: KindPassword, Target: "node", User: "ops", Stage: "ssh"}
	if err := store.Remove(ctx, invalidName, false); !errors.Is(err, ErrInvalidRef) {
		t.Fatalf("remove without a name = %v, want ErrInvalidRef", err)
	}
	if n := len(operator.snapshot()); n != 0 {
		t.Fatalf("operator asked %d times for invalid requests", n)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := store.Add(cancelled, testOperatorRef(), []byte("s")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context = %v, want context.Canceled", err)
	}
	if n := len(operator.snapshot()); n != 0 {
		t.Fatalf("operator asked %d times for a cancelled context", n)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(ctx, testOperatorRef(), []byte("s")); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed store = %v, want ErrClosed", err)
	}
	if n := len(operator.snapshot()); n != 0 {
		t.Fatalf("operator asked %d times for a closed store", n)
	}
	if keychainCallCount(fake) != 0 {
		t.Fatal("invalid requests touched the backend")
	}
}

func TestKeychainAddConcurrentSerialized(t *testing.T) {
	ctx := context.Background()
	fake := &fakeKeychain{}
	operator := &recordingOperator{}
	store := newChangeStore(t, "mssh", fake, operator, nil)
	const workers = 8
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- store.Add(ctx, testOperatorRef(), []byte("concurrent-secret"))
		}()
	}
	wg.Wait()
	close(results)
	ok, exists := 0, 0
	for err := range results {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrExists):
			exists++
		default:
			t.Fatalf("unexpected add error: %v", err)
		}
	}
	if ok != 1 || exists != workers-1 {
		t.Fatalf("add results: %d success, %d conflict, want 1 and %d", ok, exists, workers-1)
	}
	if keychainItemCount(fake) != 1 {
		t.Fatalf("want exactly one item, got %d", keychainItemCount(fake))
	}
	if got := len(operator.snapshot()); got != workers {
		t.Fatalf("operator asked %d times, want %d", got, workers)
	}
}

func TestKeychainSecretToolAddExistingBindingRejected(t *testing.T) {
	ctx := context.Background()
	ref := testOperatorRef()
	fake := &fakeKeychain{items: map[string]string{}}
	operator := &recordingOperator{}
	store, err := newKeychainStore("mssh", newFakeSecretToolBackend("mssh", fake), WithKeychainOperator(operator))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Add(ctx, ref, []byte("first-secret")); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := store.Add(ctx, ref, []byte("second-secret")); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate add = %v, want ErrExists", err)
	}
	got, err := store.Get(ctx, ref)
	if err != nil || string(got) != "first-secret" {
		t.Fatal("duplicate add overwrote the existing secret")
	}
	Wipe(got)
	if err := store.Rotate(ctx, ref, []byte("rotated")); err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if err := store.Remove(ctx, ref, false); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := store.Get(ctx, ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed entry still readable: %v", err)
	}
}

func TestKeychainOperatorMustAuthenticateCurrentAccount(t *testing.T) {
	fake := &fakeKeychain{}
	op := accountOperator{verify: func(context.Context, OperatorAction) (string, string, error) {
		return "S-1-5-21-1", "S-1-5-21-2", nil
	}}
	store := newChangeStore(t, "mssh", fake, op, nil)
	if err := store.Add(t.Context(), testOperatorRef(), []byte("fixture")); !errors.Is(err, ErrOperatorFailed) || keychainCallCount(fake) != 0 {
		t.Fatalf("other account permitted or backend reached: %v", err)
	}
}

func TestAccountOperatorConfirmation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		id     string
		err    error
		cancel bool
		want   error
	}{
		{"same account", "fixture", nil, false, nil},
		{"empty identity", "", nil, false, ErrOperatorFailed},
		{"dismissed", "fixture", ErrOperatorCancelled, false, ErrOperatorCancelled},
		{"no dialog", "", ErrOperatorUnavailable, false, ErrOperatorUnavailable},
		{"expired during prompt", "fixture", nil, true, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			op := accountOperator{verify: func(_ context.Context, action OperatorAction) (string, string, error) {
				if action != OperatorRotate {
					t.Fatalf("wrong action: %s", action)
				}
				if tc.cancel {
					cancel()
				}
				return tc.id, tc.id, tc.err
			}}
			err := op.Verify(ctx, OperatorRequest{Action: OperatorRotate, Ref: testOperatorRef()})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
