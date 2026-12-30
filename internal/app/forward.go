package app

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"

	"mssh/internal/cluster"
	"mssh/internal/connect"
	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/forward"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/sshx"
	"mssh/internal/wire"
)

// Forward is the Phase 10d facade for port forwarding (Q118, Q119). Tunnels
// listen on loopback by default; remote listeners and SOCKS5 are opt-in and
// bounded by config scope. Kubernetes port forwarding spawns kubectl
// port-forward and tears it down with the tunnel.
type Forward struct {
	a       *App
	mgr     *forward.Manager
	mu      sync.Mutex
	owners  map[string]string
	closing sync.Once
}

func newForward(a *App) *Forward {
	return &Forward{a: a, mgr: forward.NewManager(), owners: map[string]string{}}
}

// Forward returns the application's forwarding facade.
func (a *App) Forward() *Forward { return a.forward }

func (f *Forward) setOwner(id, owner string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.owners[id] = owner
}

func (f *Forward) forgetOwner(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.owners, id)
}

func (f *Forward) ownerOf(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.owners[id]
}

// CloseTunnels stops every tunnel; called when the application shuts down.
func (f *Forward) CloseTunnels() {
	if f == nil || f.mgr == nil {
		return
	}
	f.closing.Do(func() { f.mgr.CloseAll() })
}

func (f *Forward) authorize(ctx context.Context, client policy.ClientInfo, action, hostName, resource string, detail map[string]string, approvalID string) (string, bool, error) {
	client = f.a.Containers().clientOf(ctx, client)
	hostName = strings.TrimSpace(hostName)
	isLocal := hostName == "" || hostName == "local" || hostName == "localhost"
	resolved := "local"
	hi := policy.HostInfo{Name: "local"}
	if !isLocal {
		hosts := f.a.Hosts()
		if hosts == nil {
			return "", false, errcode.New(errcode.CodeUnavailable, "services not ready")
		}
		res, err := hosts.Resolve(hostName, host.Call{})
		if err != nil {
			if errors.Is(err, host.ErrNotFound) {
				return "", false, errcode.Wrap(errcode.CodeHostNotFound, "host not found", err)
			}
			return "", false, errcode.Wrap(errcode.CodePermissionDenied, "host is not accessible", err)
		}
		resolved = res.Name
		hi = policy.HostInfo{Name: res.Name, Groups: res.Groups, Address: res.Address}
	}
	d := map[string]string{"host": resolved}
	for k, v := range detail {
		d[k] = v
	}
	_, err := f.a.Authorize(ctx, policy.Request{Action: action, Client: client, Host: hi, Resource: resource},
		Subject{Action: action, Target: resolved + ":" + resource, Detail: d},
		AuthorizeOptions{ApprovalID: approvalID, Reason: "port forwarding " + resource})
	if err != nil {
		return "", isLocal, err
	}
	return resolved, isLocal, nil
}

// Execute opens, lists or closes tunnels.
func (f *Forward) Execute(ctx context.Context, client policy.ClientInfo, req wire.ForwardRequest) (*wire.ForwardResponse, error) {
	client = f.a.Containers().clientOf(ctx, client)
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "list"
	}
	switch action {
	case "list":
		return &wire.ForwardResponse{Tunnels: f.mgr.List()}, nil
	case "close":
		if strings.TrimSpace(req.ID) == "" {
			return nil, errcode.New(errcode.CodeInvalidArgument, "id is required")
		}
		owner := f.ownerOf(req.ID)
		if owner != "" && owner != client.Name && !client.Human {
			return nil, errcode.New(errcode.CodePermissionDenied, "tunnel belongs to another client")
		}
		if err := f.mgr.Close(req.ID); err != nil {
			return nil, err
		}
		return &wire.ForwardResponse{}, nil
	case "open":
		return f.open(ctx, client, req)
	default:
		return nil, errcode.New(errcode.CodeInvalidArgument, "unknown forwarding action "+action)
	}
}

