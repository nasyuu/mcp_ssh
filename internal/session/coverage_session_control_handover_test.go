//go:build unix

package session_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/lease"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/sshtest"
	"mssh/internal/termx"
)

func TestCoverageManagerValidationAndAttachBranches(t *testing.T) {
	ctx := context.Background()

	// A nil attachment detaches without touching a session.
	var nilAttachment *session.Attachment
	nilAttachment.Detach()

	// Opening without a connection service is rejected up front.
	empty := session.NewManager(session.Options{})
	if _, err := empty.Open(ctx, session.OpenRequest{Spec: "node", Client: "cli/tester", ClientInfo: human}); err == nil {
		t.Fatal("Open without Connect succeeded")
	}

	f := newFixture(t)
	m := newManager(t, f)
	defer func() { _ = m.Close() }()

	// Input validation and dial failures.
	if _, err := m.Open(ctx, session.OpenRequest{Spec: "node", Client: "cli/tester", ClientInfo: human, TTL: -time.Second}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("negative TTL = %v", err)
	}
	if _, err := m.Open(ctx, session.OpenRequest{Spec: "no-such-host", Client: "cli/tester", ClientInfo: human}); err == nil {
		t.Fatal("Open to an unknown host succeeded")
	}

	// The per-client limit counts live sessions of the same client (the loop
	// body also runs for the first session when checking the second).
	limited := newManager(t, f, func(o *session.Options) { o.Limits.MaxSessionsPerClient = 1 })
	defer func() { _ = limited.Close() }()
	first, err := limited.Open(ctx, session.OpenRequest{Spec: "node", Client: "cli/tester", ClientInfo: human, Name: "limit-one"})
	if err != nil {
		t.Fatalf("open first: %v", err)
	}
	if _, err := limited.Open(ctx, session.OpenRequest{Spec: "node", Client: "cli/tester", ClientInfo: human, Name: "limit-two"}); errcode.Code(err) != errcode.CodeSessionBusy || !errors.Is(err, session.ErrLimit) {
		t.Fatalf("second open over limit = %v", err)
	}
	_ = first.Close()

	// A second session for another client opens while the loop sees the first.
	other, err := limited.Open(ctx, session.OpenRequest{Spec: "node", Client: "mcp/other", ClientInfo: policy.ClientInfo{Kind: "mcp", Name: "other"}, Name: "limit-other"})
	if err != nil {
		t.Fatalf("open other client: %v", err)
	}
	_ = other.Close()

	s, err := m.Open(ctx, session.OpenRequest{Spec: "node", Client: "cli/tester", ClientInfo: human, Name: "attach"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	// Attach errors: unknown session, zero Info falling back to Viewer,
	// conflicting write lease and a closed session.
	if _, err := m.Attach("s-missing", session.AttachOptions{Viewer: "x"}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("attach missing = %v", err)
	}
	a, err := m.Attach(s.ID, session.AttachOptions{Viewer: "cli/tester"})
	if err != nil {
		t.Fatalf("attach by viewer name: %v", err)
	}
	a.Detach()
	if _, err := m.AcquireControl(s.ID, human); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if _, err := m.Attach(s.ID, session.AttachOptions{Viewer: "operator", Info: humanOp, Write: true}); !errors.Is(err, lease.ErrTaken) {
		t.Fatalf("attach write while lease held = %v", err)
	}

	// Layer helpers on a base session reject invalid requests.
	if err := s.ExitLayer(ctx); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("ExitLayer at base = %v", err)
	}
	if err := s.ReturnTo(ctx, 5); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("ReturnTo out of range = %v", err)
	}
	if err := s.ReturnTo(ctx, 0); err != nil {
		t.Fatalf("ReturnTo current layer: %v", err)
	}
	if err := s.EnterLayer(ctx, session.EnterRequest{Kind: "bogus", User: "appuser", CredentialRef: "app-pw"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("EnterLayer invalid kind = %v", err)
	}
	if err := s.EnterLayer(ctx, session.EnterRequest{Kind: "su", CredentialRef: "app-pw"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("EnterLayer empty user = %v", err)
	}
	if err := s.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "appuser", CredentialRef: "missing-ref"}); errcode.Code(err) != errcode.CodeCredentialLocked || !strings.Contains(err.Error(), "credential not found") {
		t.Fatalf("EnterLayer unknown credential = %v", err)
	}

	// A denying privilege approver stops the layer change before credentials.
	denied := errors.New("privilege denied")
	approver := newManager(t, f, func(o *session.Options) {
		o.ApprovePrivilege = func(context.Context, *session.Session, session.EnterRequest) error { return denied }
	})
	defer func() { _ = approver.Close() }()
	sa, err := approver.Open(ctx, session.OpenRequest{Spec: "node", Client: "cli/tester", ClientInfo: human, Name: "approver"})
	if err != nil {
		t.Fatalf("open approver: %v", err)
	}
	if err := sa.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "appuser", CredentialRef: "app-pw"}); !errors.Is(err, denied) {
		t.Fatalf("EnterLayer denied = %v", err)
	}

	// Without a credential resolver the layer change is refused.
	noCreds := newManager(t, f, func(o *session.Options) { o.Creds = nil })
	defer func() { _ = noCreds.Close() }()
	sc, err := noCreds.Open(ctx, session.OpenRequest{Spec: "node", Client: "cli/tester", ClientInfo: human, Name: "nocreds"})
	if err != nil {
		t.Fatalf("open nocreds: %v", err)
	}
	if err := sc.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "appuser", CredentialRef: "app-pw"}); errcode.Code(err) != errcode.CodeCredentialLocked || !errors.Is(err, session.ErrCredential) {
		t.Fatalf("EnterLayer without creds = %v", err)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := m.Attach(s.ID, session.AttachOptions{Viewer: "tester", Info: human}); !errors.Is(err, session.ErrNotReady) {
		t.Fatalf("attach closed = %v", err)
	}
	if _, err := m.Observe(s.ID, human); !errors.Is(err, session.ErrNotReady) {
		t.Fatalf("observe closed = %v", err)
	}
	if err := s.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "appuser", CredentialRef: "app-pw"}); !errors.Is(err, session.ErrNotReady) {
		t.Fatalf("EnterLayer closed = %v", err)
	}
	if err := s.ReturnTo(ctx, 0); !errors.Is(err, session.ErrNotReady) {
		t.Fatalf("ReturnTo closed = %v", err)
	}
}

