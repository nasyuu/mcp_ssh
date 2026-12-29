package app

import (
	"bytes"
	"io"
)

// boundedBuffer keeps at most limit bytes of stderr for an error message.
type boundedBuffer struct {
	buf bytes.Buffer
}

const directStderrLimit = 4096

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if remaining := directStderrLimit - b.buf.Len(); remaining > 0 {
		if len(p) > remaining {
			_, _ = b.buf.Write(p[:remaining])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string { return b.buf.String() }

// discardWriter drops rsync's stdout while still reporting success.
type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return io.Discard.Write(p) }
