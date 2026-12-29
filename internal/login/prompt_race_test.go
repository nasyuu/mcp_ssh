package login

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/cred"
	"mssh/internal/host"
	"mssh/internal/termx"
)

// delayedPromptShell reproduces the race where a su password prompt and the
// following shell prompt arrive well after the command echo, with only a bare
// newline in between. The login flow must wait for the prompts instead of
// treating the echo as a completed login.
type delayedPromptShell struct {
	mu     sync.Mutex
	recent []byte
	sent   []string
	done   chan struct{}
}

func newDelayedPromptShell() *delayedPromptShell {
	return &delayedPromptShell{done: make(chan struct{})}
}

func (s *delayedPromptShell) Run(context.Context, string, termx.RunOptions) (termx.RunResult, error) {
	return termx.RunResult{Output: "ops\n"}, nil
}

func (s *delayedPromptShell) appendRecent(text string) {
	s.mu.Lock()
	s.recent = append(s.recent, text...)
	s.mu.Unlock()
}

func (s *delayedPromptShell) Send(b []byte) error {
	text := string(b)
	s.mu.Lock()
	s.sent = append(s.sent, text)
	if strings.TrimSpace(text) != "pw" {
		// A command is echoed; a secret sent after stty -echo is not.
		s.recent = append(s.recent, b...)
	}
	s.mu.Unlock()
	switch {
	case strings.Contains(text, "su - appuser"):
		go func() {
			time.Sleep(2 * promptQuiet)
			s.appendRecent("Password: ")
		}()
	case strings.TrimSpace(text) == "pw":
		// Like the fixture's su, a newline is echoed as soon as the password
		// is read, but authentication and the new shell may still be delayed.
		s.appendRecent("\n")
		go func() {
			time.Sleep(2 * promptQuiet)
			s.appendRecent("[appuser@node-a]$ ")
		}()
	}
	return nil
}

func (s *delayedPromptShell) Recent() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.recent...)
}

func (s *delayedPromptShell) Done() <-chan struct{} { return s.done }

func (s *delayedPromptShell) sentText() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.sent, "")
}

type fixedSecret string

func (f fixedSecret) Resolve(context.Context, host.Target, cred.Request) ([]byte, error) {
	return []byte(f), nil
}

func TestLoginPromptsWaitForDelayedCredentialAndShell(t *testing.T) {
	ctx := context.Background()
	sh := newDelayedPromptShell()
	if err := sh.Send([]byte("su - appuser\n")); err != nil {
		t.Fatal(err)
	}
	r := newRunner(ctx, sh, Options{Secrets: fixedSecret("pw")})
	start := time.Now()
	if err := r.loginPrompts(0, "su", host.Target{Name: "node-a", Params: host.Params{User: "appuser"}}, "appuser-pw", 0, 10*time.Second); err != nil {
		t.Fatalf("loginPrompts: %v", err)
	}
	if !strings.Contains(sh.sentText(), "su - appuser") || !strings.Contains(sh.sentText(), "pw\n") {
		t.Fatalf("sent input = %q; want the su command and the password", sh.sentText())
	}
	if recent := string(sh.Recent()); !strings.Contains(recent, "[appuser@node-a]$ ") {
		t.Fatalf("loginPrompts returned before the new shell prompt appeared; recent = %q", recent)
	}
	if took := time.Since(start); took < 3*promptQuiet {
		t.Fatalf("loginPrompts returned after %s; want it to wait for the delayed prompts", took)
	}
}
