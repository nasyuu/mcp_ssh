package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/approval"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/login"
	"mssh/internal/policy"
	"mssh/internal/shellparse"
	"mssh/internal/storage"
	"mssh/internal/task"
)

func TestAnalyzeSpecPrivilegeWrappersAndTruncate(t *testing.T) {
	cases := []struct {
		name string
		spec task.Spec
		priv policy.Privilege
	}{
		{"sudo to root", task.Spec{Argv: []string{"sudo", "-u", "root", "id"}}, policy.PrivilegeRoot},
		{"su to root", task.Spec{Argv: []string{"su", "root"}}, policy.PrivilegeRoot},
		{"su login shell", task.Spec{Argv: []string{"su", "-"}}, policy.PrivilegeRoot},
		{"su named user", task.Spec{Argv: []string{"su", "alice"}}, policy.PrivilegeSu},
	}
	for _, tc := range cases {
		got := analyzeSpec(tc.spec)
		if got.Priv != tc.priv || got.HighRisk {
			t.Fatalf("%s: analysis = %+v, want privilege %s", tc.name, got, tc.priv)
		}
	}

	// A non-root, non-login su target keeps the weaker su privilege.
	an := &shellparse.Analysis{Commands: []shellparse.Command{{Su: &shellparse.Su{User: "alice"}}}}
	if priv, high := escalation(an); priv != policy.PrivilegeSu || high {
		t.Fatalf("escalation = %s, %v", priv, high)
	}

	long := strings.Repeat("x", maxSummaryRunes+1)
	if got, want := truncateRunes(long, maxSummaryRunes), strings.Repeat("x", maxSummaryRunes)+"…"; got != want {
		t.Fatalf("truncateRunes = %q, want %q", got, want)
	}
}

func TestApprovalAndClientAdaptersFailOnClosedStore(t *testing.T) {
	ctx := context.Background()
	st, err := storage.Open(ctx, filepath.Join(t.TempDir(), "closed.db"))
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	approvals := newApprovalStore(st)
	clients := NewClientStore(st)
	if err := st.Close(); err != nil {
		t.Fatalf("close storage: %v", err)
	}

	if _, err := approvals.Pending(ctx); err == nil {
		t.Fatal("pending on closed store must fail")
	}
	if _, err := approvals.List(ctx); err == nil {
		t.Fatal("list on closed store must fail")
	}
	if _, err := approvals.MarkUsed(ctx, "missing", time.Now()); err == nil {
		t.Fatal("mark used on closed store must fail")
	}
	if _, err := clients.List(ctx); err == nil {
		t.Fatal("client list on closed store must fail")
	}
	// Revocation of a missing approval reports the store lookup error.
	if _, err := approvals.Decide(ctx, "missing", approval.StatusRevoked, "bob", "audit", time.Now()); err == nil {
		t.Fatal("revoking a missing approval must fail")
	}
}

func TestUnavailableAppAndPrivilegeChecks(t *testing.T) {
	ctx := context.Background()
	a := &App{snap: &config.Snapshot{}}

	if _, err := a.NewSession(ctx, SessionRequest{}); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("new session without services = %v", err)
	}
	if _, err := a.QueryAudit(ctx, policy.ClientInfo{Human: true}, AuditQuery{}); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("audit query without services = %v", err)
	}

	approve := a.privilegeApprover(host.Target{Name: "node"})
	for _, kind := range []string{"sudo", "root", "su"} {
		if _, err := approve(ctx, login.PrivilegeRequest{Kind: kind, User: "ops"}); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("privilege %q without engine = %v", kind, err)
		}
	}

	profile := config.LoginProfile{Name: "root", Steps: []config.LoginStep{{Action: "exec"}, {Action: "sudo", User: "root"}}}
	err := a.authorizeProfile(ctx, policy.ClientInfo{Human: true}, &host.Target{Name: "node"}, profile)
	if errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("profile without engine = %v", err)
	}
}
