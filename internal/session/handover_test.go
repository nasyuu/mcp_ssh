package session_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/sshtest"
	"mssh/internal/termx"
)

var (
	agentA  = policy.ClientInfo{Kind: "mcp", Name: "agent-a", Human: false}
	agentB  = policy.ClientInfo{Kind: "mcp", Name: "agent-b", Human: false}
	humanOp = policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}
)

func openOwned(t *testing.T, m *session.Manager, owner policy.ClientInfo, name string) *session.Session {
	t.Helper()
	s, err := m.Open(context.Background(), session.OpenRequest{
		Spec: "node", Call: host.Call{User: "ops"}, Client: owner.Name, ClientInfo: owner, Name: name,
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return s
}

func attach(t *testing.T, m *session.Manager, s *session.Session, who policy.ClientInfo, write bool) *session.Attachment {
	t.Helper()
	a, err := m.Attach(s.ID, session.AttachOptions{Viewer: who.Name, Write: write, Info: who})
	if err != nil {
		t.Fatalf("attach(%s write=%v): %v", who.Name, write, err)
	}
	return a
}

// collect reads from ch for up to d and returns what arrived.
func collect(ch <-chan []byte, d time.Duration) []byte {
	var buf bytes.Buffer
	deadline := time.After(d)
	for {
		select {
		case b, ok := <-ch:
			if !ok {
				return buf.Bytes()
			}
			buf.Write(b)
		case <-deadline:
			return buf.Bytes()
		}
	}
}

func waitFor(t *testing.T, ch <-chan []byte, want string, d time.Duration) {
	t.Helper()
	deadline := time.Now().Add(d)
	var buf bytes.Buffer
	for {
		if strings.Contains(buf.String(), want) {
			return
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			t.Fatalf("did not receive %q; got %q", want, buf.String())
		}
		select {
		case b, ok := <-ch:
			if !ok {
				t.Fatalf("output closed before %q; got %q", want, buf.String())
			}
			buf.Write(b)
		case <-time.After(remaining):
			t.Fatalf("timed out waiting for %q; got %q", want, buf.String())
		}
	}
}

func TestObserversSeeLiveOutputButNotSecrets(t *testing.T) {
	f := newFixture(t, map[string]sshtest.SuProfile{"appuser": {Password: "app-secret", Home: fhome(t)}})
	m := newManager(t, f)
	s := openOwned(t, m, agentA, "shared")
	defer func() { _ = s.Close() }()
	writer := attach(t, m, s, agentA, true)
	defer writer.Detach()

	observer, err := m.Observe(s.ID, humanOp)
	if err != nil {
		t.Fatalf("human observer rejected: %v", err)
	}
	defer observer.Detach()
	if err := observer.Write([]byte("id\n")); err == nil || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("observer write: %v", err)
	}
	go func() {
		_, _ = s.Run(context.Background(), "echo visible-ok", termx.RunOptions{Timeout: 5 * time.Second})
	}()
	waitFor(t, observer.Output(), "visible-ok", 5*time.Second)

	// An authentication window hides both the typed secret and the echo.
	if err := writer.WriteSecret([]byte("su appuser\n")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, observer.Output(), "Password:", 5*time.Second)
	collect(observer.Output(), 200*time.Millisecond)
	if err := writer.WriteSecret([]byte("app-secret\n")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, observer.Output(), "[input hidden]", 5*time.Second)
	out := collect(observer.Output(), 2*time.Second)
	if bytes.Contains(out, []byte("app-secret")) {
		t.Fatalf("observer saw the secret: %q", out)
	}
	if bytes.Contains(observer.Recent(), []byte("app-secret")) {
		t.Fatal("recent history contains the secret")
	}
}

func TestCrossAgentIsolationByDefault(t *testing.T) {
	f := newFixture(t)
	m := newManager(t, f)
	s := openOwned(t, m, agentA, "owned")
	defer func() { _ = s.Close() }()
	if _, err := m.Observe(s.ID, agentB); err == nil || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("other agent observed the session: %v", err)
	}
	if _, err := m.Attach(s.ID, session.AttachOptions{Viewer: agentB.Name, Write: true, Info: agentB}); err == nil || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("other agent attached for write: %v", err)
	}
	if _, err := m.RequestControl(s.ID, agentB, "please"); err == nil {
		t.Fatal("other agent requested control")
	}
	// The owner and verified humans are not isolated.
	if _, err := m.Observe(s.ID, agentA); err != nil {
		t.Fatalf("owner observe: %v", err)
	}
	if _, err := m.Observe(s.ID, humanOp); err != nil {
		t.Fatalf("human observe: %v", err)
	}
}

