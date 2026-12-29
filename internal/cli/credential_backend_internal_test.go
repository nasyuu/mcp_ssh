package cli

import (
	"context"
	"testing"

	"mssh/internal/errcode"
)

type credBackendCaller struct {
	backend string
	err     error
	method  string
}

func (c *credBackendCaller) Call(_ context.Context, method string, _, out any) error {
	c.method = method
	if c.err != nil {
		return c.err
	}
	if p, ok := out.(*struct {
		Backend string `json:"backend"`
	}); ok {
		p.Backend = c.backend
	}
	return nil
}

func TestCredentialBackendLookup(t *testing.T) {
	for _, want := range []string{"file", "system"} {
		c := &credBackendCaller{backend: want}
		got, err := credentialBackend(context.Background(), c)
		if err != nil || got != want {
			t.Errorf("backend %q: got %q, %v", want, got, err)
		}
		if c.method != "credential.backend" {
			t.Errorf("method = %q", c.method)
		}
	}
	// Unknown or empty answers are refused instead of guessing.
	for _, backend := range []string{"", "vault", "FILE"} {
		c := &credBackendCaller{backend: backend}
		if _, err := credentialBackend(context.Background(), c); errcode.Code(err) != errcode.CodeUnavailable {
			t.Errorf("backend %q: err = %v, want UNAVAILABLE", backend, err)
		}
	}
	// An old daemon lacks the route and only supports the file vault.
	c := &credBackendCaller{err: errcode.New(errcode.CodeUnavailable, "unknown method credential.backend")}
	if got, err := credentialBackend(context.Background(), c); err != nil || got != "file" {
		t.Errorf("legacy daemon: got %q, %v", got, err)
	}
	// Other errors are reported, not turned into a passphrase prompt.
	c = &credBackendCaller{err: errcode.New(errcode.CodePermissionDenied, "denied")}
	if _, err := credentialBackend(context.Background(), c); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Errorf("denied: err = %v", err)
	}
}
