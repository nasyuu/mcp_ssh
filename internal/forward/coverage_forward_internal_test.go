package forward

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"mssh/internal/errcode"
)

func TestCoverageForwardListenLoopbackAndScopeHelpers(t *testing.T) {
	t.Run("portOf tolerates malformed addresses", func(t *testing.T) {
		if got := portOf("not-an-addr"); got != "0" {
			t.Fatalf("portOf = %q, want 0", got)
		}
		if got := portOf("127.0.0.1:8080"); got != "8080" {
			t.Fatalf("portOf = %q, want 8080", got)
		}
	})

	t.Run("isLoopback classification", func(t *testing.T) {
		for _, tc := range []struct {
			host string
			want bool
		}{
			{"localhost", true},
			{"LOCALHOST", true},
			{"127.0.0.1", true},
			{"127.1.2.3", true},
			{"::1", true},
			{"10.1.2.3", false},
			{"", false},
			{"example.com", false},
		} {
			if got := isLoopback(tc.host); got != tc.want {
				t.Fatalf("isLoopback(%q) = %v, want %v", tc.host, got, tc.want)
			}
		}
	})

	t.Run("listenLoopback validation", func(t *testing.T) {
		if _, err := listenLoopback("bad-address"); errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("bad address err = %v", err)
		}
		if _, err := listenLoopback("0.0.0.0:0"); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("non-loopback err = %v", err)
		}
		if _, err := listenLoopback("127.0.0.1:notaport"); errcode.Code(err) != errcode.CodeUnavailable {
			t.Fatalf("bad port err = %v", err)
		}
		ln, err := listenLoopback(":0")
		if err != nil {
			t.Fatalf("default host listen: %v", err)
		}
		defer func() { _ = ln.Close() }()
		if !strings.HasPrefix(ln.Addr().String(), "127.0.0.1:") {
			t.Fatalf("default listen = %q", ln.Addr())
		}
		if _, err := listenLoopback(ln.Addr().String()); errcode.Code(err) != errcode.CodeUnavailable {
			t.Fatalf("busy port err = %v", err)
		}
	})

	t.Run("requireScope checks both lists", func(t *testing.T) {
		if err := requireScope(Request{}); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("empty scope err = %v", err)
		}
		if err := requireScope(Request{AllowedHosts: []string{"h"}}); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("missing ports err = %v", err)
		}
		if err := requireScope(Request{AllowedPorts: []int{80}}); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("missing hosts err = %v", err)
		}
		if err := requireScope(Request{AllowedHosts: []string{"h"}, AllowedPorts: []int{80}}); err != nil {
			t.Fatalf("valid scope err = %v", err)
		}
	})

	t.Run("checkScope target validation", func(t *testing.T) {
		for _, target := range []string{"no-port", "h:notaport", "h:0", "h:70000"} {
			if err := checkScope(Request{}, target); errcode.Code(err) != errcode.CodeInvalidArgument {
				t.Fatalf("checkScope(%q) = %v, want invalid argument", target, err)
			}
		}
		if err := checkScope(Request{}, "127.0.0.1:80"); err != nil {
			t.Fatalf("unrestricted scope refused: %v", err)
		}
	})

	t.Run("checkScope port and host matching", func(t *testing.T) {
		req := Request{AllowedHosts: []string{"allowed.example", "Other.Example"}, AllowedPorts: []int{22, 80}}
		if err := checkScope(req, "allowed.example:80"); err != nil {
			t.Fatalf("matching port/host refused: %v", err)
		}
		if err := checkScope(req, "other.example:22"); err != nil {
			t.Fatalf("case-insensitive host refused: %v", err)
		}
		if err := checkScope(req, "allowed.example:443"); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("port outside scope = %v", err)
		}
		if err := checkScope(req, "evil.example:80"); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("host outside scope = %v", err)
		}
		wild := Request{AllowedHosts: []string{"*"}, AllowedPorts: []int{80}}
		if err := checkScope(wild, "anything.example:80"); err != nil {
			t.Fatalf("wildcard host refused: %v", err)
		}
	})

	t.Run("randomID shape and uniqueness", func(t *testing.T) {
		a := randomID()
		b := randomID()
		if !strings.HasPrefix(a, "fwd-") || len(a) != len("fwd-")+16 {
			t.Fatalf("randomID = %q", a)
		}
		if a == b {
			t.Fatalf("randomID repeated: %q", a)
		}
	})

	t.Run("session cleanup runs once and tolerates nil callback", func(t *testing.T) {
		(&session{}).cleanup()
		calls := 0
		s := &session{onClose: func() { calls++ }}
		s.cleanup()
		s.cleanup()
		if calls != 1 {
			t.Fatalf("onClose calls = %d, want 1", calls)
		}
	})
}

