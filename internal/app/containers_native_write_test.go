package app_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"mssh/internal/app"
	"mssh/internal/approval"
	"mssh/internal/audit"
	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

const allowNativeWrite = `
policies:
  - name: allow-native-write
    effect: allow
    match:
      actions: [container_native.write]
`

const allowNativeWriteAndPrivileged = allowNativeWrite + `
  - name: allow-privileged
    effect: allow
    match:
      actions: [container.privileged]
`

func detachTrue() *bool {
	v := true
	return &v
}

// TestNativeWriteRequiresIndependentAuthorization proves writes through the
// local engine API need their own container_native.write grant, never the
// ordinary container.write grant, and never fall back to the CLI (Q100, Q140).
func TestNativeWriteRequiresIndependentAuthorization(t *testing.T) {
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	req := container.RunRequest{Name: "web", Image: "nginx:1.25", Detach: detachTrue()}

	eng := newNativeEngine(t)
	a, logFile := openNativeApp(t, eng.socket, "")
	if _, err := a.Containers().NativeContainerRun(ctx, agent, "local", "", req, ""); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("default native run = %v, want permission denied", err)
	}
	if eng.requestCount() != 0 {
		t.Fatalf("denied native run reached the engine: %d requests", eng.requestCount())
	}
	if got := cliLog(t, logFile); got != "" {
		t.Fatalf("denied native run fell back to the CLI: %q", got)
	}

	engCli := newNativeEngine(t)
	aCli, cliOnlyLog := openNativeApp(t, engCli.socket, `
policies:
  - name: allow-cli-write
    effect: allow
    match:
      actions: [container.write]
`)
	if _, err := aCli.Containers().NativeContainerCreate(ctx, agent, "local", "", req, ""); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("container.write must not grant native write: %v", err)
	}
	if err := aCli.Containers().NativeContainerAction(ctx, agent, "local", "", "start", "web", nil, ""); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("container.write must not grant native action: %v", err)
	}
	if engCli.requestCount() != 0 {
		t.Fatalf("engine reached without native write grant: %d", engCli.requestCount())
	}
	if got := cliLog(t, cliOnlyLog); got != "" {
		t.Fatalf("native write fell back to the CLI: %q", got)
	}

	engAllow := newNativeEngine(t)
	aAllow, allowLog := openNativeApp(t, engAllow.socket, allowNativeWrite)
	id, err := aAllow.Containers().NativeContainerRun(ctx, agent, "local", "", req, "")
	if err != nil || id != "new123" {
		t.Fatalf("native run = %q, %v", id, err)
	}
	if got := engAllow.paths; len(got) != 2 || got[0] != "POST /containers/create" || got[1] != "POST /containers/new123/start" {
		t.Fatalf("engine requests = %v", got)
	}
	created, err := aAllow.Containers().NativeContainerCreate(ctx, agent, "local", "", req, "")
	if err != nil || created != "new123" {
		t.Fatalf("native create = %q, %v", created, err)
	}
	if err := aAllow.Containers().NativeContainerAction(ctx, agent, "local", "", "stop", "new123", map[string]any{"timeout": 5}, ""); err != nil {
		t.Fatalf("native stop = %v", err)
	}
	if got := cliLog(t, allowLog); got != "" {
		t.Fatalf("native writes must not invoke the CLI: %q", got)
	}
	if ctx.Err() != nil {
		t.Fatal(ctx.Err())
	}
}

// TestNativeWriteRejectsSensitiveMountAndPrivilege proves privileged flags,
// sensitive mounts and secret-like environment variables still require the
// separate container.privileged grant and reach no engine before approval (Q140).
func TestNativeWriteRejectsSensitiveMountAndPrivilege(t *testing.T) {
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}

	eng := newNativeEngine(t)
	a, logFile := openNativeApp(t, eng.socket, allowNativeWrite)
	cases := []container.RunRequest{
		{Name: "priv", Image: "alpine", Privileged: true},
		{Name: "mount", Image: "alpine", Mounts: []container.MountSpec{{Type: "bind", Source: "/etc", Target: "/hostetc"}}},
		{Name: "env", Image: "alpine", Env: []string{"API_TOKEN=topsecret"}},
	}
	for i, req := range cases {
		if _, err := a.Containers().NativeContainerRun(ctx, agent, "local", "", req, ""); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("case %d sensitive run = %v, want permission denied", i, err)
		}
	}
	if eng.requestCount() != 0 {
		t.Fatalf("sensitive native runs reached the engine: %d", eng.requestCount())
	}
	if got := cliLog(t, logFile); got != "" {
		t.Fatalf("sensitive native runs fell back to the CLI: %q", got)
	}

	engOK := newNativeEngine(t)
	aOK, _ := openNativeApp(t, engOK.socket, allowNativeWriteAndPrivileged)
	if _, err := aOK.Containers().NativeContainerRun(ctx, agent, "local", "", cases[1], ""); err != nil {
		t.Fatalf("granted sensitive run = %v", err)
	}
	if engOK.requestCount() == 0 {
		t.Fatal("granted sensitive run never reached the engine")
	}
}

// TestNativeWriteLocalOnly proves native writes refuse non-local hosts before
// any engine request or CLI call (Q100).
func TestNativeWriteLocalOnly(t *testing.T) {
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	eng := newNativeEngine(t)
	a, logFile := openNativeApp(t, eng.socket, allowNativeWrite)

	for _, host := range []string{"node", "127.0.0.1"} {
		if _, err := a.Containers().NativeContainerCreate(ctx, agent, host, "", container.RunRequest{Name: "web", Image: "nginx"}, ""); errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("native create on %q = %v, want invalid argument", host, err)
		}
		if err := a.Containers().NativeContainerAction(ctx, agent, host, "", "start", "web", nil, ""); errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("native action on %q = %v, want invalid argument", host, err)
		}
	}
	if eng.requestCount() != 0 {
		t.Fatalf("remote host native write reached the local engine: %d", eng.requestCount())
	}
	if got := cliLog(t, logFile); got != "" {
		t.Fatalf("remote host native write invoked the CLI: %q", got)
	}
}

