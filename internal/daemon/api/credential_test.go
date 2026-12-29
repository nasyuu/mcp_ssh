package api_test

import (
	"strings"
	"testing"

	"mssh/internal/audit"
	"mssh/internal/errcode"
	"mssh/internal/ipc"
	"mssh/internal/vault"
)

func changeInput(name string) map[string]any {
	return map[string]any{"ref": vault.Ref{Name: name, Kind: vault.KindPassword, Target: "node", User: "ops", Stage: "ssh"}, "passphrase": []byte(masterPass), "secret": []byte("fixture-SENTINEL")}
}

func TestAddCredentialBoundAndPrivate(t *testing.T) {
	h := startHarness(t)
	ctx := t.Context()
	req := changeInput("spare")
	wantCode(t, call(t, h.mcp, ctx, "credential.add", req, nil), ipc.CodeUnauthorized)
	req["passphrase"] = []byte("bad")
	wantCode(t, call(t, h.cli, ctx, "credential.add", req, nil), errcode.CodeAuthFailed)
	req["passphrase"] = []byte(masterPass)
	mustCall(t, h.cli, ctx, "credential.add", req, nil)
	req["secret"] = []byte("unexpected")
	wantCode(t, call(t, h.cli, ctx, "credential.add", req, nil), errcode.CodeFileConflict)
	if err := h.app.Lock("manual"); err != nil {
		t.Fatal(err)
	}
	wantCode(t, call(t, h.cli, ctx, "credential.add", changeInput("locked"), nil), errcode.CodeCredentialLocked)
	if err := h.app.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	got, err := h.app.Credentials().ResolveNamed(ctx, "node", "spare", vault.KindPassword, "ops", "ssh")
	defer vault.Wipe(got)
	if err != nil || string(got) != "fixture-SENTINEL" {
		t.Fatal("secret did not survive reopen or was overwritten")
	}
	var log strings.Builder
	if err := h.app.Audit().Export(ctx, &log, audit.FormatMarkdown, audit.Filter{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "credential.add") || strings.Contains(log.String(), "fixture-SENTINEL") || strings.Contains(log.String(), masterPass) {
		t.Fatal("unsafe or missing audit")
	}
}

func TestRotateCredentialExactBinding(t *testing.T) {
	h := startHarness(t)
	ctx := t.Context()
	req := changeInput("node-pw")
	wantCode(t, call(t, h.mcp, ctx, "credential.rotate", req, nil), ipc.CodeUnauthorized)
	wantCode(t, call(t, h.cli, ctx, "credential.rotate", changeInput("absent"), nil), errcode.CodeNotFound)
	bad := changeInput("node-pw")
	ref := bad["ref"].(vault.Ref)
	ref.Stage = "su"
	bad["ref"] = ref
	wantCode(t, call(t, h.cli, ctx, "credential.rotate", bad, nil), errcode.CodePermissionDenied)
	check := func(want string) {
		t.Helper()
		got, err := h.app.Credentials().ResolveNamed(ctx, "node", "node-pw", vault.KindPassword, "ops", "ssh")
		defer vault.Wipe(got)
		if err != nil || string(got) != want {
			t.Fatal("incorrect bound value")
		}
	}
	check("ops-pass")
	mustCall(t, h.cli, ctx, "credential.rotate", req, nil)
	check("fixture-SENTINEL")
}

func TestDeleteCredentialProtectsReferences(t *testing.T) {
	h := startHarness(t)
	ctx := t.Context()
	req := changeInput("spare")
	mustCall(t, h.cli, ctx, "credential.add", req, nil)
	delete(req, "secret")
	wantCode(t, call(t, h.mcp, ctx, "credential.delete", req, nil), ipc.CodeUnauthorized)
	wantCode(t, call(t, h.cli, ctx, "credential.delete", req, nil), errcode.CodeInvalidArgument)
	req["confirm"] = true
	req["passphrase"] = []byte("incorrect")
	wantCode(t, call(t, h.cli, ctx, "credential.delete", req, nil), errcode.CodeAuthFailed)
	req["passphrase"] = []byte(masterPass)
	for _, r := range []vault.Ref{
		{Name: "node-pw", Kind: vault.KindPassword, Target: "node", User: "ops", Stage: "ssh"},
		{Name: "app-pw", Kind: vault.KindPassword, Target: "node", User: "appuser", Stage: "su"},
	} {
		err := call(t, h.cli, ctx, "credential.delete", map[string]any{"ref": r, "confirm": true, "passphrase": []byte(masterPass)}, nil)
		wantCode(t, err, errcode.CodeFileConflict)
		if !strings.Contains(err.Error(), "1 reference") {
			t.Fatal("missing impact count")
		}
	}
	mustCall(t, h.cli, ctx, "credential.delete", req, nil)
	got, err := h.app.Credentials().ResolveNamed(ctx, "node", "spare", vault.KindPassword, "ops", "ssh")
	defer vault.Wipe(got)
	if err == nil {
		t.Fatal("deleted value still resolves")
	}
}
