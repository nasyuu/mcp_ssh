package app_test

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

// covApp2EchoListener starts a loopback TCP echo server for tunnel tests.
func covApp2EchoListener(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("echo listener: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				_, _ = io.Copy(c, c)
			}(c)
		}
	}()
	return ln
}

// covApp2DialEcho dials a tunnel and verifies bytes pass through unchanged.
func covApp2DialEcho(t *testing.T, addr, payload string) error {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte(payload)); err != nil {
		return err
	}
	buf := make([]byte, len(payload))
	if _, err := io.ReadFull(c, buf); err != nil {
		return err
	}
	if string(buf) != payload {
		return errors.New("echo payload mismatch: " + string(buf))
	}
	return nil
}

// TestCovApp2ForwardExecuteValidation covers the request validation and
// ownership checks of the forwarding facade.
func TestCovApp2ForwardExecuteValidation(t *testing.T) {
	a, _ := covApp2ContainerApp(t)
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}
	f := a.Forward()

	if _, err := f.Execute(ctx, agent, wire.ForwardRequest{Action: "list"}); err != nil {
		t.Fatalf("list: %v", err)
	}
	if _, err := f.Execute(ctx, agent, wire.ForwardRequest{Action: "bogus"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unknown action should be invalid, got %v", err)
	}
	if _, err := f.Execute(ctx, agent, wire.ForwardRequest{Action: "close"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("close without id should be invalid, got %v", err)
	}
	if _, err := f.Execute(ctx, agent, wire.ForwardRequest{Action: "close", ID: "missing"}); err == nil {
		t.Fatal("closing an unknown tunnel should fail")
	}

	echo := covApp2EchoListener(t)
	target := echo.Addr().String()
	cases := []struct {
		name string
		req  wire.ForwardRequest
		want string
	}{
		{"missing target", wire.ForwardRequest{Action: "open", Mode: "local"}, errcode.CodeInvalidArgument},
		{"unknown mode", wire.ForwardRequest{Action: "open", Mode: "bogus", Target: target}, errcode.CodeInvalidArgument},
		{"bad port", wire.ForwardRequest{Action: "open", Mode: "local", Target: target, Port: -1}, errcode.CodeInvalidArgument},
		{"ttl too large", wire.ForwardRequest{Action: "open", Mode: "local", Target: target, TTLSeconds: 100000}, errcode.CodeInvalidArgument},
		{"remote local host", wire.ForwardRequest{Action: "open", Mode: "remote", Host: "localhost", RemoteListen: "127.0.0.1:1", LocalTarget: target}, errcode.CodeInvalidArgument},
		{"remote no host", wire.ForwardRequest{Action: "open", Mode: "remote"}, errcode.CodeInvalidArgument},
		{"socks local host", wire.ForwardRequest{Action: "open", Mode: "socks5", Host: "local"}, errcode.CodeInvalidArgument},
		{"socks no host", wire.ForwardRequest{Action: "open", Mode: "socks5"}, errcode.CodeInvalidArgument},
		{"unknown host", wire.ForwardRequest{Action: "open", Mode: "local", Host: "ghost", Target: target}, errcode.CodeHostNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.Execute(ctx, agent, tc.req)
			if got := errcode.Code(err); got != tc.want {
				t.Fatalf("code = %q, want %q (err=%v)", got, tc.want, err)
			}
		})
	}

	// A tunnel owned by another client cannot be closed by a non-human.
	resp, err := f.Execute(ctx, agent, wire.ForwardRequest{Action: "open", Mode: "local", Target: target})
	if err != nil || resp.Tunnel == nil {
		t.Fatalf("open: %v, %+v", err, resp)
	}
	other := policy.ClientInfo{Kind: "mcp", Name: "agent-b"}
	if _, err := f.Execute(ctx, other, wire.ForwardRequest{Action: "close", ID: resp.Tunnel.ID}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("foreign close should be denied, got %v", err)
	}
	// A human may close another client's tunnel.
	human := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}
	if _, err := f.Execute(ctx, human, wire.ForwardRequest{Action: "close", ID: resp.Tunnel.ID}); err != nil {
		t.Fatalf("human close: %v", err)
	}
}

// TestCovApp2ForwardLocalTunnelTraffic opens a local tunnel, passes traffic
// through it and checks that a dial to a dead target is closed.
func TestCovApp2ForwardLocalTunnelTraffic(t *testing.T) {
	a, _ := covApp2ContainerApp(t)
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	agent := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}
	echo := covApp2EchoListener(t)
	resp, err := a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "open", Mode: "local", Target: echo.Addr().String()})
	if err != nil || resp.Tunnel == nil {
		t.Fatalf("open: %v", err)
	}
	if err := covApp2DialEcho(t, resp.Tunnel.Listen, "hello-through-tunnel"); err != nil {
		t.Fatalf("local tunnel traffic: %v", err)
	}
	if _, err := a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "close", ID: resp.Tunnel.ID}); err != nil {
		t.Fatalf("close: %v", err)
	}

	// A tunnel to a closed port accepts the listener connection but closes it
	// when the upstream dial fails.
	dead, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadAddr := dead.Addr().String()
	_ = dead.Close()
	resp, err = a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "open", Mode: "local", Target: deadAddr})
	if err != nil {
		t.Fatalf("open dead: %v", err)
	}
	defer func() {
		_, _ = a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "close", ID: resp.Tunnel.ID})
	}()
	c, err := net.DialTimeout("tcp", resp.Tunnel.Listen, 3*time.Second)
	if err != nil {
		t.Fatalf("dial tunnel: %v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 1)
	if _, err := c.Read(buf); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("dead-target tunnel should close the connection, got read err=%v", err)
	}
	_ = c.Close()
}

