package scp

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestHeaderRoundTripKeepsNamesAndMode(t *testing.T) {
	for _, name := range []string{"plain.txt", "with space.txt", `fi'le"name.txt`, "üñï-文件.txt"} {
		var buf bytes.Buffer
		if err := writeHeader(&buf, 0o640, 11, name); err != nil {
			t.Fatalf("writeHeader(%q): %v", name, err)
		}
		hdr, err := readHeader(bufio.NewReader(&buf))
		if err != nil {
			t.Fatalf("readHeader(%q): %v", name, err)
		}
		if hdr.Name != name || hdr.Mode != 0o640 || hdr.Size != 11 {
			t.Fatalf("round trip %q = %+v", name, hdr)
		}
	}
}

func TestHeaderRejectsUnsafeNames(t *testing.T) {
	for _, name := range []string{"", ".", "..", "../evil", "a/b", "line\nbreak", "nul\x00byte", "cr\rbyte", "tab\tbyte"} {
		var buf bytes.Buffer
		if err := writeHeader(&buf, 0o644, 5, name); err == nil {
			t.Fatalf("writeHeader accepted unsafe name %q", name)
		}
	}
}

func TestReadHeaderRejectsMalformedOrTraversalMessages(t *testing.T) {
	cases := []string{
		"C0644 5 ../evil\n",
		"C0644 5 a/b\n",
		"C0644 5 .\n",
		"C0644 5 ..\n",
		"C0644 5 \n",
		"C0644 -1 x\n",
		"Czzzz 5 x\n",
		"C0644 5 name\x00\n",
		"D0755 0 dir\n",
		"X0644 5 x\n",
	}
	for _, raw := range cases {
		if _, err := readHeader(bufio.NewReader(strings.NewReader(raw))); err == nil {
			t.Fatalf("readHeader accepted %q", raw)
		}
	}
}

func TestReadHeaderAcceptsSpacesInName(t *testing.T) {
	hdr, err := readHeader(bufio.NewReader(strings.NewReader("C0644 12 a b c.txt\n")))
	if err != nil {
		t.Fatal(err)
	}
	if hdr.Name != "a b c.txt" || hdr.Size != 12 {
		t.Fatalf("unexpected header: %+v", hdr)
	}
}

func TestReadHeaderEndOfStream(t *testing.T) {
	_, err := readHeader(bufio.NewReader(bytes.NewReader([]byte{0})))
	if !errors.Is(err, io.EOF) {
		t.Fatalf("zero byte header error = %v, want io.EOF", err)
	}
}

func TestReadHeaderPropagatesRemoteError(t *testing.T) {
	_, err := readHeader(bufio.NewReader(strings.NewReader("\x01scp: no such file\n")))
	if err == nil || !strings.Contains(err.Error(), "scp: no such file") {
		t.Fatalf("remote error = %v", err)
	}
}

func TestAckErrorCarriesMessage(t *testing.T) {
	err := readAck(bufio.NewReader(strings.NewReader("\x01scp: disk full\n")))
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("ack error = %v", err)
	}
	if err := readAck(bufio.NewReader(bytes.NewReader([]byte{0}))); err != nil {
		t.Fatalf("zero ack rejected: %v", err)
	}
	if err := readAck(bufio.NewReader(bytes.NewReader([]byte{'x'}))); err == nil {
		t.Fatalf("unknown ack accepted")
	}
}

func TestValidateNameAllowsQuotesAndUnicode(t *testing.T) {
	for _, name := range []string{"a", "a b", `a'b"c`, "文件.txt", "-dash"} {
		if err := ValidateName(name); err != nil {
			t.Fatalf("ValidateName(%q) = %v", name, err)
		}
	}
}
