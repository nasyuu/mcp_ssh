//go:build darwin

package peercred

import (
	"testing"

	"golang.org/x/sys/unix"
)

// TestPOC05_IdentityPIDUnavailable checks that a credential without a peer
// pid is still usable for the uid check (OK) while callers that need the pid
// can tell it apart (PIDOK).
func TestPOC05_IdentityPIDUnavailable(t *testing.T) {
	cred := &unix.Xucred{Uid: 501, Ngroups: 1}
	cred.Groups[0] = 20
	id := withPeerPID(identityFromXucred(cred), 0)
	if !id.OK || id.UID != 501 || id.GID != 20 {
		t.Fatalf("identity without pid = %+v, want OK uid 501 gid 20", id)
	}
	if id.PIDOK || id.PID != 0 {
		t.Fatalf("PIDOK/PID = %v/%d without a kernel pid, want false/0", id.PIDOK, id.PID)
	}
	id = withPeerPID(identityFromXucred(cred), 4242)
	if !id.PIDOK || id.PID != 4242 {
		t.Fatalf("PIDOK/PID = %v/%d with kernel pid 4242, want true/4242", id.PIDOK, id.PID)
	}
}
