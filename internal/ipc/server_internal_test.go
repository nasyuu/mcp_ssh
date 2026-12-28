package ipc

import (
	"strings"
	"testing"
)

// TestSafeClientID documents how an unauthenticated client id is rendered in
// logs: control characters and invalid bytes are replaced and the value is
// truncated, so a hostile hello cannot forge log lines or flood the log.
func TestSafeClientID(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"empty", "", ""},
		{"plain", "cli", "cli"},
		{"control characters", "a\x00b\x1b[31mc\nd", "a?b?[31mc?d"},
		{"invalid utf-8", "\xff\xfe", "??"},
		{"truncated", strings.Repeat("x", 200), strings.Repeat("x", 64)},
		{"truncates at a rune boundary", strings.Repeat("é", 100), strings.Repeat("é", 64)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := safeClientID(tc.in); got != tc.want {
				t.Fatalf("safeClientID(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