func (f *Forward) open(ctx context.Context, client policy.ClientInfo, req wire.ForwardRequest) (*wire.ForwardResponse, error) {
	cfg := f.a.Config().Forward
	if !cfg.Enabled {
		return nil, errcode.New(errcode.CodePermissionDenied, "port forwarding is disabled by configuration")
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "local"
	}
	ttl := time.Duration(req.TTLSeconds) * time.Second
	if req.TTLSeconds <= 0 {
		ttl = cfg.DefaultTTL.Duration
	}
	maxTTL := cfg.MaxTTL.Duration
	if maxTTL <= 0 {
		maxTTL = configForwardMaxTTL
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	if ttl > maxTTL {
		return nil, errcode.New(errcode.CodeInvalidArgument, "forwarding ttl exceeds maximum allowed")
	}
	if req.Port < 0 || req.Port > 65535 {
		return nil, errcode.New(errcode.CodeInvalidArgument, "invalid port")
	}
	if req.Pod != "" || req.Service != "" {
		return f.openKubernetes(ctx, client, req, ttl, maxTTL)
	}
	if mode == "remote" || mode == "socks5" {
		if strings.TrimSpace(req.Host) == "" || isLocalHost(req.Host) {
			return nil, errcode.New(errcode.CodeInvalidArgument, mode+" forwarding requires an SSH host")
		}
	}
	policyAction := policy.ActionTunnelOpen
	resource := mode + ":" + req.Listen + "->" + req.Target
	detail := map[string]string{"mode": mode, "listen": req.Listen, "target": req.Target, "local_target": req.LocalTarget, "remote_listen": req.RemoteListen}
	switch mode {
	case "remote":
		policyAction = policy.ActionTunnelRemote
		resource = mode + ":" + req.RemoteListen + "->" + req.LocalTarget
	case "socks5":
		policyAction = policy.ActionTunnelSOCKS5
		resource = mode + ":" + req.Listen
	case "local":
		if strings.TrimSpace(req.Target) == "" {
			return nil, errcode.New(errcode.CodeInvalidArgument, "target is required for local forwarding")
		}
	default:
		return nil, errcode.New(errcode.CodeInvalidArgument, "unknown forwarding mode "+mode)
	}
	resolved, isLocal, err := f.authorize(ctx, client, policyAction, req.Host, resource, detail, req.ApprovalID)
	if err != nil {
		return nil, err
	}
	freq := forward.Request{
		Mode: mode, Target: req.Target, Listen: req.Listen, LocalTarget: req.LocalTarget,
		RemoteListen: req.RemoteListen, TTL: ttl, MaxTTL: maxTTL,
		AllowedHosts: cfg.AllowedHosts, AllowedPorts: cfg.AllowedPorts,
		AllowRemote: cfg.AllowRemote, AllowSOCKS5: cfg.AllowSOCKS5,
	}
	var dialer forward.Dialer
	var remoteListener forward.RemoteListener
	var conn *connect.Connection
	releaseConn := func() {}
	if !isLocal {
		conn, err = f.a.Connect().Dial(ctx, resolved, host.Call{}, client)
		if err != nil {
			return nil, err
		}
		releaseConn = func() { _ = conn.Release() }
	}
	switch mode {
	case "local", "remote":
		if isLocal {
			dialer = func(dctx context.Context, network, addr string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(dctx, network, addr)
			}
		} else {
			dialer = sshDialer(conn)
		}
	}
	switch mode {
	case "remote":
		remoteListener = func(lctx context.Context, addr string) (net.Listener, error) {
			ln, err := conn.Conn.Client().Listen("tcp", addr)
			if err != nil {
				return nil, errcode.Wrap(errcode.CodeUnavailable, "remote listener failed", err)
			}
			stop := context.AfterFunc(lctx, func() { _ = ln.Close() })
			return &contextListener{Listener: ln, stop: stop}, nil
		}
	case "socks5":
		dialer = sshDialer(conn)
	}
	var tunnelID string
	freq.OnClose = func() {
		releaseConn()
		f.forgetOwner(tunnelID)
	}
	info, err := f.mgr.Open(ctx, dialer, remoteListener, freq)
	if err != nil {
		releaseConn()
		return nil, err
	}
	tunnelID = info.ID
	f.setOwner(info.ID, client.Name)
	return &wire.ForwardResponse{Tunnel: &info}, nil
}

const configForwardMaxTTL = time.Hour

func isLocalHost(h string) bool {
	h = strings.TrimSpace(h)
	return h == "" || h == "local" || h == "localhost"
}

// sshDialer dials arbitrary TCP targets through an authenticated SSH
// connection (direct-tcpip), honouring context cancellation.
func sshDialer(conn *connect.Connection) forward.Dialer {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network != "" && network != "tcp" && network != "tcp4" && network != "tcp6" {
			return nil, errcode.New(errcode.CodeInvalidArgument, "only tcp forwarding is supported")
		}
		type result struct {
			c   net.Conn
			err error
		}
		ch := make(chan result, 1)
		go func() {
			c, err := conn.Conn.DialTCP(addr)
			ch <- result{c, err}
		}()
		select {
		case r := <-ch:
			if r.err != nil {
				return nil, errcode.Wrap(errcode.CodeUnavailable, "dial through ssh failed", r.err)
			}
			return r.c, nil
		case <-ctx.Done():
			go func() {
				if r := <-ch; r.c != nil {
					_ = r.c.Close()
				}
			}()
			return nil, ctx.Err()
		}
	}
}

