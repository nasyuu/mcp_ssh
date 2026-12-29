package shellparse

import "testing"

// TestCoverageShellparseSgdiskIsDestructive guards the disk-partitioning tool:
// tables.go lists "sgdisk" in prefixRules as critical/destructive, but an
// exact-name rule shadowed that entry and reported only High/system-change.
// This test fails before the fix and passes once the exact rule is removed.
func TestCoverageShellparseSgdiskIsDestructive(t *testing.T) {
	risk, reason := classify("sgdisk", nil)
	if risk != RiskCritical || reason != ReasonDestructive {
		t.Fatalf("classify(sgdisk) = (%s, %q), want (%s, %q)", risk, reason, RiskCritical, ReasonDestructive)
	}
	// The family naming pattern must stay consistent with gdisk/cgdisk.
	for _, name := range []string{"gdisk", "cgdisk"} {
		r, rs := classify(name, nil)
		if r != RiskCritical || rs != ReasonDestructive {
			t.Errorf("classify(%s) = (%s, %q), want (%s, %q)", name, r, rs, RiskCritical, ReasonDestructive)
		}
	}
}
