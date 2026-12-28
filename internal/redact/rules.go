package redact

import "regexp"

// keyNames are the credential-like key names that share the key/value rule
// shape. Each one is its own rule so WithDisabled can switch them off
// individually.
var keyNames = []string{
	"password",
	"passwd",
	"pwd",
	"passphrase",
	"token",
	"secret",
}

// keyValueRule matches `KEY: value`, `KEY=value`, `KEY="value"` and the
// quoted JSON/YAML forms. Exactly one of the three value groups takes part
// in a match: group 1 is a double-quoted value, group 2 a single-quoted
// one, and group 3 a bare value. Quoted values may contain spaces and
// escaped quotes; when the closing quote is missing because a log line was
// cut, everything up to the end of the line is taken, so a truncated value
// is over-redacted rather than leaked. A bare value stops at whitespace and
// at the characters that commonly terminate a value in shell, JSON, YAML
// and connection-string syntaxes, so `password=abc def` keeps `def`. The
// quotes themselves stay in place. The leading boundary prevents matches
// inside longer identifiers such as `passwordless` or `token_count`.
func keyValueRule(name, key string) Rule {
	pattern := regexp.MustCompile(
		`(?i)(?:^|[^A-Za-z0-9])` + key + `\b["']?[ \t]*[:=][ \t]*` +
			`(?:"((?:[^"\\\r\n]|\\.)*)"?|'([^'\r\n]*)'?|([^"'\s,;})\[\]]+))`)
	return Rule{Name: name, Pattern: pattern}
}

// DefaultRules returns the rules installed by New, in evaluation order.
func DefaultRules() []Rule {
	rules := make([]Rule, 0, len(keyNames)+2+6)
	for _, key := range keyNames {
		rules = append(rules, keyValueRule(key, key))
	}
	rules = append(rules,
		keyValueRule("api_key", `api[_-]?key`),
		keyValueRule("access_key", `access[_-]?key`),

		// `Authorization: Bearer <token>`, `Authorization: Basic <b64>` and
		// the JSON form; any authentication scheme is accepted. The token
		// class admits brackets so an already redacted token is recognised
		// and skipped, which keeps redaction idempotent.
		Rule{
			Name: "authorization",
			Pattern: regexp.MustCompile(
				`(?i)(?:^|[^A-Za-z0-9])authorization\b["']?[ \t]*[:=][ \t]*["']?` +
					`(?:[a-z][a-z0-9*.-]*[ \t]+)?([A-Za-z0-9._~+/=\[\]-]+)`),
		},

		// `Cookie: name=value; ...` and `Set-Cookie:` headers: the rest of
		// the line (unquoted form) is the secret span.
		Rule{
			Name: "cookie",
			Pattern: regexp.MustCompile(
				`(?i)(?:^|[^A-Za-z0-9])cookie\b["']?[ \t]*[:=][ \t]*([^"\s][^\r\n]*)`),
		},
		// JSON form `"Cookie": "name=value; ..."`.
		Rule{
			Name: "cookie_quoted",
			Pattern: regexp.MustCompile(
				`(?i)(?:^|[^A-Za-z0-9])cookie\b["']?[ \t]*[:=][ \t]*"([^"\r\n]+)"`),
		},

		// `scheme://user:password@host`: group 1 is the password. The password
		// class stops at `/`, `?`, `#` and whitespace so a later `@` in the
		// path or query is not swallowed, while a password that itself
		// contains `@` is redacted completely.
		Rule{
			Name: "url_credentials",
			Pattern: regexp.MustCompile(
				`(?i)\b[a-z][a-z0-9+.-]*://[^/\s:@]*:([^/\s?#]+)@`),
		},

		// A complete PEM private key block, or the head of a block whose tail
		// was cut off by a log limit (BEGIN line plus following base64 lines;
		// the newline after the last line is left in place). Certificates and
		// public keys are not matched.
		Rule{
			Name: "pem_private_key",
			Pattern: regexp.MustCompile(
				`-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----` +
					`(?:[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----` +
					`|(?:\r?\n[ \t]*[A-Za-z0-9+/=]{16,})*)`),
		},

		// Prompt lines such as `Password:` and `Verification code:` followed
		// by a typed value. A bare prompt without a value is left alone, and a
		// value that starts with a quote is left to the key/value rules, which
		// keep the quotes and stop at the closing one.
		Rule{
			Name: "prompt",
			Pattern: regexp.MustCompile(
				`(?i)(?:^|[^A-Za-z0-9])(?:password|verification[ \t]*code)[ \t]*:[ \t]*([^"'\s][^"\r\n]*)`),
		},
	)
	return rules
}
