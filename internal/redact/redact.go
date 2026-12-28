// Package redact provides unified sensitive-data redaction for text that is
// about to be written to a cache, history, log, replay, error message or
// diagnostic export (see docs/architecture/security-model.md, Q138).
//
// A Redactor combines pattern rules (password fields, bearer tokens, cookies,
// URL credentials, PEM private keys, prompt lines) with a set of literal
// secret values supplied by the caller. Redaction is idempotent: redacting an
// already redacted text leaves it unchanged.
package redact

import (
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// DefaultPlaceholder is substituted for every redacted value unless
// WithPlaceholder selects another one.
const DefaultPlaceholder = "[REDACTED]"

// Rule describes one redaction pattern.
//
// Convention: when Pattern has at least one capturing group, the text matched
// by group 1 is the secret span and everything else in the match is context
// that must be preserved; when Pattern has no capturing groups the whole match
// is the secret span. A rule whose group 1 did not participate in a match
// contributes nothing for that match.
type Rule struct {
	// Name identifies the rule. Extra rules whose Name equals a default rule
	// name replace that default; names are also used by WithDisabled.
	Name string
	// Pattern is the compiled regular expression. It must not be nil.
	Pattern *regexp.Regexp
	// Keep is the number of leading characters of the matched value that may
	// stay visible (useful for account or key identifiers). Values shorter
	// than four characters never keep anything and Keep is capped at half of
	// the value length so a majority of the secret is always removed.
	Keep int
}

// Option configures a Redactor in New.
type Option func(*Redactor)

// Redactor redacts secrets from strings and byte slices. A Redactor is
// immutable after New and safe for concurrent use; a shared SecretSet may be
// extended concurrently with (*SecretSet).Add.
type Redactor struct {
	rules       []Rule
	secrets     *SecretSet
	placeholder string
	disabled    map[string]bool
}

// New returns a Redactor with the default rules (see DefaultRules) and the
// given options applied in order. It panics when an extra rule has an empty
// Name or a nil Pattern, which is a programming error.
func New(opts ...Option) *Redactor {
	r := &Redactor{
		rules:       DefaultRules(),
		placeholder: DefaultPlaceholder,
		disabled:    map[string]bool{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	if r.placeholder == "" {
		r.placeholder = DefaultPlaceholder
	}
	if len(r.disabled) > 0 {
		kept := r.rules[:0]
		for _, rule := range r.rules {
			if !r.disabled[rule.Name] {
				kept = append(kept, rule)
			}
		}
		r.rules = kept
	}
	for _, rule := range r.rules {
		if rule.Name == "" {
			panic("redact: rule name must not be empty")
		}
		if rule.Pattern == nil {
			panic("redact: rule " + rule.Name + " has a nil pattern")
		}
	}
	return r
}

// WithExtraRules adds rules after the defaults. A rule whose Name equals a
// default rule name replaces that default in place, so the default rule set
// can be tuned without losing its position or its other members.
func WithExtraRules(rules ...Rule) Option {
	return func(r *Redactor) {
		for _, rule := range rules {
			replaced := false
			for j := range r.rules {
				if r.rules[j].Name == rule.Name {
					r.rules[j] = rule
					replaced = true
					break
				}
			}
			if !replaced {
				r.rules = append(r.rules, rule)
			}
		}
	}
}

// WithSecrets makes the Redactor replace every occurrence of the secrets in
// set (and of their common JSON, URL and base64 encodings) with the
// placeholder before the pattern rules run. The set is shared: secrets added
// to it later are redacted as well. A nil set is ignored.
func WithSecrets(set *SecretSet) Option {
	return func(r *Redactor) {
		if set != nil {
			r.secrets = set
		}
	}
}

// WithPlaceholder selects the text substituted for redacted values. An empty
// string keeps DefaultPlaceholder.
func WithPlaceholder(placeholder string) Option {
	return func(r *Redactor) {
		if placeholder != "" {
			r.placeholder = placeholder
		}
	}
}

// WithDisabled removes the rules with the given names, whether they are
// default or extra rules. Unknown names are ignored.
func WithDisabled(names ...string) Option {
	return func(r *Redactor) {
		for _, name := range names {
			r.disabled[name] = true
		}
	}
}

// span is a half-open byte range [start, end) of s that must be replaced.
type span struct {
	start, end int
	keep       int  // leading characters that may stay visible
	hard       bool // literal secret: nothing may stay visible
}

// Text returns s with every literal secret and every pattern match replaced
// by the placeholder. The input is not modified.
func (r *Redactor) Text(s string) string {
	spans := r.collect(s)
	if len(spans) == 0 {
		return s
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	merged := spans[:1]
	for _, sp := range spans[1:] {
		last := &merged[len(merged)-1]
		if sp.start > last.end {
			merged = append(merged, sp)
			continue
		}
		// Overlapping or adjacent spans collapse into one so no fragment of
		// a partially overlapping secret survives.
		if sp.end > last.end {
			last.end = sp.end
		}
		if sp.hard {
			last.hard = true
		}
		if !sp.hard && !last.hard && sp.keep < last.keep {
			last.keep = sp.keep
		}
	}
	var b strings.Builder
	b.Grow(len(s) + len(r.placeholder)*len(merged))
	pos := 0
	for _, sp := range merged {
		b.WriteString(s[pos:sp.start])
		if sp.hard || sp.keep <= 0 {
			b.WriteString(r.placeholder)
		} else {
			b.WriteString(keepPrefix(s[sp.start:sp.end], sp.keep))
			b.WriteString(r.placeholder)
		}
		pos = sp.end
	}
	b.WriteString(s[pos:])
	return b.String()
}

// Bytes is Text for a byte slice. The input is not modified; the result is a
// fresh slice.
func (r *Redactor) Bytes(b []byte) []byte {
	return []byte(r.Text(string(b)))
}

// ContainsSecret reports whether s holds at least one literal secret or one
// value matched by an enabled rule. Values that already are the placeholder
// do not count. It is a safety net for exports and diagnostics: a true result
// means the text must be passed through Text before it leaves the process.
func (r *Redactor) ContainsSecret(s string) bool {
	return len(r.collect(s)) > 0
}

// collect returns every secret span in s. Spans that already consist of the
// placeholder are skipped, which makes redaction idempotent.
func (r *Redactor) collect(s string) []span {
	if s == "" {
		return nil
	}
	var spans []span
	if r.secrets != nil {
		for _, secret := range r.secrets.snapshot() {
			for from := 0; ; {
				i := strings.Index(s[from:], secret)
				if i < 0 {
					break
				}
				start := from + i
				end := start + len(secret)
				if s[start:end] != r.placeholder {
					spans = append(spans, span{start: start, end: end, hard: true})
				}
				from = end
			}
		}
	}
	for _, rule := range r.rules {
		matches := rule.Pattern.FindAllStringSubmatchIndex(s, -1)
		if matches == nil {
			continue
		}
		numGroups := rule.Pattern.NumSubexp()
		for _, m := range matches {
			start, end := m[0], m[1]
			if numGroups > 0 {
				// The value is the first group that took part in the match;
				// rules with alternatives (keyValueRule) put each one in
				// its own group so the quotes around it can be left in
				// place. A rule match with no participating group carries
				// nothing to redact.
				group := 0
				for g := 1; g <= numGroups; g++ {
					if m[2*g] >= 0 {
						group = g
						break
					}
				}
				if group == 0 {
					continue
				}
				start, end = m[2*group], m[2*group+1]
			}
			if start >= end || s[start:end] == r.placeholder {
				continue
			}
			spans = append(spans, span{start: start, end: end, keep: rule.Keep})
		}
	}
	return spans
}

// keepPrefix returns the leading characters of value that may stay visible.
func keepPrefix(value string, keep int) string {
	if keep <= 0 {
		return ""
	}
	n := utf8.RuneCountInString(value)
	if n < 4 || keep >= n {
		return ""
	}
	if half := n / 2; keep > half {
		keep = half
	}
	var b strings.Builder
	for _, c := range value {
		if keep == 0 {
			break
		}
		b.WriteRune(c)
		keep--
	}
	return b.String()
}
