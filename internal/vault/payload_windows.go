//go:build windows

package vault

import "bytes"

// The Windows Credential Manager stores an opaque blob, so the secret is
// kept as-is: unlike the text tools on other platforms the blob carries
// arbitrary bytes (and a secret may legitimately end in a newline, for
// example a PEM key), so nothing is trimmed on the way back.

// encodePayload returns a copy of the secret for the credential blob. The
// caller wipes the copy after use; the caller's secret buffer is left
// alone.
func encodePayload(secret []byte) []byte {
	return bytes.Clone(secret)
}

// decodePayload reverses encodePayload: the blob is the secret.
func decodePayload(payload []byte) ([]byte, error) {
	return payload, nil
}
