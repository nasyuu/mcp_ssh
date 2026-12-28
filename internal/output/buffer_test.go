package output_test

import (
	"bytes"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"

	"mssh/internal/output"
	"mssh/internal/redact"
)

// upperRedactor is a trivial deterministic redactor for tests: it uppercases
// every ASCII letter and replaces "secret" with "[X]".
type upperRedactor struct{}

func (upperRedactor) Redact(b []byte) []byte {
	s := strings.ReplaceAll(string(b), "secret", "[X]")
	out := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		out[i] = c
	}
	return out
}

// redactAdapter is the caller-side adapter the package contract asks for:
// the output package never imports internal/redact itself.
type redactAdapter struct{ r *redact.Redactor }

func (a redactAdapter) Redact(b []byte) []byte { return a.r.Bytes(b) }

func mustView(t *testing.T, s output.Viewer, spec output.ViewSpec) output.View {
	t.Helper()
	v, err := s.View(spec)
	if err != nil {
		t.Fatalf("View(%+v): %v", spec, err)
	}
	return v
}

func TestBufferAppendCompletesPartialLines(t *testing.T) {
	b := output.NewBuffer(0, nil)
	if got := b.Len(); got != 0 {
		t.Fatalf("empty Len = %d", got)
	}
	b.Append([]byte("par"))
	if got := b.Lines(); got != 1 {
		t.Fatalf("Lines after partial append = %d, want 1", got)
	}
	if got := string(b.Bytes()); got != "par" {
		t.Fatalf("Bytes after partial append = %q", got)
	}
	c := b.Append([]byte("tial\nnext\n"))
	if want := (output.Cursor{Seq: 1, Offset: 13}); c != want {
		t.Fatalf("Append cursor = %+v, want %+v", c, want)
	}
	if got := b.Lines(); got != 2 {
		t.Fatalf("Lines = %d, want 2", got)
	}
	if got := string(b.Bytes()); got != "partial\nnext\n" {
		t.Fatalf("Bytes = %q", got)
	}
	if got := b.Len(); got != len("partial\nnext\n") {
		t.Fatalf("Len = %d", got)
	}
	if got := b.Total(); got != int64(len("par")+len("tial\nnext\n")) {
		t.Fatalf("Total = %d", got)
	}
	// Empty appends return the current end cursor.
	if got := b.Append(nil); got != c {
		t.Fatalf("Append(nil) cursor = %+v, want %+v", got, c)
	}
}

