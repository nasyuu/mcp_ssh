package logsource

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ParseOptions controls how raw log text is decoded into events.
type ParseOptions struct {
	// Source and File label the produced events.
	Source string
	File   string
	// Format is one of the Format constants or "" / "auto" to detect from the
	// first lines.
	Format Format
	// CustomPattern is a regular expression for FormatCustom. Named groups
	// "time", "level" and "message" are recognised; every other named group
	// becomes a field.
	CustomPattern string
	// Location is assumed for timestamps without an explicit zone; nil means
	// time.Local.
	Location *time.Location
	// Reference is used to infer the year of syslog timestamps; zero means
	// time.Now().
	Reference time.Time
	// FirstLine is the line number of the first line read (default 1); used
	// when parsing an appended chunk.
	FirstLine int
	// FirstLineOffset is added to each line number (alias of FirstLine-1 kept
	// internal).
	// MaxEventLines / MaxEventBytes bound a single multi-line event; the
	// remainder becomes a new event marked Truncated.
	MaxEventLines int
	MaxEventBytes int
	// ContinuationPattern optionally marks a line as belonging to the
	// previous event (RE2). For java/python/custom formats automatic rules
	// apply unless NoMultiline is set.
	ContinuationPattern string
	// NoMultiline disables grouping for java/python/custom formats.
	NoMultiline bool
}

const (
	defaultMaxEventLines = 500
	defaultMaxEventBytes = 256 * 1024
	// MaxLineBytes bounds the memory used for one physical log line. Longer
	// lines are cut to this size and their events are marked Truncated.
	MaxLineBytes = 1024 * 1024
	// MaxRangeBytes bounds one range or decompressed window read.
	MaxRangeBytes = 4 * 1024 * 1024
)

type scanLine struct {
	n         int
	text      string
	truncated bool
}

// Parse decodes r into events. Failures keep the original raw text as an
// unparsed event; Parse returns an error only when the options are invalid
// or reading fails.
func Parse(r io.Reader, opts ParseOptions) ([]Event, error) {
	if opts.Location == nil {
		opts.Location = time.Local
	}
	if opts.Reference.IsZero() {
		opts.Reference = time.Now()
	}
	if opts.FirstLine <= 0 {
		opts.FirstLine = 1
	}
	if opts.MaxEventLines <= 0 {
		opts.MaxEventLines = defaultMaxEventLines
	}
	if opts.MaxEventBytes <= 0 {
		opts.MaxEventBytes = defaultMaxEventBytes
	}
	lines, err := readLines(r, opts.FirstLine)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, nil
	}
	format := opts.Format
	if format == "" || format == "auto" {
		format = DetectFormat(lines)
	}
	p := &parser{opts: opts, format: format}
	switch format {
	case FormatJSONL:
		return p.parseJSONL(lines)
	case FormatNginx:
		return p.parseLines(lines, parseNginx, false)
	case FormatSyslog:
		return p.parseLines(lines, p.parseSyslog, false)
	case FormatJava:
		return p.parseMultiline(lines, p.parseJavaStart, nil)
	case FormatPython:
		return p.parseMultiline(lines, p.parsePythonStart, isPythonContinuation)
	case FormatCustom:
		if opts.CustomPattern == "" {
			return nil, fmt.Errorf("logsource: custom format requires a pattern")
		}
		re, err := regexp.Compile(opts.CustomPattern)
		if err != nil {
			return nil, fmt.Errorf("logsource: invalid custom pattern: %w", err)
		}
		var cont *regexp.Regexp
		if opts.ContinuationPattern != "" {
			if cont, err = regexp.Compile(opts.ContinuationPattern); err != nil {
				return nil, fmt.Errorf("logsource: invalid continuation pattern: %w", err)
			}
		}
		return p.parseCustom(lines, re, cont)
	case FormatText:
		if opts.ContinuationPattern != "" {
			cont, err := regexp.Compile(opts.ContinuationPattern)
			if err != nil {
				return nil, fmt.Errorf("logsource: invalid continuation pattern: %w", err)
			}
			return p.parseMultiline(lines, p.parseTextStart, cont.MatchString)
		}
		if opts.NoMultiline {
			return p.parseLines(lines, p.parseText, true)
		}
		return p.parseMultiline(lines, p.parseTextStart, isTextContinuation)
	default:
		return nil, fmt.Errorf("logsource: unknown format %q", format)
	}
}

