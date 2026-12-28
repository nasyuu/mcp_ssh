package task

import (
	"bytes"
	"strings"
	"testing"
)

func TestRingKeepsNewestBytesAndCounts(t *testing.T) {
	r := NewRing(8)
	r.Append([]byte("hello"))
	if got := string(r.Bytes()); got != "hello" {
		t.Fatalf("Bytes() = %q", got)
	}
	r.Append([]byte(" world"))
	// "hello world" is 11 bytes; the oldest 3 are dropped.
	if got := string(r.Bytes()); got != "lo world" {
		t.Fatalf("Bytes() = %q, want %q", got, "lo world")
	}
	if r.Len() != 8 {
		t.Errorf("Len() = %d, want 8", r.Len())
	}
	if r.Total() != 11 {
		t.Errorf("Total() = %d, want 11", r.Total())
	}
	if r.Dropped() != 3 {
		t.Errorf("Dropped() = %d, want 3", r.Dropped())
	}
}

func TestRingAppendLargerThanCapacity(t *testing.T) {
	r := NewRing(4)
	r.Append([]byte("abcdefgh"))
	if got := string(r.Bytes()); got != "efgh" {
		t.Fatalf("Bytes() = %q, want efgh", got)
	}
	if r.Dropped() != 4 {
		t.Errorf("Dropped() = %d, want 4", r.Dropped())
	}
	r.Append(bytes.Repeat([]byte("x"), 10))
	if r.Len() != 4 {
		t.Errorf("Len() = %d, want 4", r.Len())
	}
	if r.Total() != 18 {
		t.Errorf("Total() = %d, want 18", r.Total())
	}
}

func TestRingHeadPartialAndDroppedLines(t *testing.T) {
	// Cutting inside line 1 leaves a fragment first.
	r := NewRing(10)
	r.Append([]byte("l1\nl2\nl3\nl4\n"))
	if got := string(r.Bytes()); got != "\nl2\nl3\nl4\n" {
		t.Fatalf("Bytes() = %q", got)
	}
	if !r.HeadPartial() {
		t.Errorf("HeadPartial() = false after cutting inside line 1")
	}
	if r.DroppedLines() != 0 {
		t.Errorf("DroppedLines() = %d, want 0", r.DroppedLines())
	}
	// Cutting exactly at a newline keeps a clean line boundary.
	r3 := NewRing(3)
	r3.Append([]byte("l1\nl2\n"))
	if got := string(r3.Bytes()); got != "l2\n" {
		t.Fatalf("Bytes() = %q, want l2\\n", got)
	}
	if r3.HeadPartial() {
		t.Errorf("HeadPartial() = true, retained data starts at a line boundary")
	}
	if r3.DroppedLines() != 1 {
		t.Errorf("DroppedLines() = %d, want 1", r3.DroppedLines())
	}
}

func TestRingSinceCursor(t *testing.T) {
	r := NewRing(4)
	r.Append([]byte("abcdef")) // retains "cdef", total 6
	tests := []struct {
		cursor  uint64
		want    string
		next    uint64
		dropped bool
	}{
		{0, "cdef", 6, true},
		{2, "cdef", 6, false},
		{4, "ef", 6, false},
		{6, "", 6, false},
		{9, "", 6, false},
	}
	for _, tt := range tests {
		got, next, dropped := r.Since(tt.cursor)
		if string(got) != tt.want || next != tt.next || dropped != tt.dropped {
			t.Errorf("Since(%d) = %q, %d, %v; want %q, %d, %v", tt.cursor, got, next, dropped, tt.want, tt.next, tt.dropped)
		}
	}
}

func TestRingEmptyAndZeroCapacity(t *testing.T) {
	r := NewRing(0)
	r.Append([]byte("abc"))
	if r.Len() != 0 || r.Total() != 3 || r.Dropped() != 3 {
		t.Errorf("zero-capacity ring: len %d total %d dropped %d", r.Len(), r.Total(), r.Dropped())
	}
	if got, _, _ := r.Since(0); len(got) != 0 {
		t.Errorf("Since on empty ring = %q", got)
	}
	e := NewRing(8)
	if e.Bytes() != nil {
		t.Errorf("empty Bytes() = %q, want nil", e.Bytes())
	}
	if e.HeadPartial() {
		t.Errorf("empty ring HeadPartial() = true")
	}
}

func TestRingBytesIsACopy(t *testing.T) {
	r := NewRing(8)
	r.Append([]byte("abc"))
	b := r.Bytes()
	b[0] = 'x'
	if got := string(r.Bytes()); got != "abc" {
		t.Errorf("Bytes() shared memory: %q", got)
	}
}

func TestRingLongLines(t *testing.T) {
	r := NewRing(1024)
	var sb strings.Builder
	for i := 0; i < 500; i++ {
		sb.WriteString("line with a moderate amount of text to fill the buffer\n")
	}
	r.Append([]byte(sb.String()))
	if r.Total() != int64(sb.Len()) {
		t.Errorf("Total() = %d, want %d", r.Total(), sb.Len())
	}
	if r.Dropped() == 0 {
		t.Errorf("expected dropped bytes for %d bytes into a 1024 ring", sb.Len())
	}
	if r.Len() > 1024 {
		t.Errorf("Len() = %d exceeds capacity", r.Len())
	}
}
