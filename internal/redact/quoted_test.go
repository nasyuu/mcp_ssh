package redact

import (
	"strings"
	"testing"
)

// Quoted values keep spaces, so the key/value rule must take the whole
// quoted string as the value instead of stopping at the first space.
func TestText_KeyValueQuotedWithSpaces(t *testing.T) {
	r := New()
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"json double quoted", `{"password": "correct horse battery staple"}`, `{"password": "[REDACTED]"}`},
		{"json nested", `{"db": {"passphrase": "a b c", "user": "bob"}, "ok": true}`, `{"db": {"passphrase": "[REDACTED]", "user": "bob"}, "ok": true}`},
		{"json several keys", `{"token": "x y", "secret": 'p q', "n": 1}`, `{"token": "[REDACTED]", "secret": '[REDACTED]', "n": 1}`},
		{"single quoted", `password='correct horse battery staple'`, `password='[REDACTED]'`},
		{"yaml", "secret: \"a b\"\nuser: bob\n", "secret: \"[REDACTED]\"\nuser: bob\n"},
		{"quoted then more text", `token: "x y" more`, `token: "[REDACTED]" more`},
		{"quoted with escapes inside", `{"password": "a\"b c"}`, `{"password": "[REDACTED]"}`},
		{"quoted value already redacted", `{"password": "[REDACTED]", "user": "bob"}`, `{"password": "[REDACTED]", "user": "bob"}`},
		{"bare value still stops at whitespace", `password=abc def=ghi`, `password=[REDACTED] def=ghi`},
		// A quote opened but never closed (log line cut) is redacted to the
		// end of the line: over-redacting beats leaking the value.
		{"unterminated quote", `{"password": "correct horse`, `{"password": "[REDACTED]`},
		{"unterminated quote multi-line", "password: 'a b\nnext line", "password: '[REDACTED]\nnext line"},
		{"empty quoted value", `password: ""`, `password: ""`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := r.Text(tc.in)
			if got != tc.want {
				t.Errorf("Text(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if twice := r.Text(got); twice != got {
				t.Errorf("not idempotent: %q -> %q", got, twice)
			}
		})
	}
}

// A PEM private key whose tail was cut off by a log limit is redacted over
// every base64 line that remains, and a cut second block does not hide a
// complete first one.
func TestText_PEMPrivateKeyCut(t *testing.T) {
	r := New()
	const header = "-----BEGIN RSA PRIVATE KEY-----"
	body := "MIIEowIBAAKCAQEA0Z3VS5JJcds3xfn/ygWyF8PbnGy0AHd\n" +
		"mI28jN4FTnhTrFuJtyYoGM6Irn0pR2nwVha1o3Oz1mUhNxN\n" +
		"rNyVK9PJBmyDG4U8r3CrGGG0EZsRWmcJXIqJDkNARJTAE\n"
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			// Every complete base64 line goes; the line the log limit cut
			// in the middle is only redacted when it still looks like base64
			// (16+ characters), which is the rule's documented limit.
			"multi-line body without END",
			"log line\n" + header + "\n" + body + "Qk9Z",
			"log line\n[REDACTED]\nQk9Z",
		},
		{
			"header only then cut",
			"x\n" + header + "\n",
			"x\n[REDACTED]\n",
		},
		{
			"complete block then cut block",
			header + "\n" + body + "-----END RSA PRIVATE KEY-----\nnext " + header + "\n" + body,
			"[REDACTED]\nnext [REDACTED]\n",
		},
		{
			"not a private key",
			"-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n",
			"-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := r.Text(tc.in)
			if got != tc.want {
				t.Errorf("Text(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// Secrets and values made of non-ASCII bytes are removed without leaving
// torn UTF-8 sequences behind.
func TestText_NonASCIISecrets(t *testing.T) {
	set := NewSecretSet()
	set.Add("pässwörd-秘密", "\xff\xfe\xfd\xfc\xfb")
	r := New(WithSecrets(set))
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"literal", "auth pässwörd-秘密 ok", "auth [REDACTED] ok"},
		{"literal invalid utf8", "x \xff\xfe\xfd\xfc\xfb y", "x [REDACTED] y"},
		{"key value non ascii", "password=pässwörd-秘密", "password=[REDACTED]"},
		{"key value quoted non ascii", `{"token": "秘密 の トークン"}`, `{"token": "[REDACTED]"}`},
		{"invalid utf8 next to key", "secret=\xff\xfe\xfd\xfc\xfb", "secret=[REDACTED]"},
		{"clean non ascii", "ユーザー bob がログインしました", "ユーザー bob がログインしました"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := r.Text(tc.in)
			if got != tc.want {
				t.Errorf("Text(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if r.ContainsSecret(tc.want) {
				t.Errorf("redacted output still reported as containing a secret: %q", got)
			}
		})
	}
	// The encoded forms the secret set derives must not survive either.
	for _, secret := range []string{"pässwörd-秘密", "\xff\xfe\xfd\xfc\xfb"} {
		for _, enc := range encodings(secret) {
			if got := r.Text("q=" + enc); strings.Contains(got, enc) {
				t.Errorf("encoded secret %q survived: %q", enc, got)
			}
		}
	}
}
