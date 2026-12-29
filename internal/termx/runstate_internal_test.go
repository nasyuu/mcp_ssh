package termx

import (
	"testing"
)

// A wrapper line can be flushed by a freshly started nested shell before it
// runs: the start marker never appears, but the shell is idle at its prompt.
// The interrupt recovery probe then prints only this run's end marker. It must
// complete the run (with the pre-probe output bounded by the cut) instead of
// leaving it stuck as ErrNoCompletion.
func TestRunStateAcceptsRecoveryEndMarkerWithoutStartMarker(t *testing.T) {
	const nonce = "0123456789abcdef0123456789abcdef"
	for _, mode := range []MarkerMode{MarkersControl, MarkersPrintable} {
		r := newRunState(nonce, RunOptions{})
		r.markers = mode
		r.markCut()
		var end string
		if mode == MarkersPrintable {
			// Echoed wrapper input holds the start marker text followed by a
			// backslash-newline, which is not a real start marker.
			r.feed([]byte("printf '<<MSSH:" + nonce + ":start>>\\n'; echo lost\r\n"))
			end = "<<MSSH:" + nonce + ":7>>\r\n"
		} else {
			r.feed([]byte("echo lost\r\n"))
			end = "\x1e" + nonce + ":7\x1e"
		}
		r.feed([]byte(end))
		select {
		case <-r.done:
		default:
			t.Fatalf("mode %v: run did not complete on recovery end marker without start marker", mode)
		}
		res, ok := r.result()
		if !ok {
			t.Fatalf("mode %v: result not marked complete", mode)
		}
		if res.ExitCode != nil {
			t.Fatalf("mode %v: exit code = %v, want nil for a command that never started", mode, res.ExitCode)
		}
		if !res.Unknown || !res.NeverStarted {
			t.Fatalf("mode %v: result must be marked unknown/never-started when the command never began", mode)
		}
		if r.started {
			t.Fatalf("mode %v: run must not claim it saw a start marker", mode)
		}
		if res.Output != "" {
			t.Fatalf("mode %v: output = %q, want empty (everything was probe echo before timeout)", mode, res.Output)
		}
	}
}
