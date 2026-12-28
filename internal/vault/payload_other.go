//go:build !windows

package vault

import (
	"bytes"
	"encoding/base64"
)

// encodePayload prepares a secret for text-oriented tools (`security -w`,
// secret-tool) so arbitrary bytes survive the round trip. The result is a
// fresh buffer: the caller wipes it after use and the caller's secret
// buffer is left alone.
func encodePayload(secret []byte) []byte {
	dst := make([]byte, base64.StdEncoding.EncodedLen(len(secret)))
	base64.StdEncoding.Encode(dst, secret)
	return dst
}

// decodePayload reverses encodePayload and tolerates the trailing newline
// added by the tools. It works on the payload buffer directly so no second
// copy of the payload has to be wiped.
func decodePayload(payload []byte) ([]byte, error) {
	src := bytes.TrimRight(payload, "\r\n")
	dst := make([]byte, base64.StdEncoding.DecodedLen(len(src)))
	n, err := base64.StdEncoding.Decode(dst, src)
	if err != nil {
		Wipe(dst)
		return nil, err
	}
	return dst[:n], nil
}
