package output_test

import (
	"math/rand/v2"
	"strings"
	"testing"

	"mssh/internal/output"
)

// TestBufferRandomAppendsNeverPanic feeds random bytes (including ANSI
// escapes, CR/LF, NUL and split multi-byte sequences) through Append and
// exercises every view mode after every step; the package must stay
// panic-free and keep its invariants (bounded size, monotonic total, a
// since-cursor at the end returning nothing).
func TestBufferRandomAppendsNeverPanic(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	alphabet := []byte("a\n\r\x1b[31m\x07\x00password=hunter2\t\xc3 中\x1b]8;;x\x1b\\")
	b := output.NewBuffer(2048, upperRedactor{})
	cursor := output.Cursor{}
	const steps = 5000
	for i := 0; i < steps; i++ {
		n := rnd.IntN(64)
		chunk := make([]byte, n)
		for j := range chunk {
			chunk[j] = alphabet[rnd.IntN(len(alphabet))]
		}
		end := b.Append(chunk)
		if end.Seq < cursor.Seq {
			t.Fatalf("step %d: cursor went backwards (%+v -> %+v)", i, cursor, end)
		}
		cursor = end
		if b.Len() > 2048 {
			t.Fatalf("step %d: Len = %d exceeds the bound", i, b.Len())
		}
		if b.Total() < int64(i) {
			t.Fatalf("step %d: Total = %d", i, b.Total())
		}
		if i%97 != 0 {
			continue
		}
		specs := []output.ViewSpec{
			{Mode: output.ModeHead, Lines: rnd.IntN(5) + 1},
			{Mode: output.ModeTail, Lines: rnd.IntN(5) + 1},
			{Mode: output.ModeHeadTail, LinesHead: rnd.IntN(3) + 1, LinesTail: rnd.IntN(3) + 1},
			{Mode: output.ModeRange, FromLine: 1, ToLine: rnd.IntN(4)},
			{Mode: output.ModeFilter, Filter: "a"},
			{Mode: output.ModeFull},
			{Mode: output.ModeReference},
			{Mode: output.ModeSince, Cursor: cursor},
			{Mode: output.ModeSince, Cursor: output.Cursor{Seq: 1, Offset: rnd.IntN(100)}, MaxBytes: rnd.IntN(200)},
			{Mode: output.ModeTail, Lines: 3, MaxBytes: rnd.IntN(50)},
		}
		for _, spec := range specs {
			v, err := b.View(spec)
			if err != nil {
				t.Fatalf("step %d: View(%+v): %v", i, spec, err)
			}
			if spec.Mode == output.ModeSince && spec.Cursor == cursor && len(v.Bytes) != 0 {
				t.Fatalf("step %d: since(end) returned %q", i, v.Bytes)
			}
			if v.Next.Seq > cursor.Seq || (v.Next.Seq == cursor.Seq && v.Next.Offset > cursor.Offset) {
				t.Fatalf("step %d: View(%+v).Next = %+v is past the end %+v", i, spec, v.Next, cursor)
			}
			if spec.MaxBytes > 0 && len(v.Bytes) > spec.MaxBytes && spec.Mode != output.ModeHeadTail {
				t.Fatalf("step %d: %s view returned %d bytes, cap %d", i, spec.Mode, len(v.Bytes), spec.MaxBytes)
			}
		}
		_ = b.Lines()
		_ = b.Bytes()
		summary := output.Summarize(mustView(t, b, output.ViewSpec{Mode: output.ModeTail, Lines: 40}), output.SummaryOptions{})
		if len(summary.Recent) > 40 {
			t.Fatalf("step %d: summary has %d lines", i, len(summary.Recent))
		}
	}
}

// TestSpoolRandomAppendsNeverPanic does the same against the disk spool with
// aggressive rotation and retention.
func TestSpoolRandomAppendsNeverPanic(t *testing.T) {
	rnd := rand.New(rand.NewPCG(3, 4))
	s := openTestSpool(t, output.SpoolOptions{MaxFileBytes: 200, MaxFiles: 3, Redactor: upperRedactor{}})
	lines := []string{"plain line\n", "\x1b[1mbold\x1b[m\n", "no newline", "password=hunter2\n", "a\r\n", ""}
	for i := 0; i < 400; i++ {
		c, err := s.Append([]byte(lines[rnd.IntN(len(lines))] + lines[rnd.IntN(len(lines))]))
		if err != nil {
			t.Fatalf("step %d: Append: %v", i, err)
		}
		v, err := s.View(output.ViewSpec{Mode: output.ModeSince, Cursor: c})
		if err != nil {
			t.Fatalf("step %d: View: %v", i, err)
		}
		if len(v.Bytes) != 0 {
			t.Fatalf("step %d: since(end) = %q", i, v.Bytes)
		}
		for _, spec := range []output.ViewSpec{
			{Mode: output.ModeTail, Lines: 2},
			{Mode: output.ModeHead, Lines: 2},
			{Mode: output.ModeFilter, Filter: "a"},
			{Mode: output.ModeSince, Cursor: output.Cursor{Seq: 1}, MaxBytes: 50},
		} {
			v, err := s.View(spec)
			if err != nil {
				t.Fatalf("step %d: View(%+v): %v", i, spec, err)
			}
			if spec.MaxBytes > 0 && len(v.Bytes) > spec.MaxBytes {
				t.Fatalf("step %d: view returned %d bytes, cap %d", i, len(v.Bytes), spec.MaxBytes)
			}
		}
		if got := s.Files(); got > 3 {
			t.Fatalf("step %d: Files = %d exceeds MaxFiles", i, got)
		}
	}
	var out strings.Builder
	if err := s.Export(&out, "text"); err != nil {
		t.Fatalf("Export: %v", err)
	}
	if strings.Contains(out.String(), "hunter2") {
		t.Fatal("export leaked the secret")
	}
}
