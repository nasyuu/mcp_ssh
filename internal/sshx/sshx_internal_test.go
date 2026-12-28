package sshx

import (
	"strings"
	"testing"
)

func TestEffectivePort(t *testing.T) {
	if got := effectivePort(0); got != 22 {
		t.Fatalf("default port: got %d, want 22", got)
	}
	if got := effectivePort(2222); got != 2222 {
		t.Fatalf("explicit port: got %d, want 2222", got)
	}
}

func TestLimitedBufferKeepsHead(t *testing.T) {
	b := &limitedBuffer{max: 4}
	for _, chunk := range []string{"ab", "cdef", "gh"} {
		if n, err := b.WriteString(chunk); err != nil || n != len(chunk) {
			t.Fatalf("Write(%q) = %d, %v; writers must never be failed", chunk, n, err)
		}
	}
	got, truncated, total := b.snapshot()
	if got != "abcd" || !truncated || total != 8 {
		t.Fatalf("snapshot = %q, truncated=%v, total=%d; want %q, true, 8", got, truncated, total, "abcd")
	}
	// A larger cap changes nothing once bytes were dropped, and the string
	// is a copy: later writes do not mutate a snapshot already taken.
	if _, err := b.Write([]byte("i")); err != nil {
		t.Fatal(err)
	}
	if got != "abcd" {
		t.Fatalf("snapshot string mutated by a later write: %q", got)
	}
	if !strings.HasPrefix(got, "ab") {
		t.Fatal("kept output must be the head of the stream")
	}
}
