package app_test

import (
	"context"
	"testing"

	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/vault"
)

func covCredRef(name, user, stage string) vault.Ref {
	return vault.Ref{Name: name, Kind: vault.KindPassword, Target: "node", User: user, Stage: stage}
}

func TestCoverageCredentialChangeValidation(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, "")
	a := openApp(t, f)
	if a.CredentialBackend() != "file" {
		t.Fatalf("backend = %q", a.CredentialBackend())
	}
	good := covCredRef("cov-new", "ops", "ssh")
	req := cred.ChangeRequest{Ref: good, Secret: []byte("s"), Passphrase: []byte(masterPass)}

	// Non-cli and non-human callers cannot change credentials.
	if err := a.ChangeCredential(ctx, f.agent, "add", req); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("agent add = %v", err)
	}
	web := policy.ClientInfo{Kind: "web", Name: "operator", Human: true}
	if err := a.ChangeCredential(ctx, web, "add", req); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("web add = %v", err)
	}
	// Locked store refuses before touching the vault.
	if err := a.ChangeCredential(ctx, f.human, "add", req); errcode.Code(err) != errcode.CodeCredentialLocked {
		t.Fatalf("locked add = %v", err)
	}
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}

	bad := req
	bad.Ref.Name = ""
	if err := a.ChangeCredential(ctx, f.human, "add", bad); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("invalid binding = %v", err)
	}
	big := req
	big.Secret = make([]byte, 65537)
	if err := a.ChangeCredential(ctx, f.human, "add", big); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("oversized secret = %v", err)
	}
	noSecret := cred.ChangeRequest{Ref: good}
	if err := a.ChangeCredential(ctx, f.human, "add", noSecret); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("add without secret = %v", err)
	}
	delNoConfirm := cred.ChangeRequest{Ref: good, Secret: []byte("s")}
	if err := a.ChangeCredential(ctx, f.human, "delete", delNoConfirm); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("delete without confirm = %v", err)
	}
	delWithSecret := cred.ChangeRequest{Ref: good, Confirm: true, Secret: []byte("s")}
	if err := a.ChangeCredential(ctx, f.human, "delete", delWithSecret); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("delete with secret = %v", err)
	}

	// Host and binding checks.
	missing := req
	missing.Ref.Target = "missing-host"
	if err := a.ChangeCredential(ctx, f.human, "add", missing); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("unknown host = %v", err)
	}
	wrongUser := req
	wrongUser.Ref.User = "other"
	if err := a.ChangeCredential(ctx, f.human, "add", wrongUser); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("ssh user mismatch = %v", err)
	}
	// Sudo stage is allowed to bind a different user on the same host.
	sudoUser := req
	sudoUser.Ref.User = "other"
	sudoUser.Ref.Stage = "sudo"
	if err := a.ChangeCredential(ctx, f.human, "add", sudoUser); err != nil {
		t.Fatalf("sudo add = %v", err)
	}
	if err := a.ChangeCredential(ctx, f.human, "delete", cred.ChangeRequest{Ref: sudoUser.Ref, Confirm: true, Passphrase: []byte(masterPass)}); err != nil {
		t.Fatalf("sudo delete = %v", err)
	}
}

func TestCoverageCredentialChangeOutcomes(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, "")
	a := openApp(t, f)
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	ref := covCredRef("cov-out", "ops", "ssh")
	add := cred.ChangeRequest{Ref: ref, Secret: []byte("s1"), Passphrase: []byte(masterPass)}

	if err := a.ChangeCredential(ctx, f.human, "add", add); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := a.ChangeCredential(ctx, f.human, "add", add); errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("duplicate add = %v", err)
	}
	wrongPass := cred.ChangeRequest{Ref: covCredRef("cov-wrong", "ops", "ssh"), Secret: []byte("s"), Passphrase: []byte("wrong")}
	if err := a.ChangeCredential(ctx, f.human, "add", wrongPass); errcode.Code(err) != errcode.CodeAuthFailed {
		t.Fatalf("add wrong pass = %v", err)
	}
	rotateWrong := cred.ChangeRequest{Ref: ref, Secret: []byte("s2"), Passphrase: []byte("wrong")}
	if err := a.ChangeCredential(ctx, f.human, "rotate", rotateWrong); errcode.Code(err) != errcode.CodeAuthFailed {
		t.Fatalf("rotate wrong pass = %v", err)
	}
	rotateMissing := cred.ChangeRequest{Ref: covCredRef("cov-missing", "ops", "ssh"), Secret: []byte("s2"), Passphrase: []byte(masterPass)}
	if err := a.ChangeCredential(ctx, f.human, "rotate", rotateMissing); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("rotate missing = %v", err)
	}
	rotate := cred.ChangeRequest{Ref: ref, Secret: []byte("s2"), Passphrase: []byte(masterPass)}
	if err := a.ChangeCredential(ctx, f.human, "rotate", rotate); err != nil {
		t.Fatalf("rotate: %v", err)
	}
	// A structurally valid binding whose user contains a vault separator is
	// rejected by the vault reference validation.
	invalidRef := cred.ChangeRequest{Ref: covCredRef("cov-bad", "bad|user", "sudo"), Secret: []byte("s"), Passphrase: []byte(masterPass)}
	if err := a.ChangeCredential(ctx, f.human, "add", invalidRef); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("invalid ref = %v", err)
	}
	// Unknown operation.
	unknown := cred.ChangeRequest{Ref: ref, Secret: []byte("s"), Passphrase: []byte(masterPass)}
	if err := a.ChangeCredential(ctx, f.human, "rename", unknown); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unknown op = %v", err)
	}
	// Delete bindings that do not match, are missing, or use a wrong passphrase.
	unbound := cred.ChangeRequest{Ref: covCredRef("cov-out", "other", "sudo"), Confirm: true, Passphrase: []byte(masterPass)}
	if err := a.ChangeCredential(ctx, f.human, "delete", unbound); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("unbound delete = %v", err)
	}
	delMissing := cred.ChangeRequest{Ref: covCredRef("cov-absent", "ops", "ssh"), Confirm: true, Passphrase: []byte(masterPass)}
	if err := a.ChangeCredential(ctx, f.human, "delete", delMissing); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("delete missing = %v", err)
	}
	delWrong := cred.ChangeRequest{Ref: ref, Confirm: true, Passphrase: []byte("wrong")}
	if err := a.ChangeCredential(ctx, f.human, "delete", delWrong); errcode.Code(err) != errcode.CodeAuthFailed {
		t.Fatalf("delete wrong pass = %v", err)
	}
	// app-pw is used by the login profile, so the facade reports a conflict.
	appPW := vault.Ref{Name: "app-pw", Kind: vault.KindPassword, Target: "node", User: "appuser", Stage: "su"}
	delUsed := cred.ChangeRequest{Ref: appPW, Confirm: true, Passphrase: []byte(masterPass)}
	err := a.ChangeCredential(ctx, f.human, "delete", delUsed)
	if errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("delete referenced = %v", err)
	}
	del := cred.ChangeRequest{Ref: ref, Confirm: true, Passphrase: []byte(masterPass)}
	if err := a.ChangeCredential(ctx, f.human, "delete", del); err != nil {
		t.Fatalf("delete: %v", err)
	}
}
