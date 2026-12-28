//go:build windows

package ipc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/user"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Named-pipe plumbing. The standard library has no pipe listener, so the
// kernel32 calls are bound here. Handles are created with
// FILE_FLAG_OVERLAPPED so that os.NewFile registers them with the runtime
// poller and net.Conn deadlines and Close work as on unix sockets.
var (
	modKernel32             = syscall.NewLazyDLL("kernel32.dll")
	procCreateNamedPipeW    = modKernel32.NewProc("CreateNamedPipeW")
	procConnectNamedPipe    = modKernel32.NewProc("ConnectNamedPipe")
	procDisconnectNamedPipe = modKernel32.NewProc("DisconnectNamedPipe")
	procCreateEventW        = modKernel32.NewProc("CreateEventW")
)

const (
	pipeAccessDuplex          = 0x00000003
	fileFlagOverlapped        = 0x40000000
	fileFlagFirstPipeInstance = 0x00080000
	pipeUnlimitedInstances    = 255
	pipeTypeByte              = 0x00000000
	pipeReadmodeByte          = 0x00000000
	pipeWait                  = 0x00000000
	securitySQoSPresent       = 0x00100000
	securityIdentification    = 0x00010000
	errorPipeBusy             = syscall.Errno(233)
	errorPipeConnected        = syscall.Errno(535)
	errorNoData               = syscall.Errno(232)
	pipeBufferSize            = 64 * 1024
)

type pipeAddr string

func (a pipeAddr) Network() string { return "pipe" }
func (a pipeAddr) String() string  { return string(a) }

// pipeConn adapts an overlapped named-pipe handle wrapped in an os.File to
// net.Conn. os.File supplies deadlines and unblocks on Close.
type pipeConn struct {
	f    *os.File
	name string
}

func (c *pipeConn) Read(b []byte) (int, error)         { return c.f.Read(b) }
func (c *pipeConn) Write(b []byte) (int, error)        { return c.f.Write(b) }
func (c *pipeConn) Close() error                       { return c.f.Close() }
func (c *pipeConn) LocalAddr() net.Addr                { return pipeAddr(c.name) }
func (c *pipeConn) RemoteAddr() net.Addr               { return pipeAddr(c.name) }
func (c *pipeConn) SetDeadline(t time.Time) error      { return c.f.SetDeadline(t) }
func (c *pipeConn) SetReadDeadline(t time.Time) error  { return c.f.SetReadDeadline(t) }
func (c *pipeConn) SetWriteDeadline(t time.Time) error { return c.f.SetWriteDeadline(t) }

// pipeListener accepts named-pipe connections by creating one server
// instance per client, the pattern the Win32 API requires.
type pipeListener struct {
	name string

	mu        sync.Mutex
	closed    bool
	pending   syscall.Handle
	pendingOV *syscall.Overlapped
	next      syscall.Handle // pre-created instance, consumed by the first Accept
	addr      pipeAddr
}

// listenEndpoint claims the pipe name resolved for the current user (see
// pipeNameFor) and protects every instance with an ACL that admits only
// SYSTEM and the current user (see pipeSDDL), which closes out pipe
// squatting and other users' connections. FILE_FLAG_FIRST_PIPE_INSTANCE
// makes CreateNamedPipe fail with ERROR_ACCESS_DENIED when a daemon already
// owns the name; unlike a socket file, a pipe name disappears with its last
// handle, so there is no stale-endpoint case.
func listenEndpoint(path string) (net.Listener, error) {
	name, err := resolvePipeName(path)
	if err != nil {
		return nil, err
	}
	securityAttributes, err := currentPipeSecurityAttributes()
	if err != nil {
		return nil, err
	}
	h, err := createNamedPipe(name, true, securityAttributes)
	if err != nil {
		if errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
			return nil, fmt.Errorf("%w: %s is owned by a live daemon", ErrAlreadyRunning, name)
		}
		return nil, fmt.Errorf("ipc: creating pipe %s: %w", name, err)
	}
	return &pipeListener{name: name, next: h, addr: pipeAddr(name)}, nil
}

