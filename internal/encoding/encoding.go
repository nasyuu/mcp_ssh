// Package encoding converts between the character encodings of Linux targets
// and the UTF-8 used by the daemon.
//
// Supported encodings (requirement Q191): UTF-8 (the default and identity),
// GBK, GB2312, GB18030, Big5, Latin-1 and ASCII. GB2312 is handled by the GBK
// codec because GBK is a strict superset of GB2312.
//
// Decoding never silently drops bytes: an invalid or truncated sequence
// becomes U+FFFD, and a sequence split across reads is decoded once it is
// complete. Encoding maps a character that does not exist in the target
// encoding to '?' (one '?' per character), and invalid UTF-8 input becomes
// '?' as well. Newlines (\r\n, \r, \n) are copied unchanged in both
// directions; they never contain bytes above 0x7F in any supported encoding.
// UTF-16 is not supported: a UTF-16 byte order mark is never recognised or
// removed, it decodes like any other byte sequence in the chosen encoding.
package encoding

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/transform"
)

// Canonical encoding names.
const (
	UTF8    = "utf-8"
	GBK     = "gbk"
	GB2312  = "gb2312"
	GB18030 = "gb18030"
	Big5    = "big5"
	Latin1  = "latin-1"
	ASCII   = "ascii"
)

// ErrUnknownEncoding is returned by every function for a name that
// Normalize does not recognise.
var ErrUnknownEncoding = errors.New("encoding: unknown character encoding")

// replacement is what an unmappable character or invalid UTF-8 byte is
// encoded to.
const replacement = '?'

// supported lists the canonical names in the order they are advertised.
var supported = []string{UTF8, GBK, GB2312, GB18030, Big5, Latin1, ASCII}

// aliases maps lower-cased, trimmed names to canonical names. The
// canonical names themselves are included.
var aliases = map[string]string{
	UTF8:         UTF8,
	"utf8":       UTF8,
	"utf_8":      UTF8,
	GBK:          GBK,
	GB2312:       GB2312,
	"gb-2312":    GB2312,
	GB18030:      GB18030,
	"gb-18030":   GB18030,
	Big5:         Big5,
	Latin1:       Latin1,
	"latin1":     Latin1,
	"iso-8859-1": Latin1,
	"iso8859-1":  Latin1,
	"iso_8859-1": Latin1,
	"cp819":      Latin1,
	ASCII:        ASCII,
	"us-ascii":   ASCII,
}

// Supported returns the canonical names of all supported encodings, in a
// freshly allocated slice.
func Supported() []string {
	return append([]string(nil), supported...)
}

// Normalize maps a user-facing encoding name (any case, with or without
// hyphens or underscores) to its canonical form. Unknown names return an
// error wrapping ErrUnknownEncoding that mentions the name and the
// supported list.
func Normalize(name string) (string, error) {
	if canonical, ok := aliases[strings.ToLower(strings.TrimSpace(name))]; ok {
		return canonical, nil
	}
	return "", unknownEncoding(name)
}

func unknownEncoding(name string) error {
	return fmt.Errorf("%w %q (supported: %s)", ErrUnknownEncoding, name, strings.Join(supported, ", "))
}

// Decode converts b from the named encoding to UTF-8. Invalid or truncated
// sequences become U+FFFD; nothing is dropped and no error is reported for
// undecodable input. With "utf-8" the bytes are returned as a copy.
func Decode(b []byte, enc string) ([]byte, error) {
	c, err := lookup(enc)
	if err != nil {
		return nil, err
	}
	if c.decode == nil {
		return append([]byte(nil), b...), nil
	}
	out, _, err := transform.Bytes(c.decode, b)
	return out, err
}

// Encode converts UTF-8 text to the named encoding. A character that does
// not exist in the target encoding becomes '?' (one '?' per character) and
// invalid UTF-8 becomes '?' as well. With "utf-8" the text is returned
// unchanged as a byte slice.
func Encode(text string, enc string) ([]byte, error) {
	c, err := lookup(enc)
	if err != nil {
		return nil, err
	}
	if c.encode == nil {
		return []byte(text), nil
	}
	out, _, err := transform.Bytes(c.encode, []byte(text))
	return out, err
}

// NewReader returns a reader that decodes r from the named encoding to
// UTF-8, joining sequences that are split across chunk boundaries. With
// "utf-8" r itself is returned.
func NewReader(r io.Reader, enc string) (io.Reader, error) {
	c, err := lookup(enc)
	if err != nil {
		return nil, err
	}
	if c.decode == nil {
		return r, nil
	}
	return transform.NewReader(r, c.decode), nil
}

// NewWriter returns a writer that encodes UTF-8 into the named encoding and
// writes the result to w. With "utf-8" w itself is returned.
func NewWriter(w io.Writer, enc string) (io.Writer, error) {
	c, err := lookup(enc)
	if err != nil {
		return nil, err
	}
	if c.encode == nil {
		return w, nil
	}
	return transform.NewWriter(w, c.encode), nil
}

// NewDecodeWriter returns a writer that decodes the named encoding into
// UTF-8 and writes the result to w. Sequences split across Write calls are
// buffered until complete. Close must be called once the input has ended: it
// flushes a trailing incomplete sequence as U+FFFD. Close is idempotent and
// does not close w. With "utf-8" the writes pass through unchanged and
// Close is a no-op.
func NewDecodeWriter(w io.Writer, enc string) (io.WriteCloser, error) {
	c, err := lookup(enc)
	if err != nil {
		return nil, err
	}
	if c.decode == nil {
		return passThroughWriter{w}, nil
	}
	return &decodeWriter{w: transform.NewWriter(w, c.decode)}, nil
}