func TestCoverageForwardOpenValidationBranches(t *testing.T) {
	ctx := context.Background()
	dial := (&net.Dialer{}).DialContext

	t.Run("mode defaults and unknown mode", func(t *testing.T) {
		m := NewManager()
		if _, err := m.Open(ctx, dial, nil, Request{}); errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("default mode without target = %v", err)
		}
		if _, err := m.Open(ctx, dial, nil, Request{Mode: "bogus"}); errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("unknown mode = %v", err)
		}
	})

	t.Run("ttl validation", func(t *testing.T) {
		m := NewManager()
		if _, err := m.Open(ctx, dial, nil, Request{Mode: "local", Target: "127.0.0.1:80", TTL: 2 * time.Hour}); errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("ttl over default max = %v", err)
		}
		info, err := m.Open(ctx, dial, nil, Request{Mode: "local", Target: "127.0.0.1:80", TTL: 50 * time.Millisecond, MaxTTL: time.Second})
		if err != nil {
			t.Fatalf("short ttl: %v", err)
		}
		if time.Until(info.ExpiresAt) > time.Second {
			t.Fatalf("expires too late: %v", info.ExpiresAt)
		}
		m.CloseAll()
	})

	t.Run("local listen validation and busier port", func(t *testing.T) {
		m := NewManager()
		if _, err := m.Open(ctx, dial, nil, Request{Mode: "local", Target: "127.0.0.1:80", Listen: "bad"}); errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("bad listen = %v", err)
		}
		if _, err := m.Open(ctx, dial, nil, Request{Mode: "local", Target: "127.0.0.1:80", Listen: "127.0.0.1:notaport"}); errcode.Code(err) != errcode.CodeUnavailable {
			t.Fatalf("bad listen port = %v", err)
		}
		if _, err := m.Open(ctx, dial, nil, Request{Mode: "local", Target: "127.0.0.1:80", Listen: "0.0.0.0:0"}); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("non-loopback listen = %v", err)
		}
	})

	t.Run("remote validation", func(t *testing.T) {
		m := NewManager()
		remote := func(context.Context, string) (net.Listener, error) {
			return net.Listen("tcp", "127.0.0.1:0")
		}
		base := Request{Mode: "remote", AllowRemote: true, LocalTarget: "127.0.0.1:80", RemoteListen: "127.0.0.1:0",
			AllowedHosts: []string{"127.0.0.1"}, AllowedPorts: []int{80}}
		if _, err := m.Open(ctx, dial, nil, base); errcode.Code(err) != errcode.CodeCapabilityUnavailable {
			t.Fatalf("remote without listener = %v", err)
		}
		if _, err := m.Open(ctx, dial, remote, Request{Mode: "remote", AllowRemote: true}); errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("remote without remote_listen = %v", err)
		}
		if _, err := m.Open(ctx, dial, remote, Request{Mode: "remote", AllowRemote: true, RemoteListen: "127.0.0.1:0"}); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("remote without scope = %v", err)
		}
		boom := errors.New("remote listen failed")
		failing := func(context.Context, string) (net.Listener, error) { return nil, boom }
		if _, err := m.Open(ctx, dial, failing, base); errcode.Code(err) != errcode.CodeUnavailable {
			t.Fatalf("remote listener error = %v", err)
		}
	})

	t.Run("socks validation", func(t *testing.T) {
		m := NewManager()
		if _, err := m.Open(ctx, dial, nil, Request{Mode: "socks5", AllowSOCKS5: true}); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("socks5 without scope = %v", err)
		}
		scope := Request{Mode: "socks5", AllowSOCKS5: true, AllowedHosts: []string{"127.0.0.1"}, AllowedPorts: []int{80}, Listen: "bad"}
		if _, err := m.Open(ctx, dial, nil, scope); errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("socks5 bad listen = %v", err)
		}
	})
}

