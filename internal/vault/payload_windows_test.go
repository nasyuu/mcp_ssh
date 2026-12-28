//go:build windows

package vault

import (
	"bytes"
	"testing"
)

// The Windows Credential Manager stores an opaque blob, so the payload is
// the secret itself and nothing may be trimmed on the way back: a PEM key
// legitimately ends with a newline. Compile-verified only; not run on
// Windows during this change.
func TestPOC10_PayloadEncodingIsRawBlob(t *testing.T) {
	for _, secret := range []string{"a", sentinel, "line\n", "line\r\n", string([]byte{0, 1, 2, 255})} {
		buf := []byte(secret)
		payload := encodePayload(buf)
		if !bytes.Equal(payload, buf) {
			t.Errorf("payload for %q = %q, want the raw secret", secret, payload)
		}
		Wipe(payload)
		if string(buf) != secret {
			t.Errorf("wiping the payload for %q modified the caller's secret", secret)
		}
		back, err := decodePayload([]byte(secret))
		if err != nil {
			t.Fatalf("decodePayload(%q): %v", secret, err)
		}
		if !bytes.Equal(back, []byte(secret)) {
			t.Errorf("round trip of %q gave %q", secret, back)
		}
	}
}