// codec pairs the transformers of one encoding. A nil transformer marks
// the UTF-8 identity.
type codec struct {
	decode transform.Transformer
	encode transform.Transformer
}

var codecs = map[string]codec{
	UTF8: {},
	// GBK is a strict superset of GB2312, so GB2312 uses the GBK codec.
	GBK:     newCodec(simplifiedchinese.GBK),
	GB2312:  newCodec(simplifiedchinese.GBK),
	GB18030: newCodec(simplifiedchinese.GB18030),
	Big5:    newCodec(traditionalchinese.Big5),
	Latin1:  newCodec(charmap.ISO8859_1),
	ASCII:   {decode: asciiDecoder{}, encode: asciiEncoder{}},
}

func newCodec(e encoding.Encoding) codec {
	return codec{
		decode: e.NewDecoder(),
		encode: questionTransformer{e.NewEncoder()},
	}
}

// lookup resolves a canonical name. Callers holding a user-facing name
// must pass it through Normalize first.
func lookup(enc string) (codec, error) {
	c, ok := codecs[enc]
	if !ok {
		return codec{}, unknownEncoding(enc)
	}
	return c, nil
}

// questionTransformer wraps an encoder so that a character the encoder
// cannot represent (or an invalid UTF-8 byte) becomes '?' instead of
// stopping the conversion. Valid runes are handed to the encoder one at a
// time; the x/text encoders for the supported encodings are stateless
// between runes.
type questionTransformer struct {
	t transform.Transformer
}

func (q questionTransformer) Reset() { q.t.Reset() }

func (q questionTransformer) Transform(dst, src []byte, atEOF bool) (nDst, nSrc int, err error) {
	for nSrc < len(src) {
		if nDst >= len(dst) {
			return nDst, nSrc, transform.ErrShortDst
		}
		r, size := utf8.DecodeRune(src[nSrc:])
		if size == 1 && r == utf8.RuneError {
			if !atEOF && !utf8.FullRune(src[nSrc:]) {
				// The tail may still be the start of a multi-byte sequence.
				return nDst, nSrc, transform.ErrShortSrc
			}
			dst[nDst] = replacement
			nDst++
			nSrc++
			continue
		}
		n, _, terr := q.t.Transform(dst[nDst:], src[nSrc:nSrc+size], atEOF)
		nDst += n
		if terr != nil {
			if errors.Is(terr, transform.ErrShortDst) {
				return nDst, nSrc, terr
			}
			// The encoder cannot represent this rune: emit '?' and skip it.
			if nDst >= len(dst) {
				return nDst, nSrc, transform.ErrShortDst
			}
			dst[nDst] = replacement
			nDst++
		}
		nSrc += size
	}
	return nDst, nSrc, nil
}

// asciiDecoder maps bytes below 0x80 to themselves and any other byte to
// U+FFFD.
type asciiDecoder struct{}

func (asciiDecoder) Reset() {}

func (asciiDecoder) Transform(dst, src []byte, _ bool) (nDst, nSrc int, err error) {
	for _, c := range src {
		if c < utf8.RuneSelf {
			if nDst >= len(dst) {
				return nDst, nSrc, transform.ErrShortDst
			}
			dst[nDst] = c
			nDst++
		} else {
			if len(dst)-nDst < 3 {
				return nDst, nSrc, transform.ErrShortDst
			}
			copy(dst[nDst:], "\uFFFD")
			nDst += 3
		}
		nSrc++
	}
	return nDst, nSrc, nil
}

// asciiEncoder maps ASCII characters to themselves and any other character
// (or invalid UTF-8 byte) to '?'.
type asciiEncoder struct{}

func (asciiEncoder) Reset() {}

func (asciiEncoder) Transform(dst, src []byte, atEOF bool) (nDst, nSrc int, err error) {
	for nSrc < len(src) {
		if nDst >= len(dst) {
			return nDst, nSrc, transform.ErrShortDst
		}
		r, size := utf8.DecodeRune(src[nSrc:])
		if size == 1 && r == utf8.RuneError && !atEOF && !utf8.FullRune(src[nSrc:]) {
			// The tail may still be the start of a multi-byte sequence.
			return nDst, nSrc, transform.ErrShortSrc
		}
		if r < utf8.RuneSelf {
			dst[nDst] = byte(r)
		} else {
			dst[nDst] = replacement
		}
		nDst++
		nSrc += size
	}
	return nDst, nSrc, nil
}

// decodeWriter makes the transform writer's Close idempotent so a trailing
// incomplete sequence is flushed as U+FFFD exactly once.
type decodeWriter struct {
	once sync.Once
	w    io.WriteCloser
}

func (d *decodeWriter) Write(p []byte) (int, error) { return d.w.Write(p) }

func (d *decodeWriter) Close() error {
	var err error
	d.once.Do(func() { err = d.w.Close() })
	return err
}

// passThroughWriter adapts an io.Writer for the UTF-8 identity codec.
type passThroughWriter struct {
	w io.Writer
}

func (p passThroughWriter) Write(b []byte) (int, error) { return p.w.Write(b) }
func (passThroughWriter) Close() error                  { return nil }
