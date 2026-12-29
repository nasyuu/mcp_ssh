// Package logsource discovers log files and system/container/pod log
// endpoints, parses them into events and filters them (Q58–Q64).
//
// Interpretation is always best-effort: a line that cannot be parsed keeps
// its raw text and is marked Parsed=false; raw content never grants any
// execution capability.
package logsource

import (
	"crypto/sha1"
	"encoding/hex"
	"time"
)

// Format identifies a supported log layout (Q64).
type Format string

// Log formats recognized by the log parsers.
const (
	FormatText   Format = "text"
	FormatJSONL  Format = "jsonl"
	FormatJava   Format = "java"
	FormatNginx  Format = "nginx"
	FormatSyslog Format = "syslog"
	FormatPython Format = "python"
	FormatCustom Format = "custom"
)

// Formats lists every supported format name, including "auto".
func Formats() []string {
	return []string{"auto", string(FormatText), string(FormatJSONL), string(FormatJava),
		string(FormatNginx), string(FormatSyslog), string(FormatPython), string(FormatCustom)}
}

// TimeConfidence records how an event timestamp was obtained (Q61).
type TimeConfidence string

const (
	// TimeExplicit means the log line carried an offset or zone.
	TimeExplicit TimeConfidence = "explicit"
	// TimeAssumed means the log line carried a local time without a zone and
	// the configured or local location was assumed.
	TimeAssumed TimeConfidence = "assumed"
	// TimeInferred applies to syslog lines whose year is derived from a
	// reference clock.
	TimeInferred TimeConfidence = "inferred"
	// TimeNone means no timestamp was present.
	TimeNone TimeConfidence = "none"
)

// Entry is one physical line.
type Entry struct {
	Source         string         `json:"source,omitempty"`
	File           string         `json:"file,omitempty"`
	Line           int            `json:"line"`
	Raw            string         `json:"raw"`
	Time           *time.Time     `json:"time,omitempty"`
	TimeConfidence TimeConfidence `json:"time_confidence,omitempty"`
	Level          string         `json:"level,omitempty"`
	Message        string         `json:"message,omitempty"`
	Fields         map[string]any `json:"fields,omitempty"`
	Continuation   bool           `json:"continuation,omitempty"`
	Parsed         bool           `json:"parsed"`
}

// Event is one logical log record: a single physical line, or a multi-line
// record (stack trace, SQL, JSON document) with its full context (Q63).
type Event struct {
	ID             string         `json:"id"`
	Source         string         `json:"source,omitempty"`
	File           string         `json:"file,omitempty"`
	Format         Format         `json:"format,omitempty"`
	StartLine      int            `json:"start_line"`
	EndLine        int            `json:"end_line"`
	Time           *time.Time     `json:"time,omitempty"`
	EndTime        *time.Time     `json:"end_time,omitempty"`
	TimeConfidence TimeConfidence `json:"time_confidence,omitempty"`
	Level          string         `json:"level,omitempty"`
	Message        string         `json:"message,omitempty"`
	Raw            string         `json:"raw"`
	Fields         map[string]any `json:"fields,omitempty"`
	Lines          []Entry        `json:"lines,omitempty"`
	Parsed         bool           `json:"parsed"`
	Truncated      bool           `json:"truncated,omitempty"`
}

// Fingerprint returns a stable identity for deduplication across re-reads.
func (e Event) Fingerprint() string {
	h := sha1.Sum([]byte(e.Source + "\x00" + e.File + "\x00" + e.Raw))
	return hex.EncodeToString(h[:8])
}

func eventID(source, file string, start, end int, raw string) string {
	h := sha1.Sum([]byte(source + "\x00" + file + "\x00" + itoa(start) + "-" + itoa(end) + "\x00" + raw))
	return hex.EncodeToString(h[:8])
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
