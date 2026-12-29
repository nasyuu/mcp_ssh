package app

import (
	"context"
	"errors"
	"testing"

	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/vault"
)

func TestCoverageCredentialAdapters(t *testing.T) {
	ctx := context.Background()
	if _, err := credentialChangesFor(nil); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("unknown store = %v", err)
	}
	ref := vault.Ref{Name: "n", Kind: vault.KindPassword, Target: "t", User: "u", Stage: "ssh"}
	store := keychainCredentialChanges{}
	checks := []error{
		store.add(ctx, ref, []byte("s"), []byte("p")),
		store.rotate(ctx, ref, []byte("s"), []byte("p")),
		store.remove(ctx, ref, []byte("p"), false),
	}
	for i, err := range checks {
		if !errors.Is(err, errKeychainPassphraseNotAccepted) {
			t.Fatalf("keychain adapter %d = %v", i, err)
		}
	}
	var zero App
	if zero.CredentialBackend() != "" {
		t.Fatalf("zero backend = %q", zero.CredentialBackend())
	}
}

func TestCoverageCredentialUsesEveryField(t *testing.T) {
	cfg := &config.Config{
		Hosts: []config.Host{{
			Name: "node",
			Credentials: config.CredentialRefs{
				Password:      "item",
				PrivateKey:    "${credential:item}",
				KeyPassphrase: "${credential:item}${credential:item}",
				Agent:         "item",
				Certificate:   "${credential:other}",
				Interactive:   "item",
				MFA:           "item",
			},
		}},
		LoginProfiles: []config.LoginProfile{{Steps: []config.LoginStep{{
			Credential: "item",
			Send:       "${credential:item}",
			Branches: []config.ExpectBranch{
				{Credential: "item", Send: "${credential:item}"},
				{Credential: "other", Send: "${credential:item}${credential:item}"},
			},
		}}}},
	}
	// Password, PrivateKey, KeyPassphrase (2), Agent, Interactive, MFA = 7 in
	// hosts; step credential/send = 2; branches = 4.
	if got := credentialUses(cfg, "item"); got != 13 {
		t.Fatalf("credentialUses = %d, want 13", got)
	}
	if got := credentialUses(&config.Config{}, "item"); got != 0 {
		t.Fatalf("empty config uses = %d", got)
	}
}
