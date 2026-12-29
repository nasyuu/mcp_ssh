package login

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"mssh/internal/config"
	"mssh/internal/host"
	"mssh/internal/termx"
)

// fakeShell answers Run from a script and records everything sent to it. It
// covers the paths the ssh fixture cannot produce (an identity the host does
// not report, probes that fail) without a real shell.
type fakeShell struct {
	outputs  map[string]string   // command -> stdout
	sequence map[string][]string // command -> answers for successive calls (before outputs)
	codes    map[string]int      // command -> exit status (default 0)
	ran      []string            // commands executed through Run
	opts     []termx.RunOptions  // options passed to Run, parallel to ran
	sent     []byte
	recent   []byte
	done     chan struct{}
}

func newFakeShell() *fakeShell {
	return &fakeShell{
		outputs:  map[string]string{"whoami": "ops", "hostname": "node-a", "pwd": "/home/ops"},
		sequence: map[string][]string{},
		codes:    map[string]int{},
		done:     make(chan struct{}),
	}
}

func (f *fakeShell) Run(_ context.Context, cmd string, opt termx.RunOptions) (termx.RunResult, error) {
	code := f.codes[cmd]
	out := f.outputs[cmd]
	if queue := f.sequence[cmd]; len(queue) > 0 {
		out, f.sequence[cmd] = queue[0], queue[1:]
	}
	f.ran = append(f.ran, cmd)
	f.opts = append(f.opts, opt)
	f.recent = append(f.recent, cmd+"\n"+out+"\n"...)
	return termx.RunResult{Output: out, ExitCode: &code}, nil
}

func (f *fakeShell) Send(b []byte) error {
	f.sent = append(f.sent, b...)
	f.recent = append(f.recent, b...)
	return nil
}

func (f *fakeShell) Recent() []byte { return append([]byte(nil), f.recent...) }

func (f *fakeShell) Done() <-chan struct{} { return f.done }

func TestPromptPatterns(t *testing.T) {
	for _, prompt := range []string{"Password: ", "ops@node-b's password: ", "[sudo] password for ops: "} {
		if !passwordPrompt.MatchString(prompt) {
			t.Errorf("passwordPrompt does not match %q", prompt)
		}
	}
	for _, text := range []string{"Verification code: ", "su: Sorry", "Last login: "} {
		if passwordPrompt.MatchString(text) {
			t.Errorf("passwordPrompt unexpectedly matches %q", text)
		}
	}
	if !mfaPrompt.MatchString("Verification code: ") {
		t.Error("mfaPrompt does not match the verification code prompt")
	}
}

func TestVerifyUnknownIdentity(t *testing.T) {
	ctx := context.Background()
	sh := newFakeShell()
	sh.outputs["whoami"] = ""

	layer, err := verifyLayer(ctx, sh, "ops", "node-a")
	if err != nil {
		t.Fatalf("Verify with an empty whoami: %v; want the identity reported as unknown, not a failure", err)
	}
	if layer.IdentityKnown || layer.User != "" || layer.Host != "" {
		t.Errorf("layer = %+v; want IdentityKnown=false with no user or host", layer)
	}
	if strings.Contains(strings.Join(sh.ran, " "), "hostname") {
		t.Error("the host was probed although the user is unknown")
	}

	st, err := run(ctx, sh, Options{Target: host.Target{Name: "node-a", Params: host.Params{User: "ops"}}})
	if err != nil {
		t.Fatalf("Run without steps on an unknown identity: %v", err)
	}
	if st == nil || len(st.Layers) != 1 || st.Layers[0].IdentityKnown || st.Layers[0].Kind != KindLocal {
		t.Fatalf("state = %+v; want one unknown local layer", st)
	}

	// Q234: steps change the layer, and that must not start from an unknown identity.
	suStep := config.LoginStep{Action: "su", User: "appuser", Credential: "appuser-pw"}
	_, err = run(ctx, sh, Options{
		Target:           host.Target{Name: "node-a", Params: host.Params{User: "ops"}},
		Profile:          &config.LoginProfile{Name: "app", Steps: []config.LoginStep{suStep}},
		ApprovePrivilege: func(context.Context, PrivilegeRequest) (time.Time, error) { return time.Time{}, nil },
	})
	if !errors.Is(err, ErrVerificationFailed) {
		t.Fatalf("Run with steps on an unknown identity = %v; want ErrVerificationFailed", err)
	}
	if strings.Contains(string(sh.sent), "su - appuser") {
		t.Errorf("a privilege change was sent although the identity was unknown: %q", sh.sent)
	}
}