// TestNativeWriteApprovalAndAudit covers the per-action ask flow: the first
// call asks, no engine request happens, and the approved retry with the same
// approval id executes and is audited (Q100, Q140).
func TestNativeWriteApprovalAndAudit(t *testing.T) {
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	eng := newNativeEngine(t)
	a, _ := openNativeApp(t, eng.socket, `
policies:
  - name: ask-native-write
    effect: ask
    match:
      actions: [container_native.write]
`)
	req := container.RunRequest{Name: "web", Image: "nginx:1.25", Detach: detachTrue()}
	_, err := a.Containers().NativeContainerRun(ctx, agent, "local", "", req, "")
	var need *app.ApprovalRequiredError
	if !errors.As(err, &need) || need.ApprovalID == "" {
		t.Fatalf("native run should ask approval, got %v", err)
	}
	if eng.requestCount() != 0 {
		t.Fatalf("request reached the engine before approval: %d", eng.requestCount())
	}
	if _, err := a.Approvals().Decide(ctx, need.ApprovalID, approval.Approver{ID: "boss", Human: true}, true, "ok"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	id, err := a.Containers().NativeContainerRun(ctx, agent, "local", "", req, need.ApprovalID)
	if err != nil || id != "new123" {
		t.Fatalf("approved native run = %q, %v", id, err)
	}
	if eng.requestCount() != 2 {
		t.Fatalf("approved run engine requests = %d, want 2", eng.requestCount())
	}
	var sb strings.Builder
	if err := a.Audit().Export(ctx, &sb, audit.FormatMarkdown, audit.Filter{}); err != nil {
		t.Fatal(err)
	}
	out := sb.String()
	if !strings.Contains(out, "container_native.write") || !strings.Contains(out, "approved") {
		t.Fatalf("audit export missing native write decision: %s", out)
	}
	if strings.Contains(out, "topsecret") {
		t.Fatal("audit export leaked a secret")
	}
}

// TestNativeWriteErrorsAndCancellation proves engine failures keep their
// codes and that a cancelled context stops before any engine request.
func TestNativeWriteErrorsAndCancellation(t *testing.T) {
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	eng := newNativeEngine(t)
	a, logFile := openNativeApp(t, eng.socket, allowNativeWrite)

	if err := a.Containers().NativeContainerAction(ctx, agent, "local", "", "start", "missing", nil, ""); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("missing container start = %v, want not found", err)
	}
	if err := a.Containers().NativeContainerAction(ctx, agent, "local", "", "start", "broken", nil, ""); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("broken container start = %v, want unavailable", err)
	}
	if err := a.Containers().NativeContainerAction(ctx, agent, "local", "", "explode", "web", nil, ""); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unsupported native action = %v, want invalid argument", err)
	}

	before := eng.requestCount()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := a.Containers().NativeContainerRun(cancelled, agent, "local", "", container.RunRequest{Name: "web", Image: "nginx"}, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled native run = %v, want context canceled", err)
	}
	if eng.requestCount() != before {
		t.Fatalf("cancelled run reached the engine: %d -> %d", before, eng.requestCount())
	}
	if got := cliLog(t, logFile); got != "" {
		t.Fatalf("native write errors fell back to the CLI: %q", got)
	}
}

// TestNativeWriteMatchesCLIExitCodes compares native write validation and
// error codes with the CLI container path so both transports report the same
// error code and process exit status (Q100, Q140).
func TestNativeWriteMatchesCLIExitCodes(t *testing.T) {
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}

	cliApp, _ := openContainerApp(t)
	eng := newNativeEngine(t)
	nativeApp, _ := openNativeApp(t, eng.socket, allowNativeWrite)

	cliRunErr := func() error {
		_, err := cliApp.Containers().ContainerRun(ctx, agent, "local", "", container.RunRequest{Name: "web"}, "")
		return err
	}()
	nativeRunErr := func() error {
		_, err := nativeApp.Containers().NativeContainerRun(ctx, agent, "local", "", container.RunRequest{Name: "web"}, "")
		return err
	}()
	cliOpErr := cliApp.Containers().ContainerAction(ctx, agent, "local", "", "explode", "web", nil, "")
	nativeOpErr := nativeApp.Containers().NativeContainerAction(ctx, agent, "local", "", "explode", "web", nil, "")

	for _, pair := range []struct {
		name        string
		cli, native error
	}{
		{"run without image", cliRunErr, nativeRunErr},
		{"unsupported action", cliOpErr, nativeOpErr},
	} {
		if pair.cli == nil || pair.native == nil {
			t.Fatalf("%s: expected errors, got cli=%v native=%v", pair.name, pair.cli, pair.native)
		}
		if errcode.Code(pair.cli) != errcode.Code(pair.native) {
			t.Fatalf("%s: code cli=%s native=%s", pair.name, errcode.Code(pair.cli), errcode.Code(pair.native))
		}
		if errcode.ExitCode(pair.cli) != errcode.ExitCode(pair.native) {
			t.Fatalf("%s: exit code cli=%d native=%d", pair.name, errcode.ExitCode(pair.cli), errcode.ExitCode(pair.native))
		}
	}
}
