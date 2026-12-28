//go:build darwin

package peercred

import "golang.org/x/sys/unix"

// Supported reports whether this platform can report peer credentials for
// local sockets.
const Supported = true

// Get returns the identity of the process connected to the other end of the
// socket referred to by fd. It performs the getsockopt calls behind
// getpeereid(2) (LOCAL_PEERCRED) and additionally asks for LOCAL_PEERPID.
// struct xucred carries no dedicated gid field, so the gid is taken from the
// first group entry exactly as getpeereid(2) does. PID is left at zero when
// the kernel does not report a peer pid.
func Get(fd int) (Identity, error) {
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return Identity{}, err
	}
	id := Identity{UID: cred.Uid, OK: true}
	if cred.Ngroups > 0 {
		id.GID = cred.Groups[0]
	}
	if pid, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID); err == nil && pid > 0 {
		id.PID = int32(pid)
	}
	return id, nil
}