func TestBufferViewModes(t *testing.T) {
	const data = "l1\nl2\nl3\nl4\nl5\n"
	b := output.NewBuffer(0, nil)
	b.Append([]byte(data))
	end := output.Cursor{Seq: 1, Offset: len(data)}

	head := mustView(t, b, output.ViewSpec{Mode: output.ModeHead, Lines: 2})
	if string(head.Bytes) != "l1\nl2\n" || head.Lines != 2 || !head.Truncated || head.Dropped {
		t.Fatalf("head = %+v (%q)", head, head.Bytes)
	}
	if head.Next != (output.Cursor{Seq: 1, Offset: 6}) {
		t.Fatalf("head.Next = %+v", head.Next)
	}
	if since := mustView(t, b, output.ViewSpec{Mode: output.ModeSince, Cursor: head.Next}); string(since.Bytes) != "l3\nl4\nl5\n" {
		t.Fatalf("since(head.Next) = %q", since.Bytes)
	}

	tail := mustView(t, b, output.ViewSpec{Mode: output.ModeTail, Lines: 2})
	if string(tail.Bytes) != "l4\nl5\n" || tail.Lines != 2 || !tail.Truncated || tail.Next != end {
		t.Fatalf("tail = %+v (%q) next=%+v", tail, tail.Bytes, tail.Next)
	}
	tailAll := mustView(t, b, output.ViewSpec{Mode: output.ModeTail, Lines: 5})
	if string(tailAll.Bytes) != data || tailAll.Truncated {
		t.Fatalf("tail(5) = %+v (%q)", tailAll, tailAll.Bytes)
	}
	tailMore := mustView(t, b, output.ViewSpec{Mode: output.ModeTail, Lines: 50})
	if string(tailMore.Bytes) != data || tailMore.Truncated || tailMore.Dropped {
		t.Fatalf("tail(50) = %+v (%q)", tailMore, tailMore.Bytes)
	}

	ht := mustView(t, b, output.ViewSpec{Mode: output.ModeHeadTail, LinesHead: 1, LinesTail: 1})
	if string(ht.Bytes) != "l1\n… (3 lines omitted)\nl5\n" || ht.Lines != 2 || !ht.Truncated || ht.Next != end {
		t.Fatalf("head_tail = %+v (%q) next=%+v", ht, ht.Bytes, ht.Next)
	}
	htAll := mustView(t, b, output.ViewSpec{Mode: output.ModeHeadTail, LinesHead: 3, LinesTail: 3})
	if string(htAll.Bytes) != data || htAll.Truncated || htAll.Lines != 5 {
		t.Fatalf("head_tail(3,3) = %+v (%q)", htAll, htAll.Bytes)
	}

	rng := mustView(t, b, output.ViewSpec{Mode: output.ModeRange, FromLine: 2, ToLine: 3})
	if string(rng.Bytes) != "l2\nl3\n" || rng.Lines != 2 || !rng.Truncated || rng.Next != (output.Cursor{Seq: 1, Offset: 9}) {
		t.Fatalf("range(2,3) = %+v (%q) next=%+v", rng, rng.Bytes, rng.Next)
	}
	rngEnd := mustView(t, b, output.ViewSpec{Mode: output.ModeRange, FromLine: 2, ToLine: 0})
	if string(rngEnd.Bytes) != "l2\nl3\nl4\nl5\n" || rngEnd.Truncated || rngEnd.Next != end {
		t.Fatalf("range(2,0) = %+v (%q)", rngEnd, rngEnd.Bytes)
	}
	rngNone := mustView(t, b, output.ViewSpec{Mode: output.ModeRange, FromLine: 9, ToLine: 0})
	if len(rngNone.Bytes) != 0 || rngNone.Lines != 0 || rngNone.Truncated {
		t.Fatalf("range(9,0) = %+v (%q)", rngNone, rngNone.Bytes)
	}
	rngFirst := mustView(t, b, output.ViewSpec{Mode: output.ModeRange, FromLine: 1, ToLine: 1})
	if string(rngFirst.Bytes) != "l1\n" || rngFirst.Next != (output.Cursor{Seq: 1, Offset: 3}) {
		t.Fatalf("range(1,1) = %+v (%q)", rngFirst, rngFirst.Bytes)
	}

	full := mustView(t, b, output.ViewSpec{Mode: output.ModeFull})
	if string(full.Bytes) != data || full.Truncated || full.Dropped || full.Lines != 5 || full.Next != end {
		t.Fatalf("full = %+v (%q)", full, full.Bytes)
	}
	if full.Total != int64(len(data)) {
		t.Fatalf("full.Total = %d", full.Total)
	}

	flt := mustView(t, b, output.ViewSpec{Mode: output.ModeFilter, Filter: `^l[24]$`})
	if string(flt.Bytes) != "l2\nl4\n" || flt.Lines != 2 || flt.Truncated || flt.Next != end {
		t.Fatalf("filter = %+v (%q) next=%+v", flt, flt.Bytes, flt.Next)
	}
	fltNone := mustView(t, b, output.ViewSpec{Mode: output.ModeFilter, Filter: "nothing"})
	if len(fltNone.Bytes) != 0 || fltNone.Lines != 0 || fltNone.Truncated {
		t.Fatalf("filter(none) = %+v (%q)", fltNone, fltNone.Bytes)
	}
	if _, err := b.View(output.ViewSpec{Mode: output.ModeFilter, Filter: "("}); !errors.Is(err, output.ErrInvalidFilter) {
		t.Fatalf("invalid filter error = %v", err)
	}

	since := mustView(t, b, output.ViewSpec{Mode: output.ModeSince})
	if string(since.Bytes) != data || since.Truncated || since.Dropped || since.Next != end {
		t.Fatalf("since(zero) = %+v (%q)", since, since.Bytes)
	}
	sinceMid := mustView(t, b, output.ViewSpec{Mode: output.ModeSince, Cursor: output.Cursor{Seq: 1, Offset: 9}})
	if string(sinceMid.Bytes) != "l4\nl5\n" || sinceMid.Next != end {
		t.Fatalf("since(9) = %+v (%q)", sinceMid, sinceMid.Bytes)
	}
	sinceEnd := mustView(t, b, output.ViewSpec{Mode: output.ModeSince, Cursor: end})
	if len(sinceEnd.Bytes) != 0 || sinceEnd.Truncated || sinceEnd.Next != end {
		t.Fatalf("since(end) = %+v (%q)", sinceEnd, sinceEnd.Bytes)
	}

	ref := mustView(t, b, output.ViewSpec{Mode: output.ModeReference})
	if len(ref.Bytes) != 0 || ref.Lines != 5 || ref.Total != int64(len(data)) || ref.Truncated || ref.Next != end {
		t.Fatalf("reference = %+v (%q)", ref, ref.Bytes)
	}
}

