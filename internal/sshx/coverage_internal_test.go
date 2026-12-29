package sshx

import "testing"

func TestCoverageKeepaliveFailures(t *testing.T) {
	if got := keepaliveFailures(0); got != DefaultKeepaliveFailures {
		t.Errorf("keepaliveFailures(0) = %d, want %d", got, DefaultKeepaliveFailures)
	}
	if got := keepaliveFailures(-3); got != DefaultKeepaliveFailures {
		t.Errorf("keepaliveFailures(-3) = %d, want %d", got, DefaultKeepaliveFailures)
	}
	if got := keepaliveFailures(4); got != 4 {
		t.Errorf("keepaliveFailures(4) = %d, want 4", got)
	}
}
