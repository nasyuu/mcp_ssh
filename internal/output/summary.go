package output

import (
	"bytes"
	"strconv"
	"time"
)

// DefaultRecentLines is the summary window used when SummaryOptions.RecentLines
// is not positive.
const DefaultRecentLines = 40

// SummaryOptions configures Summarize.
type SummaryOptions struct {
	// RecentLines is the number of most recent lines kept in the summary.
	// A non-positive value selects DefaultRecentLines.
	RecentLines int
	// Redact applies Redactor to every summary line. Storage is already
	// redacted at rest, so this is only needed when the redactor gained
	// rules since the data was stored or when the View came from elsewhere.
	Redact bool
	// Redactor is the redactor used when Redact is set; nil disables it.
	Redactor Redactor
}

// Summary is a model-free digest of recent output (Q36): it needs no
// language model and never invents content. It carries the most recent lines
// with ANSI escapes removed and long runs of an identical line collapsed, so
// a caller can hand it to a model or a log without exceeding a small budget.
type Summary struct {
	// Recent lists the most recent lines, oldest first, without trailing
	// newlines. A run of more than three identical consecutive lines is
	// represented by the line followed by an entry "… (N identical lines)".
	Recent []string
	// TotalLines is the number of lines in the underlying view.
	TotalLines int
	// Truncated reports that the summary omits lines: either older output is
	// no longer retained (view.Dropped) or more lines exist than the
	// RecentLines window holds.
	Truncated bool
	// StartedAt and LastAt are taken from the view.
	StartedAt time.Time
	LastAt    time.Time
}

// summaryEntry is one line or one collapsed run of identical lines.
type summaryEntry struct {
	text  string
	count int
}

// Summarize builds a Summary from view. Each line is stripped of ANSI escape
// sequences and of a trailing carriage return; a run of more than three
// identical consecutive lines collapses into the line plus a count marker,
// and only the last opts.RecentLines entries are kept. The summary is
// derived purely from view.Bytes: it never guesses at what a prompt was
// waiting for, so typed passwords are only absent because the store
// redacted them.
func Summarize(view View, opts SummaryOptions) Summary {
	s := Summary{TotalLines: view.Lines, Truncated: view.Dropped, StartedAt: view.StartedAt, LastAt: view.LastAt}
	recent := opts.RecentLines
	if recent <= 0 {
		recent = DefaultRecentLines
	}

	entries := make([]summaryEntry, 0, countLines(view.Bytes))
	for _, raw := range splitLines(view.Bytes) {
		line := raw
		if opts.Redact && opts.Redactor != nil {
			line = opts.Redactor.Redact(line)
		}
		line = StripANSI(line)
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if n := len(entries); n > 0 && entries[n-1].text == string(line) {
			entries[n-1].count++
			continue
		}
		entries = append(entries, summaryEntry{text: string(line), count: 1})
	}

	rendered := make([]string, 0, len(entries)*2)
	for _, e := range entries {
		if e.count > 3 {
			rendered = append(rendered, e.text, "… ("+strconv.Itoa(e.count-1)+" identical lines)")
			continue
		}
		for i := 0; i < e.count; i++ {
			rendered = append(rendered, e.text)
		}
	}
	if len(rendered) > recent {
		s.Truncated = true
		rendered = rendered[len(rendered)-recent:]
	}
	s.Recent = rendered
	return s
}

// splitLines splits b at newlines; a final line without a newline is kept.
func splitLines(b []byte) [][]byte {
	var lines [][]byte
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			lines = append(lines, b)
			break
		}
		lines = append(lines, b[:i])
		b = b[i+1:]
	}
	return lines
}