func TestCoverageControlLeaseAndHandoverBranches(t *testing.T) {
	f := newFixture(t)
	m := newManager(t, f)
	defer func() { _ = m.Close() }()
	s := openOwned(t, m, human, "control")
	defer func() { _ = s.Close() }()

	// No lease yet: Lease reports false and a write without a lease is
	// mapped to SESSION_TAKEN_OVER.
	if _, ok := s.Lease(); ok {
		t.Fatal("Lease reported a lease before any writer acquired control")
	}
	if err := s.Write("tester", 1, []byte("x\n")); errcode.Code(err) != errcode.CodeSessionTakenOver {
		t.Fatalf("Write without lease = %v", err)
	}

	// Unknown session ids are rejected by every control entry point.
	if _, err := m.AcquireControl("s-missing", human); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("AcquireControl missing = %v", err)
	}
	if err := m.ReleaseControl("s-missing", human); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("ReleaseControl missing = %v", err)
	}
	if _, err := m.RequestControl("s-missing", human, "x"); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("RequestControl missing = %v", err)
	}
	if err := m.CancelControlRequest("s-missing", "r-x", human); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("CancelControlRequest missing = %v", err)
	}
	if _, err := m.HandBack("s-missing", human, humanOp, ""); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("HandBack missing = %v", err)
	}
	if err := m.AcceptHandover("s-missing", "r-x", humanOp); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("AcceptHandover missing = %v", err)
	}
	if _, err := m.Observe("s-missing", human); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("Observe missing = %v", err)
	}
	if got := m.ControlRequests("s-missing"); got != nil {
		t.Fatalf("ControlRequests missing = %v", got)
	}
	if got := m.HandoverReports("s-missing"); got != nil {
		t.Fatalf("HandoverReports missing = %v", got)
	}

	// Another agent cannot acquire or observe without a transfer; with no
	// active lease its control request is refused as well.
	if _, err := m.AcquireControl(s.ID, agentA); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("agent acquire = %v", err)
	}
	if _, err := m.Observe(s.ID, agentA); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("agent observe = %v", err)
	}
	if _, err := m.RequestControl(s.ID, agentA, "reason"); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("agent request without lease = %v", err)
	}

	// The owner requests control without a lease: a direct grant.
	req, err := m.RequestControl(s.ID, human, "own")
	if err != nil || req.Status != session.TakeoverGranted || req.Mode != session.TakeoverDirect {
		t.Fatalf("owner direct request = %+v, %v", req, err)
	}
	// A second human is refused while the lease is live.
	if _, err := m.AcquireControl(s.ID, humanOp); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("acquire while held = %v", err)
	}
	// Renewing one's own lease takes the direct branch again.
	renew, err := m.RequestControl(s.ID, human, "renew")
	if err != nil || renew.Mode != session.TakeoverDirect {
		t.Fatalf("renew = %+v, %v", renew, err)
	}
	if got := m.PendingControllers(s.ID); len(got) != 0 {
		t.Fatalf("pending after granted request = %v", got)
	}

	// A non-owner agent queues behind the live lease.
	queued, err := m.RequestControl(s.ID, agentA, "queue")
	if err != nil || queued.Status != session.TakeoverPending || queued.Mode != session.TakeoverQueue {
		t.Fatalf("queued request = %+v, %v", queued, err)
	}
	if got := m.PendingControllers(s.ID); len(got) != 1 || got[0] != "agent-a" {
		t.Fatalf("PendingControllers = %v", got)
	}
	// Only the requester or a human may cancel it.
	if err := m.CancelControlRequest(s.ID, queued.ID, agentB); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("cancel by other agent = %v", err)
	}
	if err := m.CancelControlRequest(s.ID, queued.ID, agentA); err != nil {
		t.Fatalf("cancel by requester: %v", err)
	}
	if got := m.PendingControl(s.ID); len(got) != 0 {
		t.Fatalf("pending after cancel = %v", got)
	}
	if err := m.CancelControlRequest(s.ID, "r-nope", human); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("cancel unknown request = %v", err)
	}

	// A human forces the current holder out.
	forced, err := m.RequestControl(s.ID, humanOp, "forced")
	if err != nil || forced.Mode != session.TakeoverForce {
		t.Fatalf("force takeover = %+v, %v", forced, err)
	}
	// Releasing control grants the oldest live queued request and moves
	// ownership to that requester.
	next, err := m.RequestControl(s.ID, agentB, "next")
	if err != nil || next.Status != session.TakeoverPending {
		t.Fatalf("queued next = %+v, %v", next, err)
	}
	if err := m.ReleaseControl(s.ID, humanOp); err != nil {
		t.Fatalf("release control: %v", err)
	}
	got := m.ControlRequests(s.ID)
	if len(got) == 0 || got[len(got)-1].Status != session.TakeoverGranted || got[len(got)-1].Requester != "agent-b" {
		t.Fatalf("requests after release = %+v", got)
	}
	// The new owner can now observe and renew directly.
	if req, err := m.RequestControl(s.ID, agentB, "renew"); err != nil || req.Mode != session.TakeoverDirect {
		t.Fatalf("new owner renew = %+v, %v", req, err)
	}
	// Releasing as a non-holder is refused.
	if err := m.ReleaseControl(s.ID, agentA); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("release by non-holder = %v", err)
	}
	// Handover branches: non-holder handback, unauthorised cross-agent
	// transfer and a refusing transfer authoriser.
	if _, err := m.HandBack(s.ID, human, humanOp, ""); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("handback by non-holder = %v", err)
	}
	if _, err := m.HandBack(s.ID, agentA, humanOp, ""); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("handback without access = %v", err)
	}
	if _, err := m.HandBack(s.ID, agentB, agentA, ""); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("cross-agent transfer without authoriser = %v", err)
	}
	m.SetTransferAuthorizer(func(context.Context, policy.ClientInfo, policy.ClientInfo) error {
		return errors.New("not allowed")
	})
	if _, err := m.HandBack(s.ID, agentB, agentA, ""); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("cross-agent transfer refused by authoriser = %v", err)
	}
	m.SetTransferAuthorizer(nil)

	// A successful handback to a human, then acceptance and its error
	// branches: wrong report, wrong recipient, double acceptance.
	rep, err := m.HandBack(s.ID, agentB, humanOp, "note")
	if err != nil {
		t.Fatalf("handback: %v", err)
	}
	if err := m.AcceptHandover(s.ID, "r-wrong", humanOp); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("accept wrong report = %v", err)
	}
	if err := m.AcceptHandover(s.ID, rep.ID, agentA); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("accept as wrong client = %v", err)
	}
	if err := m.AcceptHandover(s.ID, rep.ID, humanOp); err != nil {
		t.Fatalf("accept handover: %v", err)
	}
	if err := m.AcceptHandover(s.ID, rep.ID, humanOp); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("accept accepted report = %v", err)
	}
	if reports := m.HandoverReports(s.ID); len(reports) == 0 || !reports[len(reports)-1].Verified {
		t.Fatalf("handover reports = %+v", reports)
	}
	if err := m.ReleaseControl(s.ID, humanOp); err != nil {
		t.Fatalf("release accepted control: %v", err)
	}
}