// Accept blocks until a client connects or Close is called.
func (l *pipeListener) Accept() (net.Conn, error) {
	for {
		l.mu.Lock()
		h := l.next
		l.next = 0
		closed := l.closed
		l.mu.Unlock()
		if closed {
			return nil, ErrServerClosed
		}
		if h == 0 {
			var err error
			securityAttributes, err := currentPipeSecurityAttributes()
			if err != nil {
				return nil, err
			}
			if h, err = createNamedPipe(l.name, false, securityAttributes); err != nil {
				return nil, fmt.Errorf("ipc: creating pipe instance: %w", err)
			}
		}
		connected, err := l.waitConnected(h)
		if err != nil {
			syscall.CloseHandle(h)
			if errors.Is(err, ErrServerClosed) {
				return nil, ErrServerClosed
			}
			return nil, err
		}
		if !connected {
			// A client connected and went away before Accept returned it.
			syscall.CloseHandle(h)
			continue
		}
		return &pipeConn{f: os.NewFile(uintptr(h), l.name), name: l.name}, nil
	}
}

// waitConnected issues ConnectNamedPipe on h and waits for a client. It
// registers the pending operation under the listener lock so that Close can
// cancel it; the lock order guarantees that either Close sees the pending
// operation or this call observes closed and cancels itself.
func (l *pipeListener) waitConnected(h syscall.Handle) (bool, error) {
	ev, err := createEvent()
	if err != nil {
		return false, err
	}
	defer syscall.CloseHandle(ev)
	var ov syscall.Overlapped
	ov.HEvent = ev

	ok, _, callErr := procConnectNamedPipe.Call(uintptr(h), uintptr(unsafe.Pointer(&ov)))
	if ok != 0 {
		return true, nil
	}
	switch callErr {
	case syscall.ERROR_IO_PENDING:
	case errorPipeConnected:
		return true, nil
	case errorNoData:
		return false, nil
	default:
		return false, callErr
	}

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		cancelIO(h, &ov)
		return false, ErrServerClosed
	}
	l.pending = h
	l.pendingOV = &ov
	l.mu.Unlock()

	waitErr := waitForEvent(ev)

	l.mu.Lock()
	l.pending = 0
	l.pendingOV = nil
	closed := l.closed
	l.mu.Unlock()
	if closed {
		return false, ErrServerClosed
	}
	if waitErr != nil {
		return false, waitErr
	}
	// Internal holds the NTSTATUS of the completed operation; zero is
	// STATUS_SUCCESS, anything else means the client did not connect.
	return atomic.LoadUintptr(&ov.Internal) == 0, nil
}

// Close cancels a pending ConnectNamedPipe and stops Accept.
func (l *pipeListener) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	if l.next != 0 {
		syscall.CloseHandle(l.next)
		l.next = 0
	}
	if l.pending != 0 {
		if l.pendingOV != nil {
			cancelIO(l.pending, l.pendingOV)
		}
		_, _, _ = procDisconnectNamedPipe.Call(uintptr(l.pending))
	}
	return nil
}

// Addr returns the pipe name.
func (l *pipeListener) Addr() net.Addr { return l.addr }

