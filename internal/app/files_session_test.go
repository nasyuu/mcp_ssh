package app_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/pkg/sftp"

	"mssh/internal/app"
	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/session"
)

func TestFileSessionCannotFallBack(t *testing.T) {
	f := newFixtureWithSFTP(t, "", "operations", false)
	a := openApp(t, f)
	ctx := t.Context()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	file := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(op string, err error) {
		t.Helper()
		if errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Errorf("%s: expected invalid target, got %v", op, err)
		}
	}
	for _, host := range []string{"", "localhost", "local"} {
		target := app.Target{Host: host, Session: "missing", Path: file}
		_, err := a.Files().Preview(ctx, who, app.FilePreviewRequest{Target: target, Mode: "head"})
		check("preview "+host, err)
	}
	_, err := a.Files().History(ctx, who, app.FileHistoryRequest{Target: app.Target{Host: "node", Session: " ", Path: file}})
	check("blank session", err)
	dest := app.Target{Session: "missing", Path: file + ".copy"}
	src := app.Target{Path: file}
	_, err = a.Files().TransferCopy(ctx, who, app.TransferCopyRequest{Source: src, Destination: dest, Async: true})
	check("async transfer", err)
	if len(a.TransferJobs("")) != 0 {
		t.Error("invalid job was queued")
	}
	dest.Path = file + ".moved"
	check("move", a.Files().Move(ctx, who, app.FileMoveRequest{From: src, To: dest}))
	if _, err := os.Stat(file); err != nil {
		t.Fatal("source changed")
	}
}

func TestSessionFileReadRequiresLiveLoginLease(t *testing.T) {
	f := newFixtureWithSFTP(t, "", "operations", false)
	a := openApp(t, f)
	ctx := t.Context()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	s, err := a.NewSession(ctx, app.SessionRequest{Spec: "node", Client: f.human})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(f.env.Root(), "home", "ops", "only-ops")
	if err := os.WriteFile(file, []byte("login-layer"), 0600); err != nil {
		t.Fatal(err)
	}
	target := app.Target{Host: "node", Session: string(s.ID), Path: "/only-ops"}
	read := func(who policy.ClientInfo, want string) {
		t.Helper()
		p, err := a.Files().Preview(ctx, who, app.FilePreviewRequest{Target: target, Mode: "head", Lines: 1})
		if errcode.Code(err) != want || (want != "" && p != nil) || (want == "" && (p == nil || p.Content != "login-layer")) {
			t.Fatalf("read: got %v, want %q", err, want)
		}
	}
	read(f.human, errcode.CodePermissionDenied)
	if _, err := a.Sessions().AcquireControl(s.ID, f.human); err != nil {
		t.Fatal(err)
	}
	read(f.human, "")
	read(policy.ClientInfo{Name: "another", Kind: "cli", Human: true}, errcode.CodePermissionDenied)
	target.Host = "other"
	read(f.human, errcode.CodePermissionDenied)
	target.Host = "node"
	resolved, err := a.Hosts().Resolve("node", host.Call{})
	if err != nil {
		t.Fatal(err)
	}
	called := false
	err = a.Sessions().ReadLoginFiles(ctx, s.ID, f.human, resolved, func(ch *sftp.Client) error {
		if _, err := ch.Stat("/only-ops"); err != nil {
			return err
		}
		called = true
		a.Sessions().RevokeAllLeases("test")
		return nil
	})
	if !called || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("lost lease during read: %v", err)
	}
	read(f.human, errcode.CodePermissionDenied)
	if _, err := a.Sessions().AcquireControl(s.ID, f.human); err != nil {
		t.Fatal(err)
	}
	a.SetConfirmHuman(func(_ context.Context, c policy.ClientInfo, _ app.Subject) (bool, error) { return c.Human, nil })
	if err := s.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "appuser", CredentialRef: "app-pw"}); err != nil {
		t.Fatal(err)
	}
	read(f.human, errcode.CodeCapabilityUnavailable)
}
