package termx_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"mssh/internal/sshtest"
	"mssh/internal/termx"
)

// TestQuoteChunksKeepsEveryByteAndLineLength verifies the chunking that keeps
// PTY input lines under the canonical-mode limit: re-joining the quoted
// chunks must reproduce the command exactly, and no physical line may
// exceed the limit once quotes and the continuation are added.
func TestQuoteChunksKeepsEveryByteAndLineLength(t *testing.T) {
	cases := []string{
		"",
		"echo ok",
		"echo it'\"'\"'s",            // single quotes
		"echo \"double ' and \\\"\n", // newline and backslash
		strings.Repeat("x", 5000),
		"printf '%s\\n' " + strings.Repeat("'a' ", 900),
		strings.Repeat("line\n", 400) + strings.Repeat("z", 3000),
		"echo '" + strings.Repeat("q", 700) + "' middle '" + strings.Repeat("r", 700) + "'",
	}
	const max = 512
	for _, cmd := range cases {
		chunks := termx.QuoteChunks(cmd, max)
		var rebuilt strings.Builder
		for i, c := range chunks {
			if len(c) > max {
				t.Fatalf("chunk %d has %d bytes (limit %d)", i, len(c), max)
			}
			for _, line := range strings.Split(c, "\n") {
				if len(line)+3 > 1024 {
					t.Fatalf("physical line of %d bytes exceeds the smallest tty limit", len(line)+3)
				}
			}
			rebuilt.WriteString(strings.ReplaceAll(c, `'\''`, "'"))
		}
		if rebuilt.String() != cmd {
			t.Fatalf("chunks lost data: got %q want %q", rebuilt.String(), cmd)
		}
	}
}

func TestRunLongLinesAndQuotesSurviveCanonicalMode(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	ctx := context.Background()
	sh, _ := openShell(t, env, srv, "ops", "ops-pass", 24, 80)
	defer func() { _ = sh.Close() }()

	long := strings.Repeat("0123456789", 600) // 6000 bytes on one line
	res, err := sh.Run(ctx, "s="+long+"; printf '%s\\n' \"$s\" | wc -c | tr -d ' '", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("long line: %+v %v\nRECENT:\n%s", res, err, sh.Recent())
	}
	if got := strings.TrimSpace(res.Output); got != "6001" {
		t.Fatalf("long line corrupted: wc=%q", got)
	}

	quoted := "it's a \"quoted\" 'string' with \\ backslash"
	res, err = sh.Run(ctx, `printf '%s\n' "it's a \"quoted\" 'string' with \\ backslash"`, termx.RunOptions{Timeout: 5 * time.Second})
	if err != nil || strings.TrimSpace(res.Output) != quoted {
		t.Fatalf("quoted text: %+v %v", res, err)
	}

	// A multi-line script with long lines, delivered as one command.
	script := "x=" + strings.Repeat("ab", 800) + "\n" +
		"y=" + strings.Repeat("cd", 800) + "\n" +
		"printf '%s %s %d\\n' \"${#x}\" \"${#y}\" $((1+2))"
	res, err = sh.Run(ctx, script, termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil || strings.TrimSpace(res.Output) != "1600 1600 3" {
		t.Fatalf("multi-line long script: %+v %v", res, err)
	}
}

func TestRunConcurrentReturnsBusy(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh, _ := openShell(t, env, srv, "ops", "ops-pass", 24, 80)
	defer func() { _ = sh.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		res, err := sh.Run(ctx, "sleep 30", termx.RunOptions{InterruptGrace: 500 * time.Millisecond})
		if !res.Cancelled || res.ExitCode == nil || *res.ExitCode != 130 {
			t.Errorf("cancelled run: %+v %v", res, err)
		}
	}()
	// Wait until the first Run owns the shell (its input has been echoed).
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(string(sh.Recent()), "sleep 30") {
		if time.Now().After(deadline) {
			t.Fatal("first Run never started")
		}
		time.Sleep(10 * time.Millisecond)
	}
	_, err := sh.Run(context.Background(), "echo second", termx.RunOptions{Timeout: time.Second})
	if !errors.Is(err, termx.ErrBusy) {
		t.Fatalf("concurrent Run: err=%v, want ErrBusy", err)
	}
	if strings.Contains(string(sh.Recent()), "echo second") {
		t.Fatal("busy Run wrote its command to the terminal")
	}
	cancel()
	<-done
	res, err := sh.Run(context.Background(), "echo third", termx.RunOptions{Timeout: 5 * time.Second})
	if err != nil || strings.TrimSpace(res.Output) != "third" {
		t.Fatalf("shell unusable after cancelled run: %+v %v", res, err)
	}
}

func TestWaitForZeroTimeoutMeansNoLimit(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh, _ := openShell(t, env, srv, "ops", "ops-pass", 24, 80)
	defer func() { _ = sh.Close() }()
	if err := sh.Send([]byte("(sleep 1; echo late-marker) &\n")); err != nil {
		t.Fatal(err)
	}
	if err := sh.WaitFor(context.Background(), []byte("late-marker"), 0); err != nil {
		t.Fatalf("WaitFor with no limit: %v", err)
	}
}

func TestRunOutputCapAndRawOutput(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh, _ := openShell(t, env, srv, "ops", "ops-pass", 24, 80)
	defer func() { _ = sh.Close() }()
	ctx := context.Background()

	res, err := sh.Run(ctx, "printf '%s\\n' "+strings.Repeat("abcdef", 200), termx.RunOptions{Timeout: 5 * time.Second, MaxOutputBytes: 200})
	if err != nil || !res.Truncated {
		t.Fatalf("truncation not reported: %+v %v", res, err)
	}
	if len(res.Output) > 250 {
		t.Fatalf("output exceeds cap: %d bytes", len(res.Output))
	}

	plain, err := sh.Run(ctx, "printf '\\033[31mred\\033[0m\\n'", termx.RunOptions{Timeout: 5 * time.Second})
	if err != nil || strings.TrimSpace(plain.Output) != "red" || strings.Contains(plain.Output, "\x1b") {
		t.Fatalf("ANSI not stripped: %+v %v", plain, err)
	}
	raw, err := sh.Run(ctx, "printf '\\033[31mred\\033[0m\\n'", termx.RunOptions{Timeout: 5 * time.Second, RawOutput: true})
	if err != nil || !strings.Contains(raw.Output, "\x1b[31m") || !strings.Contains(raw.Output, "\r\n") {
		t.Fatalf("raw output lost escapes: %+v %v", raw, err)
	}
}

func TestRunUninterruptibleCommandIsUnknown(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh, _ := openShell(t, env, srv, "ops", "ops-pass", 24, 80)
	defer func() { _ = sh.Close() }()

	res, err := sh.Run(context.Background(), "trap '' INT; sleep 30", termx.RunOptions{Timeout: 500 * time.Millisecond, InterruptGrace: 400 * time.Millisecond})
	if !res.TimedOut || !res.Unknown || res.ExitCode != nil {
		t.Fatalf("uninterruptible command: %+v (want timed out + unknown, no exit code)", res)
	}
	if !errors.Is(err, termx.ErrNoCompletion) {
		t.Fatalf("err = %v, want ErrNoCompletion", err)
	}
	// The running command still holds the shell: a later Run reports busy
	// behaviour until the shell is usable again; the login shell itself is
	// still alive.
	select {
	case <-sh.Done():
		t.Fatal("login shell exited during recovery")
	default:
	}
}
