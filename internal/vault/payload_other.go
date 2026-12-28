//go:build !windows

package vault

import (
	"encoding/base64"
	"strings"
)

// encodePayload prepares a secret for text-oriented tools (`security -w`,
// secret-tool) so arbitrary bytes survive the round trip.
func encodePayload(secret []byte) string {
	return base64.StdEncoding.EncodeToString(secret)
}

// decodePayload reverses encodePayload and tolerates the trailing newline
// added by the tools.
func decodePayload(payload []byte) ([]byte, error) {
	return base64.StdEncoding.DecodeString(strings.TrimRight(string(payload), "\r\n"))
}