func TestBufferViewModesPartialLastLine(t *testing.T) {
	b := output.NewBuffer(0, nil)
	b.Append([]byte("l1\nl2\nl3 partial"))
	tail := mustView(t, b, output.ViewSpec{Mode: output.ModeTail, Lines: 1})
	if string(tail.Bytes) != "l3 partial" || tail.Lines != 1 {
		t.Fatalf("tail(1) = %+v (%q)", tail, tail.Bytes)
	}
	tail2 := mustView(t, b, output.ViewSpec{Mode: output.ModeTail, Lines: 2})
	if string(tail2.Bytes) != "l2\nl3 partial" || tail2.Lines != 2 {
		t.Fatalf("tail(2) = %+v (%q)", tail2, tail2.Bytes)
	}
	head := mustView(t, b, output.ViewSpec{Mode: output.ModeHead, Lines: 3})
	if string(head.Bytes) != "l1\nl2\nl3 partial" || head.Lines != 3 || head.Truncated {
		t.Fatalf("head(3) = %+v (%q)", head, head.Bytes)
	}
	if got := b.Lines(); got != 3 {
		t.Fatalf("Lines = %d, want 3", got)
	}
}

func TestBufferViewMaxBytesCutsAtLineBoundaries(t *testing.T) {
	b := output.NewBuffer(0, nil)
	b.Append([]byte("aaaa\nbbbb\ncccc\n"))

	head := mustView(t, b, output.ViewSpec{Mode: output.ModeHead, Lines: 5, MaxBytes: 7})
	if string(head.Bytes) != "aaaa\n" || !head.Truncated || head.Lines != 1 {
		t.Fatalf("head capped = %+v (%q)", head, head.Bytes)
	}
	since := mustView(t, b, output.ViewSpec{Mode: output.ModeSince, Cursor: head.Next})
	if string(since.Bytes) != "bbbb\ncccc\n" {
		t.Fatalf("since(head.Next) = %q", since.Bytes)
	}

	hard := mustView(t, b, output.ViewSpec{Mode: output.ModeHead, Lines: 5, MaxBytes: 3})
	if string(hard.Bytes) != "aaa" || !hard.Truncated {
		t.Fatalf("head hard cut = %+v (%q)", hard, hard.Bytes)
	}

	tail := mustView(t, b, output.ViewSpec{Mode: output.ModeTail, Lines: 3, MaxBytes: 7})
	if string(tail.Bytes) != "cccc\n" || !tail.Truncated || tail.Lines != 1 {
		t.Fatalf("tail capped = %+v (%q)", tail, tail.Bytes)
	}
	tailHard := mustView(t, b, output.ViewSpec{Mode: output.ModeTail, Lines: 3, MaxBytes: 2})
	if string(tailHard.Bytes) != "c\n" || !tailHard.Truncated {
		t.Fatalf("tail hard cut = %+v (%q)", tailHard, tailHard.Bytes)
	}

	flt := mustView(t, b, output.ViewSpec{Mode: output.ModeFilter, Filter: ".", MaxBytes: 7})
	if string(flt.Bytes) != "aaaa\n" || !flt.Truncated || flt.Lines != 1 {
		t.Fatalf("filter capped = %+v (%q)", flt, flt.Bytes)
	}
}