func TestLeaseExpiryInvalidatesOldWriter(t *testing.T) {
	f := newFixture(t)
	m := newManager(t, f, func(o *session.Options) { o.LeaseTTL = 300 * time.Millisecond })
	s := openOwned(t, m, agentA, "leased")
	defer func() { _ = s.Close() }()
	a := attach(t, m, s, agentA, true)
	defer a.Detach()
	if err := a.Write([]byte("")); err != nil {
		t.Fatalf("first write: %v", err)
	}
	time.Sleep(500 * time.Millisecond)
	b := attach(t, m, s, humanOp, true)
	defer b.Detach()
	err := a.Write([]byte("echo stale\n"))
	if err == nil || errcode.Code(err) != errcode.CodeSessionTakenOver {
		t.Fatalf("stale writer accepted: %v", err)
	}
	if err := b.Write([]byte("")); err != nil {
		t.Fatalf("new holder write: %v", err)
	}
}

func TestHumanForceTakeoverKeepsRunningCommand(t *testing.T) {
	f := newFixture(t)
	m := newManager(t, f)
	s := openOwned(t, m, agentA, "busy")
	defer func() { _ = s.Close() }()
	a := attach(t, m, s, agentA, true)
	defer a.Detach()

	var wg sync.WaitGroup
	wg.Add(1)
	var res termx.RunResult
	var runErr error
	go func() {
		defer wg.Done()
		res, runErr = s.Run(context.Background(), "sleep 1; echo still-running", termx.RunOptions{Timeout: 10 * time.Second})
	}()
	time.Sleep(300 * time.Millisecond)

	req, err := m.RequestControl(s.ID, humanOp, "operator intervention")
	if err != nil {
		t.Fatalf("force takeover: %v", err)
	}
	if req.Status != session.TakeoverGranted || req.Mode != session.TakeoverForce {
		t.Fatalf("request = %+v", req)
	}
	if err := a.Write([]byte("echo late\n")); err == nil || errcode.Code(err) != errcode.CodeSessionTakenOver {
		t.Fatalf("old writer still writes: %v", err)
	}
	h := attach(t, m, s, humanOp, true)
	defer h.Detach()
	wg.Wait()
	if runErr != nil {
		t.Fatalf("running command failed after takeover: %v", runErr)
	}
	if res.ExitCode == nil || *res.ExitCode != 0 || !strings.Contains(res.Output, "still-running") {
		t.Fatalf("running command lost: %+v", res)
	}
	if _, err := s.Run(context.Background(), "whoami", termx.RunOptions{Timeout: 5 * time.Second}); err != nil {
		t.Fatalf("new holder cannot run: %v", err)
	}
}

