//go:build !windows

package vault

import (
	"bytes"
	"encoding/base64"
	"testing"
)

// The text-oriented tools on macOS and Linux (`security -w`, secret-tool)
// only carry text, so the payload is base64 and tolerates the newline the
// tools append. Windows stores an opaque blob instead; see
// payload_windows_test.go.
func TestPOC10_PayloadEncodingIsBase64(t *testing.T) {
	for _, secret := range []string{"a", sentinel, "line\n", "line\r\n", string([]byte{0, 1, 2, 255})} {
		payload := encodePayload([]byte(secret))
		if string(payload) == secret {
			t.Errorf("payload for %q must not be the raw secret", secret)
		}
		for _, suffix := range []string{"", "\n", "\r\n"} {
			back, err := decodePayload(append(bytes.Clone(payload), suffix...))
			if err != nil {
				t.Fatalf("decodePayload(%q%s): %v", secret, suffix, err)
			}
			if !bytes.Equal(back, []byte(secret)) {
				t.Errorf("round trip of %q with %q gave %q", secret, suffix, back)
			}
		}
	}
	if _, err := decodePayload([]byte("not base64!")); err == nil {
		t.Error("invalid payload must be rejected")
	}
	if !bytes.HasPrefix(encodePayload([]byte(sentinel)), []byte(base64.StdEncoding.EncodeToString([]byte(sentinel)))) {
		t.Error("payload must be base64")
	}
}