func TestBufferViewMaxBytesClampedToMaxViewBytes(t *testing.T) {
	b := output.NewBuffer(0, nil)
	var sb strings.Builder
	for sb.Len() < 2*output.MaxViewBytes {
		sb.WriteString("0123456789012345678901234567890123456789\n")
	}
	b.Append([]byte(sb.String()))

	v := mustView(t, b, output.ViewSpec{Mode: output.ModeFull, MaxBytes: 10 << 20})
	if len(v.Bytes) > output.MaxViewBytes {
		t.Fatalf("full view returned %d bytes, cap is %d", len(v.Bytes), output.MaxViewBytes)
	}
	if !v.Truncated {
		t.Fatal("clamped full view must be Truncated")
	}
	def := mustView(t, b, output.ViewSpec{Mode: output.ModeFull})
	if len(def.Bytes) > output.DefaultMaxViewBytes {
		t.Fatalf("default cap view returned %d bytes, default is %d", len(def.Bytes), output.DefaultMaxViewBytes)
	}
}

func TestBufferDropsOldBlocksAndReportsDropped(t *testing.T) {
	b := output.NewBuffer(64, nil)
	first := b.Append([]byte("line-000\n"))
	for i := 1; i < 30; i++ {
		b.Append([]byte("line-001\n"))
	}
	if b.Len() > 64 {
		t.Fatalf("Len = %d exceeds maxBytes", b.Len())
	}
	if b.Total() != int64(30*len("line-000\n")) {
		t.Fatalf("Total = %d", b.Total())
	}
	// The single block was trimmed to its tail: whole lines plus a partial
	// one at the start, which counts as a line like any partial line.
	all := b.Bytes()
	want := bytes.Count(all, []byte{'\n'})
	if all[len(all)-1] != '\n' {
		want++
	}
	if got := b.Lines(); got != want {
		t.Fatalf("Lines = %d, want %d", got, want)
	}
	since := mustView(t, b, output.ViewSpec{Mode: output.ModeSince, Cursor: first})
	if !since.Dropped || since.Truncated || string(since.Bytes) != string(b.Bytes()) {
		t.Fatalf("since(first) = %+v (%q), want Dropped with oldest retained data", since, since.Bytes)
	}
	head := mustView(t, b, output.ViewSpec{Mode: output.ModeHead, Lines: 1})
	if !head.Dropped {
		t.Fatal("head of a buffer that dropped blocks must report Dropped")
	}
	tail := mustView(t, b, output.ViewSpec{Mode: output.ModeTail, Lines: 1000})
	if !tail.Dropped {
		t.Fatal("tail that ran back to the oldest retained block must report Dropped")
	}
}

