package cred

import (
	"errors"
	"testing"

	"mssh/internal/config"
	"mssh/internal/host"
	"mssh/internal/vault"
)

func TestCoverageCredRefForKindsAndTargets(t *testing.T) {
	target := host.Target{
		Name:    "app1",
		Address: "10.0.0.1",
		Params:  host.Params{User: "ops"},
		CredentialRefs: config.CredentialRefs{
			Password:      "pw",
			PrivateKey:    "key",
			KeyPassphrase: "kp",
			Interactive:   "ki",
			MFA:           "mfa",
		},
	}
	cases := []struct {
		kind vault.Kind
		ref  string
	}{
		{vault.KindPassword, "pw"},
		{vault.KindPrivateKey, "key"},
		{vault.KindKeyPassphrase, "kp"},
		{vault.KindKeyboardInteractive, "ki"},
	}
	for _, tc := range cases {
		got, err := refFor(target, Request{Kind: tc.kind, Stage: "ssh"})
		if err != nil {
			t.Fatalf("kind %s: %v", tc.kind, err)
		}
		want := vault.Ref{Name: tc.ref, Kind: tc.kind, Target: "app1", User: "ops", Stage: "ssh"}
		if got != want {
			t.Fatalf("kind %s: got %+v, want %+v", tc.kind, got, want)
		}
	}

	t.Run("token reference uses the mfa mapping", func(t *testing.T) {
		got, err := refFor(target, Request{Kind: vault.KindToken, Stage: "mfa"})
		if err != nil || got.Name != "mfa" || got.Kind != vault.KindToken || got.Stage != "mfa" {
			t.Fatalf("token ref = %+v, %v", got, err)
		}
	})

	t.Run("explicit ref name overrides mapping", func(t *testing.T) {
		got, err := refFor(target, Request{Kind: vault.KindPassword, Stage: "sudo"})
		if err != nil || got.Name != "pw" || got.Stage != "sudo" {
			t.Fatalf("stage override ref = %+v, %v", got, err)
		}
	})

	t.Run("unknown kind is refused", func(t *testing.T) {
		if _, err := refFor(target, Request{Kind: vault.Kind("bogus"), Stage: "ssh"}); !errors.Is(err, ErrNoReference) {
			t.Fatalf("unknown kind err = %v, want ErrNoReference", err)
		}
	})

	t.Run("missing configured reference is not bound", func(t *testing.T) {
		tgt := target
		tgt.CredentialRefs = config.CredentialRefs{}
		for _, kind := range []vault.Kind{vault.KindPassword, vault.KindPrivateKey, vault.KindKeyPassphrase, vault.KindKeyboardInteractive, vault.KindToken} {
			if _, err := refFor(tgt, Request{Kind: kind, Stage: "ssh"}); !errors.Is(err, ErrNoReference) {
				t.Fatalf("kind %s err = %v, want ErrNoReference", kind, err)
			}
		}
	})

	t.Run("temporary target binds by address", func(t *testing.T) {
		tgt := target
		tgt.Temporary = true
		got, err := refFor(tgt, Request{Kind: vault.KindPassword, Stage: "ssh"})
		if err != nil || got.Target != "10.0.0.1" {
			t.Fatalf("temporary ref = %+v, %v", got, err)
		}
	})

	t.Run("unnamed target binds by address", func(t *testing.T) {
		tgt := target
		tgt.Name = ""
		got, err := refFor(tgt, Request{Kind: vault.KindPassword, Stage: "ssh"})
		if err != nil || got.Target != "10.0.0.1" {
			t.Fatalf("unnamed ref = %+v, %v", got, err)
		}
	})

	t.Run("missing address, user and stage are not bound", func(t *testing.T) {
		tgt := target
		tgt.Name = ""
		tgt.Address = ""
		if _, err := refFor(tgt, Request{Kind: vault.KindPassword, Stage: "ssh"}); !errors.Is(err, ErrNotBound) {
			t.Fatalf("missing target err = %v, want ErrNotBound", err)
		}
	})

	t.Run("host record name wins when present", func(t *testing.T) {
		tgt := target
		tgt.Host = &config.Host{Name: "recorded"}
		got, err := refFor(tgt, Request{Kind: vault.KindPassword, Stage: "ssh"})
		if err != nil || got.Target != "recorded" {
			t.Fatalf("host-record ref = %+v, %v", got, err)
		}
	})

	t.Run("missing user or stage is not bound", func(t *testing.T) {
		tgt := target
		tgt.Params.User = ""
		if _, err := refFor(tgt, Request{Kind: vault.KindPassword, Stage: "ssh"}); !errors.Is(err, ErrNotBound) {
			t.Fatalf("missing user err = %v, want ErrNotBound", err)
		}
		if _, err := refFor(target, Request{Kind: vault.KindPassword}); !errors.Is(err, ErrNotBound) {
			t.Fatalf("missing stage err = %v, want ErrNotBound", err)
		}
	})
}