// dialEndpoint opens the client end of the named pipe and verifies that the
// server process runs as the current user before the connection is handed
// out, so a pipe planted by another user is rejected before any credential
// is sent. ERROR_PIPE_BUSY means every server instance is taken; the daemon
// creates a new instance per Accept, so a short retry resolves it.
func dialEndpoint(ctx context.Context, path string, timeout time.Duration) (net.Conn, error) {
	name, err := resolvePipeName(path)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		h, err := openPipe(name)
		if err == nil {
			if err := verifyPipeServer(h); err != nil {
				_ = syscall.CloseHandle(h)
				return nil, fmt.Errorf("ipc: dialing %s: %w", name, err)
			}
			return &pipeConn{f: os.NewFile(uintptr(h), name), name: name}, nil
		}
		if !errors.Is(err, errorPipeBusy) {
			return nil, fmt.Errorf("ipc: dialing %s: %w", name, err)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("ipc: dialing %s: %w", name, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// peerIdentityOf cannot report kernel credentials on Windows. The pipe's
// per-user name and ACL and the server-process check in dialEndpoint stand
// in for it, so Peer() stays empty and peercred.Supported is false.
func peerIdentityOf(net.Conn) PeerIdentity { return PeerIdentity{} }

// endpointOwnedByCurrentUser has no file to inspect for a named pipe: the
// ownership guarantee comes from pipeNameFor, pipeSDDL and verifyPipeServer.
func endpointOwnedByCurrentUser(string) bool { return true }

// resolvePipeName maps the configured name to the current user's pipe.
func resolvePipeName(path string) (string, error) {
	sid, err := currentUserSID()
	if err != nil {
		return "", fmt.Errorf("ipc: resolving the current user for the pipe name: %w", err)
	}
	name, err := pipeNameFor(path, sid)
	if err != nil {
		return "", fmt.Errorf("ipc: pipe name %q: %w", path, err)
	}
	return name, nil
}

// currentUserSID returns the SID of the calling user in string form
// (S-1-5-21-...), which is what os/user reports as the uid on Windows.
func currentUserSID() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return u.Uid, nil
}

// currentPipeSecurityAttributes builds the ACL every server pipe instance
// is created with: full access for SYSTEM and the current user only.
func currentPipeSecurityAttributes() (*windows.SecurityAttributes, error) {
	sid, err := currentUserSID()
	if err != nil {
		return nil, fmt.Errorf("ipc: resolving the current user for the pipe ACL: %w", err)
	}
	sd, err := windows.SecurityDescriptorFromString(pipeSDDL(sid))
	if err != nil {
		return nil, fmt.Errorf("ipc: building the pipe security descriptor: %w", err)
	}
	return &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}, nil
}

// verifyPipeServer checks that the process serving the pipe runs as the
// current user. The pipe ACL already limits who may create it; this guards
// the client against a pipe that exists under the user's own name but was
// not created by the daemon's user, and reports a rejection the client
// turns into PEER_REJECTED.
func verifyPipeServer(h syscall.Handle) error {
	var serverPID uint32
	if err := windows.GetNamedPipeServerProcessId(windows.Handle(h), &serverPID); err != nil {
		return fmt.Errorf("ipc: identifying the pipe server process: %w", err)
	}
	same, err := processRunsAsCurrentUser(serverPID)
	if err != nil {
		return fmt.Errorf("ipc: checking the pipe server process %d: %w", serverPID, err)
	}
	if !same {
		return peerRejected("pipe server runs as a different user")
	}
	return nil
}

// processRunsAsCurrentUser reports whether pid holds a token whose user is
// the calling user.
func processRunsAsCurrentUser(pid uint32) (bool, error) {
	wantSID, err := currentUserSID()
	if err != nil {
		return false, err
	}
	want, err := windows.StringToSid(wantSID)
	if err != nil {
		return false, err
	}
	ph, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false, err
	}
	defer func() { _ = windows.CloseHandle(ph) }()
	var token windows.Token
	if err := windows.OpenProcessToken(ph, windows.TOKEN_QUERY, &token); err != nil {
		return false, err
	}
	defer func() { _ = token.Close() }()
	tu, err := token.GetTokenUser()
	if err != nil {
		return false, err
	}
	return tu.User.Sid.Equals(want), nil
}

func createNamedPipe(path string, first bool, securityAttributes *windows.SecurityAttributes) (syscall.Handle, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	flags := uint32(pipeAccessDuplex | fileFlagOverlapped)
	if first {
		flags |= fileFlagFirstPipeInstance
	}
	mode := uint32(pipeTypeByte | pipeReadmodeByte | pipeWait | securitySQoSPresent | securityIdentification)
	h, _, callErr := procCreateNamedPipeW.Call(
		uintptr(unsafe.Pointer(name)),
		uintptr(flags),
		uintptr(mode),
		uintptr(pipeUnlimitedInstances),
		uintptr(pipeBufferSize),
		uintptr(pipeBufferSize),
		uintptr(unsafe.Pointer(securityAttributes)),
		0,
	)
	if syscall.Handle(h) == syscall.InvalidHandle {
		return 0, callErr
	}
	return syscall.Handle(h), nil
}

func openPipe(path string) (syscall.Handle, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	h, err := syscall.CreateFile(
		name,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		0,
		nil,
		syscall.OPEN_EXISTING,
		fileFlagOverlapped,
		0,
	)
	if err != nil {
		return 0, err
	}
	return h, nil
}

func createEvent() (syscall.Handle, error) {
	h, _, err := procCreateEventW.Call(0, 0, 0, 0)
	if h == 0 {
		return 0, err
	}
	return syscall.Handle(h), nil
}

func waitForEvent(ev syscall.Handle) error {
	event, err := syscall.WaitForSingleObject(ev, syscall.INFINITE)
	if err != nil {
		return fmt.Errorf("ipc: waiting for pipe connection: %w", err)
	}
	if event != syscall.WAIT_OBJECT_0 {
		return fmt.Errorf("ipc: waiting for pipe connection: unexpected wait result %d", event)
	}
	return nil
}

func cancelIO(h syscall.Handle, ov *syscall.Overlapped) {
	_ = syscall.CancelIoEx(h, ov)
}
