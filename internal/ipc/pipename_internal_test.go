package ipc

import (
	"strings"
	"testing"
)

const testSID = "S-1-5-21-3623811015-3361044348-30300820-1001"

// TestPOC05_PipeNameIsNamespacedPerUser checks that a bare name and a full
// pipe path resolve to the same per-user pipe and that a SID or name that
// could escape the namespace is rejected.
func TestPOC05_PipeNameIsNamespacedPerUser(t *testing.T) {
	const want = `\\.\pipe\mssh-` + testSID + `-daemon`
	for _, in := range []string{"daemon", `\\.\pipe\daemon`, `\\.\pipe\mssh-` + testSID + `-daemon`} {
		got, err := pipeNameFor(in, testSID)
		if err != nil {
			t.Fatalf("PipeNameFor(%q): %v", in, err)
		}
		if got != want {
			t.Fatalf("PipeNameFor(%q) = %q, want %q", in, got, want)
		}
	}
	for _, in := range []string{"", `\\.\pipe\`, `sub\dir`, `\\.\pipe\a\b`} {
		if _, err := pipeNameFor(in, testSID); err == nil {
			t.Fatalf("PipeNameFor(%q) succeeded, want rejection", in)
		}
	}
	for _, sid := range []string{"", "S-1-5-21;)(A;;GA;;;WD)", `S-1-5-21\..\x`} {
		if _, err := pipeNameFor("daemon", sid); err == nil {
			t.Fatalf("PipeNameFor with sid %q succeeded, want rejection", sid)
		}
	}
	other, err := pipeNameFor("daemon", "S-1-5-21-1-2-3-1001")
	if err != nil {
		t.Fatal(err)
	}
	if other == want {
		t.Fatal("two users resolved to the same pipe name")
	}
}

// TestPOC05_PipeSDDLGrantsAccessToSystemAndUserOnly checks the descriptor
// that keeps the pipe private to the daemon's user.
func TestPOC05_PipeSDDLGrantsAccessToSystemAndUserOnly(t *testing.T) {
	got := pipeSDDL(testSID)
	want := "D:P(A;;GA;;;SY)(A;;GA;;;" + testSID + ")"
	if got != want {
		t.Fatalf("PipeSDDL = %q, want %q", got, want)
	}
	for _, ace := range []string{"WD", "BU", "BA", "AU"} {
		if strings.Contains(got, ";;"+ace+")") {
			t.Fatalf("PipeSDDL grants access to group %s: %q", ace, got)
		}
	}
}
