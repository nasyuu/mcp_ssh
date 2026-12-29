package sshx

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestCoverageKeepaliveFailures(t *testing.T) {
	if got := keepaliveFailures(0); got != DefaultKeepaliveFailures {
		t.Errorf("keepaliveFailures(0) = %d, want %d", got, DefaultKeepaliveFailures)
	}
	if got := keepaliveFailures(-3); got != DefaultKeepaliveFailures {
		t.Errorf("keepaliveFailures(-3) = %d, want %d", got, DefaultKeepaliveFailures)
	}
	if got := keepaliveFailures(4); got != 4 {
		t.Errorf("keepaliveFailures(4) = %d, want 4", got)
	}
}

func testPrivateKeyPEM(t *testing.T) []byte {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(block)
}

func TestBuildAuthMethodsRejectsBadCertificateAndAgentConfigs(t *testing.T) {
	ctx := context.Background()
	keyPEM := testPrivateKeyPEM(t)
	copyKey := func() []byte { return append([]byte(nil), keyPEM...) }
	_, _, err := buildAuthMethods(ctx, []AuthMethod{{Type: AuthCertificate, KeyData: copyKey(), Certificate: []byte("not-a-cert")}}, MapSecrets{})
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("bad certificate error = %v", err)
	}
	signer, err := ssh.ParsePrivateKey(keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = buildAuthMethods(ctx, []AuthMethod{{Type: AuthCertificate, KeyData: copyKey(), Certificate: signer.PublicKey().Marshal()}}, MapSecrets{})
	if err == nil || !strings.Contains(err.Error(), "not an SSH certificate") {
		t.Fatalf("plain public key as certificate error = %v", err)
	}
	otherPriv, err := ssh.ParsePrivateKey(testPrivateKeyPEM(t))
	if err != nil {
		t.Fatal(err)
	}
	mismatch := (&ssh.Certificate{
		CertType: ssh.UserCert, Key: otherPriv.PublicKey(),
		SignatureKey: otherPriv.PublicKey(),
		Signature:    &ssh.Signature{Format: ssh.KeyAlgoED25519, Blob: []byte("sig")},
	}).Marshal()
	_, _, err = buildAuthMethods(ctx, []AuthMethod{{Type: AuthCertificate, KeyData: copyKey(), Certificate: mismatch}}, MapSecrets{})
	if err == nil || !strings.Contains(err.Error(), "different public key") {
		t.Fatalf("mismatched certificate error = %v", err)
	}
	valid := (&ssh.Certificate{
		CertType: ssh.UserCert, Key: signer.PublicKey(),
		SignatureKey: signer.PublicKey(),
		Signature:    &ssh.Signature{Format: ssh.KeyAlgoED25519, Blob: []byte("sig")},
	}).Marshal()
	out, closers, err := buildAuthMethods(ctx, []AuthMethod{{Type: AuthCertificate, KeyData: copyKey(), Certificate: valid}}, MapSecrets{})
	if err != nil || len(out) != 1 || len(closers) != 0 {
		t.Fatalf("valid certificate auth = %d methods, %d closers, err %v", len(out), len(closers), err)
	}
	if _, _, err := buildAuthMethods(ctx, []AuthMethod{{Type: AuthAgent}}, MapSecrets{}); err == nil || !strings.Contains(err.Error(), "agent socket") {
		t.Fatalf("empty agent socket error = %v", err)
	}
	if _, _, err := buildAuthMethods(ctx, []AuthMethod{{Type: AuthAgent, AgentSocket: "/nonexistent/mssh-agent.sock"}}, MapSecrets{}); err == nil || !strings.Contains(err.Error(), "ssh-agent unavailable") {
		t.Fatalf("missing agent socket error = %v", err)
	}
	if _, _, err := buildAuthMethods(ctx, []AuthMethod{{Type: "unsupported"}}, MapSecrets{}); err == nil || !strings.Contains(err.Error(), "unsupported auth type") {
		t.Fatalf("unknown auth type error = %v", err)
	}
}
