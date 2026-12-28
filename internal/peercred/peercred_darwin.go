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
// first group entry exactly as getpeereid(2) does. The uid and gid are
// reported with OK=true whenever LOCAL_PEERCRED succeeds; when the kernel
// does not answer LOCAL_PEERPID the call still succeeds with OK=true,
// PIDOK=false and a zero PID, so the identity remains usable for uid checks
// and only the pid must be treated as unknown.
func Get(fd int) (Identity, error) {
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return Identity{}, err
	}
	id := identityFromXucred(cred)
	if pid, err := unix.GetsockoptInt(fd, unix.SOL_LOCAL, unix.LOCAL_PEERPID); err == nil {
		id = withPeerPID(id, pid)
	}
	return id, nil
}

// identityFromXucred maps an xucred to an Identity with OK set and no pid.
func identityFromXucred(cred *unix.Xucred) Identity {
	id := Identity{UID: cred.Uid, OK: true}
	if cred.Ngroups > 0 {
		id.GID = cred.Groups[0]
	}
	return id
}

// withPeerPID records the kernel-reported pid. A pid that is not positive
// marks the pid as unavailable (PIDOK=false) and leaves the identity valid.
func withPeerPID(id Identity, pid int) Identity {
	if pid > 0 {
		id.PID = int32(pid)
		id.PIDOK = true
	}
	return id
}
