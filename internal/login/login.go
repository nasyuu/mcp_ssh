// Package login drives a login profile (Q15–Q18, Q128, Q234) inside one
// persistent interactive shell and records the identity of every layer it
// verifies.
//
// A profile is a sequence of steps: interactive ssh hops, su and sudo
// privilege changes, expect/wait prompts and manual take-overs. Every step is
// typed into the same shell; after each step (unless SkipVerify) the current
// user, host and working directory are probed and compared with what the step
// promises. A credential is resolved only when the trusted prompt of the
// current step asks for it (Q17), is sent exactly once and never retried
// (Q12), and is wiped after transmission. Errors name the credential
// reference, never its value.
package login

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"mssh/internal/config"
	"mssh/internal/cred"
	"mssh/internal/host"
	"mssh/internal/termx"
	"mssh/internal/vault"
)

// Sentinel errors returned by Run and Verify. They are wrapped with the step
// index and the context in which the failure happened; test with errors.Is.
var (
	ErrVerificationFailed = errors.New("login: identity verification failed")
	ErrManualRequired     = errors.New("login: manual intervention required")
	ErrCancelled          = errors.New("login: login cancelled")
	ErrFailCondition      = errors.New("login: fail condition matched")
	ErrPrivilegeDenied    = errors.New("login: privilege change denied")
	ErrStepFailed         = errors.New("login: login step failed")
)

// Layer kinds recorded in State.Layers. Steps without a dedicated kind
// (expect, wait, manual) record their action name.
const (
	KindLocal = "local"
	KindSSH   = "ssh"
	KindSU    = "su"
	KindSudo  = "sudo"
)

// Step statuses recorded in State.Steps. A failed step makes Run return an
// error instead of a State, so StatusFailed is never part of a returned State.
const (
	StatusDone    = "done"
	StatusManual  = "manual"
	StatusFailed  = "failed"
	StatusSkipped = "skipped"
)

// Stages that credentials are bound to while they are resolved (Q17).
const (
	StageSSH    = "ssh"
	StageSU     = "su"
	StageSudo   = "sudo"
	StageMFA    = "mfa"
	StageExpect = "expect"
)

const (
	// DefaultStepTimeout is used when neither Options.StepTimeout nor the
	// step's Timeout is set.
	DefaultStepTimeout = 30 * time.Second
	// probeTimeout bounds each whoami/hostname/pwd probe of Verify.
	probeTimeout = 15 * time.Second
	// promptQuiet is how long a newly opened shell must stay silent before
	// the login that opened it is considered complete.
	promptQuiet  = 400 * time.Millisecond
	pollInterval = 20 * time.Millisecond
)

// SecretResolver resolves a credential for a target. *cred.Service satisfies it.
type SecretResolver interface {
	Resolve(ctx context.Context, target host.Target, req cred.Request) ([]byte, error)
}

// ManualRequest asks a human to take over a step.
type ManualRequest struct {
	Step   int    // index of the step in the profile
	Reason string // why the step needs a human
	Recent []byte // copy of the shell's recent output
}

// ManualHandler performs a manual step. Returning nil lets the flow continue.
type ManualHandler func(ctx context.Context, req ManualRequest) error

// PrivilegeRequest asks permission for a privilege-changing step (Q128).
type PrivilegeRequest struct {
	Step config.LoginStep
	User string // target user ("root" for a sudo to root)
	Kind string // "su", "sudo" or "root"
}

// PrivilegeApprover grants or denies a privilege change. A non-zero expiry
// limits the grant; an expiry already passed counts as a denial.
type PrivilegeApprover func(ctx context.Context, req PrivilegeRequest) (expires time.Time, err error)

// Options configures Run.
type Options struct {
	Target           host.Target
	Profile          *config.LoginProfile
	Init             []string         // commands run after the last step, before Profile.Init
	FailOn           []*regexp.Regexp // patterns that abort the login when they appear
	Secrets          SecretResolver
	ApprovePrivilege PrivilegeApprover // nil denies every su/sudo step
	Manual           ManualHandler     // nil makes manual outcomes fail with ErrManualRequired
	StepTimeout      time.Duration     // default 30s when a step has no Timeout
	Now              func() time.Time
	Logger           *slog.Logger
}

// Layer is a verified identity of the shell at some point of the login.
type Layer struct {
	Index            int
	Kind             string
	User, Host, Cwd  string
	IdentityKnown    bool
	VerifiedAt       time.Time
	PrivilegeExpires time.Time
}

// StepResult records the outcome of one profile step.
type StepResult struct {
	Index    int
	Action   string
	Status   string // done | manual | failed | skipped
	Detail   string
	Duration time.Duration
}

// State is what Run achieved.
type State struct {
	Layers     []Layer
	Steps      []StepResult
	FinishedAt time.Time
}

// identity is what the shell is expected to report after a step.
type identity struct {
	user, host string
}

type stepOutcome struct {
	kind             string
	identity         identity
	privilegeExpires time.Time
	status           string
	detail           string
	nextStart        int // window start of the following step; -1 keeps the default
}

