package redact

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
)

// minVariantLength is the shortest secret (in bytes) for which encoded forms
// are derived. Shorter values would turn common fragments such as base64 of
// two characters into over-eager redaction triggers.
const minVariantLength = 4

// SecretSet holds literal secret values that a Redactor replaces wherever
// they appear. It also derives the common encodings of each secret (JSON
// escaping, URL escaping, base64) so a value that was encoded on its way
// into a log is still recognised. The zero value is not usable; call
// NewSecretSet. All methods are safe for concurrent use.
type SecretSet struct {
	mu        sync.RWMutex
	seen      map[string]struct{}
	values    []string // originals first, then derived encodings
	originals int      // distinct values passed to Add
}

// NewSecretSet returns an empty SecretSet.
func NewSecretSet() *SecretSet {
	return &SecretSet{seen: map[string]struct{}{}}
}

// Add registers literal secrets. Blank and duplicate values are ignored.
func (s *SecretSet) Add(secrets ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, secret := range secrets {
		if strings.TrimSpace(secret) == "" {
			continue
		}
		s.addLocked(secret)
	}
}

// Len reports the number of distinct secrets added with Add. Derived
// encodings are not counted.
func (s *SecretSet) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.originals
}

// addLocked appends secret and, when it is long enough, its encoded forms.
func (s *SecretSet) addLocked(secret string) {
	if _, dup := s.seen[secret]; dup {
		return
	}
	s.seen[secret] = struct{}{}
	s.values = append(s.values, secret)
	s.originals++
	if len(secret) < minVariantLength {
		return
	}
	for _, variant := range encodings(secret) {
		if _, dup := s.seen[variant]; dup {
			continue
		}
		s.seen[variant] = struct{}{}
		s.values = append(s.values, variant)
	}
}

// encodings returns the encoded forms of secret that are likely to appear
// in logs: the JSON string body, URL query and path escaping, and the four
// base64 alphabets.
func encodings(secret string) []string {
	out := make([]string, 0, 7)
	if b, err := json.Marshal(secret); err == nil {
		out = append(out, strings.Trim(string(b), `"`))
	}
	out = append(out,
		url.QueryEscape(secret),
		url.PathEscape(secret),
		base64.StdEncoding.EncodeToString([]byte(secret)),
		base64.URLEncoding.EncodeToString([]byte(secret)),
		base64.RawStdEncoding.EncodeToString([]byte(secret)),
		base64.RawURLEncoding.EncodeToString([]byte(secret)),
	)
	return out
}

// snapshot returns a copy of the registered values: originals first, then
// derived encodings.
func (s *SecretSet) snapshot() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, len(s.values))
	copy(out, s.values)
	return out
}