func TestCoverageHandoverExpiryAndPausedRefusal(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, map[string]sshtest.SuProfile{
		"appuser": {Password: "app-secret", Home: fhome(t)},
	})
	clock := time.Now()
	m := newManager(t, f, func(o *session.Options) {
		o.TakeoverQueueTTL = 30 * time.Millisecond
		o.TransferTTL = time.Minute
		o.Now = func() time.Time { return clock }
	})
	defer func() { _ = m.Close() }()

	// A queued request that expires before the holder releases control is
	// marked expired by grantNextLocked instead of being granted.
	s := openOwned(t, m, human, "expiry")
	defer func() { _ = s.Close() }()
	if _, err := m.AcquireControl(s.ID, human); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	q, err := m.RequestControl(s.ID, agentA, "late")
	if err != nil {
		t.Fatalf("queue: %v", err)
	}
	clock = clock.Add(time.Minute)
	if err := m.ReleaseControl(s.ID, human); err != nil {
		t.Fatalf("release: %v", err)
	}
	reqs := m.ControlRequests(s.ID)
	if len(reqs) == 0 || reqs[0].ID != q.ID || reqs[0].Status != session.TakeoverExpired {
		t.Fatalf("expired queue = %+v", reqs)
	}

	// Cross-agent transfers require the authoriser; a report offered to an
	// agent expires against the manager clock.
	s2 := openOwned(t, m, human, "transfer")
	defer func() { _ = s2.Close() }()
	if _, err := m.AcquireControl(s2.ID, human); err != nil {
		t.Fatalf("acquire s2: %v", err)
	}
	if _, err := m.HandBack(s2.ID, human, agentA, "cross"); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("handback to agent without authoriser = %v", err)
	}
	m.SetTransferAuthorizer(func(context.Context, policy.ClientInfo, policy.ClientInfo) error { return nil })
	rep, err := m.HandBack(s2.ID, human, agentA, "cross")
	if err != nil {
		t.Fatalf("handback to agent: %v", err)
	}
	clock = clock.Add(2 * time.Minute)
	if err := m.AcceptHandover(s2.ID, rep.ID, agentA); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("accept expired transfer = %v", err)
	}

	// A handback is refused when the live identity no longer matches the
	// top layer: after leaving the su shell directly the layer bookkeeping
	// still says appuser while the shell is back at ops.
	s3 := openOwned(t, m, human, "stale-layer")
	defer func() { _ = s3.Close() }()
	if _, err := m.AcquireControl(s3.ID, human); err != nil {
		t.Fatalf("acquire s3: %v", err)
	}
	if err := s3.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "appuser", CredentialRef: "app-pw"}); err != nil {
		t.Fatalf("appuser layer: %v", err)
	}
	if err := s3.Send([]byte("exit\n")); err != nil {
		t.Fatalf("send exit: %v", err)
	}
	if _, err := s3.Run(ctx, "echo sync", termx.RunOptions{Timeout: 5 * time.Second}); err != nil {
		t.Fatalf("sync after exit: %v", err)
	}
	if _, err := m.HandBack(s3.ID, human, humanOp, "check"); !errors.Is(err, session.ErrVerification) {
		t.Fatalf("handback with stale layer identity = %v", err)
	}
	if reports := m.HandoverReports(s3.ID); len(reports) == 0 || reports[len(reports)-1].Status != session.TransferPending || reports[len(reports)-1].Verified {
		t.Fatalf("refused handback report = %+v", reports)
	}

	// Closed sessions refuse control requests and handbacks; RequestControl
	// on a closed session fails before queueing.
	s4 := openOwned(t, m, human, "closed")
	if err := s4.Close(); err != nil {
		t.Fatalf("close s4: %v", err)
	}
	if _, err := m.RequestControl(s4.ID, human, "closed"); !errors.Is(err, session.ErrNotReady) {
		t.Fatalf("request on closed session = %v", err)
	}
	if _, err := m.HandBack(s4.ID, human, humanOp, "closed"); !errors.Is(err, session.ErrNotReady) {
		t.Fatalf("handback on closed session = %v", err)
	}
}

