package output_test

import (
	"bytes"
	"testing"

	"mssh/internal/output"
)

func TestStripANSI(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "plain text", "plain text"},
		{"empty", "", ""},
		{"no escapes keeps control bytes", "a\tb\rc\nd\x00", "a\tb\rc\nd\x00"},
		{"sgr color", "\x1b[31mred\x1b[0m plain", "red plain"},
		{"sgr many params", "\x1b[1;32;40mbold\x1b[m", "bold"},
		{"private mode cursor", "\x1b[?25lhidden\x1b[?25h", "hidden"},
		{"csi intermediate", "\x1b[0 qspaces", "spaces"},
		{"osc title bel", "\x1b]0;window title\x07text", "text"},
		{"osc hyperlink st", "\x1b]8;;http://example.com\x1b\\link\x1b]8;;\x1b\\after", "linkafter"},
		{"dcs st", "\x1bP+q544e\x1b\\x", "x"},
		{"two char escape", "a\x1bMb\x1b7c\x1b8d", "abcd"},
		{"charset designator", "\x1b(B\x1b)0A", "A"},
		{"trailing lone escape", "abc\x1b", "abc"},
		{"unterminated csi", "abc\x1b[12", "abc"},
		{"unterminated osc", "abc\x1b]0;title", "abc"},
		{"escape escape", "\x1b\x1b[0m", ""},
		{"utf8 kept", "中文\x1b[1m粗体\x1b[m", "中文粗体"},
		{"crlf kept", "line\r\nnext\r\n", "line\r\nnext\r\n"},
		{"osc ended by a new sequence keeps controls", "\x1b]a\x1b[0mb\x07c", "b\x07c"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := []byte(tt.in)
			orig := bytes.Clone(in)
			got := output.StripANSI(in)
			if !bytes.Equal(got, []byte(tt.want)) {
				t.Fatalf("StripANSI(%q) = %q, want %q", tt.in, got, tt.want)
			}
			if !bytes.Equal(in, orig) {
				t.Fatalf("StripANSI modified its input: %q", in)
			}
		})
	}
}

func TestStripANSIReturnsFreshSlice(t *testing.T) {
	in := []byte("plain")
	got := output.StripANSI(in)
	if &got[0] == &in[0] {
		t.Fatal("StripANSI returned the input slice; callers may mutate the result")
	}
	got[0] = 'X'
	if in[0] != 'p' {
		t.Fatal("mutating the result changed the input")
	}
}
