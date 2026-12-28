//go:build linux

package peercred

import "golang.org/x/sys/unix"

// Supported reports whether this platform can report peer credentials for
// local sockets.
const Supported = true

// Get returns the identity of the process connected to the other end of the
// socket referred to by fd, using the SO_PEERCRED socket option.
func Get(fd int) (Identity, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return Identity{}, err
	}
	id := Identity{UID: cred.Uid, GID: cred.Gid, PID: cred.Pid, OK: true}
	id.PIDOK = cred.Pid > 0
	return id, nil
}
