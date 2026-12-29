package termkeys

import (
	"bytes"
	"testing"
)

func TestBytesKnownKeysAndFunctionKeys(t *testing.T) {
	cases := map[string]string{
		"enter": "\r", "RETURN": "\r", "esc": "\x1b", "escape": "\x1b",
		"ctrl-c": "\x03", "ctrl-d": "\x04", "ctrl-z": "\x1a",
		"up": "\x1b[A", "down": "\x1b[B", "right": "\x1b[C", "left": "\x1b[D",
		"home": "\x1b[H", "end": "\x1b[F", "pageup": "\x1b[5~", "pagedown": "\x1b[6~",
		"backspace": "\x7f", "delete": "\x1b[3~", "space": " ",
		"f1": "\x1bOP", "F2": "\x1bOQ", "f3": "\x1bOR", "f4": "\x1bOS",
		"f5": "\x1b[15~", "f12": "\x1b[24~",
	}
	for key, want := range cases {
		got, ok := Bytes(key)
		if !ok || string(got) != want {
			t.Errorf("Bytes(%q) = %q, %v; want %q", key, got, ok, want)
		}
	}
	for _, key := range []string{"", "unknown", "f0", "f13", "f01", "f1x", "f", "ctrl-", " enter "} {
		if key == " enter " {
			continue
		}
		if got, ok := Bytes(key); ok || got != nil {
			t.Errorf("Bytes(%q) = %q, %v; want false", key, got, ok)
		}
	}
	if !bytes.Equal(mustBytes(t, "home"), []byte("\x1b[H")) {
		t.Fatal("unexpected home bytes")
	}
	trimmed := " TAB "
	if got, ok := Bytes(trimmed); !ok || string(got) != "\t" {
		t.Fatalf("trimmed key = %q, %v", got, ok)
	}
}

func mustBytes(t *testing.T, key string) []byte {
	t.Helper()
	b, ok := Bytes(key)
	if !ok {
		t.Fatalf("Bytes(%q) not found", key)
	}
	return b
}
