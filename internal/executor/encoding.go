package executor

import (
	"fmt"
	"strings"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

// lookupEncoding maps the common command encodings to x/text codecs. An
// empty or UTF-8 name means no conversion.
func lookupEncoding(name string) (encoding.Encoding, error) {
	key := strings.ToLower(strings.TrimSpace(name))
	key = strings.ReplaceAll(key, "_", "-")
	switch key {
	case "", "utf-8", "utf8":
		return nil, nil
	case "gbk", "cp936":
		return simplifiedchinese.GBK, nil
	case "gb18030":
		return simplifiedchinese.GB18030, nil
	case "gb2312":
		return simplifiedchinese.GBK, nil
	case "hz-gb-2312", "hzgb2312":
		return simplifiedchinese.HZGB2312, nil
	case "big5", "big-5":
		return traditionalchinese.Big5, nil
	case "shift-jis", "shiftjis", "sjis", "cp932":
		return japanese.ShiftJIS, nil
	case "euc-jp":
		return japanese.EUCJP, nil
	case "iso-2022-jp":
		return japanese.ISO2022JP, nil
	case "euc-kr", "cp949":
		return korean.EUCKR, nil
	case "iso-8859-1", "latin1", "latin-1":
		return charmap.ISO8859_1, nil
	case "windows-1252", "cp1252":
		return charmap.Windows1252, nil
	}
	return nil, fmt.Errorf("unsupported encoding %q", name)
}

// encodeInput converts UTF-8 command text to the target encoding.
func encodeInput(name string, in []byte) ([]byte, error) {
	enc, err := lookupEncoding(name)
	if err != nil || enc == nil || len(in) == 0 {
		return in, err
	}
	out, err := enc.NewEncoder().Bytes(in)
	if err != nil {
		return nil, fmt.Errorf("encode stdin as %s: %w", name, err)
	}
	return out, nil
}

// decodeOutput converts target-encoded output to UTF-8.
func decodeOutput(name string, in []byte) ([]byte, error) {
	enc, err := lookupEncoding(name)
	if err != nil || enc == nil || len(in) == 0 {
		return in, err
	}
	out, err := enc.NewDecoder().Bytes(in)
	if err != nil {
		return nil, fmt.Errorf("decode output as %s: %w", name, err)
	}
	return out, nil
}
