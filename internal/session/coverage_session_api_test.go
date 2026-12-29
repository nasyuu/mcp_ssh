//go:build unix

package session_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/session"
	"mssh/internal/sshtest"
	"mssh/internal/termx"
	"mssh/internal/vault"
)

func TestCoverageSessionAccessorsSendAndClose(t *testing.T) {
	f := newFixture(t)
	m := newManager(t, f)
	ctx := context.Background()
	s, err := m.Open(ctx, session.OpenRequest{Spec: "node", Client: "cli/tester", ClientInfo: human, Name: "api"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if got := s.Client(); got.Name != "tester" || !got.Human {
		t.Fatalf("client = %+v", got)
	}
	if s.Shell() == nil {
		t.Fatal("shell is nil")
	}
	snap := s.Snapshot()
	if snap.ID != s.ID || snap.Name != "api" || snap.Status != session.StatusReady {
		t.Fatalf("snapshot = %+v", snap)
	}
	done := s.Done()
	select {
	case <-done:
		t.Fatal("done channel closed for a ready session")
	default:
	}
	if err := s.Send([]byte("echo send-one\n")); err != nil {
		t.Fatalf("send: %v", err)
	}
	if err := s.SendSecret([]byte("echo hidden\n")); err != nil {
		t.Fatalf("send secret: %v", err)
	}
	// Listing applies the client, host and status filters.
	if got := m.List(session.Filter{Client: "cli/tester"}); len(got) != 1 {
		t.Fatalf("list by client = %d", len(got))
	}
	if got := m.List(session.Filter{Client: "other", Host: "node", Status: session.StatusReady}); len(got) != 0 {
		t.Fatalf("list by other client = %d", len(got))
	}
	if got := m.List(session.Filter{Host: "node", Status: session.StatusReady}); len(got) != 1 {
		t.Fatalf("list by host/status = %d", len(got))
	}
	if got := m.List(session.Filter{Host: "elsewhere"}); len(got) != 0 {
		t.Fatalf("list by wrong host = %d", len(got))
	}
	if got := m.List(session.Filter{Status: session.StatusClosed}); len(got) != 0 {
		t.Fatalf("list by closed status = %d", len(got))
	}
	// SetConnect swaps the connection service without affecting live sessions.
	m.SetConnect(f.conn)
	// Closing twice is idempotent and closes the done channel.
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	select {
	case <-done:
	default:
		t.Fatal("done channel not closed after Close")
	}
	if err := s.Send([]byte("x")); errcode.Code(err) != errcode.CodeSessionExpired {
		t.Fatalf("send after close = %v", err)
	}
	if err := s.SendSecret([]byte("x")); errcode.Code(err) != errcode.CodeSessionExpired {
		t.Fatalf("send secret after close = %v", err)
	}
	if s.Shell() != nil {
		t.Fatal("shell after close must be nil")
	}
	if _, err := s.Run(ctx, "echo x", termx.RunOptions{Timeout: time.Second}); errcode.Code(err) != errcode.CodeSessionExpired {
		t.Fatalf("run after close = %v", err)
	}

	// Done called for the first time after close returns an already closed channel.
	s2, err := m.Open(ctx, session.OpenRequest{Spec: "node", Client: "cli/tester", ClientInfo: human, Name: "closed-first"})
	if err != nil {
		t.Fatalf("open second: %v", err)
	}
	if err := s2.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s2.Done():
	default:
		t.Fatal("Done after close must be closed")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCoverageSessionPausedRejectsWrites(t *testing.T) {
	f := newFixture(t, map[string]sshtest.SuProfile{
		"appuser": {Password: "app-secret", Home: fhome(t)},
		"ghost":   {Password: "app-secret", Home: fhome(t), HideIdentity: true},
	})
	m := newManager(t, f)
	defer func() { _ = m.Close() }()
	ctx := context.Background()
	s, err := m.Open(ctx, session.OpenRequest{Spec: "node", Client: "cli/tester", ClientInfo: human})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := s.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "ghost", CredentialRef: "ghost-pw"}); !errors.Is(err, session.ErrVerification) {
		t.Fatalf("unverified layer = %v", err)
	}
	if s.CanWrite() {
		t.Fatal("paused session must not be writable")
	}
	if err := s.Send([]byte("x")); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("send paused = %v", err)
	}
	if err := s.SendSecret([]byte("x")); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("send secret paused = %v", err)
	}
	if _, err := s.Run(ctx, "echo x", termx.RunOptions{Timeout: time.Second}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("run paused = %v", err)
	}

	// A wrong su password leaves the identity unchanged and fails verification.
	if err := f.creds.Store(ctx, vault.Ref{Name: "wrong-pw", Kind: vault.KindPassword, Target: "node", User: "appuser", Stage: "su"}, []byte("wrong"), cred.StoreOptions{}); err != nil {
		t.Fatalf("store wrong credential: %v", err)
	}
	s2, err := m.Open(ctx, session.OpenRequest{Spec: "node", Client: "cli/tester", ClientInfo: human, Name: "wrong-pass"})
	if err != nil {
		t.Fatalf("open second: %v", err)
	}
	if err := s2.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "appuser", CredentialRef: "wrong-pw"}); !errors.Is(err, session.ErrVerification) {
		t.Fatalf("wrong password layer = %v", err)
	}
	if s2.CanWrite() {
		t.Fatal("wrong password must pause writes")
	}
}

func TestCoverageManagerPollingLoop(t *testing.T) {
	f := newFixture(t)
	m := newManager(t, f, func(o *session.Options) { o.Poll = 10 * time.Millisecond })
	ctx := context.Background()
	s, err := m.Open(ctx, session.OpenRequest{Spec: "node", Client: "cli/tester", ClientInfo: human})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	// Let the polling loop run at least one health/reclaim pass, then close.
	time.Sleep(50 * time.Millisecond)
	_ = s
	if err := m.Close(); err != nil {
		t.Fatalf("close manager: %v", err)
	}
}
