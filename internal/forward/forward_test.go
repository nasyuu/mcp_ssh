package forward_test

import (
	"context"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/forward"
)

func startEcho(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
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
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func TestLocalForwardLoopbackAndClose(t *testing.T) {
	target, stop := startEcho(t)
	defer stop()
	m := forward.NewManager()
	var closed int32
	info, err := m.Open(context.Background(), (&net.Dialer{}).DialContext, nil, forward.Request{
		Mode: "local", Target: target, OnClose: func() { atomic.AddInt32(&closed, 1) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(info.Listen, "127.0.0.1:") {
		t.Fatalf("listen = %q, want loopback", info.Listen)
	}
	c, err := net.DialTimeout("tcp", info.Listen, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo = %q, %v", buf, err)
	}
	_ = c.Close()
	if err := m.Close(info.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(info.ID); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("second close = %v", err)
	}
	if atomic.LoadInt32(&closed) != 1 {
		t.Fatalf("OnClose called %d times", closed)
	}
	if len(m.List()) != 0 {
		t.Fatalf("list after close = %v", m.List())
	}
	// Listener must be gone.
	if c, err := net.DialTimeout("tcp", info.Listen, 300*time.Millisecond); err == nil {
		_ = c.Close()
		t.Fatalf("listener still open after close: %s", info.Listen)
	}
}

func TestLocalForwardTTLExpiresListener(t *testing.T) {
	target, stop := startEcho(t)
	defer stop()
	m := forward.NewManager()
	var closed int32
	info, err := m.Open(context.Background(), (&net.Dialer{}).DialContext, nil, forward.Request{
		Mode: "local", Target: target, TTL: 150 * time.Millisecond, MaxTTL: time.Second,
		OnClose: func() { atomic.AddInt32(&closed, 1) },
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for atomic.LoadInt32(&closed) == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if atomic.LoadInt32(&closed) != 1 {
		t.Fatal("OnClose not called after TTL expiry")
	}
	waitUnlisten(t, info.Listen)
	if len(m.List()) != 0 {
		t.Fatalf("expired tunnel still listed: %v", m.List())
	}
}

func waitUnlisten(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err != nil {
			return
		}
		_ = c.Close()
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("listener %s still accepting after expiry", addr)
}

func TestLocalForwardRejectsNonLoopbackAndBadTTL(t *testing.T) {
	m := forward.NewManager()
	dial := (&net.Dialer{}).DialContext
	if _, err := m.Open(context.Background(), dial, nil, forward.Request{Mode: "local", Target: "127.0.0.1:80", Listen: "0.0.0.0:0"}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("non-loopback listen = %v", err)
	}
	if _, err := m.Open(context.Background(), dial, nil, forward.Request{Mode: "local", Target: "127.0.0.1:80", Listen: "localhost:0"}); err != nil {
		t.Fatalf("localhost listen should be allowed: %v", err)
	}
	if _, err := m.Open(context.Background(), dial, nil, forward.Request{Mode: "local", Target: "127.0.0.1:80", TTL: 2 * time.Hour, MaxTTL: time.Hour}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("ttl over max = %v", err)
	}
}

func TestRemoteAndSOCKS5DisabledByDefault(t *testing.T) {
	m := forward.NewManager()
	dial := (&net.Dialer{}).DialContext
	if _, err := m.Open(context.Background(), dial, nil, forward.Request{Mode: "remote", RemoteListen: "127.0.0.1:0", LocalTarget: "127.0.0.1:80", AllowedHosts: []string{"127.0.0.1"}, AllowedPorts: []int{80}}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("remote without allow = %v", err)
	}
	if _, err := m.Open(context.Background(), dial, nil, forward.Request{Mode: "socks5", AllowedHosts: []string{"127.0.0.1"}, AllowedPorts: []int{80}}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("socks5 without allow = %v", err)
	}
}

func TestScopeRestrictsTargetsAndPorts(t *testing.T) {
	target, stop := startEcho(t)
	defer stop()
	m := forward.NewManager()
	dial := (&net.Dialer{}).DialContext
	if _, err := m.Open(context.Background(), dial, nil, forward.Request{
		Mode: "local", Target: target, AllowedHosts: []string{"allowed.internal"}, AllowedPorts: []int{443},
	}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("host outside scope = %v", err)
	}
	if _, err := m.Open(context.Background(), dial, nil, forward.Request{
		Mode: "local", Target: target, AllowedPorts: []int{443},
	}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("port outside scope = %v", err)
	}
}

func TestRemoteForwardWithAllowedScope(t *testing.T) {
	target, stop := startEcho(t)
	defer stop()
	_, portStr, err := net.SplitHostPort(target)
	if err != nil {
		t.Fatal(err)
	}
	targetPort, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	// A fake remote listener on loopback standing in for ssh remote Listen.
	remoteListener := func(_ context.Context, _ string) (net.Listener, error) {
		return net.Listen("tcp", "127.0.0.1:0")
	}
	m := forward.NewManager()
	info, err := m.Open(context.Background(), nil, remoteListener, forward.Request{
		Mode: "remote", RemoteListen: "127.0.0.1:0", LocalTarget: target,
		AllowedHosts: []string{"127.0.0.1"}, AllowedPorts: []int{targetPort}, AllowRemote: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.DialTimeout("tcp", info.Listen, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "hi" {
		t.Fatalf("remote echo = %q, %v", buf, err)
	}
	_ = c.Close()
	m.CloseAll()
	if len(m.List()) != 0 {
		t.Fatalf("CloseAll left tunnels: %v", m.List())
	}
}

func TestRemoteForwardEnforcesLocalTargetScope(t *testing.T) {
	target, stop := startEcho(t)
	defer stop()
	remoteListener := func(_ context.Context, _ string) (net.Listener, error) {
		return net.Listen("tcp", "127.0.0.1:0")
	}
	m := forward.NewManager()
	defer m.CloseAll()
	if _, err := m.Open(context.Background(), nil, remoteListener, forward.Request{
		Mode: "remote", RemoteListen: "127.0.0.1:0", LocalTarget: target,
		AllowedHosts: []string{"127.0.0.1"}, AllowedPorts: []int{80}, AllowRemote: true,
	}); err == nil {
		t.Fatal("remote forward to disallowed port must be rejected")
	}
	if _, err := m.Open(context.Background(), nil, remoteListener, forward.Request{
		Mode: "remote", RemoteListen: "127.0.0.1:0", LocalTarget: "",
		AllowedHosts: []string{"127.0.0.1"}, AllowedPorts: []int{80}, AllowRemote: true,
	}); err == nil {
		t.Fatal("remote forward with empty local_target must be rejected")
	}
}
