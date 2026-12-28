package task

import (
	"strings"
	"testing"
)

// viewFixture builds a view over a plain byte slice with the given metadata.
// It panics on an invalid spec because the fixtures are all valid.
func viewFixture(data string, src viewSource, spec ViewSpec) View {
	src.data = []byte(data)
	if src.total == 0 {
		src.total = int64(len(data))
	}
	norm, err := spec.validate()
	if err != nil {
		panic(err)
	}
	return buildView(src, norm)
}

func TestViewModesOnCompleteOutput(t *testing.T) {
	// Truncated reports that retained output beyond the Lines/ToLine/MaxBytes
	// bounds was not returned (the client can page until it is false).
	// NextCursor is the stream position after the newest byte for every mode.
	data := "l1\nl2\nl3\nl4\nl5\n"
	tests := []struct {
		name    string
		spec    ViewSpec
		want    string
		trunc   bool
		dropped bool
		next    uint64
	}{
		{"head default", ViewSpec{Mode: "head"}, "l1\nl2\nl3\nl4\nl5\n", false, false, 15},
		{"head 2", ViewSpec{Mode: "head", Lines: 2}, "l1\nl2\n", true, false, 15},
		{"tail 2", ViewSpec{Mode: "tail", Lines: 2}, "l4\nl5\n", true, false, 15},
		{"tail more than available", ViewSpec{Mode: "tail", Lines: 50}, "l1\nl2\nl3\nl4\nl5\n", false, false, 15},
		{"head_tail 1/1", ViewSpec{Mode: "head_tail", LinesHead: 1, LinesTail: 1}, "l1\nl5\n", true, false, 15},
		{"head_tail 2/2", ViewSpec{Mode: "head_tail", LinesHead: 2, LinesTail: 2}, "l1\nl2\nl4\nl5\n", true, false, 15},
		{"head_tail overlapping merges", ViewSpec{Mode: "head_tail", LinesHead: 3, LinesTail: 3}, "l1\nl2\nl3\nl4\nl5\n", false, false, 15},
		{"head_tail adjacent merges", ViewSpec{Mode: "head_tail", LinesHead: 2, LinesTail: 3}, "l1\nl2\nl3\nl4\nl5\n", false, false, 15},
		{"range 2-4", ViewSpec{Mode: "range", FromLine: 2, ToLine: 4}, "l2\nl3\nl4\n", true, false, 15},
		{"range 2-end", ViewSpec{Mode: "range", FromLine: 2, ToLine: 0}, "l2\nl3\nl4\nl5\n", false, false, 15},
		{"range 0-2 clamps", ViewSpec{Mode: "range", FromLine: 0, ToLine: 2}, "l1\nl2\n", true, false, 15},
		{"range beyond end", ViewSpec{Mode: "range", FromLine: 9, ToLine: 12}, "", false, false, 15}, // nothing retained matches
		{"filter odd", ViewSpec{Mode: "filter", Filter: "^l[135]$"}, "l1\nl3\nl5\n", false, false, 15},
		{"filter with Lines cap", ViewSpec{Mode: "filter", Filter: "^l", Lines: 2}, "l1\nl2\n", true, false, 15},
		{"filter no match", ViewSpec{Mode: "filter", Filter: "^zzz"}, "", false, false, 15},
		{"full", ViewSpec{Mode: "full"}, "l1\nl2\nl3\nl4\nl5\n", false, false, 15},
		{"since 0", ViewSpec{Mode: "since", Cursor: 0}, "l1\nl2\nl3\nl4\nl5\n", false, false, 15},
		{"since 3", ViewSpec{Mode: "since", Cursor: 3}, "l2\nl3\nl4\nl5\n", false, false, 15},
		{"since at end", ViewSpec{Mode: "since", Cursor: 15}, "", false, false, 15},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := viewFixture(data, viewSource{}, tt.spec)
			if string(got.Bytes) != tt.want {
				t.Errorf("Bytes = %q, want %q", got.Bytes, tt.want)
			}
			if got.Truncated != tt.trunc {
				t.Errorf("Truncated = %v, want %v", got.Truncated, tt.trunc)
			}
			if got.Dropped != tt.dropped {
				t.Errorf("Dropped = %v, want %v", got.Dropped, tt.dropped)
			}
			if got.NextCursor != tt.next {
				t.Errorf("NextCursor = %d, want %d", got.NextCursor, tt.next)
			}
			if got.Total != int64(len(data)) {
				t.Errorf("Total = %d, want %d", got.Total, len(data))
			}
		})
	}
}

