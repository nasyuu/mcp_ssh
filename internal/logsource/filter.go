package logsource

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Filter selects events (Q61, Q62). Empty fields do not constrain.
type Filter struct {
	// Keywords are substring matches; all must match unless MatchAny is set.
	Keywords []string `json:"keywords,omitempty"`
	MatchAny bool     `json:"match_any,omitempty"`
	// Regex terms (RE2) must all match; RegexMatchAny selects OR.
	Regex         []string `json:"regex,omitempty"`
	RegexMatchAny bool     `json:"regex_match_any,omitempty"`
	// Levels selects canonical levels (error, warn, info, debug, trace, fatal, critical).
	Levels []string `json:"levels,omitempty"`
	// Exclude rejects an event when any term is a substring of its raw text.
	Exclude []string `json:"exclude,omitempty"`
	// JSONFields constrains parsed JSON fields by dotted path. A value may be
	// "=exact", "~regexp", "!not-equal substring" or a plain substring.
	JSONFields map[string]string `json:"json_fields,omitempty"`
	// LineFrom / LineTo restrict the physical line range (inclusive).
	LineFrom int `json:"line_from,omitempty"`
	LineTo   int `json:"line_to,omitempty"`
	// From / To are absolute instants (Q61). Events without a timestamp are
	// excluded when either bound is set.
	From *time.Time `json:"from,omitempty"`
	To   *time.Time `json:"to,omitempty"`
	// Relative selects the trailing window ending at Now, e.g. "15m", "2h", "1d".
	Relative string `json:"relative,omitempty"`
	// Last keeps only the last N matching events (most recent).
	Last int `json:"last,omitempty"`
	// TaskStart / TaskEnd select the window of a task.
	TaskStart *time.Time `json:"task_start,omitempty"`
	TaskEnd   *time.Time `json:"task_end,omitempty"`
	// Now is the reference instant for Relative; zero means time.Now().
	Now time.Time `json:"-"`
	// Location resolves the assumed zone for zone-less bounds (unused when
	// bounds carry a zone).
	Location *time.Location `json:"-"`
}

// CompiledFilter is a Filter with regular expressions compiled and the
// effective time window resolved.
type CompiledFilter struct {
	f       Filter
	regex   []*regexp.Regexp
	jsonRe  map[string]*regexp.Regexp
	exclude []string
	from    *time.Time
	to      *time.Time
}

// CompileFilter validates and resolves f.
func CompileFilter(f Filter) (*CompiledFilter, error) {
	c := &CompiledFilter{f: f}
	for _, r := range f.Regex {
		re, err := regexp.Compile(r)
		if err != nil {
			return nil, fmt.Errorf("logsource: invalid regex %q: %w", r, err)
		}
		c.regex = append(c.regex, re)
	}
	if len(f.JSONFields) > 0 {
		c.jsonRe = map[string]*regexp.Regexp{}
		for k, v := range f.JSONFields {
			if strings.HasPrefix(v, "~") {
				re, err := regexp.Compile(strings.TrimPrefix(v, "~"))
				if err != nil {
					return nil, fmt.Errorf("logsource: invalid JSON field regex for %s: %w", k, err)
				}
				c.jsonRe[k] = re
			}
		}
	}
	c.exclude = f.Exclude
	c.from = f.From
	c.to = f.To
	if f.Relative != "" {
		d, err := ParseSpan(f.Relative)
		if err != nil {
			return nil, err
		}
		now := f.Now
		if now.IsZero() {
			now = time.Now()
		}
		from := now.Add(-d)
		if c.from == nil || from.After(*c.from) {
			c.from = &from
		}
		if c.to == nil {
			to := now
			c.to = &to
		}
	}
	if f.TaskStart != nil || f.TaskEnd != nil {
		if f.TaskStart != nil && (c.from == nil || f.TaskStart.After(*c.from)) {
			c.from = f.TaskStart
		}
		if f.TaskEnd != nil && (c.to == nil || f.TaskEnd.Before(*c.to)) {
			c.to = f.TaskEnd
		}
	}
	if f.LineFrom > 0 && f.LineTo > 0 && f.LineFrom > f.LineTo {
		return nil, fmt.Errorf("logsource: line_from %d is greater than line_to %d", f.LineFrom, f.LineTo)
	}
	if f.Last < 0 {
		return nil, fmt.Errorf("logsource: last must not be negative")
	}
	return c, nil
}

// ParseSpan parses a duration with s/m/h/d/w units ("90s", "5m", "2h", "1d").
func ParseSpan(s string) (time.Duration, error) {
	if s == "" {
		return 0, fmt.Errorf("logsource: empty span")
	}
	if strings.HasSuffix(s, "d") {
		return parseUnit(s[:len(s)-1], 24*time.Hour, s)
	}
	if strings.HasSuffix(s, "w") {
		return parseUnit(s[:len(s)-1], 7*24*time.Hour, s)
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("logsource: invalid span %q", s)
	}
	return d, nil
}

