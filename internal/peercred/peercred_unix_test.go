//go:build darwin || linux

package peercred_test

import (
	"os"
	"syscall"
	"testing"

	"mssh/internal/peercred"
)

// TestPOC05_PeercredUnixSocketPair checks that the identity reported for the
// far end of an AF_UNIX socket pair is the identity of the current process.
func TestPOC05_PeercredUnixSocketPair(t *testing.T) {
	if !peercred.Supported {
		t.Skip("peer credentials are not available on this platform")
	}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatalf("Socketpair: %v", err)
	}
	defer func() { _ = syscall.Close(fds[0]) }()
	defer func() { _ = syscall.Close(fds[1]) }()

	id, err := peercred.Get(fds[0])
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !id.OK {
		t.Fatalf("OK = false, want true")
	}
	if got, want := id.UID, uint32(os.Getuid()); got != want {
		t.Errorf("UID = %d, want %d", got, want)
	}
	if got, want := id.GID, uint32(os.Getgid()); got != want {
		t.Errorf("GID = %d, want %d", got, want)
	}
	if got, want := id.PID, int32(os.Getpid()); got != want {
		t.Errorf("PID = %d, want %d", got, want)
	}
	if !id.PIDOK {
		t.Errorf("PIDOK = false, want true: the kernel reported a pid for the socket pair")
	}
}

// TestPOC05_PeercredInvalidFD checks that an invalid descriptor reports an
// error instead of a zero-valued identity.
func TestPOC05_PeercredInvalidFD(t *testing.T) {
	if !peercred.Supported {
		t.Skip("peer credentials are not available on this platform")
	}
	if _, err := peercred.Get(-1); err == nil {
		t.Fatal("Get(-1) = nil error, want error")
	}
}
