package encoding_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"unicode/utf8"

	"mssh/internal/encoding"
)

func hexString(b []byte) string {
	var sb strings.Builder
	for i, c := range b {
		if i > 0 {
			sb.WriteByte(' ')
		}
		fmt.Fprintf(&sb, "%02x", c)
	}
	return sb.String()
}

func mustEncode(t *testing.T, text, enc string) []byte {
	t.Helper()
	b, err := encoding.Encode(text, enc)
	if err != nil {
		t.Fatalf("Encode(%q, %q): %v", text, enc, err)
	}
	return b
}

func mustDecode(t *testing.T, b []byte, enc string) string {
	t.Helper()
	out, err := encoding.Decode(b, enc)
	if err != nil {
		t.Fatalf("Decode(%s, %q): %v", hexString(b), enc, err)
	}
	return string(out)
}

func TestNormalize(t *testing.T) {
	cases := map[string]string{
		"utf-8":      "utf-8",
		"UTF-8":      "utf-8",
		"utf8":       "utf-8",
		"Utf8":       "utf-8",
		"gbk":        "gbk",
		"GBK":        "gbk",
		"GbK":        "gbk",
		"gb2312":     "gb2312",
		"GB2312":     "gb2312",
		"gb-2312":    "gb2312",
		"gb18030":    "gb18030",
		"GB18030":    "gb18030",
		"gb-18030":   "gb18030",
		"big5":       "big5",
		"Big5":       "big5",
		"BIG5":       "big5",
		"latin-1":    "latin-1",
		"latin1":     "latin-1",
		"ISO-8859-1": "latin-1",
		"iso8859-1":  "latin-1",
		"iso_8859-1": "latin-1",
		"cp819":      "latin-1",
		"ascii":      "ascii",
		"ASCII":      "ascii",
		"us-ascii":   "ascii",
	}
	for in, want := range cases {
		got, err := encoding.Normalize(in)
		if err != nil || got != want {
			t.Errorf("Normalize(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	// Surrounding whitespace is tolerated; case and separators are not
	// significant.
	for _, ws := range []string{" utf_8", "\tutf_8\n", "Utf-8 "} {
		if got, err := encoding.Normalize(ws); err != nil || got != "utf-8" {
			t.Errorf("Normalize(%q) = %q, %v; want %q", ws, got, err, "utf-8")
		}
	}
	for _, bad := range []string{"", "utf-16", "klingon", "utf-8x"} {
		_, err := encoding.Normalize(bad)
		if !errors.Is(err, encoding.ErrUnknownEncoding) {
			t.Errorf("Normalize(%q): got %v, want ErrUnknownEncoding", bad, err)
			continue
		}
		if !strings.Contains(err.Error(), fmt.Sprintf("%q", bad)) {
			t.Errorf("Normalize(%q): error %q does not mention the name", bad, err)
		}
		for _, s := range encoding.Supported() {
			if !strings.Contains(err.Error(), s) {
				t.Errorf("Normalize(%q): error %q does not list %q", bad, err, s)
			}
		}
	}
}

func TestSupported(t *testing.T) {
	want := []string{"utf-8", "gbk", "gb2312", "gb18030", "big5", "latin-1", "ascii"}
	got := encoding.Supported()
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Supported() = %v; want %v", got, want)
	}
	got[0] = "mutated"
	if encoding.Supported()[0] != "utf-8" {
		t.Fatal("Supported() returns a slice that callers can mutate")
	}
	for _, name := range want {
		if n, err := encoding.Normalize(name); err != nil || n != name {
			t.Errorf("canonical name %q must normalise to itself, got %q %v", name, n, err)
		}
	}
}

func TestEncodeKnownBytes(t *testing.T) {
	cases := []struct {
		enc, text, want string
	}{
		{"utf-8", "中文", "e4 b8 ad e6 96 87"},
		{"gbk", "中文", "d6 d0 ce c4"},
		{"gbk", "€", "80"},              // Code Page 936 euro sign
		{"gb2312", "中文", "d6 d0 ce c4"}, // same codec as GBK, which is a superset
		{"gb18030", "中文", "d6 d0 ce c4"},
		{"gb18030", "😀", "94 39 fc 36"}, // 4-byte sequence outside GBK
		{"big5", "繁體", "c1 63 c5 e9"},
		{"latin-1", "café", "63 61 66 e9"},
		{"ascii", "ok\n", "6f 6b 0a"},
	}
	for _, c := range cases {
		if got := hexString(mustEncode(t, c.text, c.enc)); got != c.want {
			t.Errorf("Encode(%q, %q) = %s; want %s", c.text, c.enc, got, c.want)
		}
	}
}

func TestEncodeRoundTripsThroughDecode(t *testing.T) {
	cases := []struct{ enc, text string }{
		{"utf-8", "中文 — ünïcödé 😀"},
		{"gbk", "中文测试，。\n"},
		{"gb2312", "中文测试，。\n"},
		{"gb18030", "中文测试，。😀\n"},
		{"big5", "繁體中文測試。\n"},
		{"latin-1", "café über naïve\n"},
		{"ascii", "plain ascii 123\n\t"},
	}
	for _, c := range cases {
		enc := mustEncode(t, c.text, c.enc)
		if got := mustDecode(t, enc, c.enc); got != c.text {
			t.Errorf("%s: Decode(Encode(%q)) = %q", c.enc, c.text, got)
		}
		// streaming both ways must agree with the one-shot calls
		var buf bytes.Buffer
		w, err := encoding.NewWriter(&buf, c.enc)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(w, iotest.OneByteReader(strings.NewReader(c.text))); err != nil {
			t.Fatalf("%s: NewWriter: %v", c.enc, err)
		}
		if !bytes.Equal(buf.Bytes(), enc) {
			t.Errorf("%s: NewWriter produced %s; want %s", c.enc, hexString(buf.Bytes()), hexString(enc))
		}
		r, err := encoding.NewReader(iotest.OneByteReader(bytes.NewReader(enc)), c.enc)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(r); err != nil || string(got) != c.text {
			t.Errorf("%s: NewReader produced %q, %v", c.enc, got, err)
		}
	}
}

func TestEncodeUnmappableBecomesQuestionMark(t *testing.T) {
	cases := []struct {
		enc, text, want string
	}{
		{"latin-1", "a中b", "61 3f 62"},
		{"latin-1", "a😀b", "61 3f 62"}, // one rune → one '?'
		{"latin-1", "café 中", "63 61 66 e9 20 3f"},
		{"gbk", "😀", "3f"},
		{"big5", "中文😀", "a4 a4 a4 e5 3f"},
		{"ascii", "aé中", "61 3f 3f"},
		{"ascii", "a\xffb", "61 3f 62"}, // invalid UTF-8 → '?'
		{"gbk", "\xff\xfe", "3f 3f"},
		{"gbk", "中\x80", "d6 d0 3f"},
		{"gb18030", "中\xff", "d6 d0 3f"},
		{"big5", "\xc3", "3f"}, // truncated UTF-8 sequence → '?'
	}
	for _, c := range cases {
		if got := hexString(mustEncode(t, c.text, c.enc)); got != c.want {
			t.Errorf("Encode(%q, %q) = %s; want %s", c.text, c.enc, got, c.want)
		}
	}
	// The question mark must also appear when the bytes stream through a writer
	// in pieces, including a rune split across two writes.
	var buf bytes.Buffer
	w, err := encoding.NewWriter(&buf, "latin-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, piece := range []string{"a", "\xe4", "\xb8\xad", "b"} {
		if _, err := w.Write([]byte(piece)); err != nil {
			t.Fatal(err)
		}
	}
	if got := buf.String(); got != "a?b" {
		t.Errorf("streamed encode of split 中 → %q; want a?b", got)
	}
}

func TestDecodeKnownBytes(t *testing.T) {
	cases := []struct {
		enc  string
		in   []byte
		want string
	}{
		{"gbk", []byte{0xd6, 0xd0, 0xce, 0xc4}, "中文"},
		{"gbk", []byte{0x80}, "€"}, // Code Page 936 euro sign
		{"gbk", []byte{0xff}, "\uFFFD"},
		{"gbk", []byte{0xd6}, "\uFFFD"},                    // truncated 2-byte sequence
		{"gbk", []byte{0x81, 0x30, 0x41}, "\uFFFD" + "0A"}, // 0x30 is not a valid trail byte: one U+FFFD, then "0A"
		{"gb18030", []byte{0x94, 0x39, 0xfc, 0x36}, "😀"},
		{"gb18030", []byte{0x81, 0x30}, "\uFFFD0"}, // truncated 4-byte sequence
		{"gb18030", []byte{0xff}, "\uFFFD"},
		{"big5", []byte{0xc1, 0x63, 0xc5, 0xe9}, "繁體"},
		{"big5", []byte{0xff}, "\uFFFD"},
		{"big5", []byte{0xa4}, "\uFFFD"},
		{"big5", []byte{0xa4, 0x30, 0x41}, "\uFFFD0A"},
		{"latin-1", []byte{0x63, 0x61, 0x66, 0xe9}, "café"},
		{"latin-1", []byte{0xff, 0xfe, 0x41}, "ÿþA"}, // every byte is valid Latin-1
		{"ascii", []byte{0x80, 0x41}, "\uFFFDA"},
		{"ascii", []byte{0xff}, "\uFFFD"},
		{"ascii", []byte("ok\n"), "ok\n"},
		{"utf-8", []byte("中文"), "中文"},
	}
	for _, c := range cases {
		if got := mustDecode(t, c.in, c.enc); got != c.want {
			t.Errorf("Decode(%s, %q) = %q; want %q", hexString(c.in), c.enc, got, c.want)
		}
	}
}

// TestDecodeNeverDropsBytes: every single byte of every encoding decodes to at
// least one rune, so nothing silently disappears, and no byte value makes
// Decode fail.
func TestDecodeNeverDropsBytes(t *testing.T) {
	for _, enc := range encoding.Supported() {
		var all []byte
		for v := 0; v < 256; v++ {
			b := []byte{byte(v)}
			out, err := encoding.Decode(b, enc)
			if err != nil {
				t.Errorf("Decode(%02x, %q): %v", v, enc, err)
			}
			if enc != "utf-8" && !utf8.Valid(out) {
				t.Errorf("Decode(%02x, %q) = %x is not valid UTF-8", v, enc, out)
			}
			if enc != "utf-8" && utf8.RuneCount(out) < 1 {
				t.Errorf("Decode(%02x, %q) = %q dropped the byte", v, enc, out)
			}
			all = append(all, byte(v))
		}
		if _, err := encoding.Decode(all, enc); err != nil {
			t.Errorf("Decode(all bytes, %q): %v", enc, err)
		}
	}
}

func TestDecodeUTF8IsIdentityCopy(t *testing.T) {
	in := []byte("中文 \xff\xfe")
	out, err := encoding.Decode(in, "utf-8")
	if err != nil || !bytes.Equal(out, in) {
		t.Fatalf("utf-8 Decode must be the identity, got %x %v", out, err)
	}
	out[0] = 'x'
	if in[0] != 0xe4 { // first byte of 中
		t.Fatal("utf-8 Decode must return a copy")
	}
	// Encode with utf-8 is the identity as well.
	if got := mustEncode(t, "中文 \xff", "utf-8"); !bytes.Equal(got, []byte("中文 \xff")) {
		t.Fatalf("utf-8 Encode must be the identity, got %x", got)
	}
}

func TestNewReaderDecodesAcrossChunkBoundaries(t *testing.T) {
	gbk := mustEncode(t, "中文测试abc\r\n", "gbk")
	// One byte per Read splits every multibyte sequence.
	r, err := encoding.NewReader(iotest.OneByteReader(bytes.NewReader(gbk)), "gbk")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(r); err != nil || string(got) != "中文测试abc\r\n" {
		t.Errorf("one-byte chunks: got %q, %v", got, err)
	}
	// A reader that returns the halves of 中 in separate reads, then EOF
	// with a truncated 文.
	r, err = encoding.NewReader(bytes.NewReader([]byte{0xd6}), "gbk")
	if err != nil {
		t.Fatal(err)
	}
	// (sanity: a single dangling lead byte at EOF is U+FFFD, not an error)
	if got, err := io.ReadAll(r); err != nil || string(got) != "\uFFFD" {
		t.Errorf("dangling lead byte: got %q, %v", got, err)
	}
	// Chunks larger than one character but split inside one.
	split := &splitReader{chunks: [][]byte{gbk[:1], gbk[1:3], gbk[3:]}}
	r, err = encoding.NewReader(split, "gbk")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(r); err != nil || string(got) != "中文测试abc\r\n" {
		t.Errorf("split chunks: got %q, %v", got, err)
	}
	// A truncated sequence at EOF decodes to U+FFFD instead of an error.
	r, err = encoding.NewReader(bytes.NewReader([]byte{0xd6, 0xd0, 0xce}), "gbk")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(r); err != nil || string(got) != "中\uFFFD" {
		t.Errorf("truncated tail: got %q, %v", got, err)
	}
	// utf-8 passes the reader through unchanged.
	var raw bytes.Buffer
	_, _ = raw.WriteString("中文")
	orig := iotest.OneByteReader(bytes.NewReader(raw.Bytes()))
	r, err = encoding.NewReader(orig, "utf-8")
	if err != nil {
		t.Fatal(err)
	}
	if r != orig {
		t.Error("utf-8 NewReader should return the reader itself")
	}
	if _, err := encoding.NewReader(bytes.NewReader(nil), "klingon"); !errors.Is(err, encoding.ErrUnknownEncoding) {
		t.Errorf("unknown encoding: got %v", err)
	}
}

type splitReader struct {
	chunks [][]byte
}

func (s *splitReader) Read(p []byte) (int, error) {
	if len(s.chunks) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.chunks[0])
	s.chunks = s.chunks[1:]
	return n, nil
}

func TestNewWriterEncodes(t *testing.T) {
	var buf bytes.Buffer
	w, err := encoding.NewWriter(&buf, "gbk")
	if err != nil {
		t.Fatal(err)
	}
	for _, piece := range []string{"中", "文", "\r\n", "ascii"} {
		if _, err := w.Write([]byte(piece)); err != nil {
			t.Fatal(err)
		}
	}
	if got := hexString(buf.Bytes()); got != "d6 d0 ce c4 0d 0a 61 73 63 69 69" {
		t.Errorf("NewWriter gbk: got %s", got)
	}
	// utf-8 passes the writer through unchanged.
	rw := &recordingWriter{}
	w, err = encoding.NewWriter(rw, "utf-8")
	if err != nil {
		t.Fatal(err)
	}
	if w != io.Writer(rw) {
		t.Error("utf-8 NewWriter should return the writer itself")
	}
	if _, err := encoding.NewWriter(&buf, "klingon"); !errors.Is(err, encoding.ErrUnknownEncoding) {
		t.Errorf("unknown encoding: got %v", err)
	}
}

// TestNewlineFidelity (换行保真): \r\n, lone \r and lone \n pass through
// Encode and Decode — one-shot and streaming — unchanged, in every encoding.
func TestNewlineFidelity(t *testing.T) {
	cases := []struct{ enc, text string }{
		{"utf-8", "é\r\n中\rc\n\r\n"},
		{"gbk", "中\r\n文\r体\n\r\n"},
		{"gb2312", "中\r\n文\r体\n\r\n"},
		{"gb18030", "中\r\n文\r体\n\r\n"},
		{"big5", "中\r\n文\r繁\n\r\n"},
		{"latin-1", "é\r\nü\rç\n\r\n"},
		{"ascii", "a\r\nb\rc\n\r\n"},
	}
	for _, c := range cases {
		enc := mustEncode(t, c.text, c.enc)
		// The encoded bytes keep exactly the same CR and LF bytes.
		if bytes.Count(enc, []byte("\r\n")) != strings.Count(c.text, "\r\n") ||
			bytes.Count(enc, []byte("\r")) != strings.Count(c.text, "\r") ||
			bytes.Count(enc, []byte("\n")) != strings.Count(c.text, "\n") {
			t.Errorf("%s: Encode changed newlines: %s", c.enc, hexString(enc))
		}
		if got := mustDecode(t, enc, c.enc); got != c.text {
			t.Errorf("%s: Decode(Encode(text)) = %q; want %q", c.enc, got, c.text)
		}
		// Streaming with one byte per chunk separates every \r from its \n.
		r, err := encoding.NewReader(iotest.OneByteReader(bytes.NewReader(enc)), c.enc)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(r); err != nil || string(got) != c.text {
			t.Errorf("%s: streaming decode changed newlines: %q %v", c.enc, got, err)
		}
	}
}

// TestUTF16BOMNotInterpreted: UTF-16 is not supported, so a UTF-16 BOM is
// never recognised or removed; its bytes decode like any other bytes in the
// selected encoding.
func TestUTF16BOMNotInterpreted(t *testing.T) {
	cases := []struct {
		enc  string
		bom  []byte
		want string
	}{
		{"utf-8", []byte{0xef, 0xbb, 0xbf}, "\ufeffA"}, // identity: the UTF-8 BOM is just a character
		{"ascii", []byte{0xff, 0xfe}, "\uFFFD\uFFFDA"},
		{"ascii", []byte{0xfe, 0xff}, "\uFFFD\uFFFDA"},
		{"latin-1", []byte{0xff, 0xfe}, "ÿþA"},
		{"latin-1", []byte{0xfe, 0xff}, "þÿA"},
		{"gbk", []byte{0xfe, 0xff}, "\uFFFD\uFFFDA"},
		{"big5", []byte{0xfe, 0xff}, "\uFFFDA"},
		{"gb18030", []byte{0xfe, 0xff}, "\uFFFD\uFFFDA"},
	}
	for _, c := range cases {
		in := append(append([]byte(nil), c.bom...), 'A')
		got := mustDecode(t, in, c.enc)
		if got != c.want {
			t.Errorf("%s: Decode(BOM LE+\"A\") = %q; want %q", c.enc, got, c.want)
		}
		// In every encoding the LE BOM (FF FE) is not stripped: the output
		// has more than the single "A" that a UTF-16 decoder would return.
		le := mustDecode(t, []byte{0xff, 0xfe, 'A'}, c.enc)
		if le == "A" || utf8.RuneCountInString(le) < 2 {
			t.Errorf("%s: UTF-16 LE BOM was swallowed: %q", c.enc, le)
		}
	}
}

// TestMarkerTextIsIdentityInEveryEncoding: the completion-marker and wrapper
// text termx sends around a command is pure ASCII (the RS byte 0x1e, the
// nonce and the printf/eval scaffolding), so encoding it through any
// supported encoding is the identity and decoding it back yields the same
// bytes. Only the user's command itself is ever non-ASCII.
func TestMarkerTextIsIdentityInEveryEncoding(t *testing.T) {
	const nonce = "0123456789abcdef0123456789abcdef"
	marker := "printf '\\036" + nonce + ":start\\036\\n'; eval \"$(printf '%s' 'echo ok')\"; printf '\\036" + nonce + ":%d\\036\\n' $?\n"
	control := "\x03\x1e" + nonce + ":0\x1e\r\n\x1b[?2004h"
	for _, enc := range encoding.Supported() {
		for _, text := range []string{marker, control} {
			if got := mustEncode(t, text, enc); string(got) != text {
				t.Errorf("%s: Encode(marker) = %x; want identity", enc, got)
			}
			if got := mustDecode(t, []byte(text), enc); got != text {
				t.Errorf("%s: Decode(marker) = %x; want identity", enc, got)
			}
		}
	}
}

// TestNewDecodeWriter covers the decode-to-writer used by termx on the
// session's stdout: chunks are decoded to UTF-8 across writes, a dangling
// partial sequence at the end is flushed as U+FFFD by Close, Close is
// idempotent and does not close the underlying writer.
func TestNewDecodeWriter(t *testing.T) {
	down := &recordingWriter{}
	w, err := encoding.NewDecodeWriter(down, "gbk")
	if err != nil {
		t.Fatal(err)
	}
	for _, piece := range [][]byte{{0xd6}, {0xd0, 0xce}, {0xc4}, {'a', '\r', '\n'}} {
		if _, err := w.Write(piece); err != nil {
			t.Fatal(err)
		}
	}
	if got := down.String(); got != "中文a\r\n" {
		t.Fatalf("before Close: got %q", got)
	}
	if _, err := w.Write([]byte{0xce}); err != nil { // dangling lead byte
		t.Fatal(err)
	}
	if got := down.String(); got != "中文a\r\n" {
		t.Fatalf("partial sequence must be buffered until Close: %q", got)
	}
	for i := 0; i < 2; i++ {
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if got := down.String(); got != "中文a\r\n\uFFFD" {
		t.Fatalf("after Close: got %q; want one U+FFFD for the truncated tail", got)
	}
	if down.closed {
		t.Fatal("NewDecodeWriter.Close must not close the underlying writer")
	}
	if _, err := encoding.NewDecodeWriter(down, "klingon"); !errors.Is(err, encoding.ErrUnknownEncoding) {
		t.Errorf("unknown encoding: got %v", err)
	}
	// utf-8 is the identity and passes writes straight through.
	w, err = encoding.NewDecodeWriter(down, "utf-8")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("x")); err != nil || down.String() != "中文a\r\n\uFFFDx" {
		t.Fatalf("utf-8 passthrough: %q %v", down.String(), err)
	}
}

type recordingWriter struct {
	buf    bytes.Buffer
	closed bool
}

func (r *recordingWriter) Write(p []byte) (int, error) { return r.buf.Write(p) }
func (r *recordingWriter) Close() error                { r.closed = true; return nil }
func (r *recordingWriter) String() string              { return r.buf.String() }
