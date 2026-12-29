// Package termkeys maps portable key names (the names exchanged on the wire
// and in the MCP tool contract) to the byte sequences a terminal expects.
package termkeys

import (
	"fmt"
	"strings"
)

// Bytes returns the bytes for a key name. The names are case-insensitive.
func Bytes(key string) ([]byte, bool) {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "enter", "return":
		return []byte("\r"), true
	case "tab":
		return []byte("\t"), true
	case "esc", "escape":
		return []byte("\x1b"), true
	case "ctrl-c":
		return []byte("\x03"), true
	case "ctrl-d":
		return []byte("\x04"), true
	case "ctrl-z":
		return []byte("\x1a"), true
	case "up":
		return []byte("\x1b[A"), true
	case "down":
		return []byte("\x1b[B"), true
	case "right":
		return []byte("\x1b[C"), true
	case "left":
		return []byte("\x1b[D"), true
	case "home":
		return []byte("\x1b[H"), true
	case "end":
		return []byte("\x1b[F"), true
	case "pageup":
		return []byte("\x1b[5~"), true
	case "pagedown":
		return []byte("\x1b[6~"), true
	case "backspace":
		return []byte("\x7f"), true
	case "delete":
		return []byte("\x1b[3~"), true
	case "space":
		return []byte(" "), true
	}
	lower := strings.ToLower(strings.TrimSpace(key))
	if strings.HasPrefix(lower, "f") {
		var n int
		if _, err := fmt.Sscanf(lower, "f%d", &n); err == nil && n >= 1 && n <= 12 && lower == fmt.Sprintf("f%d", n) {
			if n <= 4 {
				return []byte("\x1bO" + string(rune('P'+n-1))), true
			}
			codes := [...]int{15, 17, 18, 19, 20, 21, 23, 24}
			return []byte(fmt.Sprintf("\x1b[%d~", codes[n-5])), true
		}
	}
	return nil, false
}