func TestViewReferenceDescriptor(t *testing.T) {
	v := viewFixture("l1\nl2\n", viewSource{total: 15, dropped: 7}, ViewSpec{Mode: "reference"})
	if v.Bytes != nil {
		t.Errorf("Bytes = %q, want nil", v.Bytes)
	}
	if v.Total != 15 || v.NextCursor != 15 {
		t.Errorf("Total/NextCursor = %d/%d, want 15/15", v.Total, v.NextCursor)
	}
	if !v.Truncated || !v.Dropped {
		t.Errorf("Truncated/Dropped = %v/%v, want true/true for a buffer with evicted bytes", v.Truncated, v.Dropped)
	}
}

func TestViewRunningOutputWithoutTrailingNewline(t *testing.T) {
	data := "l1\nl2\npartial"
	if got := viewFixture(data, viewSource{running: true}, ViewSpec{Mode: "tail", Lines: 1}); string(got.Bytes) != "partial" {
		t.Errorf("tail 1 = %q, want the partial last line", got.Bytes)
	}
	if got := viewFixture(data, viewSource{running: true}, ViewSpec{Mode: "tail", Lines: 2}); string(got.Bytes) != "l2\npartial" {
		t.Errorf("tail 2 = %q, want %q", got.Bytes, "l2\npartial")
	}
	if got := viewFixture(data, viewSource{running: true}, ViewSpec{Mode: "head", Lines: 3}); string(got.Bytes) != data {
		t.Errorf("head 3 = %q, want %q", got.Bytes, data)
	}
	if got := viewFixture(data, viewSource{running: true}, ViewSpec{Mode: "range", FromLine: 3}); string(got.Bytes) != "partial" {
		t.Errorf("range 3- = %q, want partial", got.Bytes)
	}
}

func TestViewMaxBytesCutsAtLineBoundaryWhenPossible(t *testing.T) {
	data := "l1\nl2\nl3\nl4\n"
	tests := []struct {
		name  string
		spec  ViewSpec
		want  string
		trunc bool
	}{
		{"head cut", ViewSpec{Mode: "head", MaxBytes: 4}, "l1\n", true},
		{"tail cut keeps the end", ViewSpec{Mode: "tail", MaxBytes: 4}, "l4\n", true},
		{"range cut", ViewSpec{Mode: "range", FromLine: 2, MaxBytes: 4}, "l2\n", true},
		{"full cut", ViewSpec{Mode: "full", MaxBytes: 6}, "l1\nl2\n", true},
		{"exact fit", ViewSpec{Mode: "full", MaxBytes: 12}, data, false},
		{"since cut advances cursor", ViewSpec{Mode: "since", MaxBytes: 4}, "l1\n", true},
		{"since cut next cursor", ViewSpec{Mode: "since", Cursor: 3, MaxBytes: 4}, "l2\n", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := viewFixture(data, viewSource{}, tt.spec)
			if string(got.Bytes) != tt.want {
				t.Errorf("Bytes = %q, want %q", got.Bytes, tt.want)
			}
			if got.Truncated != tt.trunc {
				t.Errorf("Truncated = %v, want %v", got.Truncated, tt.trunc)
			}
		})
	}
	if got := viewFixture(data, viewSource{}, ViewSpec{Mode: "since", MaxBytes: 4}); got.NextCursor != 3 {
		t.Errorf("since NextCursor = %d, want 3 (start of the unreturned bytes)", got.NextCursor)
	}
	if got := viewFixture(data, viewSource{}, ViewSpec{Mode: "since", Cursor: 3, MaxBytes: 4}); got.NextCursor != 6 {
		t.Errorf("since(3) NextCursor = %d, want 6", got.NextCursor)
	}
}

func TestViewMaxBytesSplitsSingleLongLine(t *testing.T) {
	data := "aaaaaaaa\nbbbb\n"
	head := viewFixture(data, viewSource{}, ViewSpec{Mode: "head", Lines: 1, MaxBytes: 4})
	if string(head.Bytes) != "aaaa" || !head.Truncated {
		t.Errorf("head = %q truncated=%v, want \"aaaa\" true", head.Bytes, head.Truncated)
	}
	// tail keeps the end of the newest line (the newline stays intact).
	tail := viewFixture(data, viewSource{}, ViewSpec{Mode: "tail", Lines: 1, MaxBytes: 4})
	if string(tail.Bytes) != "bbb\n" || !tail.Truncated {
		t.Errorf("tail = %q truncated=%v, want \"bbb\\n\" true", tail.Bytes, tail.Truncated)
	}
	// A cap smaller than a single line still returns MaxBytes bytes.
	since := viewFixture(data, viewSource{}, ViewSpec{Mode: "since", MaxBytes: 2})
	if string(since.Bytes) != "aa" || since.NextCursor != 2 {
		t.Errorf("since = %q next=%d, want \"aa\" next 2", since.Bytes, since.NextCursor)
	}
}

