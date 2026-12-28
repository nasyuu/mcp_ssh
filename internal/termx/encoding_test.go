package termx_test

import (
	"context"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"mssh/internal/encoding"
	"mssh/internal/sshtest"
	"mssh/internal/sshx"
	"mssh/internal/termx"
)

func dialOps(t *testing.T, env *sshtest.Env, s *sshtest.Server) *sshx.Conn {
	t.Helper()
	conn, err := sshx.Dial(context.Background(), sshx.Options{
		Target:  sshx.Target{Host: "127.0.0.1", Port: portOf(t, s.Addr()), User: "ops", Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "pw"}}},
		Secrets: sshx.MapSecrets{"pw": "ops-pass"}, KnownHostsFile: env.KnownHostsFile(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// openEncodedShell opens a shell configured with enc ("" selects the default
// UTF-8 behaviour).
func openEncodedShell(t *testing.T, env *sshtest.Env, s *sshtest.Server, enc string) *termx.Shell {
	t.Helper()
	sh, err := termx.Open(context.Background(), termx.Options{Conn: dialOps(t, env, s), Rows: 24, Cols: 80, Encoding: enc})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sh.Close() })
	return sh
}

// waitRecentAfter waits until the regular expression pattern matches
// Recent() beyond offset from and returns the offset just past the match,
// so the next search starts after it.
func waitRecentAfter(t *testing.T, sh *termx.Shell, from int, pattern string) int {
	t.Helper()
	re := regexp.MustCompile(pattern)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		recent := sh.Recent()
		if loc := re.FindIndex(recent[from:]); loc != nil {
			return from + loc[1]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("output %q not seen after offset %d; recent output:\n%s", pattern, from, sh.Recent())
	return 0
}

// odBytes normalises the output of `od -An -tx1` (bytes separated by runs of
// spaces) into one byte per space, so the byte list can be compared on any
// platform.
func odBytes(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// hexSpaced renders b as lower-case hex bytes separated by single spaces,
// the same shape odBytes produces.
func hexSpaced(b []byte) string {
	full := hex.EncodeToString(b)
	var sb strings.Builder
	for i := 0; i < len(full); i += 2 {
		if i > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteString(full[i : i+2])
	}
	return sb.String()
}

func TestOpenNormalisesEncoding(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	for _, c := range []struct{ opt, want string }{{"", "utf-8"}, {"GBK", "gbk"}, {"GB2312", "gb2312"}, {"Big5", "big5"}, {"ISO-8859-1", "latin-1"}, {"Ascii", "ascii"}} {
		sh := openEncodedShell(t, env, s, c.opt)
		if got := sh.Encoding(); got != c.want {
			t.Errorf("Open(Encoding: %q).Encoding() = %q; want %q", c.opt, got, c.want)
		}
	}
}

func TestOpenRejectsUnknownEncoding(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	_, err := termx.Open(context.Background(), termx.Options{Conn: dialOps(t, env, s), Encoding: "utf-16"})
	if !errors.Is(err, encoding.ErrUnknownEncoding) {
		t.Fatalf("Open with unknown encoding: got %v, want ErrUnknownEncoding", err)
	}
}

// TestQuoteChunksPreservesNonASCIIBytes: the chunker works on bytes. A
// byte at or above 0x80 must pass through unchanged (string(byte) would
// widen it into a two-byte UTF-8 sequence), a chunk may split a multi-byte
// character, and the chunks must reassemble into the original command.
func TestQuoteChunksPreservesNonASCIIBytes(t *testing.T) {
	cmds := []string{
		"echo 中文",
		"echo '中文' \"😀\"",
		"a'b\r\nc",
		"printf 'caf\\351'",
		strings.Repeat("中文", 100) + "'" + strings.Repeat("é", 50),
	}
	for _, cmd := range cmds {
		for _, max := range []int{4, 10, 400} {
			var got strings.Builder
			for _, chunk := range termx.QuoteChunks(cmd, max) {
				if len(chunk) > max {
					t.Errorf("QuoteChunks(%q, %d): chunk of %d bytes exceeds the limit", cmd, max, len(chunk))
				}
				// In the shell, '…'\''…' yields the chunk text with each
				// '\'' being a single quote.
				got.WriteString(strings.ReplaceAll(chunk, `'\''`, "'"))
			}
			if got.String() != cmd {
				t.Errorf("QuoteChunks(%q, %d) reassembles to %q", cmd, max, got.String())
			}
		}
	}
}

// TestRunDecodesTargetOutput: bytes the target prints in its own encoding
// reach RunResult.Output as UTF-8; invalid bytes become U+FFFD rather than
// disappearing. The fixture shell is UTF-8, so the target bytes are produced
// with printf octal escapes.
func TestRunDecodesTargetOutput(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	cases := []struct{ enc, cmd, want string }{
		{"gbk", `printf '\326\320\316\304\n'`, "中文\n"},
		{"gb2312", `printf '\326\320\316\304\n'`, "中文\n"},
		{"gb18030", `printf '\326\320\316\304\224\071\374\066\n'`, "中文😀\n"}, // 4-byte GB18030 sequence
		{"big5", `printf '\244\244\244\345\n'`, "中文\n"},
		{"latin-1", `printf 'caf\351\n'`, "café\n"},
		{"ascii", `printf 'caf\351\n'`, "caf\uFFFD\n"},
		{"gbk", `printf '\377A\n'`, "\uFFFDA\n"}, // 0xFF is never a valid GBK byte
	}
	for _, c := range cases {
		sh := openEncodedShell(t, env, s, c.enc)
		res, err := sh.Run(context.Background(), c.cmd, termx.RunOptions{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatalf("%s: %v", c.enc, err)
		}
		if res.Output != c.want || res.ExitCode == nil || *res.ExitCode != 0 {
			t.Errorf("%s: Run(%q) = code %v, %q; want code 0, %q", c.enc, c.cmd, res.ExitCode, res.Output, c.want)
		}
	}
	// Without an encoding the same bytes are delivered untouched: the
	// decoding above is the Encoding option at work.
	sh := openEncodedShell(t, env, s, "")
	res, err := sh.Run(context.Background(), `printf '\326\320\316\304\n'`, termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Output, "\xd6\xd0\xce\xc4") || strings.Contains(res.Output, "中文") {
		t.Errorf("utf-8 shell must pass the bytes through raw, got %q", res.Output)
	}
}

// TestRunEncodesCommandToTargetEncoding: the wrapper text Run sends is
// encoded with the target encoding. The fixture shell reports the exact
// bytes it received with od, so a GBK-configured shell must hand the shell
// d6 d0 ce c4 for 中文 where a UTF-8 shell hands it e4 b8 ad e6 96 87. The
// command's own output is decoded back, so a GBK echo round-trips.
func TestRunEncodesCommandToTargetEncoding(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	ctx := context.Background()
	gbk := openEncodedShell(t, env, s, "gbk")
	res, err := gbk.Run(ctx, "printf '%s' '中文' | od -An -tx1", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if got := odBytes(res.Output); !strings.Contains(got, "d6 d0 ce c4") {
		t.Errorf("gbk shell received %q; want the GBK bytes d6 d0 ce c4", got)
	}
	res, err = gbk.Run(ctx, "echo 中文", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if res.Output != "中文\n" {
		t.Errorf("gbk echo round trip: got %q", res.Output)
	}
	// A command long enough to be split into several quoted chunks with
	// continuation lines survives chunking and pacing under GBK. The chunk
	// boundary falls inside a character, so the bytes the shell reassembles
	// are checked one by one (od -v prints every line, no "*" runs).
	long := strings.Repeat("中文", 150)
	wantGbk, err := encoding.Encode(long, "gbk")
	if err != nil {
		t.Fatal(err)
	}
	res, err = gbk.Run(ctx, "echo "+long, termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if res.Output != long+"\n" {
		t.Errorf("gbk long command: got %d bytes %q, want %d bytes", len(res.Output), res.Output[:min(len(res.Output), 60)], len(long)+1)
	}
	res, err = gbk.Run(ctx, "printf '%s' '"+long+"' | od -An -v -tx1", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := odBytes(res.Output), hexSpaced(wantGbk); got != want {
		t.Errorf("gbk long command bytes: got %d bytes, want %d bytes", len(strings.Fields(got)), len(strings.Fields(want)))
	}
	// Unmappable characters reach the target as '?' (one per character).
	res, err = gbk.Run(ctx, "printf '%s' 'a😀b' | od -An -tx1", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if got := odBytes(res.Output); !strings.Contains(got, "61 3f 62") {
		t.Errorf("gbk unmappable: got %q; want 61 3f 62", got)
	}

	utf := openEncodedShell(t, env, s, "")
	res, err = utf.Run(ctx, "printf '%s' '中文' | od -An -tx1", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if got := odBytes(res.Output); !strings.Contains(got, "e4 b8 ad e6 96 87") {
		t.Errorf("utf-8 shell received %q; want e4 b8 ad e6 96 87", got)
	}
}

// TestSendTextEncodesAndSendIsRaw: SendText converts UTF-8 text to the
// target encoding before writing it to stdin, while Send writes its bytes
// untouched.
func TestSendTextEncodesAndSendIsRaw(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh := openEncodedShell(t, env, s, "gbk")
	const line = "printf '%s' '中文' | od -An -tx1\n"
	from := len(sh.Recent())
	if err := sh.SendText(line); err != nil {
		t.Fatal(err)
	}
	from = waitRecentAfter(t, sh, from, `d6\s+d0\s+ce\s+c4`)
	if err := sh.Send([]byte(line)); err != nil {
		t.Fatal(err)
	}
	waitRecentAfter(t, sh, from, `e4\s+b8\s+ad\s+e6\s+96\s+87`)
	// Both report the closed shell the same way.
	if err := sh.Close(); err != nil {
		t.Fatal(err)
	}
	if err := sh.SendText("x\n"); !errors.Is(err, termx.ErrClosed) {
		t.Errorf("SendText after Close: got %v", err)
	}
	if err := sh.Send([]byte("x\n")); !errors.Is(err, termx.ErrClosed) {
		t.Errorf("Send after Close: got %v", err)
	}
}

// TestCloseStopsReaderWithEncoding mirrors TestCloseStopsReader for a shell
// whose stdout passes through the decoder: closing still ends the reader
// promptly.
func TestCloseStopsReaderWithEncoding(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh := openEncodedShell(t, env, s, "gbk")
	if _, err := sh.Run(context.Background(), "echo x", termx.RunOptions{Timeout: 5 * time.Second}); err != nil {
		t.Fatal(err)
	}
	if err := sh.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sh.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("shell reader goroutine still running after Close")
	}
}
