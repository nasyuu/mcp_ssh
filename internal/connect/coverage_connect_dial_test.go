package connect_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"mssh/internal/config"
	"mssh/internal/connect"
	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/policy"
)

func TestCoverageConnectDialFreshIsExclusiveAndClosesOnRelease(t *testing.T) {
	f := newFixture(t, config.ModeOperations)
	svc := f.service(t)
	conn, err := svc.DialFresh(context.Background(), "bastion", host.Call{}, human)
	if err != nil {
		t.Fatalf("DialFresh: %v", err)
	}
	if conn.Identity.User != "ops" || len(conn.Path) != 1 {
		t.Fatalf("identity = %+v path=%v", conn.Identity, conn.Path)
	}
	res, err := conn.Exec(context.Background(), "whoami", nil)
	if err != nil || strings.TrimSpace(res.Stdout) != "ops" {
		t.Fatalf("Exec on fresh connection = %+v %v", res, err)
	}
	proc, err := conn.StartExec(context.Background(), "whoami", nil)
	if err != nil {
		t.Fatalf("StartExec: %v", err)
	}
	if res, err := proc.Wait(); err != nil || strings.TrimSpace(res.Stdout) != "ops" {
		t.Fatalf("StartExec wait = %+v %v", res, err)
	}
	if err := conn.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	// An unpooled release closes the transport, so a later Exec is refused
	// at the connection-state gate rather than hitting a dead socket.
	if _, err := conn.Exec(context.Background(), "whoami", nil); !errors.Is(err, errcode.ErrSessionExpired) {
		t.Fatalf("Exec after Release = %v", err)
	}
	if _, err := conn.StartExec(context.Background(), "whoami", nil); !errors.Is(err, errcode.ErrSessionExpired) {
		t.Fatalf("StartExec after Release = %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("Close after Release: %v", err)
	}
	if _, err := conn.Conn.NewSession(); err == nil {
		t.Fatal("released fresh transport is still usable")
	}
}

func TestCoverageConnectApprovalPaths(t *testing.T) {
	f := newFixture(t, config.ModeOperations)
	f.cfg.Policies = []config.Policy{{Name: "ask-app1", Effect: "ask", Match: config.Match{Hosts: []string{"app1"}}, Shell: config.LevelL3}}

	// Ask without an approval callback fails before any credential is touched.
	svc := f.service(t)
	if _, err := svc.Dial(context.Background(), "app1", host.Call{}, human); !errors.Is(err, errcode.ErrApprovalRequired) {
		t.Fatalf("Dial(ask, no approver) = %v", err)
	}
	if len(f.secrets.resolved()) != 0 {
		t.Fatalf("credentials resolved before approval: %v", f.secrets.resolved())
	}

	// A rejected approval returns the approver's error and still never dials.
	rejected := errors.New("user declined")
	var gotDecision policy.Decision
	var gotRequest policy.Request
	svc = f.service(t, func(o *connect.Options) {
		o.Approve = func(_ context.Context, d policy.Decision, req policy.Request) error {
			gotDecision = d
			gotRequest = req
			return rejected
		}
	})
	if _, err := svc.Dial(context.Background(), "app1", host.Call{}, human); !errors.Is(err, rejected) {
		t.Fatalf("Dial(approval rejected) = %v", err)
	}
	if gotDecision.Effect != policy.Ask || gotRequest.Host.Name != "app1" || gotRequest.Identity != "deploy" || !strings.Contains(gotRequest.Credential, "password:app1-pw") {
		t.Fatalf("approval saw decision=%+v request=%+v", gotDecision, gotRequest)
	}
	if len(f.secrets.resolved()) != 0 {
		t.Fatalf("credentials resolved after rejection: %v", f.secrets.resolved())
	}

	// An approved dial proceeds and uses the bound credentials.
	approved := 0
	svc = f.service(t, func(o *connect.Options) {
		o.Approve = func(context.Context, policy.Decision, policy.Request) error {
			approved++
			return nil
		}
	})
	conn, err := svc.Dial(context.Background(), "app1", host.Call{}, human)
	if err != nil {
		t.Fatalf("Dial(approved): %v", err)
	}
	defer func() { _ = conn.Close() }()
	if approved != 1 {
		t.Fatalf("approvals = %d", approved)
	}
	if conn.Decision.Effect != policy.Ask {
		t.Fatalf("decision recorded = %+v", conn.Decision)
	}
}

func TestCoverageConnectNilPolicyAndResolutionErrors(t *testing.T) {
	f := newFixture(t, config.ModeOperations)
	// A service without a policy engine allows every target (tests/tools only).
	svc := connect.New(connect.Options{
		Hosts:          f.registry,
		Creds:          f.secrets,
		KnownHostsFile: f.known,
		Timeout:        5 * time.Second,
	})
	if _, err := svc.Dial(context.Background(), "missing", host.Call{}, human); !errors.Is(err, errcode.ErrHostNotFound) {
		t.Fatalf("Dial(missing host) = %v", err)
	}
	conn, err := svc.Dial(context.Background(), "bastion", host.Call{}, human)
	if err != nil {
		t.Fatalf("Dial(nil policy): %v", err)
	}
	if conn.Decision.Effect != policy.Allow {
		t.Fatalf("nil-policy decision = %+v", conn.Decision)
	}
	_ = conn.Close()

	// Keepalive can be changed at runtime and applies to subsequent dials.
	svc2 := f.service(t)
	svc2.SetKeepalive(2*time.Second, 4)
	svc2.SetKeepalive(0, 0)
	conn, err = svc2.Dial(context.Background(), "bastion", host.Call{}, human)
	if err != nil {
		t.Fatalf("Dial after SetKeepalive: %v", err)
	}
	_ = conn.Close()
}