func TestBufferSinceCursorAcrossAppends(t *testing.T) {
	b := output.NewBuffer(0, nil)
	c1 := b.Append([]byte("a\n"))
	if v := mustView(t, b, output.ViewSpec{Mode: output.ModeSince, Cursor: c1}); len(v.Bytes) != 0 || v.Truncated || v.Dropped {
		t.Fatalf("since at end = %+v (%q)", v, v.Bytes)
	}
	b.Append([]byte("b\n"))
	if v := mustView(t, b, output.ViewSpec{Mode: output.ModeSince, Cursor: c1}); string(v.Bytes) != "b\n" {
		t.Fatalf("since(c1) after append = %q", v.Bytes)
	}
	c2 := b.Append([]byte("c"))
	b.Append([]byte("c\n"))
	if v := mustView(t, b, output.ViewSpec{Mode: output.ModeSince, Cursor: c1}); string(v.Bytes) != "b\ncc\n" {
		t.Fatalf("since(c1) = %q", v.Bytes)
	}
	// A cursor inside the open block keeps pointing at the same bytes.
	if v := mustView(t, b, output.ViewSpec{Mode: output.ModeSince, Cursor: c2}); string(v.Bytes) != "c\n" {
		t.Fatalf("since(c2) = %q", v.Bytes)
	}
	// A cursor past the end of its block (the block shrank or was rewritten)
	// is clamped and reported as dropped rather than rejected.
	if v := mustView(t, b, output.ViewSpec{Mode: output.ModeSince, Cursor: output.Cursor{Seq: 1, Offset: 1000}}); len(v.Bytes) != 0 || !v.Dropped {
		t.Fatalf("since(offset beyond block) = %+v (%q)", v, v.Bytes)
	}
}

func TestBufferCursorValidation(t *testing.T) {
	b := output.NewBuffer(0, nil)
	b.Append([]byte("a\nb\n"))
	for _, c := range []output.Cursor{{Seq: 1, Offset: -1}, {Seq: 7, Offset: 0}, {Seq: 0, Offset: 3}} {
		if _, err := b.View(output.ViewSpec{Mode: output.ModeSince, Cursor: c}); !errors.Is(err, output.ErrInvalid) {
			t.Fatalf("since(%+v) error = %v, want ErrInvalid", c, err)
		}
	}
}

func TestBufferSpecValidation(t *testing.T) {
	b := output.NewBuffer(0, nil)
	b.Append([]byte("a\n"))
	bad := []output.ViewSpec{
		{},
		{Mode: output.Mode("bogus")},
		{Mode: output.ModeHead},
		{Mode: output.ModeTail, Lines: -1},
		{Mode: output.ModeHeadTail, LinesHead: 1},
		{Mode: output.ModeHeadTail, LinesTail: 1},
		{Mode: output.ModeRange, FromLine: 0},
		{Mode: output.ModeRange, FromLine: 3, ToLine: 2},
		{Mode: output.ModeFull, MaxBytes: -1},
	}
	for _, spec := range bad {
		if _, err := b.View(spec); !errors.Is(err, output.ErrInvalid) {
			t.Fatalf("View(%+v) error = %v, want ErrInvalid", spec, err)
		}
	}
}

func TestBufferRedactsAtRest(t *testing.T) {
	r := redact.New()
	b := output.NewBuffer(0, redactAdapter{r})
	b.Append([]byte("password=hunter2\n"))
	b.Append([]byte("password="))
	b.Append([]byte("hunter2\n"))
	b.Append([]byte("Authorization: Bearer "))
	b.Append([]byte("eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk\n"))
	b.Append([]byte("clean line\n"))

	const bearer = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk\n"
	all := b.Bytes()
	if bytes.Contains(all, []byte("hunter2")) {
		t.Fatalf("secret leaked into stored bytes: %q", all)
	}
	if bytes.Contains(all, []byte("eyJhbGciOiJIUzI1NiJ9")) {
		t.Fatalf("bearer token leaked into stored bytes: %q", all)
	}
	for _, spec := range []output.ViewSpec{
		{Mode: output.ModeFull},
		{Mode: output.ModeTail, Lines: 10},
		{Mode: output.ModeFilter, Filter: "password"},
		{Mode: output.ModeHeadTail, LinesHead: 2, LinesTail: 2},
	} {
		v := mustView(t, b, spec)
		if bytes.Contains(v.Bytes, []byte("hunter2")) {
			t.Fatalf("%s view leaked a secret: %q", spec.Mode, v.Bytes)
		}
	}
	if !bytes.Contains(all, []byte("password=[REDACTED]\n")) {
		t.Fatalf("redacted placeholder missing: %q", all)
	}
	// Redaction happened before storage: Total counts the raw input.
	if b.Total() != int64(len("password=hunter2\n")+len("password=")+len("hunter2\n")+len("Authorization: Bearer ")+
		len(bearer)+len("clean line\n")) {
		t.Fatalf("Total = %d", b.Total())
	}
}

