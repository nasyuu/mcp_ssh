// Package peercred reports the operating-system identity of the process at
// the far end of a local socket connection.
//
// On unix sockets the credentials are supplied by the kernel when the
// connection is established, so they cannot be forged by the peer. On Windows
// named pipes the package reports [ErrUnsupported]; callers must enforce
// first-instance and access semantics at the listener instead.
package peercred

import "errors"

// ErrUnsupported is returned by Get on platforms that cannot report peer
// credentials for the local transport.
var ErrUnsupported = errors.New("peercred: peer credentials are not available on this platform")

// Identity is the operating-system identity of the process connected to the
// other end of a local socket.
type Identity struct {
	UID uint32 `json:"uid"`
	GID uint32 `json:"gid"`
	PID int32  `json:"pid"`
	// OK is true when the operating system reported credentials. When it is
	// false the other fields are zero and must not be trusted.
	OK bool `json:"ok"`
}