func TestAgentTakeoverQueueIsOrderedAndExpirable(t *testing.T) {
	f := newFixture(t)
	m := newManager(t, f, func(o *session.Options) { o.TakeoverQueueTTL = 400 * time.Millisecond })
	s := openOwned(t, m, agentA, "queued")
	defer func() { _ = s.Close() }()
	a := attach(t, m, s, agentA, true)
	// Agent B may not seize the session, but it may ask.
	rb, err := m.RequestControl(s.ID, agentB, "handover please")
	if err != nil {
		t.Fatalf("agent request: %v", err)
	}
	if rb.Status != session.TakeoverPending {
		t.Fatalf("agent request granted immediately: %+v", rb)
	}
	if len(m.PendingControl(s.ID)) != 1 {
		t.Fatal("request not queued")
	}
	// Owner releases; the queued request is granted in order.
	if err := m.ReleaseControl(s.ID, agentA); err != nil {
		t.Fatal(err)
	}
	a.Detach()
	if got := m.PendingControl(s.ID); len(got) != 0 {
		t.Fatalf("queue after release: %+v", got)
	}
	// The requester attaches with write and now holds the lease.
	b := attach(t, m, s, agentB, true)
	defer b.Detach()
	if err := b.Write([]byte("")); err != nil {
		t.Fatalf("granted requester cannot write: ReleaseControl granted to %v: %v", rb.ID, err)
	}
	// Agent A no longer owns the session, so it can only queue behind B;
	// another agent queues behind A.
	rb2, err := m.RequestControl(s.ID, agentA, "give it back")
	if err != nil {
		t.Fatalf("second request: %v", err)
	}
	agentC := policy.ClientInfo{Kind: "mcp", Name: "agent-c"}
	rc, err := m.RequestControl(s.ID, agentC, "me too")
	if err != nil {
		t.Fatalf("third request: %v", err)
	}
	if rb2.Status != session.TakeoverPending || rc.Status != session.TakeoverPending {
		t.Fatalf("requests = %+v %+v", rb2, rc)
	}
	a.Detach()
	if err := m.ReleaseControl(s.ID, agentB); err != nil {
		t.Fatal(err)
	}
	b.Detach()
	// Order is preserved: A got control, C is still waiting.
	if got := m.ControlRequests(s.ID); len(got) != 3 || got[1].Status != session.TakeoverGranted || got[2].Status != session.TakeoverPending {
		t.Fatalf("requests = %+v", got)
	}
	// Requests time out while nobody releases.
	time.Sleep(700 * time.Millisecond)
	m.ExpireHandovers(m.Now())
	if len(m.PendingControl(s.ID)) != 0 {
		t.Fatalf("expired request still pending: %+v", m.PendingControl(s.ID))
	}
	if got := m.ControlRequests(s.ID); got[2].Status != session.TakeoverExpired {
		t.Fatalf("requests = %+v", got)
	}
	// A cancelled request never gets control.
	rc2, err := m.RequestControl(s.ID, agentC, "again")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.CancelControlRequest(s.ID, rc2.ID, agentC); err != nil {
		t.Fatal(err)
	}
	if err := m.ReleaseControl(s.ID, agentA); err != nil {
		t.Fatal(err)
	}
	if got := m.ControlRequests(s.ID); got[3].Status != session.TakeoverCancelled {
		t.Fatalf("requests = %+v", got)
	}
}

