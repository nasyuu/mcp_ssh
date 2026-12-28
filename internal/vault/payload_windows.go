//go:build windows

package vault

import "strings"

// The Windows Credential Manager stores an opaque blob, so the secret is
// kept as-is.

func encodePayload(secret []byte) string {
	return string(secret)
}

func decodePayload(payload []byte) ([]byte, error) {
	return []byte(strings.TrimRight(string(payload), "\r\n")), nil
}