func TestCoverageControlErrorsAndObservationRedaction(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, map[string]sshtest.SuProfile{
		"ghost": {Password: "app-secret", Home: fhome(t), HideIdentity: true},
	})
	m := newManager(t, f, func(o *session.Options) {
		o.Redact = func(s string) string { return strings.ReplaceAll(s, "secret", "***") }
	})
	defer func() { _ = m.Close() }()
	s := openOwned(t, m, human, "errors")
	defer func() { _ = s.Close() }()
	if _, err := m.AcquireControl(s.ID, human); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	// A forced takeover invalidates writes made with the old epoch.
	forced, err := m.RequestControl(s.ID, humanOp, "force")
	if err != nil || forced.Mode != session.TakeoverForce {
		t.Fatalf("force = %+v, %v", forced, err)
	}
	if err := s.Write("tester", 1, []byte("stale\n")); errcode.Code(err) != errcode.CodeSessionTakenOver {
		t.Fatalf("stale epoch write = %v", err)
	}
	// A failed layer verification pauses writes and resizes for the holder.
	if err := s.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "ghost", CredentialRef: "ghost-pw"}); !errors.Is(err, session.ErrVerification) {
		t.Fatalf("ghost layer = %v", err)
	}
	cur, ok := s.Lease()
	if !ok {
		t.Fatal("no lease after takeover")
	}
	if err := s.Write(cur.Holder, cur.Epoch, []byte("paused\n")); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("paused write = %v", err)
	}
	if err := s.Resize(cur.Holder, cur.Epoch, 24, 80); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("paused resize = %v", err)
	}

	// Observation recent output is passed through the configured redactor.
	s2 := openOwned(t, m, human, "redact")
	defer func() { _ = s2.Close() }()
	if _, err := s2.Run(ctx, "echo secret-value", termx.RunOptions{Timeout: 5 * time.Second}); err != nil {
		t.Fatalf("run: %v", err)
	}
	obs, err := m.Observe(s2.ID, human)
	if err != nil {
		t.Fatalf("observe: %v", err)
	}
	defer obs.Detach()
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(string(obs.Recent()), "***-value") {
		if time.Now().After(deadline) {
			t.Fatalf("recent was not redacted: %q", obs.Recent())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if strings.Contains(string(obs.Recent()), "secret") {
		t.Fatalf("recent leaked the unredacted text: %q", obs.Recent())
	}

	// Write and Resize after close report the session as expired.
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := s.Write(cur.Holder, cur.Epoch, []byte("closed\n")); errcode.Code(err) != errcode.CodeSessionExpired {
		t.Fatalf("closed write = %v", err)
	}
	if err := s.Resize(cur.Holder, cur.Epoch, 24, 80); errcode.Code(err) != errcode.CodeSessionExpired {
		t.Fatalf("closed resize = %v", err)
	}
}
