// Package scp implements the legacy SCP data channel (Q85, Q87) over SSH exec
// sessions. It carries file data only; metadata operations stay on the
// resolved filesystem so policy roots and session guards are unchanged.
package scp

import (
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"strings"

	"mssh/internal/files"
)

// maxHeaderBytes bounds one protocol control line so a hostile remote cannot
// grow memory without limit.
const maxHeaderBytes = 4096

// Header is one C message of the SCP protocol.
type Header struct {
	Mode fs.FileMode
	Size int64
	Name string
}

// ValidateName rejects a file name from or for the protocol unless it is a
// single safe path element: no slash, no traversal, no control characters
// (including the newline that would otherwise break out of the C line).
func ValidateName(name string) error {
	if name == "" || name == "." || name == ".." {
		return fmt.Errorf("%w: unsafe scp file name %q", files.ErrValidation, name)
	}
	if strings.ContainsRune(name, '/') {
		return fmt.Errorf("%w: unsafe scp file name %q", files.ErrValidation, name)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%w: unsafe scp file name %q", files.ErrValidation, name)
		}
	}
	return nil
}

// writeHeader emits a C message. The file name is quoted by the protocol
// itself: everything after the second space up to the newline is the name,
// so spaces, quotes and UTF-8 pass through unchanged.
func writeHeader(w io.Writer, mode fs.FileMode, size int64, name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	if size < 0 {
		return fmt.Errorf("%w: invalid scp size %d", files.ErrValidation, size)
	}
	_, err := fmt.Fprintf(w, "C%04o %d %s\n", uint32(mode.Perm()), size, name)
	return err
}

func readLine(r *bufio.Reader) (string, error) {
	var buf []byte
	for {
		b, err := r.ReadByte()
		if err != nil {
			return "", err
		}
		if b == '\n' {
			return string(buf), nil
		}
		if len(buf) >= maxHeaderBytes {
			return "", fmt.Errorf("scp: protocol line exceeds %d bytes", maxHeaderBytes)
		}
		buf = append(buf, b)
	}
}

// readHeader reads one C message. A zero byte is the end of the file list and
// is reported as io.EOF; error messages (T/D/unknown) are rejected.
func readHeader(r *bufio.Reader) (Header, error) {
	b, err := r.ReadByte()
	if err != nil {
		return Header{}, err
	}
	switch b {
	case 0:
		return Header{}, io.EOF
	case 1, 2:
		msg, lerr := readLine(r)
		if lerr != nil {
			return Header{}, fmt.Errorf("scp: remote error without a message")
		}
		return Header{}, fmt.Errorf("scp: remote error: %s", msg)
	case 'C':
	default:
		return Header{}, fmt.Errorf("scp: unexpected protocol message %q", string(b))
	}
	line, err := readLine(r)
	if err != nil {
		return Header{}, fmt.Errorf("scp: truncated file header: %w", err)
	}
	modeStr, rest, ok := strings.Cut(line, " ")
	if !ok {
		return Header{}, fmt.Errorf("scp: malformed file header %q", line)
	}
	sizeStr, name, ok := strings.Cut(rest, " ")
	if !ok {
		return Header{}, fmt.Errorf("scp: malformed file header %q", line)
	}
	mode, err := strconv.ParseUint(modeStr, 8, 32)
	if err != nil || mode > 0o7777 {
		return Header{}, fmt.Errorf("scp: invalid mode %q in file header", modeStr)
	}
	size, err := strconv.ParseInt(sizeStr, 10, 64)
	if err != nil || size < 0 {
		return Header{}, fmt.Errorf("scp: invalid size %q in file header", sizeStr)
	}
	if err := ValidateName(name); err != nil {
		return Header{}, err
	}
	return Header{Mode: fs.FileMode(mode), Size: size, Name: name}, nil
}

// readAck waits for a zero acknowledgement from the peer; an error byte is
// followed by a human-readable message line.
func readAck(r *bufio.Reader) error {
	b, err := r.ReadByte()
	if err != nil {
		return err
	}
	switch b {
	case 0:
		return nil
	case 1, 2:
		msg, lerr := readLine(r)
		if lerr != nil {
			return fmt.Errorf("scp: remote error without a message")
		}
		return fmt.Errorf("scp: remote error: %s", msg)
	default:
		return fmt.Errorf("scp: unexpected acknowledgement %q", string(b))
	}
}

// writeAck sends the zero acknowledgement byte.
func writeAck(w io.Writer) error {
	_, err := w.Write([]byte{0})
	return err
}