// contextListener closes the wrapped listener when its context ends.
type contextListener struct {
	net.Listener
	stop func() bool
}

func (l *contextListener) Close() error {
	if l.stop != nil {
		l.stop()
	}
	return l.Listener.Close()
}

func (f *Forward) openKubernetes(ctx context.Context, client policy.ClientInfo, req wire.ForwardRequest, ttl, maxTTL time.Duration) (*wire.ForwardResponse, error) {
	if req.Port <= 0 {
		return nil, errcode.New(errcode.CodeInvalidArgument, "port is required for kubernetes forwarding")
	}
	if cfg := f.a.Config().Forward; len(cfg.AllowedPorts) > 0 && !containsInt(cfg.AllowedPorts, req.Port) {
		return nil, errcode.New(errcode.CodePermissionDenied, fmt.Sprintf("port %d is not in forward.allowed_ports", req.Port))
	}
	namespace := req.Namespace
	if namespace == "" {
		namespace = "default"
	}
	// Resolve the target pod (read-only, authorised as k8s.read).
	podsResp, err := f.a.Cluster().Execute(ctx, client, wire.ClusterRequest{
		Action: "pods", Host: req.Host, Kubeconfig: req.Kubeconfig, Context: req.Context, Namespace: namespace,
		Pod: req.Pod, Service: req.Service, ApprovalID: req.ApprovalID,
	})
	if err != nil {
		return nil, err
	}
	pod, err := cluster.SinglePod(podsResp.Pods)
	if err != nil {
		return nil, err
	}
	resource := "forward:" + namespace + "/pod/" + pod.Name + ":" + formatPort(req.Port)
	hostName, isLocal, err := f.authorize(ctx, client, policy.ActionTunnelOpen, req.Host, resource, map[string]string{
		"namespace": namespace, "pod": pod.Name, "port": formatPort(req.Port), "mode": "kubernetes",
	}, req.ApprovalID)
	if err != nil {
		return nil, err
	}
	// Pick a free loopback port for kubectl to listen on, then front it with
	// the forward manager so lifecycle, TTL and scope are shared with other
	// tunnel modes.
	localPort, err := freeLoopbackPort()
	if err != nil {
		return nil, err
	}
	dialer, stop, err := f.startPortForward(ctx, client, hostName, isLocal, req.Kubeconfig, req.Context, namespace, pod.Name, localPort, req.Port)
	if err != nil {
		return nil, err
	}
	var tunnelID string
	freq := forward.Request{
		Mode: "local", Target: fmt.Sprintf("127.0.0.1:%d", localPort), Listen: req.Listen,
		TTL: ttl, MaxTTL: maxTTL, AllowedHosts: []string{"127.0.0.1", "localhost"}, AllowedPorts: []int{localPort},
		OnClose: func() {
			stop()
			f.forgetOwner(tunnelID)
		},
	}
	info, err := f.mgr.Open(ctx, dialer, nil, freq)
	if err != nil {
		stop()
		return nil, err
	}
	tunnelID = info.ID
	f.setOwner(info.ID, client.Name)
	return &wire.ForwardResponse{Tunnel: &info}, nil
}