// TestCovApp2ForwardDisabled checks that an explicit configuration disables
// the forwarding facade.
func TestCovApp2ForwardDisabled(t *testing.T) {
	a, _ := covApp2ContainerAppWithConfig(t, `
forward:
  enabled: false
`)
	_, err := a.Forward().Execute(context.Background(), policy.ClientInfo{Kind: "mcp", Name: "agent"}, wire.ForwardRequest{Action: "open", Mode: "local", Target: "127.0.0.1:9"})
	if errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("disabled forwarding should be denied, got %v", err)
	}
}

// covApp2ContainerAppWithConfig opens an app with no hosts and a fake docker
// in PATH, appending extra YAML to the base configuration. It is shared by
// local facade tests that do not rely on SSH.
func covApp2ContainerAppWithConfig(t *testing.T, extra string) (*app.App, string) {
	t.Helper()
	bin := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "calls.log")
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(covApp2DockerScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("FAKE_LOG", logFile)
	t.Setenv("FAKE_FAIL", "")
	t.Setenv("FAKE_STDERR", "")
	dataDir := t.TempDir()
	writeFile(t, dataDir, "config.yaml", `
version: 1
mode: operations
credential_store:
  backend: file
hosts: []
`+extra)
	seedVault(t, dataDir)
	loader := config.NewLoader(config.LoaderOptions{DataDir: dataDir})
	cfg, err := config.NewManager(config.ManagerOptions{Loader: loader})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	a, err := app.Open(context.Background(), app.Options{DataDir: dataDir, Config: cfg})
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })
	t.Cleanup(func() { _ = a.Close() })
	return a, logFile
}

// TestCovApp2ForwardRemoteHostTunnel exercises forwarding through an SSH
// host: a local-mode tunnel dials its target through direct-tcpip.
func TestCovApp2ForwardRemoteHostTunnel(t *testing.T) {
	echo := covApp2EchoListener(t)
	target := echo.Addr().String()
	_, targetPort, err := net.SplitHostPort(target)
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, `
forward:
  enabled: true
  allow_socks5: true
  allowed_hosts: ["127.0.0.1", "localhost"]
  allowed_ports: [`+targetPort+`, 9]
`)
	a := openApp(t, f)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	human := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}
	resp, err := a.Forward().Execute(ctx, human, wire.ForwardRequest{Action: "open", Mode: "local", Host: "node", Target: target})
	if err != nil || resp.Tunnel == nil {
		t.Fatalf("remote-host local tunnel: %v", err)
	}
	if err := covApp2DialEcho(t, resp.Tunnel.Listen, "through-ssh"); err != nil {
		t.Fatalf("remote-host local tunnel traffic: %v", err)
	}
	if _, err := a.Forward().Execute(ctx, human, wire.ForwardRequest{Action: "close", ID: resp.Tunnel.ID}); err != nil {
		t.Fatalf("close remote-host tunnel: %v", err)
	}

	// SOCKS5 requires a remote host and explicit scope; opening it covers the
	// sshDialer wiring for the socks5 mode.
	socks, err := a.Forward().Execute(ctx, human, wire.ForwardRequest{Action: "open", Mode: "socks5", Host: "node"})
	if err != nil || socks.Tunnel == nil {
		t.Fatalf("socks5 tunnel: %v", err)
	}
	if _, err := a.Forward().Execute(ctx, human, wire.ForwardRequest{Action: "close", ID: socks.Tunnel.ID}); err != nil {
		t.Fatalf("close socks5: %v", err)
	}

	// Remote listeners are enabled here but the isolated SSH server does not
	// implement tcpip-forward, so the facade must surface a listener error.
	if _, err := a.Forward().Execute(ctx, human, wire.ForwardRequest{Action: "open", Mode: "remote", Host: "node", RemoteListen: "127.0.0.1:0", LocalTarget: target}); err == nil {
		t.Fatal("remote listener on a server without tcpip-forward should fail")
	}
	a.Forward().CloseTunnels()
}

