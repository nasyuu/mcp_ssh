package forward_test

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"mssh/internal/forward"
)

func TestCoverageForwardLocalDialFailure(t *testing.T) {
	m := forward.NewManager()
	var onClose int32
	boom := errors.New("dial failed")
	info, err := m.Open(context.Background(), func(context.Context, string, string) (net.Conn, error) {
		return nil, boom
	}, nil, forward.Request{
		Mode: "local", Target: "127.0.0.1:1", OnClose: func() { atomic.AddInt32(&onClose, 1) },
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	c, err := net.DialTimeout("tcp", info.Listen, 2*time.Second)
	if err != nil {
		t.Fatalf("dial tunnel: %v", err)
	}
	defer func() { _ = c.Close() }()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1)
	if _, err := c.Read(buf); err == nil {
		t.Fatal("client connection stayed open after dial failure")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		list := m.List()
		if len(list) == 1 && list[0].Conns >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	list := m.List()
	if len(list) != 1 || list[0].Conns < 1 {
		t.Fatalf("accepted connection was not counted: %+v", list)
	}
	if err := m.Close(info.ID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if atomic.LoadInt32(&onClose) != 1 {
		t.Fatalf("OnClose calls = %d", onClose)
	}
}

func TestCoverageForwardSOCKS5EndToEnd(t *testing.T) {
	target, stop := startEcho(t)
	defer stop()
	_, portStr, err := net.SplitHostPort(target)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	m := forward.NewManager()
	info, err := m.Open(context.Background(), (&net.Dialer{}).DialContext, nil, forward.Request{
		Mode:         "socks5",
		AllowSOCKS5:  true,
		AllowedHosts: []string{"127.0.0.1"},
		AllowedPorts: []int{port},
	})
	if err != nil {
		t.Fatalf("Open socks5: %v", err)
	}
	defer m.CloseAll()
	if info.Mode != "socks5" || info.Target != "" {
		t.Fatalf("socks info = %+v", info)
	}
	c, err := net.DialTimeout("tcp", info.Listen, 2*time.Second)
	if err != nil {
		t.Fatalf("dial socks: %v", err)
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write([]byte{5, 1, 0}); err != nil {
		t.Fatal(err)
	}
	method := make([]byte, 2)
	if _, err := io.ReadFull(c, method); err != nil || method[0] != 5 || method[1] != 0 {
		t.Fatalf("method reply = %v, %v", method, err)
	}
	req := []byte{5, 1, 0, 1, 127, 0, 0, 1, byte(port >> 8), byte(port & 0xff)}
	if _, err := c.Write(req); err != nil {
		t.Fatal(err)
	}
	rep := make([]byte, 10)
	if _, err := io.ReadFull(c, rep); err != nil || rep[0] != 5 || rep[1] != 0 {
		t.Fatalf("connect reply = %v, %v", rep, err)
	}
	if _, err := c.Write([]byte("socks")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "socks" {
		t.Fatalf("echo = %q, %v", buf, err)
	}
	if err := m.Close(info.ID); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if len(m.List()) != 0 {
		t.Fatalf("tunnels left after close: %v", m.List())
	}
}

func TestCoverageForwardRemoteDialFailureAndListOrder(t *testing.T) {
	remoteListener := func(context.Context, string) (net.Listener, error) {
		return net.Listen("tcp", "127.0.0.1:0")
	}
	m := forward.NewManager()
	info, err := m.Open(context.Background(), nil, remoteListener, forward.Request{
		Mode: "remote", AllowRemote: true, RemoteListen: "127.0.0.1:0",
		LocalTarget:  "127.0.0.1:1", // nothing listens here: the relay dial fails
		AllowedHosts: []string{"127.0.0.1"}, AllowedPorts: []int{80},
	})
	if err != nil {
		t.Fatalf("Open remote: %v", err)
	}
	c, err := net.DialTimeout("tcp", info.Listen, 2*time.Second)
	if err != nil {
		t.Fatalf("dial remote listener: %v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1)
	if _, err := c.Read(buf); err == nil {
		t.Fatal("remote connection stayed open after local dial failure")
	}
	_ = c.Close()

	// Opening several local tunnels must be listed in ID order.
	for i := 0; i < 3; i++ {
		if _, err := m.Open(context.Background(), (&net.Dialer{}).DialContext, nil, forward.Request{
			Mode: "local", Target: "127.0.0.1:1",
		}); err != nil {
			t.Fatalf("Open local %d: %v", i, err)
		}
	}
	list := m.List()
	if len(list) != 4 {
		t.Fatalf("List length = %d, want 4", len(list))
	}
	for i := 1; i < len(list); i++ {
		if list[i-1].ID >= list[i].ID {
			t.Fatalf("List not sorted by ID: %s >= %s", list[i-1].ID, list[i].ID)
		}
	}
	m.CloseAll()
	if len(m.List()) != 0 {
		t.Fatalf("CloseAll left tunnels: %v", m.List())
	}
}
