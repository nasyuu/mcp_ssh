package output

// StripANSI removes ANSI terminal escape sequences from b and returns the
// remaining bytes as a fresh slice; b itself is not modified. It recognises
// CSI sequences (ESC [ … final byte), string sequences (OSC, DCS, SOS, PM
// and APC, terminated by BEL or ST), n-byte escapes and two-character
// escapes, which covers the sequences produced by common shells, editors
// and command-line tools. Anything else, including C0 control bytes such as
// CR, LF, TAB and BEL, is kept so the output stays byte-faithful for
// non-escape content.
//
// An escape sequence that is cut off at the end of b is dropped entirely,
// which makes the function safe to apply to arbitrary slices of a stream.
func StripANSI(b []byte) []byte {
	out := make([]byte, 0, len(b))
	i := 0
	for i < len(b) {
		c := b[i]
		if c != esc {
			out = append(out, c)
			i++
			continue
		}
		i++
		if i >= len(b) {
			break
		}
		switch c2 := b[i]; {
		case c2 == '[':
			i = skipCSI(b, i+1)
		case c2 == ']' || c2 == 'P' || c2 == 'X' || c2 == '^' || c2 == '_':
			i = skipString(b, i+1)
		case c2 >= 0x20 && c2 <= 0x2f:
			for i < len(b) && b[i] >= 0x20 && b[i] <= 0x2f {
				i++
			}
			if i < len(b) && b[i] >= 0x30 && b[i] <= 0x7e {
				i++
			}
		case c2 >= 0x30 && c2 <= 0x7e:
			i++
		default:
			// ESC followed by another control byte (for example a second
			// ESC): only the first byte is dropped and the next one starts
			// a new sequence.
		}
	}
	return out
}

// esc is the ANSI escape byte.
const esc = 0x1b

// skipCSI consumes parameter bytes (0x30-0x3F), intermediate bytes
// (0x20-0x2F) and the final byte (0x40-0x7E) of a CSI sequence starting at
// i, returning the index just after it.
func skipCSI(b []byte, i int) int {
	for i < len(b) && b[i] >= 0x30 && b[i] <= 0x3f {
		i++
	}
	for i < len(b) && b[i] >= 0x20 && b[i] <= 0x2f {
		i++
	}
	if i < len(b) && b[i] >= 0x40 && b[i] <= 0x7e {
		i++
	}
	return i
}

// skipString consumes a string sequence body starting at i. The sequence
// ends at BEL, at the ST terminator (ESC \) or at an ESC that begins another
// sequence; that ESC is left for the caller.
func skipString(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case 0x07:
			return i + 1
		case esc:
			if i+1 < len(b) && b[i+1] == '\\' {
				return i + 2
			}
			return i
		}
		i++
	}
	return i
}