// covApp2KubectlScript serves the cluster pod lookup and configurable
// port-forward behaviour selected by KUBECTL_MODE.
const covApp2KubectlScript = `#!/bin/sh
echo "$@" >> "$FAKE_LOG"
case " $* " in
  *" get pod "*)
    case "$KUBECTL_MODE" in
      selfdelete) /bin/rm -f "$FAKE_KUBECTL_BIN" ;;
    esac
    echo '{"metadata":{"name":"web","namespace":"default"}}'
    exit 0 ;;
  *" get deployment "*)
    echo '{"metadata":{"name":"web","namespace":"prod"},"spec":{"selector":{"matchLabels":{"app":"web"}}}}'
    exit 0 ;;
  *" get pods "*)
    case "$KUBECTL_MODE" in
      empty) echo '{"metadata":{"resourceVersion":"1"},"items":[]}' ;;
      many) echo '{"metadata":{"resourceVersion":"1"},"items":[{"metadata":{"name":"a","namespace":"default"}},{"metadata":{"name":"b","namespace":"default"}}]}' ;;
      *) echo '{"metadata":{"resourceVersion":"1"},"items":[{"metadata":{"name":"web","namespace":"default","uid":"u1"},"status":{"phase":"Running"}}]}' ;;
    esac
    exit 0 ;;
  *" port-forward "*)
    case "$KUBECTL_MODE" in
      exit) echo "error: unable to listen on any of the requested ports" >&2; exit 1 ;;
      hang) trap 'exit 0' TERM; while true; do /bin/sleep 0.2; done ;;
      *) echo "Forwarding from 127.0.0.1:8080 -> 8080"; trap 'exit 0' TERM; while true; do /bin/sleep 0.2; done ;;
    esac ;;
esac
echo '{}'
`

// covApp2KubectlApp opens an app with the fake kubectl in PATH.
func covApp2KubectlApp(t *testing.T) *app.App {
	t.Helper()
	bin := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "calls.log")
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte(covApp2KubectlScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("FAKE_LOG", logFile)
	t.Setenv("FAKE_KUBECTL_BIN", filepath.Join(bin, "kubectl"))
	dataDir := t.TempDir()
	writeFile(t, dataDir, "config.yaml", `
version: 1
mode: operations
credential_store:
  backend: file
hosts: []
`+covApp2ServicesExtra)
	seedVault(t, dataDir)
	loader := config.NewLoader(config.LoaderOptions{DataDir: dataDir})
	cfg, err := config.NewManager(config.ManagerOptions{Loader: loader})
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.Open(context.Background(), app.Options{DataDir: dataDir, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })
	t.Cleanup(func() {
		_ = a.Close()
		if t.Failed() {
			if b, rerr := os.ReadFile(logFile); rerr == nil {
				t.Logf("fake CLI log:\n%s", b)
			}
		}
	})
	return a
}

// TestCovApp2ForwardKubernetesFailures covers pod resolution and
// port-forward start failures for Kubernetes tunnels.
func TestCovApp2ForwardKubernetesFailures(t *testing.T) {
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}

	t.Run("port required", func(t *testing.T) {
		a := covApp2KubectlApp(t)
		_, err := a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "open", Pod: "web"})
		if errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("missing port should be invalid, got %v", err)
		}
	})

	for _, mode := range []string{"empty", "many"} {
		t.Run("pod resolution "+mode, func(t *testing.T) {
			t.Setenv("KUBECTL_MODE", mode)
			a := covApp2KubectlApp(t)
			_, err := a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "open", Service: "web", Port: 8080})
			if err == nil {
				t.Fatal("pod resolution should fail")
			}
		})
	}

	t.Run("exited before ready", func(t *testing.T) {
		t.Setenv("KUBECTL_MODE", "exit")
		a := covApp2KubectlApp(t)
		_, err := a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "open", Pod: "web", Port: 8080})
		if errcode.Code(err) != errcode.CodeUnavailable || !strings.Contains(err.Error(), "kubectl port-forward") {
			t.Fatalf("exited port-forward error = %v", err)
		}
	})

	t.Run("cannot start", func(t *testing.T) {
		t.Setenv("KUBECTL_MODE", "selfdelete")
		a := covApp2KubectlApp(t)
		_, err := a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "open", Pod: "web", Port: 8080})
		if errcode.Code(err) != errcode.CodeCapabilityUnavailable {
			t.Fatalf("missing kubectl should be CAPABILITY_UNAVAILABLE, got %v", err)
		}
	})

	t.Run("context cancelled", func(t *testing.T) {
		t.Setenv("KUBECTL_MODE", "hang")
		a := covApp2KubectlApp(t)
		cctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		_, err := a.Forward().Execute(cctx, agent, wire.ForwardRequest{Action: "open", Pod: "web", Port: 8080})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("cancelled port-forward error = %v", err)
		}
	})

	t.Run("ready and close", func(t *testing.T) {
		t.Setenv("KUBECTL_MODE", "ready")
		a := covApp2KubectlApp(t)
		resp, err := a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "open", Pod: "web", Port: 8080})
		if err != nil || resp.Tunnel == nil {
			t.Fatalf("port-forward: %v", err)
		}
		if _, err := a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "close", ID: resp.Tunnel.ID}); err != nil {
			t.Fatalf("close: %v", err)
		}
	})
}