func parseUnit(num string, unit time.Duration, orig string) (time.Duration, error) {
	n, err := strconv.ParseFloat(num, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("logsource: invalid span %q", orig)
	}
	return time.Duration(n * float64(unit)), nil
}

// Window returns the resolved [from, to] bounds (either may be nil).
func (c *CompiledFilter) Window() (from, to *time.Time) { return c.from, c.to }

// Match reports whether e is selected.
func (c *CompiledFilter) Match(e Event) bool {
	f := c.f
	if c.from != nil || c.to != nil {
		if e.Time == nil {
			return false
		}
		if c.from != nil && e.Time.Before(*c.from) {
			return false
		}
		if c.to != nil && e.Time.After(*c.to) {
			return false
		}
	}
	if f.LineFrom > 0 || f.LineTo > 0 {
		to := f.LineTo
		if to == 0 {
			to = int(^uint(0) >> 1)
		}
		from := f.LineFrom
		if from == 0 {
			from = 1
		}
		if e.EndLine < from || e.StartLine > to {
			return false
		}
	}
	if len(f.Levels) > 0 {
		ok := false
		for _, lv := range f.Levels {
			if canonicalLevel(lv) == canonicalLevel(e.Level) && e.Level != "" {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	for _, ex := range c.exclude {
		if ex != "" && strings.Contains(e.Raw, ex) {
			return false
		}
	}
	if len(f.Keywords) > 0 {
		matched := 0
		for _, kw := range f.Keywords {
			if strings.Contains(e.Raw, kw) {
				matched++
			}
		}
		if f.MatchAny {
			if matched == 0 {
				return false
			}
		} else if matched != len(f.Keywords) {
			return false
		}
	}
	if len(c.regex) > 0 {
		matched := 0
		for _, re := range c.regex {
			if re.MatchString(e.Raw) {
				matched++
			}
		}
		if f.RegexMatchAny {
			if matched == 0 {
				return false
			}
		} else if matched != len(c.regex) {
			return false
		}
	}
	for path, want := range f.JSONFields {
		v, ok := FieldPath(e, path)
		if !ok {
			return false
		}
		s := stringify(v)
		switch {
		case strings.HasPrefix(want, "="):
			if s != strings.TrimPrefix(want, "=") {
				return false
			}
		case strings.HasPrefix(want, "~"):
			if re := c.jsonRe[path]; re == nil || !re.MatchString(s) {
				return false
			}
		case strings.HasPrefix(want, "!"):
			if strings.Contains(s, strings.TrimPrefix(want, "!")) {
				return false
			}
		default:
			if !strings.Contains(s, want) {
				return false
			}
		}
	}
	return true
}

// FieldPath looks up a dotted path in an event's parsed fields and top-level
// structural values (trace_id, span_id, request_id, session_id, level, source).
func FieldPath(e Event, path string) (any, bool) {
	roots := []map[string]any{}
	if e.Fields != nil {
		roots = append(roots, e.Fields)
	}
	meta := map[string]any{}
	if e.Source != "" {
		meta["source"] = e.Source
	}
	if e.Level != "" {
		meta["level"] = e.Level
	}
	if e.Message != "" {
		meta["message"] = e.Message
	}
	roots = append(roots, meta)
	parts := strings.Split(path, ".")
	for _, root := range roots {
		var cur any = root
		ok := true
		for _, p := range parts {
			m, isMap := cur.(map[string]any)
			if !isMap {
				ok = false
				break
			}
			next, exists := m[p]
			if !exists {
				ok = false
				break
			}
			cur = next
		}
		if ok {
			if _, isMap := cur.(map[string]any); isMap {
				return cur, true
			}
			return stringify(cur), true
		}
	}
	return nil, false
}

func stringify(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	case nil:
		return ""
	default:
		b, err := json.Marshal(x)
		if err == nil {
			return string(b)
		}
		return fmt.Sprint(x)
	}
}

// FilterEvents applies f to events, preserving order. An invalid filter
// returns no events and the validation error.
func FilterEvents(events []Event, f Filter) ([]Event, error) {
	c, err := CompileFilter(f)
	if err != nil {
		return nil, err
	}
	out := make([]Event, 0, len(events))
	for _, e := range events {
		if c.Match(e) {
			out = append(out, e)
		}
	}
	if f.Last > 0 && len(out) > f.Last {
		out = out[len(out)-f.Last:]
	}
	return out, nil
}