func TestCoverageForwardServeSocks5Protocol(t *testing.T) {
	ctx := context.Background()
	scope := func() Request {
		return Request{AllowedHosts: []string{"127.0.0.1", "::1", "localhost"}, AllowedPorts: []int{80}}
	}
	echoDialer := func() (Dialer, func()) {
		a, b := net.Pipe()
		go func() {
			defer func() { _ = b.Close() }()
			_, _ = io.Copy(b, b)
		}()
		return func(context.Context, string, string) (net.Conn, error) { return a, nil }, func() { _ = a.Close() }
	}
	run := func(t *testing.T, req Request, dialer Dialer, script func(t *testing.T, c net.Conn)) {
		t.Helper()
		srv, cli := net.Pipe()
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer func() { _ = srv.Close() }()
			NewManager().serveSOCKS(ctx, &session{}, srv, dialer, req)
		}()
		_ = cli.SetDeadline(time.Now().Add(3 * time.Second))
		script(t, cli)
		_ = cli.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("serveSOCKS did not return")
		}
	}
	write := func(t *testing.T, c net.Conn, b []byte) {
		t.Helper()
		if _, err := c.Write(b); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	greet := func(t *testing.T, c net.Conn) {
		t.Helper()
		write(t, c, []byte{5, 1, 0})
		reply := make([]byte, 2)
		if _, err := io.ReadFull(c, reply); err != nil {
			t.Fatalf("greeting reply: %v", err)
		}
		if reply[0] != 5 || reply[1] != 0 {
			t.Fatalf("greeting reply = %v", reply)
		}
	}
	reply := func(t *testing.T, c net.Conn, wantRep byte) {
		t.Helper()
		b := make([]byte, 10)
		if _, err := io.ReadFull(c, b); err != nil {
			t.Fatalf("socks reply: %v", err)
		}
		if b[0] != 5 || b[1] != wantRep {
			t.Fatalf("socks reply = %v, want rep %d", b, wantRep)
		}
	}

	t.Run("bad version closes silently", func(t *testing.T) {
		run(t, scope(), nil, func(t *testing.T, c net.Conn) { write(t, c, []byte{4, 1}) })
	})
	t.Run("truncated greeting", func(t *testing.T) {
		run(t, scope(), nil, func(t *testing.T, c net.Conn) { write(t, c, []byte{5}) })
	})
	t.Run("truncated methods", func(t *testing.T) {
		run(t, scope(), nil, func(t *testing.T, c net.Conn) { write(t, c, []byte{5, 2, 0}) })
	})
	t.Run("bad command reply", func(t *testing.T) {
		run(t, scope(), nil, func(t *testing.T, c net.Conn) {
			greet(t, c)
			write(t, c, []byte{5, 2, 0, 1})
			reply(t, c, 7)
		})
	})
	t.Run("request header truncated", func(t *testing.T) {
		run(t, scope(), nil, func(t *testing.T, c net.Conn) {
			greet(t, c)
			write(t, c, []byte{5, 1})
		})
	})
	t.Run("unsupported address type", func(t *testing.T) {
		run(t, scope(), nil, func(t *testing.T, c net.Conn) {
			greet(t, c)
			write(t, c, []byte{5, 1, 0, 9})
			reply(t, c, 8)
		})
	})
	t.Run("ipv4 address truncated", func(t *testing.T) {
		run(t, scope(), nil, func(t *testing.T, c net.Conn) {
			greet(t, c)
			write(t, c, []byte{5, 1, 0, 1, 127, 0})
		})
	})
	t.Run("domain length truncated", func(t *testing.T) {
		run(t, scope(), nil, func(t *testing.T, c net.Conn) {
			greet(t, c)
			write(t, c, []byte{5, 1, 0, 3})
		})
	})
	t.Run("domain truncated", func(t *testing.T) {
		run(t, scope(), nil, func(t *testing.T, c net.Conn) {
			greet(t, c)
			write(t, c, []byte{5, 1, 0, 3, 5, 'a', 'b'})
		})
	})
	t.Run("ipv6 address truncated", func(t *testing.T) {
		run(t, scope(), nil, func(t *testing.T, c net.Conn) {
			greet(t, c)
			write(t, c, []byte{5, 1, 0, 4, 0, 1})
		})
	})
	t.Run("port truncated", func(t *testing.T) {
		run(t, scope(), nil, func(t *testing.T, c net.Conn) {
			greet(t, c)
			write(t, c, []byte{5, 1, 0, 1, 127, 0, 0, 1, 0})
		})
	})
	t.Run("scope denies port", func(t *testing.T) {
		run(t, scope(), nil, func(t *testing.T, c net.Conn) {
			greet(t, c)
			write(t, c, []byte{5, 1, 0, 1, 127, 0, 0, 1, 0, 81})
			reply(t, c, 2)
		})
	})
	t.Run("dialer failure reply", func(t *testing.T) {
		failing := func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("boom") }
		run(t, scope(), failing, func(t *testing.T, c net.Conn) {
			greet(t, c)
			write(t, c, []byte{5, 1, 0, 1, 127, 0, 0, 1, 0, 80})
			reply(t, c, 5)
		})
	})
	t.Run("ipv4 connect and echo", func(t *testing.T) {
		dialer, stop := echoDialer()
		defer stop()
		run(t, scope(), dialer, func(t *testing.T, c net.Conn) {
			greet(t, c)
			write(t, c, []byte{5, 1, 0, 1, 127, 0, 0, 1, 0, 80})
			reply(t, c, 0)
			write(t, c, []byte("ping"))
			buf := make([]byte, 4)
			if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
				t.Fatalf("ipv4 echo = %q, %v", buf, err)
			}
		})
	})
	t.Run("domain connect and echo", func(t *testing.T) {
		dialer, stop := echoDialer()
		defer stop()
		run(t, scope(), dialer, func(t *testing.T, c net.Conn) {
			greet(t, c)
			host := []byte("localhost")
			b := append([]byte{5, 1, 0, 3, byte(len(host))}, host...)
			b = append(b, 0, 80)
			write(t, c, b)
			reply(t, c, 0)
			write(t, c, []byte("hi"))
			buf := make([]byte, 2)
			if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "hi" {
				t.Fatalf("domain echo = %q, %v", buf, err)
			}
		})
	})
	t.Run("ipv6 connect", func(t *testing.T) {
		dialer, stop := echoDialer()
		defer stop()
		run(t, scope(), dialer, func(t *testing.T, c net.Conn) {
			greet(t, c)
			b := append([]byte{5, 1, 0, 4}, net.ParseIP("::1").To16()...)
			b = append(b, 0, 80)
			write(t, c, b)
			reply(t, c, 0)
		})
	})
	t.Run("empty domain is denied by scope", func(t *testing.T) {
		run(t, scope(), nil, func(t *testing.T, c net.Conn) {
			greet(t, c)
			write(t, c, []byte{5, 1, 0, 3, 0, 0, 80})
			reply(t, c, 2)
		})
	})
}