func TestVerifyProbeFailures(t *testing.T) {
	ctx := context.Background()

	t.Run("failing whoami is a verification failure", func(t *testing.T) {
		sh := newFakeShell()
		sh.codes["whoami"] = 1
		if _, err := verifyLayer(ctx, sh, "ops", "node-a"); !errors.Is(err, ErrVerificationFailed) || !strings.Contains(err.Error(), "whoami") {
			t.Fatalf("Verify error = %v; want ErrVerificationFailed naming the whoami probe", err)
		}
	})

	t.Run("host comparison ignores case and an empty host is a mismatch", func(t *testing.T) {
		sh := newFakeShell()
		layer, err := verifyLayer(ctx, sh, "ops", "NODE-A")
		if err != nil || layer.Host != "node-a" {
			t.Fatalf("Verify = %+v, %v; want host node-a to match NODE-A", layer, err)
		}
		sh.outputs["hostname"] = ""
		if _, err := verifyLayer(ctx, sh, "ops", "node-a"); !errors.Is(err, ErrVerificationFailed) || !strings.Contains(err.Error(), "host") {
			t.Fatalf("Verify error = %v; want ErrVerificationFailed naming the host", err)
		}
	})

	t.Run("pwd is informational", func(t *testing.T) {
		sh := newFakeShell()
		sh.codes["pwd"] = 1
		layer, err := verifyLayer(ctx, sh, "ops", "node-a")
		if err != nil || layer.User != "ops" || layer.Host != "node-a" || layer.Cwd != "" {
			t.Fatalf("Verify = %+v, %v; want a verified layer without a directory", layer, err)
		}
	})

	t.Run("an empty answer from a successful hostname probe is retried once", func(t *testing.T) {
		sh := newFakeShell()
		sh.sequence["hostname"] = []string{"", "node-a"}
		layer, err := verifyLayer(ctx, sh, "ops", "node-a")
		if err != nil || layer.Host != "node-a" {
			t.Fatalf("Verify = %+v, %v; want the retried probe to establish the host", layer, err)
		}
		if n := strings.Count(strings.Join(sh.ran, "\n"), "hostname"); n != 2 {
			t.Errorf("hostname ran %d times; want the failed capture retried exactly once", n)
		}
	})
}

func TestVerifyLayerStripsLeadingProbeNoise(t *testing.T) {
	ctx := context.Background()
	sh := newFakeShell()
	// The identity probes are strict parsers: they must opt into the same
	// leading job-control diagnostic stripping as the file probes.
	if _, err := verifyLayer(ctx, sh, "ops", "node-a"); err != nil {
		t.Fatal(err)
	}
	if len(sh.opts) != 3 {
		t.Fatalf("identity probes = %d; want whoami, hostname and pwd", len(sh.opts))
	}
	for i, opt := range sh.opts {
		if !opt.StripProbeNoise {
			t.Errorf("probe %d (%s) did not request probe noise stripping", i, sh.ran[i])
		}
		if opt.Timeout != probeTimeout {
			t.Errorf("probe %d (%s) timeout = %v; want %v", i, sh.ran[i], opt.Timeout, probeTimeout)
		}
	}
}

func TestRunTimeoutPoliciesWithFakeShell(t *testing.T) {
	ctx := context.Background()
	target := host.Target{Name: "node-a", Params: host.Params{User: "ops"}}
	waitStep := config.LoginStep{Action: "wait", Expect: "never-printed", Timeout: config.Duration{Duration: 30 * time.Millisecond}}

	t.Run("continue skips the step", func(t *testing.T) {
		step := waitStep
		step.OnTimeout = "continue"
		sh := newFakeShell()
		st, err := run(ctx, sh, Options{Target: target, Profile: &config.LoginProfile{Steps: []config.LoginStep{step}}})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(st.Steps) != 1 || st.Steps[0].Status != StatusSkipped || len(st.Layers) != 1 {
			t.Errorf("state = %+v; want one skipped step and the unchanged local layer", st)
		}
	})

	t.Run("manual hands the step to the handler", func(t *testing.T) {
		step := waitStep
		step.OnTimeout = "manual"
		sh := newFakeShell()
		var got ManualRequest
		handler := func(_ context.Context, req ManualRequest) error {
			got = req
			return nil
		}
		st, err := run(ctx, sh, Options{Target: target, Profile: &config.LoginProfile{Steps: []config.LoginStep{step}}, Manual: handler})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if got.Step != 0 || !strings.Contains(got.Reason, "timed out") {
			t.Errorf("manual request = %+v; want step 0 with a timeout reason", got)
		}
		if st.Steps[0].Status != StatusManual {
			t.Errorf("step status = %q; want manual", st.Steps[0].Status)
		}
	})

	t.Run("no handler fails the step", func(t *testing.T) {
		step := waitStep
		step.OnTimeout = "manual"
		sh := newFakeShell()
		if _, err := run(ctx, sh, Options{Target: target, Profile: &config.LoginProfile{Steps: []config.LoginStep{step}}}); !errors.Is(err, ErrManualRequired) {
			t.Fatalf("Run error = %v; want ErrManualRequired", err)
		}
		step.OnTimeout = ""
		if _, err := run(ctx, sh, Options{Target: target, Profile: &config.LoginProfile{Steps: []config.LoginStep{step}}}); !errors.Is(err, ErrStepFailed) || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("Run error = %v; want ErrStepFailed after a timeout", err)
		}
	})
}

func TestRunCancelledDuringWaitInterruptsShell(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	sh := newFakeShell()
	step := config.LoginStep{Action: "wait", Expect: "never-printed", Timeout: config.Duration{Duration: 10 * time.Second}}
	timer := time.AfterFunc(30*time.Millisecond, cancel)
	t.Cleanup(func() { timer.Stop() })

	_, err := run(ctx, sh, Options{
		Target:  host.Target{Name: "node-a", Params: host.Params{User: "ops"}},
		Profile: &config.LoginProfile{Steps: []config.LoginStep{step}},
	})
	if !errors.Is(err, ErrCancelled) || !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v; want an error wrapping ErrCancelled and context.Canceled", err)
	}
	if len(sh.sent) == 0 || sh.sent[len(sh.sent)-1] != 0x03 {
		t.Errorf("the shell did not receive an interrupt: %q", sh.sent)
	}
}
