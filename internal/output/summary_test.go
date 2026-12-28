package output_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"mssh/internal/output"
)

func TestSummarizeStripsANSIAndCollapsesRepeats(t *testing.T) {
	view := output.View{
		Bytes: []byte("\x1b[32mok\x1b[0m\nsame\nsame\nsame\nsame\ndifferent\nsame\r\nlast"),
		Lines: 8,
	}
	s := output.Summarize(view, output.SummaryOptions{RecentLines: 10})
	want := []string{"ok", "same", "… (3 identical lines)", "different", "same", "last"}
	if strings.Join(s.Recent, "|") != strings.Join(want, "|") {
		t.Fatalf("Recent = %q, want %q", s.Recent, want)
	}
	if s.TotalLines != 8 {
		t.Fatalf("TotalLines = %d, want 8", s.TotalLines)
	}
	if s.Truncated {
		t.Fatal("Truncated must be false when nothing was dropped")
	}
}

func TestSummarizeKeepsShortRuns(t *testing.T) {
	view := output.View{Bytes: []byte("a\na\na\nb\n"), Lines: 4}
	s := output.Summarize(view, output.SummaryOptions{})
	if strings.Join(s.Recent, "|") != "a|a|a|b" {
		t.Fatalf("runs of three or fewer must stay verbatim: %q", s.Recent)
	}
}

func TestSummarizeRecentLinesLimit(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 100; i++ {
		sb.WriteString("line\n")
	}
	view := output.View{Bytes: []byte(sb.String()), Lines: 100}
	s := output.Summarize(view, output.SummaryOptions{RecentLines: 5})
	// 100 identical lines collapse before the limit is applied.
	if strings.Join(s.Recent, "|") != "line|… (99 identical lines)" {
		t.Fatalf("Recent = %q", s.Recent)
	}

	// Zero or negative RecentLines uses the default of 40.
	view = output.View{Bytes: []byte("x\nx\nx\n"), Lines: 3}
	s = output.Summarize(view, output.SummaryOptions{RecentLines: -1})
	if len(s.Recent) != 3 {
		t.Fatalf("Recent = %q, want the default window", s.Recent)
	}

	var sb2 strings.Builder
	for i := 0; i < 60; i++ {
		sb2.WriteString("distinct-")
		sb2.WriteString(strings.Repeat("y", i+1))
		sb2.WriteString("\n")
	}
	s = output.Summarize(output.View{Bytes: []byte(sb2.String()), Lines: 60}, output.SummaryOptions{})
	if len(s.Recent) != 40 || !strings.HasPrefix(s.Recent[0], "distinct-") {
		t.Fatalf("default window = %d entries", len(s.Recent))
	}
	if !s.Truncated {
		t.Fatal("lines outside the window must be reported as Truncated")
	}
	// Collapsing a run does not count as truncation: the content is
	// represented by its marker.
	s = output.Summarize(output.View{Bytes: []byte(sb.String()), Lines: 100}, output.SummaryOptions{})
	if s.Truncated {
		t.Fatal("collapsed runs alone must not set Truncated")
	}
}

func TestSummarizeRedactsWhenAsked(t *testing.T) {
	view := output.View{Bytes: []byte("password=hunter2\n"), Lines: 1}
	s := output.Summarize(view, output.SummaryOptions{Redact: true})
	if strings.Join(s.Recent, "|") != "password=hunter2" {
		t.Fatalf("without a redactor the summary should stay verbatim: %q", s.Recent)
	}
	s = output.Summarize(view, output.SummaryOptions{Redact: true, Redactor: maskRedactor{}})
	if strings.Join(s.Recent, "|") != "password=[X]" {
		t.Fatalf("Recent = %q", s.Recent)
	}
}

// maskRedactor replaces one known secret; it stands in for internal/redact.
type maskRedactor struct{}

func (maskRedactor) Redact(b []byte) []byte {
	return bytes.ReplaceAll(b, []byte("hunter2"), []byte("[X]"))
}

func TestSummarizeCarriesTimesAndDropped(t *testing.T) {
	start := time.Now().Add(-time.Minute)
	end := time.Now()
	view := output.View{
		Bytes:     []byte("a\n"),
		Lines:     1,
		Dropped:   true,
		StartedAt: start,
		LastAt:    end,
	}
	s := output.Summarize(view, output.SummaryOptions{})
	if !s.Truncated {
		t.Fatal("Truncated must mirror View.Dropped")
	}
	if !s.StartedAt.Equal(start) || !s.LastAt.Equal(end) {
		t.Fatalf("times = %v / %v", s.StartedAt, s.LastAt)
	}
}

func TestSummarizeEmpty(t *testing.T) {
	s := output.Summarize(output.View{}, output.SummaryOptions{})
	if len(s.Recent) != 0 || s.TotalLines != 0 || s.Truncated {
		t.Fatalf("empty summary = %+v", s)
	}
}
