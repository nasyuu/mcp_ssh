//go:build unix

package ipc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"mssh/internal/peercred"
)

// livenessDialTimeout bounds the probe that decides whether a socket path
// left behind by another process still has a live listener.
const livenessDialTimeout = 250 * time.Millisecond

// listenEndpoint creates the parent directory, binds a unix socket at path
// and restricts the socket to the owner. A socket file is replaced only when
// nothing is listening on it (connect fails); a live listener yields
// ErrAlreadyRunning.
func listenEndpoint(path string) (net.Listener, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("ipc: creating socket directory: %w", err)
		}
	}
	ln, err := net.Listen("unix", path)
	if err == nil {
		if err := os.Chmod(path, 0o600); err != nil {
			_ = ln.Close()
			return nil, fmt.Errorf("ipc: restricting socket permissions: %w", err)
		}
		return ln, nil
	}
	if !errors.Is(err, syscall.EADDRINUSE) {
		return nil, fmt.Errorf("ipc: listening on %s: %w", path, err)
	}
	probe, derr := net.DialTimeout("unix", path, livenessDialTimeout)
	if derr == nil {
		_ = probe.Close()
		return nil, fmt.Errorf("%w: %s is in use by a live daemon", ErrAlreadyRunning, path)
	}
	// Stale socket: the kernel still holds the name but nobody accepts on it.
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("ipc: removing stale socket %s: %w", path, err)
	}
	ln, err = net.Listen("unix", path)
	if err != nil {
		return nil, fmt.Errorf("ipc: listening on %s: %w", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("ipc: restricting socket permissions: %w", err)
	}
	return ln, nil
}

// dialEndpoint connects to the unix socket at path.
func dialEndpoint(ctx context.Context, path string, timeout time.Duration) (net.Conn, error) {
	d := net.Dialer{Timeout: timeout}
	nc, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("ipc: dialing %s: %w", path, err)
	}
	return nc, nil
}

// endpointOwnedByCurrentUser reports whether the endpoint at path exists and
// belongs to the calling uid. It is the file-ownership half of the client's
// peer check: a socket another user planted in a shared directory fails it.
func endpointOwnedByCurrentUser(path string) bool {
	fi, err := os.Stat(path)
	if err != nil {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	return int(st.Uid) == os.Getuid()
}

// peerIdentityOf asks the kernel for the identity of the process on the other
// end of nc.
func peerIdentityOf(nc net.Conn) PeerIdentity {
	uc, ok := nc.(*net.UnixConn)
	if !ok {
		return PeerIdentity{}
	}
	sc, err := uc.SyscallConn()
	if err != nil {
		return PeerIdentity{}
	}
	var id PeerIdentity
	_ = sc.Control(func(fd uintptr) {
		id, _ = peercred.Get(int(fd))
	})
	return id
}