func TestViewHeadTailMaxBytesSplitsBudget(t *testing.T) {
	data := "h1\nh2\nh3\nt1\nt2\nt3\n"
	got := viewFixture(data, viewSource{}, ViewSpec{Mode: "head_tail", LinesHead: 2, LinesTail: 2, MaxBytes: 12})
	// Half the budget goes to each side: "h1\nh2\n" (6 bytes) + "t2\nt3\n" (6 bytes).
	if string(got.Bytes) != "h1\nh2\nt2\nt3\n" {
		t.Errorf("Bytes = %q", got.Bytes)
	}
	if !got.Truncated {
		t.Errorf("Truncated = false, want true")
	}
}

func TestViewDroppedOlderOutput(t *testing.T) {
	// "l1\nl2\nl3\n" (9 bytes) lost its first byte "l": the fragment
	// "1\n" is the oldest retained line and belongs to absolute line 1.
	src := viewSource{total: 9, dropped: 1, droppedN: 0, headPartial: true}
	head := viewFixture("1\nl2\nl3\n", src, ViewSpec{Mode: "head", Lines: 2})
	if string(head.Bytes) != "1\nl2\n" {
		t.Errorf("head = %q", head.Bytes)
	}
	if !head.Dropped {
		t.Errorf("head.Dropped = false, want true")
	}
	tail := viewFixture("1\nl2\nl3\n", src, ViewSpec{Mode: "tail", Lines: 2})
	if string(tail.Bytes) != "l2\nl3\n" || tail.Dropped {
		t.Errorf("tail = %q dropped=%v, want l2\\nl3\\n false", tail.Bytes, tail.Dropped)
	}
	since := viewFixture("1\nl2\nl3\n", src, ViewSpec{Mode: "since", Cursor: 0})
	if string(since.Bytes) != "1\nl2\nl3\n" || !since.Dropped || since.NextCursor != 9 {
		t.Errorf("since = %q dropped=%v next=%d", since.Bytes, since.Dropped, since.NextCursor)
	}
	// Line numbers are absolute: line 1 is gone, the fragment belongs to it.
	rng := viewFixture("1\nl2\nl3\n", src, ViewSpec{Mode: "range", FromLine: 1, ToLine: 2})
	if string(rng.Bytes) != "1\nl2\n" || !rng.Dropped {
		t.Errorf("range 1-2 = %q dropped=%v", rng.Bytes, rng.Dropped)
	}
	rng = viewFixture("1\nl2\nl3\n", src, ViewSpec{Mode: "range", FromLine: 2, ToLine: 0})
	if string(rng.Bytes) != "l2\nl3\n" || rng.Dropped {
		t.Errorf("range 2- = %q dropped=%v", rng.Bytes, rng.Dropped)
	}
	ref := viewFixture("1\nl2\nl3\n", src, ViewSpec{Mode: "reference"})
	if !ref.Dropped || ref.Total != 9 {
		t.Errorf("reference dropped=%v total=%d, want true 9", ref.Dropped, ref.Total)
	}
}

func TestViewSpecValidation(t *testing.T) {
	tests := []ViewSpec{
		{Mode: ""},
		{Mode: "middle"},
		{Mode: "head", MaxBytes: -1, Lines: -1}, // negative values fall back to defaults: valid
		{Mode: "filter", Filter: "("},
		{Mode: "range", FromLine: -1}, // negative bounds are clamped: valid
	}
	for i, spec := range tests {
		_, err := spec.validate()
		switch i {
		case 2, 4:
			if err != nil {
				t.Errorf("spec %d: validate() = %v, want nil", i, err)
			}
		default:
			if err == nil {
				t.Errorf("spec %d (%s): validate() = nil, want error", i, spec.Mode)
			}
		}
	}
	spec := ViewSpec{Mode: "full", MaxBytes: 10 << 20}
	norm, err := spec.validate()
	if err != nil {
		t.Fatalf("validate() = %v", err)
	}
	if norm.MaxBytes != MaxViewBytes {
		t.Errorf("MaxBytes = %d, want clamp to %d", spec.MaxBytes, MaxViewBytes)
	}
}

func TestViewLargeOutputIsBounded(t *testing.T) {
	data := strings.Repeat("x", 3<<20) // 3 MiB, far beyond MaxViewBytes
	got := viewFixture(data, viewSource{}, ViewSpec{Mode: "full", MaxBytes: 5 << 20})
	if len(got.Bytes) != MaxViewBytes {
		t.Errorf("len(Bytes) = %d, want %d", len(got.Bytes), MaxViewBytes)
	}
	if !got.Truncated {
		t.Errorf("Truncated = false, want true")
	}
}
