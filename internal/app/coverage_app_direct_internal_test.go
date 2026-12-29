package app

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"

	"mssh/internal/config"
	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/vault"
)

func covDirectTarget(name, keyRef, passRef string) host.Target {
	return host.Target{
		Name:           name,
		Params:         host.Params{User: "ops"},
		CredentialRefs: config.CredentialRefs{PrivateKey: keyRef, KeyPassphrase: passRef},
	}
}

func TestCoverageDirectSignerCredentialHandling(t *testing.T) {
	a := localApp(t)
	ctx := context.Background()
	if err := a.Unlock(ctx, []byte("master-passphrase"), true); err != nil {
		t.Fatalf("unlock vault: %v", err)
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	plainPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecDER, err := x509.MarshalECPrivateKey(ecKey)
	if err != nil {
		t.Fatal(err)
	}
	//lint:ignore SA1019 intentionally exercises legacy encrypted PEM handling
	//nolint:staticcheck // deliberately tests legacy encrypted PEM handling
	encBlock, err := x509.EncryptPEMBlock(rand.Reader, "EC PRIVATE KEY", ecDER, []byte("key-pass"), x509.PEMCipherAES256)
	if err != nil {
		t.Fatal(err)
	}
	encryptedPEM := pem.EncodeToMemory(encBlock)
	store := func(ref vault.Ref, secret []byte) {
		t.Helper()
		if err := a.Credentials().Store(ctx, ref, secret, cred.StoreOptions{Bind: true}); err != nil {
			t.Fatalf("store %s: %v", ref.Name, err)
		}
	}
	bound := func(name string, kind vault.Kind) vault.Ref {
		return vault.Ref{Name: name, Kind: kind, Target: "node", User: "ops", Stage: "ssh"}
	}
	store(bound("plain-key", vault.KindPrivateKey), plainPEM)
	store(bound("enc-key", vault.KindPrivateKey), encryptedPEM)
	store(bound("key-pass", vault.KindKeyPassphrase), []byte("key-pass"))
	store(bound("bad-key", vault.KindPrivateKey), []byte("not a private key"))

	// No private key reference is configured.
	target := covDirectTarget("node", "", "")
	if signer, raw, err := a.Files().directSigner(ctx, &target); err == nil || signer != nil || raw != nil || errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("missing key ref = %v, %v, %v", signer, raw, err)
	}
	// Missing vault item.
	target = covDirectTarget("node", "absent", "")
	if _, _, err := a.Files().directSigner(ctx, &target); errcode.Code(err) != errcode.CodeCapabilityUnavailable || !strings.Contains(err.Error(), "requires a private_key credential") {
		t.Fatalf("missing key item = %v", err)
	}
	// Malformed PEM.
	target = covDirectTarget("node", "bad-key", "")
	if _, _, err := a.Files().directSigner(ctx, &target); errcode.Code(err) != errcode.CodeCapabilityUnavailable || !strings.Contains(err.Error(), "could not be parsed") {
		t.Fatalf("malformed key = %v", err)
	}
	// Encrypted key without the passphrase credential.
	target = covDirectTarget("node", "enc-key", "")
	if _, _, err := a.Files().directSigner(ctx, &target); errcode.Code(err) != errcode.CodeCapabilityUnavailable || !strings.Contains(err.Error(), "requires a key_passphrase credential") {
		t.Fatalf("encrypted key without passphrase = %v", err)
	}
	// Encrypted key with its passphrase credential decrypts.
	target = covDirectTarget("node", "enc-key", "key-pass")
	signer, raw, err := a.Files().directSigner(ctx, &target)
	if err != nil || signer == nil || raw == nil {
		t.Fatalf("encrypted key = %v, %v, %v", signer, raw, err)
	}
	// Plain key parses without a passphrase and the signer is usable.
	target = covDirectTarget("node", "plain-key", "")
	signer, raw, err = a.Files().directSigner(ctx, &target)
	if err != nil || signer == nil || raw == nil {
		t.Fatalf("plain key = %v, %v, %v", signer, raw, err)
	}
	if signer.PublicKey() == nil {
		t.Fatal("signer has no public key")
	}
	if sig, err := signer.Sign(rand.Reader, []byte("payload")); err != nil || sig == nil {
		t.Fatalf("sign = %v, %v", sig, err)
	}
}