func readLines(r io.Reader, firstLine int) ([]scanLine, error) {
	br := bufio.NewReaderSize(r, 64*1024)
	var out []scanLine
	n := firstLine
	for {
		var sb strings.Builder
		sawAny := false
		// Keep at most the content limit plus CR/LF so that an exactly
		// MaxLineBytes line is not reported as truncated while a longer one
		// never allocates more than a small constant beyond the bound.
		const rawLimit = MaxLineBytes + 2
		for {
			frag, err := br.ReadSlice('\n')
			if len(frag) > 0 {
				sawAny = true
				if remain := rawLimit - sb.Len(); remain > 0 {
					if len(frag) > remain {
						frag = frag[:remain]
					}
					_, _ = sb.Write(frag)
				}
			}
			if err == nil {
				break
			}
			if err == bufio.ErrBufferFull {
				continue
			}
			if err == io.EOF {
				break
			}
			return nil, fmt.Errorf("logsource: read: %w", err)
		}
		if !sawAny {
			break
		}
		text := sb.String()
		text = strings.TrimSuffix(text, "\n")
		text = strings.TrimSuffix(text, "\r")
		truncated := false
		if len(text) > MaxLineBytes {
			text = text[:MaxLineBytes]
			truncated = true
		}
		out = append(out, scanLine{n: n, text: text, truncated: truncated})
		n++
	}
	return out, nil
}

// DetectFormat sniffs the layout from the first lines (Q64).
func DetectFormat(lines []scanLine) Format {
	for _, l := range lines {
		t := strings.TrimSpace(l.text)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "{") {
			var m map[string]any
			if json.Unmarshal([]byte(t), &m) == nil {
				return FormatJSONL
			}
		}
		if nginxRe.MatchString(l.text) {
			return FormatNginx
		}
		if rfcSyslogRe.MatchString(l.text) || syslogRe.MatchString(l.text) {
			return FormatSyslog
		}
		if javaStartRe.MatchString(l.text) || springStartRe.MatchString(l.text) {
			return FormatJava
		}
		if pythonStartRe.MatchString(l.text) || strings.HasPrefix(t, "Traceback (most recent call last):") {
			return FormatPython
		}
		return FormatText
	}
	return FormatText
}

