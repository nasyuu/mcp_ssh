package shellparse

import (
	"strings"
	"testing"
)

// TestCoverageShellparseBoolLongOptionsAnalyseCommand guards that boolean
// long options of interpreters ("bash --norc -c ...") do not swallow the next
// word (the -c flag and its script), which would previously keep the shell at
// High/interpreter and skip the embedded command's risk entirely.
func TestCoverageShellparseBoolLongOptionsAnalyseCommand(t *testing.T) {
	for _, src := range []string{
		"bash --norc -c 'rm -rf /'",
		"bash --noprofile -c 'rm -rf /'",
		"sh --posix -c 'rm -rf /'",
		"bash -o pipefail -c 'rm -rf /'",
		"bash -O extglob -c 'rm -rf /'",
	} {
		a := Parse(src)
		if a.Unparsed {
			t.Errorf("%q: unexpectedly unparsed: %v", src, a.Reasons)
			continue
		}
		if a.Risk != RiskCritical || !a.HasReason(ReasonDestructive) {
			t.Errorf("%q: risk=%s reasons=%v, want critical with destructive", src, a.Risk, a.Reasons)
		}
	}
	// Running a script must preserve the script path in argv.
	a := Parse("bash --norc /tmp/setup.sh")
	if a.Unparsed || len(a.Commands) != 1 {
		t.Fatalf("bash --norc script: unparsed=%v commands=%d", a.Unparsed, len(a.Commands))
	}
	if !strings.Contains(strings.Join(a.Commands[0].Argv, " "), "/tmp/setup.sh") {
		t.Errorf("bash --norc script argv = %q, want it to contain the script path", a.Commands[0].Argv)
	}
}