func TestHandBackVerifiesLayersAndMasksSummary(t *testing.T) {
	f := newFixture(t, map[string]sshtest.SuProfile{"appuser": {Password: "app-secret", Home: fhome(t)}})
	m := newManager(t, f, func(o *session.Options) {
		o.Redact = func(s string) string { return strings.ReplaceAll(s, "app-secret", "***") }
	})
	ctx := context.Background()
	s, err := m.Open(ctx, session.OpenRequest{Spec: "node", Call: host.Call{User: "ops"}, Client: agentA.Name, ClientInfo: agentA, Name: "layered", Prepare: suAppuser(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	a := attach(t, m, s, agentA, true)
	defer a.Detach()
	if _, err := s.Run(ctx, "echo token=app-secret visible", termx.RunOptions{Timeout: 5 * time.Second}); err != nil {
		t.Fatal(err)
	}

	report, err := m.HandBack(s.ID, agentA, humanOp, "fixing the deploy")
	if err != nil {
		t.Fatalf("hand back: %v", err)
	}
	if !report.Verified || report.VerifiedUser != "appuser" || len(report.Layers) != 2 || report.Note != "fixing the deploy" {
		t.Fatalf("report = %+v", report)
	}
	if strings.Contains(report.Summary, "app-secret") || !strings.Contains(report.Summary, "***") {
		t.Fatalf("summary not masked: %q", report.Summary)
	}
	// The operator reviews and accepts; the agent loses control.
	if err := m.AcceptHandover(s.ID, report.ID, humanOp); err != nil {
		t.Fatalf("accept: %v", err)
	}
	if err := a.Write([]byte("echo late\n")); err == nil || errcode.Code(err) != errcode.CodeSessionTakenOver {
		t.Fatalf("agent still writes after hand back: %v", err)
	}
	h := attach(t, m, s, humanOp, true)
	defer h.Detach()
	res, err := s.Run(ctx, "whoami", termx.RunOptions{Timeout: 5 * time.Second})
	if err != nil || strings.TrimSpace(res.Output) != "appuser" {
		t.Fatalf("operator run: %+v %v", res, err)
	}
}

func TestCrossAgentTransferNeedsAuthorisationAndAcceptance(t *testing.T) {
	f := newFixture(t)
	m := newManager(t, f, func(o *session.Options) {
		o.TransferTTL = 300 * time.Millisecond
	})
	s := openOwned(t, m, agentA, "transfer")
	defer func() { _ = s.Close() }()
	a := attach(t, m, s, agentA, true)
	defer a.Detach()

	if _, err := m.HandBack(s.ID, agentA, agentB, "take it"); err == nil || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("unauthorised cross-agent transfer accepted: %v", err)
	}
	m.SetTransferAuthorizer(func(_ context.Context, from, to policy.ClientInfo) error {
		if !to.Human && from.Name != agentA.Name {
			return errors.New("unexpected")
		}
		return nil
	})
	rep, err := m.HandBack(s.ID, agentA, agentB, "authorised handover")
	if err != nil {
		t.Fatalf("authorised transfer: %v", err)
	}
	if rep.Status != session.TransferPending {
		t.Fatalf("status = %q", rep.Status)
	}
	// Until the recipient reviews the report nobody holds control.
	if err := a.Write([]byte("echo x\n")); err == nil {
		t.Fatal("sender still writes during a pending transfer")
	}
	if _, err := m.Attach(s.ID, session.AttachOptions{Viewer: agentB.Name, Write: true, Info: agentB}); err == nil {
		t.Fatal("recipient attached before accepting")
	}
	// Recipient accepts; it now owns the session.
	if err := m.AcceptHandover(s.ID, rep.ID, agentB); err != nil {
		t.Fatalf("accept: %v", err)
	}
	b := attach(t, m, s, agentB, true)
	defer b.Detach()
	if err := b.Write([]byte("")); err != nil {
		t.Fatalf("recipient write: %v", err)
	}
	// The sender may not observe any more.
	if _, err := m.Observe(s.ID, agentA); err == nil || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("sender still observes: %v", err)
	}
	_ = s.Close()
}

func TestUnacceptedTransferExpiresAndReverts(t *testing.T) {
	f := newFixture(t)
	m := newManager(t, f, func(o *session.Options) {
		o.TransferTTL = 300 * time.Millisecond
		o.TakeoverQueueTTL = 300 * time.Millisecond
	})
	m.SetTransferAuthorizer(func(context.Context, policy.ClientInfo, policy.ClientInfo) error { return nil })
	s := openOwned(t, m, agentB, "will-expire")
	defer func() { _ = s.Close() }()
	a := attach(t, m, s, agentB, true)
	defer a.Detach()
	rep, err := m.HandBack(s.ID, agentB, agentA, "try")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != session.TransferPending {
		t.Fatalf("status = %q", rep.Status)
	}
	time.Sleep(600 * time.Millisecond)
	m.ExpireHandovers(m.Now())
	reports := m.HandoverReports(s.ID)
	if len(reports) != 1 || reports[0].Status != session.TransferExpired {
		t.Fatalf("reports = %+v", reports)
	}
	// The recipient never accepted: it keeps no access and the owner can
	// take control again.
	if _, err := m.Observe(s.ID, agentA); err == nil {
		t.Fatal("unaccepted recipient kept access")
	}
	if _, err := m.RequestControl(s.ID, agentB, "reclaim"); err != nil {
		t.Fatalf("owner reclaim: %v", err)
	}
}

func TestReleaseControlEnforcesTransferAuthAndUpdatesClientInfo(t *testing.T) {
	f := newFixture(t)
	m := newManager(t, f)
	owner := policy.ClientInfo{ID: "id-a", Name: "agent-a", Kind: "mcp"}
	denied := policy.ClientInfo{ID: "id-b", Name: "agent-b", Kind: "mcp"}
	allowed := policy.ClientInfo{ID: "id-c", Name: "agent-c", Kind: "mcp"}
	m.SetTransferAuthorizer(func(_ context.Context, _, to policy.ClientInfo) error {
		if to.Name == "agent-b" {
			return errcode.New(errcode.CodePermissionDenied, "not authorized")
		}
		return nil
	})
	s := openOwned(t, m, owner, "s1")
	defer func() { _ = s.Close() }()
	a := attach(t, m, s, owner, true)
	defer a.Detach()
	if _, err := m.RequestControl(s.ID, denied, "unauth"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RequestControl(s.ID, allowed, "auth"); err != nil {
		t.Fatal(err)
	}
	if err := m.ReleaseControl(s.ID, owner); err != nil {
		t.Fatal(err)
	}
	// Unauthorized agent-b must be skipped; authorized agent-c receives lease and full ClientInfo.
	if got := s.Client(); got.Name != "agent-c" || got.ID != "id-c" {
		t.Fatalf("session Client() after release = %+v, want agent-c (id-c)", got)
	}
	if _, err := m.Observe(s.ID, denied); err == nil {
		t.Fatal("unauthorized agent-b gained access after release")
	}
}
