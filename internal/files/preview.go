package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"strings"
	"unicode/utf8"

	"mssh/internal/errcode"
)

// DefaultMaxPreviewBytes limits a read preview when the caller does not set
// MaxBytes (Q79/Q96).
const DefaultMaxPreviewBytes int64 = 64 * 1024

// HardMaxPreviewBytes is the absolute ceiling on a single read.
const HardMaxPreviewBytes int64 = 4 * 1024 * 1024

// PreviewOptions selects the view of a file (Q79).
type PreviewOptions struct {
	// Mode is head, tail, lines, bytes or auto (default auto = head).
	Mode string `json:"mode,omitempty"`
	// Lines is the number of lines for head/tail (default 50).
	Lines int `json:"lines,omitempty"`
	// FromLine/ToLine are 1-based inclusive line range bounds for lines mode.
	FromLine int `json:"from_line,omitempty"`
	ToLine   int `json:"to_line,omitempty"`
	// Offset and Length select a byte range for bytes mode.
	Offset int64 `json:"offset,omitempty"`
	Length int64 `json:"length,omitempty"`
	// Context includes N lines before and after a line range (lines mode).
	Context int `json:"context,omitempty"`
	// MaxBytes caps the returned content (default DefaultMaxPreviewBytes).
	MaxBytes int64 `json:"max_bytes,omitempty"`
}

// Preview is a bounded view of a file.
type Preview struct {
	Path       string `json:"path"`
	Content    string `json:"content"`
	Encoding   string `json:"encoding"`
	Newlines   string `json:"newlines"`
	Binary     bool   `json:"binary"`
	TotalLines int    `json:"total_lines"`
	TotalBytes int64  `json:"total_bytes"`
	Truncated  bool   `json:"truncated"`
	StartLine  int    `json:"start_line,omitempty"`
	EndLine    int    `json:"end_line,omitempty"`
	Offset     int64  `json:"offset,omitempty"`
	SHA256     string `json:"sha256"`
	MIMEGuess  string `json:"mime_guess,omitempty"`
	Format     string `json:"format,omitempty"`
}

