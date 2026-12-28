//go:build windows

package peercred

// Supported reports whether this platform can report peer credentials for
// local sockets. Windows named pipes do not expose them through this package;
// the listener enforces first-instance semantics instead.
const Supported = false

// Get always returns ErrUnsupported on Windows.
func Get(fd int) (Identity, error) {
	return Identity{}, ErrUnsupported
}
