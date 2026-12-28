//go:build !windows && !unix

package ipc

import (
	"context"
	"errors"
	"net"
	"time"
)

// errNoTransport is returned on platforms that have neither unix sockets nor
// Windows named pipes; MSSH does not target them.
var errNoTransport = errors.New("ipc: no local transport on this platform")

func listenEndpoint(string) (net.Listener, error) { return nil, errNoTransport }

func dialEndpoint(context.Context, string, time.Duration) (net.Conn, error) {
	return nil, errNoTransport
}

func peerIdentityOf(net.Conn) PeerIdentity { return PeerIdentity{} }

// endpointOwnedByCurrentUser has no file to inspect on platforms without a
// local transport.
func endpointOwnedByCurrentUser(string) bool { return true }