var (
	isoPrefixRe   = regexp.MustCompile(`^\[?(\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:?\d{2})?)\]?`)
	javaStartRe   = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}:\d{2}(?:[.,]\d{3})?)\s+\S`)
	springStartRe = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:[.,]\d+)?(?:Z|[+-]\d{2}:?\d{2}))\s+(\w+)\s+\S+\s+---\s+\[`)
	pythonStartRe = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}:\d{2}(?:[.,]\d+)?)\s+(?:[-–—]\s*)?(TRACE|DEBUG|INFO|WARNING|WARN|ERROR|CRITICAL|FATAL)\b`)
	nginxRe       = regexp.MustCompile(`^(\S+) \S+ \S+ \[([^\]]+)\] "([^"]*)" (\d{3}) (\d+|-)` + `(?: "([^"]*)" "([^"]*)")?`)
	syslogRe      = regexp.MustCompile(`^([A-Z][a-z]{2})\s+(\d{1,2})\s+(\d{2}:\d{2}:\d{2})\s+(\S+)\s+([^\[:\s]+)(?:\[(\d+)\])?:\s?(.*)$`)
	rfcSyslogRe   = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2}))\s+(\S+)\s+([^\s\[:]+)(?:\[(\d+)\])?:\s?(.*)$`)
	levelRe       = regexp.MustCompile(`(?i)\b(TRACE|DEBUG|INFO|WARN|WARNING|ERROR|ERR|FATAL|CRITICAL|PANIC)\b`)
	timeLayouts   = []string{
		time.RFC3339Nano,
		"2006-01-02T15:04:05.000Z07:00",
		"2006-01-02 15:04:05.000Z07:00",
		"2006-01-02 15:04:05,000Z07:00",
		"2006-01-02 15:04:05 -0700",
		"2006-01-02T15:04:05.000-0700",
		"2006-01-02 15:04:05.000 -0700",
		"2006-01-02 15:04:05,000 -0700",
		"2006-01-02 15:04:05.000 -07:00",
		"2006-01-02 15:04:05,000 -07:00",
		"02/Jan/2006:15:04:05 -0700",
		"Jan _2 15:04:05",
		"Jan _2 15:04:05.000",
	}
	localLayouts = []string{
		"2006-01-02 15:04:05.000",
		"2006-01-02 15:04:05,000",
		"2006-01-02T15:04:05.000",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
	}
)

// parseTime parses s and reports how trustworthy the zone is.
func parseTime(s string, loc *time.Location, ref time.Time, syslog bool) (*time.Time, TimeConfidence) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, TimeNone
	}
	for _, layout := range timeLayouts {
		t, err := time.Parse(layout, s)
		if err != nil {
			continue
		}
		if layout == "Jan _2 15:04:05" || layout == "Jan _2 15:04:05.000" {
			if syslog || t.Year() == 0 {
				t = time.Date(ref.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), loc)
				if t.After(ref.Add(24 * time.Hour)) {
					t = t.AddDate(-1, 0, 0)
				}
				return &t, TimeInferred
			}
		}
		// Layouts without an explicit zone were parsed in UTC; re-interpret
		// them in the assumed location.
		if !hasZone(layout) {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), loc)
			return &t, TimeAssumed
		}
		return &t, TimeExplicit
	}
	for _, layout := range localLayouts {
		t, err := time.ParseInLocation(layout, s, loc)
		if err == nil {
			return &t, TimeAssumed
		}
	}
	return nil, TimeNone
}

func hasZone(layout string) bool {
	return strings.Contains(layout, "Z07") || strings.Contains(layout, "-07")
}

func canonicalLevel(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "trace":
		return "trace"
	case "debug":
		return "debug"
	case "info", "information":
		return "info"
	case "warn", "warning":
		return "warn"
	case "error", "err":
		return "error"
	case "fatal", "panic":
		return "fatal"
	case "critical", "crit", "emerg", "alert":
		return "critical"
	}
	return ""
}

func levelFromText(s string) string {
	if m := levelRe.FindString(s); m != "" {
		return canonicalLevel(m)
	}
	return ""
}

type parser struct {
	opts   ParseOptions
	format Format
}

type lineParser func(l scanLine) (Entry, bool)

// parseLines parses each physical line independently.
func (p *parser) parseLines(lines []scanLine, fn lineParser, detectLevel bool) ([]Event, error) {
	out := make([]Event, 0, len(lines))
	for _, l := range lines {
		entry, ok := fn(l)
		if !ok {
			entry = p.rawEntry(l)
		}
		if entry.Source == "" {
			entry.Source = p.opts.Source
		}
		if entry.File == "" {
			entry.File = p.opts.File
		}
		ev := p.eventFromEntry(entry)
		if detectLevel && ev.Level == "" {
			ev.Level = levelFromText(ev.Raw)
		}
		if l.truncated {
			ev.Truncated = true
		}
		out = append(out, ev)
	}
	return out, nil
}

func (p *parser) rawEntry(l scanLine) Entry {
	return Entry{Source: p.opts.Source, File: p.opts.File, Line: l.n, Raw: l.text, Message: l.text, Parsed: false, TimeConfidence: TimeNone}
}

func (p *parser) eventFromEntry(e Entry) Event {
	ev := Event{
		ID:             eventID(p.opts.Source, p.opts.File, e.Line, e.Line, e.Raw),
		Source:         p.opts.Source,
		File:           p.opts.File,
		Format:         p.format,
		StartLine:      e.Line,
		EndLine:        e.Line,
		Time:           e.Time,
		TimeConfidence: e.TimeConfidence,
		Level:          e.Level,
		Message:        e.Message,
		Raw:            e.Raw,
		Fields:         e.Fields,
		Lines:          []Entry{e},
		Parsed:         e.Parsed,
	}
	return ev
}

func (p *parser) parseJSONL(lines []scanLine) ([]Event, error) {
	out := make([]Event, 0, len(lines))
	for _, l := range lines {
		t := strings.TrimSpace(l.text)
		if t == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(t), &m); err != nil {
			ev := p.eventFromEntry(p.rawEntry(l))
			if l.truncated {
				ev.Truncated = true
			}
			out = append(out, ev)
			continue
		}
		e := Entry{Source: p.opts.Source, File: p.opts.File, Line: l.n, Raw: l.text, Fields: m, Parsed: true, TimeConfidence: TimeNone}
		for _, k := range []string{"time", "timestamp", "ts", "@timestamp", "time_local", "datetime", "date"} {
			if v, ok := m[k]; ok {
				if ts, conf := p.timeFromValue(v); ts != nil {
					e.Time = ts
					e.TimeConfidence = conf
					break
				}
			}
		}
		for _, k := range []string{"level", "severity", "lvl", "log.level"} {
			if v, ok := m[k]; ok {
				if s, ok := v.(string); ok {
					if lv := canonicalLevel(s); lv != "" {
						e.Level = lv
						break
					}
				}
			}
		}
		for _, k := range []string{"msg", "message", "_msg", "log"} {
			if v, ok := m[k]; ok {
				if s, ok := v.(string); ok {
					e.Message = s
					break
				}
			}
		}
		if e.Message == "" {
			e.Message = l.text
		}
		if e.Level == "" {
			e.Level = levelFromText(e.Message)
		}
		ev := p.eventFromEntry(e)
		if l.truncated {
			ev.Truncated = true
		}
		out = append(out, ev)
	}
	return out, nil
}

func (p *parser) timeFromValue(v any) (*time.Time, TimeConfidence) {
	switch x := v.(type) {
	case string:
		return parseTime(x, p.opts.Location, p.opts.Reference, false)
	case float64:
		sec := int64(x)
		nsec := int64((x - float64(sec)) * 1e9)
		t := time.Unix(sec, nsec).In(p.opts.Location)
		return &t, TimeExplicit
	case json.Number:
		f, err := x.Float64()
		if err != nil {
			return nil, TimeNone
		}
		return p.timeFromValue(f)
	}
	return nil, TimeNone
}

func (p *parser) parseTextStart(l scanLine) (Entry, bool) {
	e := Entry{Source: p.opts.Source, File: p.opts.File, Line: l.n, Raw: l.text, Message: l.text, Parsed: false, TimeConfidence: TimeNone}
	if m := isoPrefixRe.FindStringSubmatch(l.text); m != nil {
		ts, conf := parseTime(strings.Replace(m[1], ",", ".", 1), p.opts.Location, p.opts.Reference, false)
		if ts != nil {
			e.Time = ts
			e.TimeConfidence = conf
			e.Parsed = true
		}
	}
	if lv := levelFromText(l.text); lv != "" {
		e.Level = lv
		e.Parsed = true
	}
	return e, e.Parsed
}

var exceptionLineRe = regexp.MustCompile(`^(?:[A-Za-z_$][\w$]*\.)*[A-Z][\w$]*(?:Error|Exception|Throwable|Failure|Panic|Interrupt)\b`)

// isTextContinuation reports a physical line that continues the previous
// event: indented stack frames, "at ...", "Caused by:", "..." or an uncaught
// exception header (Q63).
func isTextContinuation(line string) bool {
	if line == "" {
		return false
	}
	if line[0] == ' ' || line[0] == '\t' {
		return true
	}
	t := strings.TrimSpace(line)
	for _, p := range []string{"at ", "Caused by:", "...", "Suppressed:", "During handling", "The above exception", "Traceback (most recent call last):"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return exceptionLineRe.MatchString(t)
}

func (p *parser) parseText(l scanLine) (Entry, bool) {
	e, _ := p.parseTextStart(l)
	if lv := levelFromText(l.text); lv != "" {
		e.Level = lv
	}
	return e, true
}

func parseNginx(l scanLine) (Entry, bool) {
	m := nginxRe.FindStringSubmatch(l.text)
	if m == nil {
		return Entry{}, false
	}
	ts, conf := parseTime(m[2], time.UTC, time.Now(), false)
	if ts != nil {
		_, off := ts.Zone()
		zone := time.FixedZone("", off)
		localized := ts.In(zone)
		ts = &localized
	}
	status, _ := strconv.Atoi(m[4])
	e := Entry{
		Source:         "", // filled by caller through raw? source/file omitted here; fixed in parseLines
		File:           "",
		Line:           l.n,
		Raw:            l.text,
		Time:           ts,
		TimeConfidence: conf,
		Message:        m[3],
		Parsed:         true,
		Fields: map[string]any{
			"remote_addr":     m[1],
			"request":         m[3],
			"status":          status,
			"body_bytes_sent": m[5],
		},
	}
	switch {
	case status >= 500:
		e.Level = "error"
	case status >= 400:
		e.Level = "warn"
	default:
		e.Level = "info"
	}
	return e, true
}

func (p *parser) parseSyslog(l scanLine) (Entry, bool) {
	if m := rfcSyslogRe.FindStringSubmatch(l.text); m != nil {
		ts, conf := parseTime(m[1], p.opts.Location, p.opts.Reference, true)
		fields := map[string]any{"host": m[2], "program": m[3]}
		if m[4] != "" {
			if pid, err := strconv.Atoi(m[4]); err == nil {
				fields["pid"] = pid
			}
		}
		return Entry{Source: p.opts.Source, File: p.opts.File, Line: l.n, Raw: l.text, Time: ts, TimeConfidence: conf,
			Level: levelFromText(m[5]), Message: m[5], Fields: fields, Parsed: true}, true
	}
	m := syslogRe.FindStringSubmatch(l.text)
	if m == nil {
		return Entry{}, false
	}
	stamp := fmt.Sprintf("%s %s %s", m[1], m[2], m[3])
	ts, conf := parseTime(stamp, p.opts.Location, p.opts.Reference, true)
	fields := map[string]any{"host": m[4], "program": m[5]}
	if m[6] != "" {
		if pid, err := strconv.Atoi(m[6]); err == nil {
			fields["pid"] = pid
		}
	}
	return Entry{Source: p.opts.Source, File: p.opts.File, Line: l.n, Raw: l.text, Time: ts, TimeConfidence: conf,
		Level: levelFromText(m[7]), Message: m[7], Fields: fields, Parsed: true}, true
}

func (p *parser) parseJavaStart(l scanLine) (Entry, bool) {
	var stamp, level, msg string
	if m := springStartRe.FindStringSubmatch(l.text); m != nil {
		stamp, level = m[1], m[2]
		// Message is whatever follows the thread bracket.
		if i := strings.Index(l.text, "] "); i >= 0 {
			msg = strings.TrimSpace(l.text[i+2:])
		} else {
			msg = l.text
		}
	} else if m := javaStartRe.FindStringSubmatch(l.text); m != nil {
		stamp = m[1]
		rest := strings.TrimSpace(l.text[len(m[1]):])
		if lv := levelRe.FindString(rest); lv != "" {
			level = lv
			msg = strings.TrimSpace(rest[len(lv):])
			msg = strings.TrimLeft(msg, " -:[]")
		} else {
			msg = rest
		}
	} else {
		return Entry{}, false
	}
	ts, conf := parseTime(strings.Replace(stamp, ",", ".", 1), p.opts.Location, p.opts.Reference, false)
	return Entry{Source: p.opts.Source, File: p.opts.File, Line: l.n, Raw: l.text, Time: ts, TimeConfidence: conf,
		Level: canonicalLevel(level), Message: msg, Parsed: ts != nil}, ts != nil
}

func (p *parser) parsePythonStart(l scanLine) (Entry, bool) {
	if strings.HasPrefix(strings.TrimSpace(l.text), "Traceback (most recent call last):") {
		return Entry{Source: p.opts.Source, File: p.opts.File, Line: l.n, Raw: l.text, TimeConfidence: TimeNone, Message: l.text, Parsed: true}, true
	}
	m := pythonStartRe.FindStringSubmatch(l.text)
	if m == nil {
		return Entry{}, false
	}
	ts, conf := parseTime(strings.Replace(m[1], ",", ".", 1), p.opts.Location, p.opts.Reference, false)
	msg := strings.TrimSpace(l.text[len(m[0]):])
	msg = strings.TrimLeft(msg, " -:]\n")
	return Entry{Source: p.opts.Source, File: p.opts.File, Line: l.n, Raw: l.text, Time: ts, TimeConfidence: conf,
		Level: canonicalLevel(m[2]), Message: msg, Parsed: ts != nil}, ts != nil
}

func isPythonContinuation(line string) bool {
	if line == "" {
		return false
	}
	if line[0] == ' ' || line[0] == '\t' {
		return true
	}
	for _, p := range []string{"Traceback (most recent call last):", "During handling of the above", "The above exception", "  File ", "Caused by:"} {
		if strings.HasPrefix(line, p) {
			return true
		}
	}
	return exceptionLineRe.MatchString(strings.TrimSpace(line))
}

// parseMultiline groups continuation lines into the preceding event.
func (p *parser) parseMultiline(lines []scanLine, start lineParser, cont func(string) bool) ([]Event, error) {
	var out []Event
	cur := -1
	curLines := 0
	curBytes := 0
	for _, l := range lines {
		isCont := cont != nil && cont(l.text) && cur >= 0 && !p.opts.NoMultiline
		if !isCont {
			if entry, ok := start(l); ok {
				ev := p.eventFromEntry(entry)
				if l.truncated {
					ev.Truncated = true
				}
				out = append(out, ev)
				cur = len(out) - 1
				curLines = 1
				curBytes = len(l.text)
				continue
			}
		}
		if cur >= 0 && isCont {
			if curLines >= p.opts.MaxEventLines || curBytes+len(l.text) > p.opts.MaxEventBytes {
				// Event too large: keep the line as its own unparsed event.
				raw := p.rawEntry(l)
				ev := p.eventFromEntry(raw)
				ev.Truncated = true
				out = append(out, ev)
				cur = len(out) - 1
				curLines = 1
				curBytes = len(l.text)
				continue
			}
			ev := &out[cur]
			e := Entry{Source: p.opts.Source, File: p.opts.File, Line: l.n, Raw: l.text, Message: l.text, Parsed: false,
				TimeConfidence: TimeNone, Continuation: true}
			ev.Lines = append(ev.Lines, e)
			ev.Raw += "\n" + l.text
			ev.EndLine = l.n
			if l.truncated {
				ev.Truncated = true
			}
			if ev.Level == "" {
				if lv := levelFromText(l.text); lv != "" {
					ev.Level = lv
				}
			}
			curLines++
			curBytes += len(l.text)
			continue
		}
		// Not a continuation and not a valid start: raw event of its own.
		ev := p.eventFromEntry(p.rawEntry(l))
		if l.truncated {
			ev.Truncated = true
		}
		out = append(out, ev)
		cur = len(out) - 1
		curLines = 1
		curBytes = len(l.text)
	}
	// Recompute IDs with final line ranges and fill defaults.
	for i := range out {
		ev := &out[i]
		ev.ID = eventID(ev.Source, ev.File, ev.StartLine, ev.EndLine, ev.Raw)
		if ev.Level == "" {
			ev.Level = levelFromText(ev.Raw)
		}
		if ev.Message == "" {
			ev.Message = ev.Raw
		}
	}
	return out, nil
}

func (p *parser) parseCustom(lines []scanLine, re *regexp.Regexp, cont *regexp.Regexp) ([]Event, error) {
	names := re.SubexpNames()
	start := func(l scanLine) (Entry, bool) {
		m := re.FindStringSubmatch(l.text)
		if m == nil {
			return Entry{}, false
		}
		e := Entry{Source: p.opts.Source, File: p.opts.File, Line: l.n, Raw: l.text, Parsed: true, TimeConfidence: TimeNone}
		fields := map[string]any{}
		for i, name := range names {
			if i == 0 || name == "" || i >= len(m) {
				continue
			}
			val := m[i]
			switch name {
			case "time":
				if ts, conf := parseTime(val, p.opts.Location, p.opts.Reference, false); ts != nil {
					e.Time = ts
					e.TimeConfidence = conf
				}
			case "level":
				e.Level = canonicalLevel(val)
			case "message", "msg":
				e.Message = val
			default:
				fields[name] = val
			}
		}
		if len(fields) > 0 {
			e.Fields = fields
		}
		if e.Message == "" {
			e.Message = l.text
		}
		return e, true
	}
	isCont := func(line string) bool {
		if cont != nil {
			return cont.MatchString(line)
		}
		return len(line) > 0 && (line[0] == ' ' || line[0] == '\t' || strings.HasPrefix(line, "at ") || strings.HasPrefix(line, "Caused by") || strings.HasPrefix(line, "Traceback"))
	}
	return p.parseMultiline(lines, start, isCont)
}
