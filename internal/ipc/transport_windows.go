//go:build windows

package ipc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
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

// pipeNamePrefix is the only accepted form of ServerOptions.Path on Windows.
const pipeNamePrefix = `\\.\pipe\`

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

// listenEndpoint claims the pipe name. FILE_FLAG_FIRST_PIPE_INSTANCE makes
// CreateNamedPipe fail with ERROR_ACCESS_DENIED when a daemon already owns
// the name; unlike a socket file, a pipe name disappears with its last
// handle, so there is no stale-endpoint case.
func listenEndpoint(path string) (net.Listener, error) {
	if !strings.HasPrefix(path, pipeNamePrefix) {
		return nil, fmt.Errorf("ipc: pipe name %q must start with %s", path, pipeNamePrefix)
	}
	h, err := createNamedPipe(path, true)
	if err != nil {
		if errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
			return nil, fmt.Errorf("%w: %s is owned by a live daemon", ErrAlreadyRunning, path)
		}
		return nil, fmt.Errorf("ipc: creating pipe %s: %w", path, err)
	}
	return &pipeListener{name: path, next: h, addr: pipeAddr(path)}, nil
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
			if h, err = createNamedPipe(l.name, false); err != nil {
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

// dialEndpoint opens the client end of the named pipe. ERROR_PIPE_BUSY means
// every server instance is taken; the daemon creates a new instance per
// Accept, so a short retry resolves it.
func dialEndpoint(ctx context.Context, path string, timeout time.Duration) (net.Conn, error) {
	deadline := time.Now().Add(timeout)
	for {
		h, err := openPipe(path)
		if err == nil {
			return &pipeConn{f: os.NewFile(uintptr(h), path), name: path}, nil
		}
		if !errors.Is(err, errorPipeBusy) {
			return nil, fmt.Errorf("ipc: dialing %s: %w", path, err)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("ipc: dialing %s: %w", path, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// peerIdentityOf cannot report credentials on Windows; the listener's
// first-instance flag and the pipe's ACL stand in for the uid check.
func peerIdentityOf(net.Conn) PeerIdentity { return PeerIdentity{} }

func createNamedPipe(path string, first bool) (syscall.Handle, error) {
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
		0,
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