func containsInt(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func formatPort(p int) string { return fmt.Sprintf("%d", p) }

func freeLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, errcode.Wrap(errcode.CodeUnavailable, "no free local port", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

// startPortForward launches kubectl port-forward locally or on the target
// host and waits until it reports that forwarding is active. The returned
// stop function terminates it.
func (f *Forward) startPortForward(ctx context.Context, client policy.ClientInfo, hostName string, isLocal bool, kubeconfig, kubecontext, namespace, pod string, localPort, remotePort int) (forward.Dialer, func(), error) {
	argv := []string{"kubectl"}
	if kubeconfig != "" {
		argv = append(argv, "--kubeconfig", kubeconfig)
	}
	if kubecontext != "" {
		argv = append(argv, "--context", kubecontext)
	}
	argv = append(argv, "-n", namespace, "port-forward", "pod/"+pod, fmt.Sprintf("%d:%d", localPort, remotePort), "--address", "127.0.0.1")
	pctx, cancel := context.WithCancel(context.Background())
	if isLocal {
		cmd := exec.CommandContext(pctx, argv[0], argv[1:]...)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			cancel()
			return nil, nil, errcode.Wrap(errcode.CodeUnavailable, "kubectl port-forward failed", err)
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			cancel()
			return nil, nil, errcode.Wrap(errcode.CodeCapabilityUnavailable, "cannot start kubectl port-forward", err)
		}
		ready := make(chan error, 1)
		go scanForwardReady(stdout, ready)
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case err := <-ready:
			if err != nil {
				cancel()
				_ = cmd.Process.Kill()
				<-done
				return nil, nil, errcode.New(errcode.CodeUnavailable, fmt.Sprintf("kubectl port-forward did not start: %s", strings.TrimSpace(stderr.String())))
			}
		case <-done:
			cancel()
			return nil, nil, errcode.New(errcode.CodeUnavailable, fmt.Sprintf("kubectl port-forward exited: %s", strings.TrimSpace(stderr.String())))
		case <-time.After(15 * time.Second):
			cancel()
			_ = cmd.Process.Kill()
			<-done
			return nil, nil, errcode.New(errcode.CodeCommandTimeout, "kubectl port-forward did not become ready")
		case <-ctx.Done():
			cancel()
			_ = cmd.Process.Kill()
			<-done
			return nil, nil, ctx.Err()
		}
		var once sync.Once
		stop := func() {
			once.Do(func() {
				cancel()
				_ = cmd.Process.Kill()
				select {
				case <-done:
				case <-time.After(3 * time.Second):
				}
			})
		}
		localDialer := func(dctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(dctx, network, addr)
		}
		return localDialer, stop, nil
	}
	conn, err := f.a.Connect().Dial(ctx, hostName, host.Call{}, client)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	pr, pw := io.Pipe()
	proc, err := conn.StartExec(pctx, container.Quote(argv), nil, sshx.WithStream(pw), sshx.WithMaxOutputBytes(64*1024))
	if err != nil {
		cancel()
		_ = pw.Close()
		_ = pr.Close()
		_ = conn.Release()
		return nil, nil, err
	}
	ready := make(chan error, 1)
	go scanForwardReady(pr, ready)
	done := make(chan struct{})
	go func() { _, _ = proc.Wait(); close(done) }()
	select {
	case err := <-ready:
		if err != nil {
			cancel()
			proc.Stop(2 * time.Second)
			_ = conn.Release()
			return nil, nil, errcode.New(errcode.CodeUnavailable, "kubectl port-forward did not start")
		}
	case <-done:
		cancel()
		_ = conn.Release()
		return nil, nil, errcode.New(errcode.CodeUnavailable, "kubectl port-forward exited")
	case <-time.After(15 * time.Second):
		cancel()
		proc.Stop(2 * time.Second)
		_ = conn.Release()
		return nil, nil, errcode.New(errcode.CodeCommandTimeout, "kubectl port-forward did not become ready")
	case <-ctx.Done():
		cancel()
		proc.Stop(2 * time.Second)
		_ = conn.Release()
		return nil, nil, ctx.Err()
	}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			proc.Stop(2 * time.Second)
			_ = pw.Close()
			_ = pr.Close()
			_ = conn.Release()
		})
	}
	remoteDialer := func(_ context.Context, _, addr string) (net.Conn, error) {
		return conn.Conn.DialTCP(addr)
	}
	return remoteDialer, stop, nil
}

func scanForwardReady(r io.Reader, ready chan<- error) {
	sc := bufio.NewScanner(r)
	sent := false
	for sc.Scan() {
		line := sc.Text()
		if !sent && strings.Contains(line, "Forwarding from") {
			sent = true
			ready <- nil
		}
	}
	if !sent {
		ready <- errors.New("stream ended before forwarding was ready")
	}
}