// shell is the part of *termx.Shell the login flow relies on, so unit tests
// can drive Run and Verify with a scripted shell.
type shell interface {
	Run(ctx context.Context, cmd string, opt termx.RunOptions) (termx.RunResult, error)
	Send([]byte) error
	Recent() []byte
	Done() <-chan struct{}
}

var (
	errWaitTimeout = errors.New("timed out")
	errShellClosed = errors.New("shell closed")
	errNoResolver  = errors.New("no secret resolver configured")
)

var (
	// passwordPrompt matches "Password:", "user@host's password:" and sudo's
	// "[sudo] password for user:".
	passwordPrompt = regexp.MustCompile(`assword(?: for [^:\s]+)?:`)
	mfaPrompt      = regexp.MustCompile(`erification code:`)
	// authFailures are terminal responses to a credential or to the command
	// that asked for it: the step fails and nothing is retried (Q12).
	authFailures = mustCompileAll(
		`su: Sorry`,
		`su: invalid verification code`,
		`su: Authentication failure`,
		`[Pp]ermission denied`,
		`[Aa]uthentication failed`,
		`[Aa]uthentication failure`,
		`Login incorrect`,
		`Login failed`,
		`incorrect password attempt`,
		`Connection closed`,
		`Connection refused`,
		`Connection timed out`,
		`No route to host`,
		`Could not resolve hostname`,
		`Name or service not known`,
		`Host key verification failed`,
		`REMOTE HOST IDENTIFICATION HAS CHANGED`,
		`Too many authentication failures`,
	)
	identifierPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	hostPattern       = regexp.MustCompile(`^[A-Za-z0-9.\[\]:_-]+$`)
	credentialPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*$`)
)

func mustCompileAll(patterns ...string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(patterns))
	for i, p := range patterns {
		out[i] = regexp.MustCompile(p)
	}
	return out
}

// Verify probes the shell for the current user, host and working directory
// and compares them with the expected identity. The host comparison ignores
// case. A mismatch returns an error wrapping ErrVerificationFailed that names
// the field, the expected and the observed value. When whoami reports nothing
// usable the layer comes back with IdentityKnown=false and no error; Index
// and Kind are left for the caller to fill in.
func Verify(ctx context.Context, sh *termx.Shell, expectedUser, expectedHost string) (Layer, error) {
	if sh == nil {
		return Layer{}, errors.New("login: shell is required")
	}
	return verifyLayer(ctx, sh, expectedUser, expectedHost)
}

func verifyLayer(ctx context.Context, sh shell, expectedUser, expectedHost string) (Layer, error) {
	var layer Layer
	who, err := probe(ctx, sh, "whoami")
	if err != nil {
		return Layer{}, fmt.Errorf("%w: whoami probe: %v", ErrVerificationFailed, err)
	}
	layer.User, layer.IdentityKnown = parseIdentity(who)
	layer.VerifiedAt = time.Now()
	if !layer.IdentityKnown {
		return layer, nil
	}
	if expectedUser != "" && layer.User != expectedUser {
		return Layer{}, identityMismatch("user", expectedUser, layer.User)
	}
	hostOut, err := probe(ctx, sh, "hostname")
	if err != nil {
		return Layer{}, fmt.Errorf("%w: hostname probe: %v", ErrVerificationFailed, err)
	}
	host, known := parseIdentity(hostOut)
	layer.Host = host
	if !known && ctx.Err() == nil {
		// A host that answers a successful probe with nothing is a capture
		// glitch far more often than a host without a name: one read-only
		// retry settles which it is before the identity is called a mismatch.
		if hostOut, err = probe(ctx, sh, "hostname"); err != nil {
			return Layer{}, fmt.Errorf("%w: hostname probe: %v", ErrVerificationFailed, err)
		}
		layer.Host, _ = parseIdentity(hostOut)
	}
	if expectedHost != "" && (layer.Host == "" || !strings.EqualFold(layer.Host, expectedHost)) {
		observed := layer.Host
		if observed == "" {
			observed = "(empty)"
		}
		return Layer{}, identityMismatch("host", expectedHost, observed)
	}
	// The directory is informational: a shell whose cwd was removed is still
	// a verified identity.
	cwd, _ := probe(ctx, sh, "pwd")
	if line, _, _ := strings.Cut(cwd, "\n"); line != "" {
		layer.Cwd = strings.TrimSpace(line)
	}
	return layer, nil
}

func probe(ctx context.Context, sh shell, cmd string) (string, error) {
	var res termx.RunResult
	var err error
	for attempt := 0; ; attempt++ {
		res, err = sh.Run(ctx, cmd, termx.RunOptions{Timeout: probeTimeout, StripProbeNoise: true})
		// The wrapper line can be flushed by a newly started nested shell at
		// startup (NeverStarted). The shell is idle by the time the recovery
		// probe answers, so retry the idempotent probe once; a pending auth
		// prompt that swallowed the line fails closed instead of passing.
		if err != nil || !res.NeverStarted || attempt > 0 || ctx.Err() != nil {
			break
		}
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if res.Cancelled {
		return "", context.Canceled
	}
	if err != nil {
		return "", err
	}
	if res.ExitCode == nil {
		return "", errors.New("exit status unknown")
	}
	if *res.ExitCode != 0 {
		return "", fmt.Errorf("exit status %d", *res.ExitCode)
	}
	return res.Output, nil
}

func identityMismatch(field, expected, observed string) error {
	return fmt.Errorf("%w: %s is %q, expected %q", ErrVerificationFailed, field, truncate(observed, 128), expected)
}

// parseIdentity extracts a single identifier from a command's output. Empty,
// multi-token, control-character or invalid output leaves the identity unknown.
func parseIdentity(out string) (string, bool) {
	id := strings.TrimSpace(out)
	if id == "" || len(id) > 255 || !utf8.ValidString(id) {
		return "", false
	}
	for _, r := range id {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", false
		}
	}
	return id, true
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// Run executes the profile on sh and returns the verified layers and step
// results. On any error Run returns a nil State: the layers verified so far
// are not a usable session.
//
// The flow is: verify the initial identity (user Options.Target.Params.User,
// host the registered name or the address of a temporary target); run the
// steps in order; run Options.Init and Profile.Init; apply the fail_on
// patterns of Options and Profile after every step and init command. If ctx is
// cancelled after the first verification, Run sends an interrupt (0x03) to the
// shell and returns an error wrapping both ErrCancelled and ctx.Err().
func Run(ctx context.Context, sh *termx.Shell, opts Options) (*State, error) {
	if sh == nil {
		return nil, errors.New("login: shell is required")
	}
	return run(ctx, sh, opts)
}

func run(ctx context.Context, sh shell, opts Options) (*State, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCancelled, err)
	}
	r := newRunner(ctx, sh, opts)
	var steps []config.LoginStep
	var initCommands, profileFailOn []string
	if opts.Profile != nil {
		steps = opts.Profile.Steps
		initCommands = opts.Profile.Init
		profileFailOn = opts.Profile.FailOn
	}
	failOn, err := compileFailOn(opts.FailOn, profileFailOn)
	if err != nil {
		return nil, err
	}

	cur := identity{user: opts.Target.Params.User, host: expectedHostName(opts.Target)}
	first, err := verifyLayer(ctx, sh, cur.user, cur.host)
	if ctx.Err() != nil {
		return nil, r.cancelled(ctx.Err())
	}
	if err != nil {
		return nil, fmt.Errorf("initial layer: %w", err)
	}
	first.Index, first.Kind = 0, KindLocal
	state := &State{Layers: []Layer{first}}
	if !first.IdentityKnown && len(steps) > 0 {
		// Q234: never change layers when the identity they change from is unknown.
		return nil, fmt.Errorf("%w: the identity of the initial layer is unknown; refusing to run login steps", ErrVerificationFailed)
	}
	r.log.Debug("login: initial layer verified", "user", first.User, "host", first.Host)

	next := -1
	for i, step := range steps {
		if err := ctx.Err(); err != nil {
			return nil, r.cancelled(err)
		}
		begin := r.now()
		start := len(sh.Recent())
		if next >= 0 && next <= start {
			// The previous step sent input: its response belongs to this window.
			start = next
		}
		out, err := r.runStep(i, step, start, cur)
		if ctx.Err() != nil {
			return nil, r.cancelled(ctx.Err())
		}
		if err != nil {
			return nil, err
		}
		next = out.nextStart
		cur = out.identity
		if !step.SkipVerify {
			layer, err := verifyLayer(ctx, sh, cur.user, cur.host)
			if ctx.Err() != nil {
				return nil, r.cancelled(ctx.Err())
			}
			if err != nil {
				return nil, fmt.Errorf("step %d (%s): %w", i, step.Action, err)
			}
			if !layer.IdentityKnown {
				return nil, fmt.Errorf("%w: step %d (%s): the identity is unknown after the step", ErrVerificationFailed, i, step.Action)
			}
			if layer.Kind, layer.PrivilegeExpires = out.kind, out.privilegeExpires; newLayer(state.Layers, layer, step.Action) {
				layer.Index = len(state.Layers)
				state.Layers = append(state.Layers, layer)
			} else {
				// Same identity as before: the step only refreshed the layer.
				state.Layers[len(state.Layers)-1].VerifiedAt = layer.VerifiedAt
				state.Layers[len(state.Layers)-1].Cwd = layer.Cwd
			}
		}
		if pattern := matchFirst(failOn, r.window(start)); pattern != nil {
			return nil, fmt.Errorf("%w: %s (after step %d)", ErrFailCondition, pattern.String(), i)
		}
		if out.status == "" {
			out.status = StatusDone
		}
		state.Steps = append(state.Steps, StepResult{
			Index: i, Action: step.Action, Status: out.status, Detail: out.detail, Duration: r.now().Sub(begin),
		})
		r.log.Debug("login: step finished", "index", i, "action", step.Action, "status", out.status)
	}

	initCommands = append(append([]string(nil), opts.Init...), initCommands...)
	for i, cmd := range initCommands {
		if err := ctx.Err(); err != nil {
			return nil, r.cancelled(err)
		}
		res, err := sh.Run(ctx, cmd, termx.RunOptions{Timeout: r.timeout})
		if ctx.Err() != nil {
			return nil, r.cancelled(ctx.Err())
		}
		if res.Cancelled {
			return nil, r.cancelled(context.Canceled)
		}
		if err != nil {
			return nil, fmt.Errorf("%w: init command %d (%s): %v", ErrStepFailed, i, truncate(cmd, 80), err)
		}
		if res.ExitCode == nil {
			return nil, fmt.Errorf("%w: init command %d (%s): exit status unknown", ErrStepFailed, i, truncate(cmd, 80))
		}
		if *res.ExitCode != 0 {
			return nil, fmt.Errorf("%w: init command %d (%s): exit status %d", ErrStepFailed, i, truncate(cmd, 80), *res.ExitCode)
		}
		if pattern := matchFirst(failOn, []byte(res.Output)); pattern != nil {
			return nil, fmt.Errorf("%w: %s (after init command %d)", ErrFailCondition, pattern.String(), i)
		}
	}
	state.FinishedAt = r.now()
	r.log.Info("login: finished", "steps", len(state.Steps), "layers", len(state.Layers))
	return state, nil
}

// newLayer reports whether a verified layer starts a new identity level: the
// step changed layers by design, or the shell now reports another user or host.
func newLayer(layers []Layer, layer Layer, action string) bool {
	if len(layers) == 0 || changesLayer(action) {
		return true
	}
	last := layers[len(layers)-1]
	return last.User != layer.User || !strings.EqualFold(last.Host, layer.Host)
}

// changesLayer reports whether an action opens a new identity level.
func changesLayer(action string) bool {
	return action == "ssh" || action == "su" || action == "sudo"
}

func newRunner(ctx context.Context, sh shell, opts Options) *runner {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	timeout := opts.StepTimeout
	if timeout <= 0 {
		timeout = DefaultStepTimeout
	}
	return &runner{ctx: ctx, sh: sh, opts: opts, now: now, log: logger, timeout: timeout}
}

type runner struct {
	ctx     context.Context
	sh      shell
	opts    Options
	now     func() time.Time
	log     *slog.Logger
	timeout time.Duration
}

// cancelled reports an interrupt to the shell and builds the cancellation error.
func (r *runner) cancelled(cause error) error {
	_ = r.sh.Send([]byte{0x03})
	return fmt.Errorf("%w: %w", ErrCancelled, cause)
}

// window returns the output produced since the step started.
func (r *runner) window(start int) []byte {
	recent := r.sh.Recent()
	if len(recent) < start {
		return recent
	}
	return recent[start:]
}

func (r *runner) runStep(i int, step config.LoginStep, start int, cur identity) (stepOutcome, error) {
	out := stepOutcome{identity: cur, nextStart: -1}
	timeout := effectiveTimeout(step.Timeout.Duration, r.timeout)
	switch step.Action {
	case "ssh":
		return r.ssh(i, step, start, timeout, out)
	case "su":
		return r.privilegeChange(i, step, start, timeout, out, cur, KindSU)
	case "sudo":
		return r.privilegeChange(i, step, start, timeout, out, cur, KindSudo)
	case "expect":
		return r.expect(i, step, start, timeout, out, cur)
	case "wait":
		return r.wait(i, step, start, timeout, out)
	case "manual":
		return out, r.manual(i, "manual step", &out)
	default:
		return out, fmt.Errorf("%w: step %d: unknown action %q", ErrStepFailed, i, step.Action)
	}
}

// ssh opens an interactive second hop (Q16) and answers its prompts.
func (r *runner) ssh(i int, step config.LoginStep, start int, timeout time.Duration, out stepOutcome) (stepOutcome, error) {
	cmd, err := sshCommand(step)
	if err != nil {
		return out, fmt.Errorf("%w: step %d (ssh): %v", ErrStepFailed, i, err)
	}
	if err := r.send(cmd + "\n"); err != nil {
		return out, fmt.Errorf("%w: step %d (ssh): %v", ErrStepFailed, i, err)
	}
	hop := host.Target{
		Name:    step.Host,
		Address: step.Host,
		Params:  host.Params{Port: step.Port, User: step.User},
	}
	if err := r.loginPrompts(i, "ssh", hop, step.Credential, start, timeout); err != nil {
		return out, err
	}
	out.kind = KindSSH
	out.identity = identity{user: step.User, host: step.Host}
	out.detail = "hopped to " + step.User + "@" + step.Host
	return out, nil
}

// privilegeChange performs a su or sudo step (Q128): the approver must grant
// the change before anything is typed.
func (r *runner) privilegeChange(i int, step config.LoginStep, start int, timeout time.Duration, out stepOutcome, cur identity, kind string) (stepOutcome, error) {
	if kind == KindSU {
		if !identifierPattern.MatchString(step.User) {
			return out, fmt.Errorf("%w: step %d (su): invalid user %q", ErrStepFailed, i, truncate(step.User, 64))
		}
		expires, err := r.approve(i, step, step.User, KindSU)
		if err != nil {
			return out, err
		}
		out.privilegeExpires = expires
		if err := r.send("su - " + step.User + "\n"); err != nil {
			return out, fmt.Errorf("%w: step %d (su): %v", ErrStepFailed, i, err)
		}
		// su asks for the password of the target user.
		target := r.opts.Target
		target.Params.User = step.User
		if err := r.loginPrompts(i, KindSU, target, step.Credential, start, timeout); err != nil {
			return out, err
		}
		out.kind = KindSU
		out.identity = identity{user: step.User, host: cur.host}
		out.detail = "switched to " + step.User
		return out, nil
	}

	approvalKind, cmd, wantUser := KindSudo, "sudo -i -u "+step.User, step.User
	if step.User == "" {
		approvalKind, cmd, wantUser = "root", "sudo -i", "root"
	} else if !identifierPattern.MatchString(step.User) {
		return out, fmt.Errorf("%w: step %d (sudo): invalid user %q", ErrStepFailed, i, truncate(step.User, 64))
	}
	expires, err := r.approve(i, step, wantUser, approvalKind)
	if err != nil {
		return out, err
	}
	out.privilegeExpires = expires
	if err := r.send(cmd + "\n"); err != nil {
		return out, fmt.Errorf("%w: step %d (sudo): %v", ErrStepFailed, i, err)
	}
	// sudo asks for the password of the invoking user.
	if err := r.loginPrompts(i, KindSudo, r.credentialTarget(cur.user), step.Credential, start, timeout); err != nil {
		return out, err
	}
	out.kind = KindSudo
	out.identity = identity{user: wantUser, host: cur.host}
	out.detail = "switched to " + wantUser
	return out, nil
}

func (r *runner) approve(i int, step config.LoginStep, user, kind string) (time.Time, error) {
	if r.opts.ApprovePrivilege == nil {
		return time.Time{}, fmt.Errorf("%w: step %d (%s %s): no privilege approver configured", ErrPrivilegeDenied, i, step.Action, user)
	}
	expires, err := r.opts.ApprovePrivilege(r.ctx, PrivilegeRequest{Step: step, User: user, Kind: kind})
	if ctxErr := r.ctx.Err(); ctxErr != nil {
		return time.Time{}, ctxErr
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: step %d (%s %s): %v", ErrPrivilegeDenied, i, step.Action, user, err)
	}
	if !expires.IsZero() && !r.now().Before(expires) {
		return time.Time{}, fmt.Errorf("%w: step %d (%s %s): approval expired at %s", ErrPrivilegeDenied, i, step.Action, user, expires.Format(time.RFC3339))
	}
	return expires, nil
}

// loginPrompts answers the password and verification-code prompts that follow
// an interactive ssh, su or sudo command and returns once the new shell has
// gone quiet. A credential is sent only after its prompt appeared and only
// once; a repeated prompt or a failure message ends the step without a retry.
func (r *runner) loginPrompts(i int, action string, target host.Target, ref string, start int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	prompts := []*regexp.Regexp{passwordPrompt, mfaPrompt}
	answered := map[*regexp.Regexp]int{passwordPrompt: 0, mfaPrompt: 0}
	sawContent, lastLen := false, 0
	var quietSince time.Time
	for {
		w := r.window(start)
		if idx := matchIndex(authFailures, w); idx >= 0 {
			return fmt.Errorf("%w: step %d (%s): remote reported %q", ErrStepFailed, i, action, authFailures[idx].String())
		}
		for _, p := range prompts {
			if n := len(p.FindAllIndex(w, -1)); n > answered[p] {
				answered[p] = n
				kind, stage := vault.KindPassword, stageFor(action, vault.KindPassword)
				if p == mfaPrompt {
					kind, stage = vault.KindToken, StageMFA
				}
				if err := r.sendSecret(i, action, target, ref, stage, kind); err != nil {
					return err
				}
				// Wait for fresh output before the shell may count as quiet.
				sawContent, lastLen = false, len(w)
			}
		}
		if len(w) > lastLen {
			fresh := w[lastLen:]
			lastLen, quietSince = len(w), time.Now()
			if len(bytes.TrimSpace(fresh)) > 0 {
				sawContent = true
			}
		}
		// A quiet echo or whitespace banner is not a completed login: a
		// credential prompt may still arrive, so wait until the credential
		// was actually requested before treating quiet output as the shell.
		if sawContent && time.Since(quietSince) >= promptQuiet && (ref == "" || answered[passwordPrompt] > 0) {
			return nil
		}
		if err := r.pause(deadline); err != nil {
			if errors.Is(err, errWaitTimeout) {
				return fmt.Errorf("%w: step %d (%s): timed out after %s waiting for the login to complete", ErrStepFailed, i, action, timeout)
			}
			return err
		}
	}
}

func stageFor(action string, kind vault.Kind) string {
	if kind == vault.KindToken {
		return StageMFA
	}
	return action
}

func (r *runner) expect(i int, step config.LoginStep, start int, timeout time.Duration, out stepOutcome, cur identity) (stepOutcome, error) {
	if len(step.Branches) == 0 {
		if step.Expect == "" {
			return out, fmt.Errorf("%w: step %d (expect): nothing to expect", ErrStepFailed, i)
		}
		pattern, err := regexp.Compile(step.Expect)
		if err != nil {
			return out, fmt.Errorf("%w: step %d (expect): invalid pattern %q: %v", ErrStepFailed, i, truncate(step.Expect, 80), err)
		}
		if _, err := r.waitMatch(start, timeout, []*regexp.Regexp{pattern}); err != nil {
			return out, r.timeoutPolicy(i, step, "pattern "+pattern.String(), timeout, err, &out)
		}
		out.detail = "matched " + pattern.String()
		out.nextStart = len(r.sh.Recent())
		if step.Send != "" {
			if err := r.sendExpanded(i, step.Send, cur); err != nil {
				return out, err
			}
			out.detail += "; sent input"
		}
		if step.Credential != "" {
			if err := r.sendSecret(i, "expect", r.credentialTarget(cur.user), step.Credential, StageExpect, vault.KindPassword); err != nil {
				return out, err
			}
			out.detail += "; sent credential"
		}
		if err := r.settle(i, step, start, timeout); err != nil {
			return out, err
		}
		return out, nil
	}

	patterns := make([]*regexp.Regexp, len(step.Branches))
	for b, branch := range step.Branches {
		p, err := regexp.Compile(branch.Match)
		if err != nil {
			return out, fmt.Errorf("%w: step %d (expect): invalid pattern %q in branch %d: %v", ErrStepFailed, i, truncate(branch.Match, 80), b, err)
		}
		patterns[b] = p
	}
	idx, err := r.waitMatch(start, timeout, patterns)
	if err != nil {
		return out, r.timeoutPolicy(i, step, "a branch pattern", timeout, err, &out)
	}
	branch := step.Branches[idx]
	out.detail = "branch " + strconv.Itoa(idx) + " matched " + patterns[idx].String()
	out.nextStart = len(r.sh.Recent())
	switch {
	case branch.Fail != "":
		return out, fmt.Errorf("%w: step %d (expect): %s", ErrStepFailed, i, branch.Fail)
	case branch.Manual:
		if err := r.manual(i, "branch matched "+patterns[idx].String(), &out); err != nil {
			return out, err
		}
	default:
		if branch.Send != "" {
			if err := r.sendExpanded(i, branch.Send, cur); err != nil {
				return out, err
			}
			out.detail += "; sent input"
		}
		if branch.Credential != "" {
			if err := r.sendSecret(i, "expect", r.credentialTarget(cur.user), branch.Credential, StageExpect, vault.KindPassword); err != nil {
				return out, err
			}
			out.detail += "; sent credential"
		}
		if err := r.settle(i, step, start, timeout); err != nil {
			return out, err
		}
	}
	return out, nil
}

// settle waits until the shell stopped producing output after an expect step
// sent its input, so that the response is part of the window the fail_on
// patterns and the next step see. A shell that keeps talking until the step
// timeout is not an error.
func (r *runner) settle(i int, step config.LoginStep, start int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	lastLen := len(r.window(start))
	quietSince := time.Now()
	for {
		if n := len(r.window(start)); n != lastLen {
			lastLen, quietSince = n, time.Now()
		} else if time.Since(quietSince) >= promptQuiet {
			return nil
		}
		switch err := r.pause(deadline); {
		case err == nil:
		case errors.Is(err, errWaitTimeout):
			return nil
		case errors.Is(err, errShellClosed):
			return fmt.Errorf("%w: step %d (%s): shell closed while waiting for the response", ErrStepFailed, i, step.Action)
		default:
			return err
		}
	}
}

func (r *runner) wait(i int, step config.LoginStep, start int, timeout time.Duration, out stepOutcome) (stepOutcome, error) {
	if step.Expect == "" {
		return out, fmt.Errorf("%w: step %d (wait): nothing to wait for", ErrStepFailed, i)
	}
	pattern, err := regexp.Compile(step.Expect)
	if err != nil {
		return out, fmt.Errorf("%w: step %d (wait): invalid pattern %q: %v", ErrStepFailed, i, truncate(step.Expect, 80), err)
	}
	if _, err := r.waitMatch(start, timeout, []*regexp.Regexp{pattern}); err != nil {
		return out, r.timeoutPolicy(i, step, "pattern "+pattern.String(), timeout, err, &out)
	}
	out.detail = "matched " + pattern.String()
	return out, nil
}

// timeoutPolicy applies the step's on_timeout to a wait that ran out of time.
// Any other wait error (cancellation, closed shell) is returned as is.
func (r *runner) timeoutPolicy(i int, step config.LoginStep, what string, timeout time.Duration, err error, out *stepOutcome) error {
	if !errors.Is(err, errWaitTimeout) {
		if errors.Is(err, errShellClosed) {
			return fmt.Errorf("%w: step %d (%s): shell closed while waiting for %s", ErrStepFailed, i, step.Action, what)
		}
		return err
	}
	switch step.OnTimeout {
	case "manual":
		if err := r.manual(i, "timed out waiting for "+what, out); err != nil {
			return err
		}
		out.detail = "timed out waiting for " + what + "; handled manually"
		return nil
	case "continue":
		out.status = StatusSkipped
		out.detail = "timed out waiting for " + what + "; continued"
		return nil
	default:
		return fmt.Errorf("%w: step %d (%s): timed out after %s waiting for %s", ErrStepFailed, i, step.Action, timeout, what)
	}
}

func (r *runner) manual(i int, reason string, out *stepOutcome) error {
	if r.opts.Manual == nil {
		return fmt.Errorf("%w: step %d: %s", ErrManualRequired, i, reason)
	}
	recent := r.sh.Recent()
	req := ManualRequest{Step: i, Reason: reason, Recent: append([]byte(nil), recent...)}
	if err := r.opts.Manual(r.ctx, req); err != nil {
		if ctxErr := r.ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return fmt.Errorf("%w: step %d: manual handler: %w", ErrStepFailed, i, err)
	}
	out.status = StatusManual
	if out.detail == "" {
		out.detail = reason
	}
	return nil
}

// waitMatch polls the output window until one of the patterns matches. It
// returns the index of the first matching pattern (in pattern order), an error
// wrapping errWaitTimeout when the time is up, ctx.Err() when the context is
// done, or an error wrapping errShellClosed when the shell exited.
func (r *runner) waitMatch(start int, timeout time.Duration, patterns []*regexp.Regexp) (int, error) {
	deadline := time.Now().Add(timeout)
	for {
		if idx := matchIndex(patterns, r.window(start)); idx >= 0 {
			return idx, nil
		}
		if err := r.pause(deadline); err != nil {
			return -1, err
		}
	}
}

// pause waits for the next poll, the deadline, the context or the shell.
func (r *runner) pause(deadline time.Time) error {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return errWaitTimeout
	}
	if remaining > pollInterval {
		remaining = pollInterval
	}
	select {
	case <-time.After(remaining):
		return nil
	case <-r.ctx.Done():
		return r.ctx.Err()
	case <-r.sh.Done():
		return errShellClosed
	}
}

func (r *runner) send(text string) error {
	if err := r.sh.Send([]byte(text)); err != nil {
		return fmt.Errorf("sending input: %w", err)
	}
	return nil
}

// sendSecret resolves the credential named by ref for the given stage and
// kind, sends it as one line and wipes every copy of it.
func (r *runner) sendSecret(i int, action string, target host.Target, ref, stage string, kind vault.Kind) error {
	if ref == "" {
		return fmt.Errorf("%w: step %d (%s): a %s prompt appeared but the step names no credential", ErrStepFailed, i, action, kind)
	}
	if r.opts.Secrets == nil {
		return fmt.Errorf("%w: step %d (%s): credential %q (stage %q): %v", ErrStepFailed, i, action, ref, stage, errNoResolver)
	}
	target.CredentialRefs = config.CredentialRefs{}
	if kind == vault.KindToken {
		target.CredentialRefs.MFA = ref
	} else {
		target.CredentialRefs.Password = ref
	}
	secret, err := r.opts.Secrets.Resolve(r.ctx, target, cred.Request{Kind: kind, Stage: stage})
	if err != nil {
		return fmt.Errorf("%w: step %d (%s): credential %q (stage %q): %w", ErrStepFailed, i, action, ref, stage, err)
	}
	defer cred.Wipe(secret)
	if len(secret) == 0 {
		return fmt.Errorf("%w: step %d (%s): credential %q (stage %q) is empty", ErrStepFailed, i, action, ref, stage)
	}
	line, err := secretLine(secret)
	if err != nil {
		return fmt.Errorf("%w: step %d (%s): credential %q (stage %q): %v", ErrStepFailed, i, action, ref, stage, err)
	}
	defer cred.Wipe(line)
	if err := r.sh.Send(line); err != nil {
		return fmt.Errorf("%w: step %d (%s): sending credential %q: %v", ErrStepFailed, i, action, ref, err)
	}
	return nil
}

// sendExpanded sends text whose ${credential:<name>} placeholders were
// replaced with credentials resolved for stage "expect".
func (r *runner) sendExpanded(i int, text string, cur identity) error {
	target := r.credentialTarget(cur.user)
	lookup := func(name string) ([]byte, error) {
		if r.opts.Secrets == nil {
			return nil, errNoResolver
		}
		t := target
		t.CredentialRefs.Password = name
		return r.opts.Secrets.Resolve(r.ctx, t, cred.Request{Kind: vault.KindPassword, Stage: StageExpect})
	}
	buf, err := expandSend(text, lookup)
	if err != nil {
		cred.Wipe(buf)
		return fmt.Errorf("%w: step %d (expect): %v", ErrStepFailed, i, err)
	}
	defer cred.Wipe(buf)
	if err := r.sh.Send(buf); err != nil {
		return fmt.Errorf("%w: step %d (expect): sending input: %v", ErrStepFailed, i, err)
	}
	return nil
}

// credentialTarget is the target a stage "expect" credential is bound to: the
// login target with the user of the current layer.
func (r *runner) credentialTarget(user string) host.Target {
	target := r.opts.Target
	target.Params.User = user
	return target
}

// sshCommand renders the command of an interactive hop. The host key must
// already be known to the remote ssh (StrictHostKeyChecking=yes).
func sshCommand(step config.LoginStep) (string, error) {
	if !identifierPattern.MatchString(step.User) {
		return "", fmt.Errorf("invalid ssh user %q", truncate(step.User, 64))
	}
	if !hostPattern.MatchString(step.Host) {
		return "", fmt.Errorf("invalid ssh host %q", truncate(step.Host, 64))
	}
	if step.Port < 0 || step.Port > 65535 {
		return "", fmt.Errorf("port %d out of range", step.Port)
	}
	cmd := "ssh -o StrictHostKeyChecking=yes"
	if step.Port != 0 && step.Port != 22 {
		cmd += " -p " + strconv.Itoa(step.Port)
	}
	return cmd + " " + step.User + "@" + step.Host, nil
}

// expandSend replaces every ${credential:<name>} in text with the credential
// the lookup returns for name. Only that placeholder form is known; a secret
// containing a line break is refused because it would be executed as input.
func expandSend(text string, lookup func(name string) ([]byte, error)) ([]byte, error) {
	out := make([]byte, 0, len(text))
	for len(text) > 0 {
		k := strings.Index(text, "${")
		if k < 0 {
			out = append(out, text...)
			break
		}
		out = append(out, text[:k]...)
		rest := text[k+2:]
		end := strings.Index(rest, "}")
		if end < 0 {
			cred.Wipe(out)
			return nil, fmt.Errorf("unterminated placeholder in %q", truncate(text, 64))
		}
		name, ok := strings.CutPrefix(rest[:end], "credential:")
		if !ok {
			cred.Wipe(out)
			return nil, fmt.Errorf("unknown placeholder ${%s}", truncate(rest[:end], 64))
		}
		if !credentialPattern.MatchString(name) {
			cred.Wipe(out)
			return nil, fmt.Errorf("invalid credential placeholder ${%s}", truncate(rest[:end], 64))
		}
		secret, err := lookup(name)
		if err != nil {
			cred.Wipe(out)
			return nil, fmt.Errorf("credential %q: %w", name, err)
		}
		if bytes.ContainsAny(secret, "\r\n\x00") {
			cred.Wipe(secret)
			cred.Wipe(out)
			return nil, fmt.Errorf("credential %q contains a line break", name)
		}
		out = append(out, secret...)
		cred.Wipe(secret)
		text = rest[end+1:]
	}
	return out, nil
}

// secretLine turns a credential into the single line that submits it.
func secretLine(secret []byte) ([]byte, error) {
	if bytes.ContainsAny(secret, "\r\n\x00") {
		return nil, errors.New("secret contains a line break")
	}
	line := make([]byte, 0, len(secret)+1)
	line = append(line, secret...)
	return append(line, '\n'), nil
}

func compileFailOn(precompiled []*regexp.Regexp, patterns []string) ([]*regexp.Regexp, error) {
	out := make([]*regexp.Regexp, 0, len(precompiled)+len(patterns))
	out = append(out, precompiled...)
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("login: invalid fail_on pattern %q: %w", p, err)
		}
		out = append(out, re)
	}
	return out, nil
}

func matchFirst(patterns []*regexp.Regexp, window []byte) *regexp.Regexp {
	if idx := matchIndex(patterns, window); idx >= 0 {
		return patterns[idx]
	}
	return nil
}

func matchIndex(patterns []*regexp.Regexp, window []byte) int {
	for i, p := range patterns {
		if p.Match(window) {
			return i
		}
	}
	return -1
}

func effectiveTimeout(step, def time.Duration) time.Duration {
	switch {
	case step > 0:
		return step
	case def > 0:
		return def
	default:
		return DefaultStepTimeout
	}
}

// expectedHostName is the host the initial layer must report: the registered
// name, or the address for temporary and unnamed targets.
func expectedHostName(target host.Target) string {
	if target.Temporary || target.Name == "" {
		return target.Address
	}
	return target.Name
}