func TestCoverageDirectHelpersAndProtocolValidation(t *testing.T) {
	if token := randomDirectToken(); len(token) != 16 {
		t.Fatalf("random token = %q", token)
	}
	for _, bad := range []string{"", "-flag", "a b", "a\nb", "a'b", "a\"b", "a\\b", "a$b", "a`b", "a;b", "a&b", "a|b", "a<b", "a>b", "a(b", "a)b", "a{b", "a}b", "a[b", "a]b", "a*b", "a?b", "a!b", "a~b", "a\x7fb"} {
		if safeSSHAtom(bad) {
			t.Errorf("safeSSHAtom(%q) = true", bad)
		}
	}
	for _, good := range []string{"ops", "deploy_user", "user@example.com", "host.example:2200"} {
		if !safeSSHAtom(good) {
			t.Errorf("safeSSHAtom(%q) = false", good)
		}
	}
	detail := withPathDetail(map[string]string{"operation": "copy"}, "node", "/x")
	if detail["host"] != "node" || detail["path"] != "/x" || detail["operation"] != "copy" {
		t.Fatalf("withPathDetail = %+v", detail)
	}
	secret := []byte("secret")
	zeroDirectBytes(secret)
	for i, b := range secret {
		if b != 0 {
			t.Fatalf("byte %d not zeroed", i)
		}
	}

	remote := Target{Host: "node", Path: "/a"}
	other := Target{Host: "node2", Path: "/b"}
	base := TransferCopyRequest{Source: remote, Destination: other}
	cases := []struct {
		name string
		req  TransferCopyRequest
		want string
	}{
		{"empty", TransferCopyRequest{Source: remote, Destination: other}, ""},
		{"auto", func() TransferCopyRequest { r := base; r.Protocol = " auto "; return r }(), ""},
		{"direct resume", func() TransferCopyRequest { r := base; r.Protocol = "direct"; r.Resume = true; return r }(), errcode.CodeCapabilityUnavailable},
		{"direct retry", func() TransferCopyRequest { r := base; r.Protocol = "direct"; r.Retry = 1; return r }(), errcode.CodeCapabilityUnavailable},
		{"direct async", func() TransferCopyRequest { r := base; r.Protocol = "direct"; r.Async = true; return r }(), errcode.CodeCapabilityUnavailable},
		{"direct maxbytes", func() TransferCopyRequest { r := base; r.Protocol = "direct"; r.MaxBytes = 1; return r }(), errcode.CodeCapabilityUnavailable},
		{"direct local source", func() TransferCopyRequest { r := base; r.Protocol = "direct"; r.Source = Target{Path: "/a"}; return r }(), errcode.CodeCapabilityUnavailable},
		{"direct local dest", func() TransferCopyRequest {
			r := base
			r.Protocol = "direct"
			r.Destination = Target{Path: "/b"}
			return r
		}(), errcode.CodeCapabilityUnavailable},
		{"direct session source", func() TransferCopyRequest { r := base; r.Protocol = "direct"; r.Source.Session = "s"; return r }(), errcode.CodeCapabilityUnavailable},
		{"direct session dest", func() TransferCopyRequest { r := base; r.Protocol = "direct"; r.Destination.Session = "s"; return r }(), errcode.CodeCapabilityUnavailable},
		{"direct container", func() TransferCopyRequest { r := base; r.Protocol = "direct"; r.Source.Container = "web"; return r }(), errcode.CodeCapabilityUnavailable},
		{"direct pod", func() TransferCopyRequest { r := base; r.Protocol = "direct"; r.Destination.Pod = "p"; return r }(), errcode.CodeCapabilityUnavailable},
		{"scp resume", func() TransferCopyRequest { r := base; r.Protocol = "scp"; r.Resume = true; return r }(), errcode.CodeCapabilityUnavailable},
		{"scp async", func() TransferCopyRequest { r := base; r.Protocol = "scp"; r.Async = true; return r }(), errcode.CodeCapabilityUnavailable},
		{"scp maxbytes", func() TransferCopyRequest { r := base; r.Protocol = "scp"; r.MaxBytes = 1; return r }(), errcode.CodeCapabilityUnavailable},
		{"scp session", func() TransferCopyRequest { r := base; r.Protocol = "scp"; r.Source.Session = "s"; return r }(), errcode.CodeCapabilityUnavailable},
		{"scp container", func() TransferCopyRequest { r := base; r.Protocol = "scp"; r.Destination.Container = "web"; return r }(), errcode.CodeCapabilityUnavailable},
		{"scp pod", func() TransferCopyRequest { r := base; r.Protocol = "scp"; r.Source.Pod = "p"; return r }(), errcode.CodeCapabilityUnavailable},
		{"scp ok", func() TransferCopyRequest { r := base; r.Protocol = "SCP"; return r }(), ""},
		{"unknown", func() TransferCopyRequest { r := base; r.Protocol = "bogus"; return r }(), errcode.CodeInvalidArgument},
	}
	for _, tc := range cases {
		err := validateTransferProtocol(tc.req)
		if tc.want == "" && err != nil {
			t.Errorf("%s: unexpected error %v", tc.name, err)
		}
		if tc.want != "" && errcode.Code(err) != tc.want {
			t.Errorf("%s: error %v, want %s", tc.name, err, tc.want)
		}
	}

	// withTransferChannel round-trips through the context.
	ctx := withTransferChannel(context.Background(), TransferChannelSCP)
	if got := transferChannelOf(ctx); got != TransferChannelSCP {
		t.Fatalf("channel = %q", got)
	}
	if transferChannelOf(context.Background()) != "" {
		t.Fatal("plain context must have no channel")
	}
}
