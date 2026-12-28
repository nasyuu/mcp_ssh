//go:build !darwin && !linux && !windows

package peercred

// Supported reports whether this platform can report peer credentials for
// local sockets.
const Supported = false

// Get always returns ErrUnsupported on this platform.
func Get(fd int) (Identity, error) {
	return Identity{}, ErrUnsupported
}