// ReadFile reads the whole file bounded by max. It returns ErrLimit when the
// file is larger than max.
func ReadFile(ctx context.Context, fsys FS, p string, max int64) ([]byte, error) {
	if max <= 0 {
		max = HardMaxPreviewBytes
	}
	rc, err := fsys.OpenRead(ctx, p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	data, err := ReadAllLimit(rc, max)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// ReadAllLimit reads r into memory, failing with ErrLimit when more than max
// bytes arrive.
func ReadAllLimit(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return data, err
	}
	if int64(len(data)) > max {
		return nil, ErrLimit
	}
	return data, nil
}

// decodeText detects the text encoding and returns UTF-8 content. ok is
// false for binary content.
func decodeText(raw []byte) (text string, encoding string, binary bool) {
	switch {
	case len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF:
		return string(raw[3:]), "utf-8-bom", false
	case len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE:
		return decodeUTF16(raw[2:], false), "utf-16le", false
	case len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF:
		return decodeUTF16(raw[2:], true), "utf-16be", false
	case bytes.IndexByte(raw, 0) >= 0:
		return "", "binary", true
	case utf8.Valid(raw):
		return string(raw), "utf-8", false
	}
	// Validate: if mostly printable latin-1, treat as latin-1.
	bad := 0
	for _, b := range raw {
		if b < 0x09 || (b > 0x0D && b < 0x20) {
			bad++
		}
	}
	if len(raw) > 0 && float64(bad)/float64(len(raw)) > 0.1 {
		return "", "binary", true
	}
	return string(raw), "latin-1", false
}

func decodeUTF16(raw []byte, bigEndian bool) string {
	var sb strings.Builder
	for i := 0; i+1 < len(raw); i += 2 {
		var u uint16
		if bigEndian {
			u = uint16(raw[i])<<8 | uint16(raw[i+1])
		} else {
			u = uint16(raw[i]) | uint16(raw[i+1])<<8
		}
		sb.WriteRune(rune(u))
	}
	return sb.String()
}

func detectNewlines(text string) string {
	switch {
	case strings.Contains(text, "\r\n"):
		return "crlf"
	case strings.Contains(text, "\n"):
		return "lf"
	case strings.Contains(text, "\r"):
		return "cr"
	default:
		return "none"
	}
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func clampMaxBytes(v int64) int64 {
	if v <= 0 {
		return DefaultMaxPreviewBytes
	}
	if v > HardMaxPreviewBytes {
		return HardMaxPreviewBytes
	}
	return v
}

// PreviewFile returns a bounded preview of a file (Q79).
func PreviewFile(ctx context.Context, fsys FS, p string, opt PreviewOptions) (Preview, error) {
	raw, err := ReadFile(ctx, fsys, p, HardMaxPreviewBytes+1)
	if err != nil {
		if err == ErrLimit {
			// File is larger than the hard preview cap: read the head only via
			// streaming and report truncation.
			return previewLarge(ctx, fsys, p, opt)
		}
		return Preview{}, err
	}
	return PreviewBytes(p, raw, opt)
}

// PreviewBytes applies the same decoding and range selection to a bounded response.
func PreviewBytes(p string, raw []byte, opt PreviewOptions) (Preview, error) {
	if int64(len(raw)) > HardMaxPreviewBytes+1 {
		return Preview{}, ErrLimit
	}
	sum := sha256.Sum256(raw)
	pv := Preview{Path: p, TotalBytes: int64(len(raw)), SHA256: hex.EncodeToString(sum[:])}
	text, enc, binary := decodeText(raw)
	pv.Encoding = enc
	if binary {
		pv.Binary = true
		lim := clampMaxBytes(opt.MaxBytes)
		enc64 := base64.StdEncoding.EncodeToString(raw)
		if int64(len(enc64)) > lim {
			enc64 = enc64[:lim]
			pv.Truncated = true
		}
		pv.Content = enc64
		return pv, nil
	}
	pv.Newlines = detectNewlines(text)
	pv.Format = DetectFormat(p)
	lines := splitLines(text)
	pv.TotalLines = len(lines)
	maxBytes := clampMaxBytes(opt.MaxBytes)

	switch strings.ToLower(opt.Mode) {
	case "", "auto", "head":
		n := opt.Lines
		if n <= 0 {
			n = 50
		}
		if n > len(lines) {
			n = len(lines)
		}
		content := strings.Join(lines[:n], "\n")
		if n < len(lines) {
			content += "\n"
		}
		content, pv.Truncated = capBytes(content, maxBytes, n < len(lines))
		pv.Content = content
		pv.StartLine, pv.EndLine = 1, n
	case "tail":
		n := opt.Lines
		if n <= 0 {
			n = 50
		}
		if n > len(lines) {
			n = len(lines)
		}
		start := len(lines) - n
		content := strings.Join(lines[start:], "\n")
		content, pv.Truncated = capBytes(content, maxBytes, start > 0)
		pv.Content = content
		pv.StartLine, pv.EndLine = start+1, len(lines)
	case "lines":
		from := opt.FromLine
		if from <= 0 {
			from = 1
		}
		to := opt.ToLine
		if to <= 0 {
			to = from + 49
		}
		if opt.Context > 0 {
			from -= opt.Context
			to += opt.Context
		}
		if from < 1 {
			from = 1
		}
		if to > len(lines) {
			to = len(lines)
		}
		if from > len(lines) || to < from {
			pv.Content = ""
			pv.StartLine, pv.EndLine = from, from-1
			return pv, nil
		}
		content := strings.Join(lines[from-1:to], "\n")
		content, pv.Truncated = capBytes(content, maxBytes, from > 1 || to < len(lines))
		pv.Content = content
		pv.StartLine, pv.EndLine = from, to
	case "bytes":
		off := opt.Offset
		if off < 0 {
			off = 0
		}
		if off > int64(len(raw)) {
			off = int64(len(raw))
		}
		length := opt.Length
		if length <= 0 || length > int64(len(raw))-off {
			length = int64(len(raw)) - off
		}
		if length > maxBytes {
			length = maxBytes
			pv.Truncated = true
		}
		chunk := raw[off : off+length]
		t, _, bin := decodeText(chunk)
		if bin {
			pv.Binary = true
			pv.Content = base64.StdEncoding.EncodeToString(chunk)
		} else {
			pv.Content = t
		}
		pv.Offset = off
		if off+length < int64(len(raw)) {
			pv.Truncated = true
		}
	default:
		return Preview{}, errcode.New(errcode.CodeInvalidArgument, "unknown preview mode "+opt.Mode)
	}
	return pv, nil
}

func capBytes(s string, max int64, alreadyTruncated bool) (string, bool) {
	if int64(len(s)) <= max {
		return s, alreadyTruncated
	}
	cut := max
	// Avoid cutting a multi-byte rune.
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

func previewLarge(ctx context.Context, fsys FS, p string, opt PreviewOptions) (Preview, error) {
	rc, err := fsys.OpenRead(ctx, p)
	if err != nil {
		return Preview{}, err
	}
	defer func() { _ = rc.Close() }()
	maxBytes := clampMaxBytes(opt.MaxBytes)
	buf := make([]byte, maxBytes)
	read, rerr := io.ReadFull(rc, buf)
	if rerr != nil && rerr != io.ErrUnexpectedEOF && rerr != io.EOF {
		return Preview{}, rerr
	}
	buf = buf[:read]
	sum := sha256.Sum256(buf)
	pv := Preview{Path: p, TotalBytes: -1, SHA256: hex.EncodeToString(sum[:]), Truncated: true, Format: DetectFormat(p)}
	text, enc, binary := decodeText(buf)
	pv.Encoding = enc
	if binary {
		pv.Binary = true
		pv.Content = base64.StdEncoding.EncodeToString(buf)
		return pv, nil
	}
	pv.Newlines = detectNewlines(text)
	lines := splitLines(text)
	pv.TotalLines = -1
	n := opt.Lines
	if n <= 0 {
		n = 50
	}
	switch strings.ToLower(opt.Mode) {
	case "tail":
		if n > len(lines) {
			n = len(lines)
		}
		if len(lines) > n {
			lines = lines[len(lines)-n:]
		}
		pv.Content = strings.Join(lines, "\n")
	default:
		if n < len(lines) {
			lines = lines[:n]
		}
		pv.Content = strings.Join(lines, "\n")
	}
	if int64(len(pv.Content)) > maxBytes {
		pv.Content = pv.Content[:maxBytes]
	}
	pv.StartLine = 1
	pv.EndLine = len(lines)
	return pv, nil
}