func TestBufferRedactionAtRestWithSimpleRedactor(t *testing.T) {
	b := output.NewBuffer(0, upperRedactor{})
	b.Append([]byte("has a secret here\n"))
	if got := string(b.Bytes()); got != "HAS A [X] HERE\n" {
		t.Fatalf("Bytes = %q", got)
	}
	v := mustView(t, b, output.ViewSpec{Mode: output.ModeFull, Redact: true})
	if string(v.Bytes) != "HAS A [X] HERE\n" {
		t.Fatalf("View = %q", v.Bytes)
	}
}

func TestBufferOversizedSingleLineStaysBounded(t *testing.T) {
	b := output.NewBuffer(100, nil)
	b.Append([]byte(strings.Repeat("x", 5000)))
	if b.Len() > 100 {
		t.Fatalf("Len = %d, want bounded to 100", b.Len())
	}
	tail := mustView(t, b, output.ViewSpec{Mode: output.ModeTail, Lines: 1})
	if string(tail.Bytes) != strings.Repeat("x", 100) || !tail.Dropped {
		t.Fatalf("tail = %+v (%d bytes), want the last 100 bytes with Dropped", tail, len(tail.Bytes))
	}
	b.Append([]byte("y\n"))
	if b.Len() > 100 {
		t.Fatalf("Len = %d after completing the oversized line", b.Len())
	}
}

func TestBufferConcurrentAppendAndView(t *testing.T) {
	b := output.NewBuffer(1<<20, upperRedactor{})
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				b.Append([]byte("worker " + strconv.Itoa(w) + " line\n"))
			}
		}(w)
	}
	for r := 0; r < 2; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				specs := []output.ViewSpec{
					{Mode: output.ModeTail, Lines: 10},
					{Mode: output.ModeHead, Lines: 10},
					{Mode: output.ModeSince},
					{Mode: output.ModeFull},
				}
				for _, spec := range specs {
					if _, err := b.View(spec); err != nil {
						t.Errorf("View(%v): %v", spec.Mode, err)
						return
					}
				}
				_ = b.Len()
				_ = b.Lines()
				_ = b.Bytes()
			}
		}()
	}
	wg.Wait()
	if got := b.Total(); got != int64(2000*len("worker 0 line\n")) {
		t.Fatalf("Total = %d", got)
	}
	if b.Len() > 1<<20 {
		t.Fatalf("Len = %d exceeds bound", b.Len())
	}
}

func TestBufferSincePagesThroughEverything(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 500; i++ {
		sb.WriteString("line\n")
	}
	b := output.NewBuffer(0, nil)
	b.Append([]byte(sb.String()))
	var got strings.Builder
	cursor := output.Cursor{}
	pages := 0
	for {
		v := mustView(t, b, output.ViewSpec{Mode: output.ModeSince, Cursor: cursor, MaxBytes: 100})
		got.Write(v.Bytes)
		pages++
		if !v.Truncated {
			break
		}
		if v.Next == cursor {
			t.Fatal("since paging made no progress")
		}
		cursor = v.Next
	}
	if got.String() != sb.String() {
		t.Fatalf("paged content differs (pages=%d)", pages)
	}
	if pages < 10 {
		t.Fatalf("expected several pages, got %d", pages)
	}
}
