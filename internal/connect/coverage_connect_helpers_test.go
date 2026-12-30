package connect

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/config"
	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/sshtest"
	"mssh/internal/sshx"
	"mssh/internal/vault"
)

// coverageResolver records credential requests and returns scripted answers.
type coverageResolver struct {
	mu    sync.Mutex
	calls []string
	fn    func(t host.Target, req cred.Request) ([]byte, error)
}

func (r *coverageResolver) Resolve(_ context.Context, t host.Target, req cred.Request) ([]byte, error) {
	r.mu.Lock()
	r.calls = append(r.calls, t.Name+"/"+string(req.Kind)+"/"+req.Stage)
	r.mu.Unlock()
	if r.fn != nil {
		return r.fn(t, req)
	}
	return []byte("secret-" + string(req.Kind)), nil
}

func (r *coverageResolver) recorded() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func TestCoverageConnectResolutionClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"not found", host.ErrNotFound, errcode.CodeHostNotFound},
		{"not allowed", host.ErrNotAllowed, errcode.CodePermissionDenied},
		{"approval", host.ErrApprovalRequired, errcode.CodeApprovalRequired},
		{"ambiguous", host.ErrAmbiguous, errcode.CodeInvalidArgument},
		{"credential required", host.ErrCredentialRequired, errcode.CodeInvalidArgument},
		{"user required", host.ErrUserRequired, errcode.CodeInvalidArgument},
		{"invalid", host.ErrInvalid, errcode.CodeInvalidArgument},
		{"generic", errors.New("boom"), errcode.CodeInvalidArgument},
		{"wrapped", fmt.Errorf("outer: %w", host.ErrNotFound), errcode.CodeHostNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, got := range []error{ClassifyTargetError(tc.err), classifyResolution(tc.err)} {
				if errcode.Code(got) != tc.want {
					t.Fatalf("classify %v = %s, want %s", tc.err, errcode.Code(got), tc.want)
				}
				if !errors.Is(got, tc.err) && tc.err != host.ErrAmbiguous && tc.err != host.ErrCredentialRequired && tc.err != host.ErrUserRequired && tc.err != host.ErrInvalid {
					t.Fatalf("classify %v lost the cause", tc.err)
				}
			}
		})
	}
}

func TestCoverageConnectDialClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"host key changed", sshx.ErrHostKeyChanged, errcode.CodeHostKeyChanged},
		{"host key unknown", sshx.ErrHostKeyUnknown, errcode.CodeHumanRequired},
		{"host key rejected", sshx.ErrHostKeyRejected, errcode.CodeHumanRequired},
		{"auth failed", sshx.ErrAuthFailed, errcode.CodeAuthFailed},
		{"secret not found", sshx.ErrSecretNotFound, errcode.CodePermissionDenied},
		{"vault unbound", vault.ErrUnbound, errcode.CodePermissionDenied},
		{"cred locked idle", cred.ErrLockedIdle, errcode.CodeCredentialLocked},
		{"vault locked", vault.ErrLocked, errcode.CodeCredentialLocked},
		{"timeout", sshx.ErrTimeout, errcode.CodeConnectionFailed},
		{"connect", sshx.ErrConnect, errcode.CodeConnectionFailed},
		{"generic", errors.New("other"), errcode.CodeConnectionFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyDial(tc.err)
			if errcode.Code(got) != tc.want {
				t.Fatalf("classifyDial(%v) = %s, want %s", tc.err, errcode.Code(got), tc.want)
			}
			if !errors.Is(got, tc.err) {
				t.Fatalf("classifyDial(%v) lost its cause", tc.err)
			}
		})
	}
	// A HopError around one of the classified errors maps through its cause.
	hop := &sshx.HopError{Index: 0, Host: "jump", User: "u", Err: fmt.Errorf("dial: %w", sshx.ErrAuthFailed)}
	if got := classifyDial(hop); errcode.Code(got) != errcode.CodeAuthFailed {
		t.Fatalf("HopError classification = %s", errcode.Code(got))
	}
	// A HopError wrapping an unclassified error still becomes CONNECTION_FAILED.
	hop = &sshx.HopError{Index: 0, Host: "jump", User: "u", Err: errors.New("plain")}
	if got := classifyDial(hop); errcode.Code(got) != errcode.CodeConnectionFailed {
		t.Fatalf("HopError generic classification = %s", errcode.Code(got))
	}
}

func TestCoverageConnectReferenceHelpers(t *testing.T) {
	if got := refName(2, vault.KindPrivateKey, "key"); got != "2"+refSep+"private_key"+refSep+"key" {
		t.Fatalf("refName = %q", got)
	}
	valid := refName(1, vault.KindPassword, "pw")
	hop, kind, name, err := parseRef(valid)
	if err != nil || hop != 1 || kind != vault.KindPassword || name != "pw" {
		t.Fatalf("parseRef(%q) = %d %q %q %v", valid, hop, kind, name, err)
	}
	for _, bad := range []string{"onlyone", "a" + refSep + "b" + refSep + "c", "1" + refSep + "password"} {
		if _, _, _, err := parseRef(bad); err == nil || !strings.Contains(err.Error(), "invalid credential reference") {
			t.Fatalf("parseRef(%q) = %v, want invalid reference", bad, err)
		}
	}

	resolver := &coverageResolver{}
	svc := New(Options{Creds: resolver, Keepalive: 3 * time.Second, KeepaliveFailures: 4})
	if iv, fails := svc.keepalive(); iv != 3*time.Second || fails != 4 {
		t.Fatalf("keepalive = %v %d", iv, fails)
	}
	svc.SetKeepalive(7*time.Second, 2)
	if iv, fails := svc.keepalive(); iv != 7*time.Second || fails != 2 {
		t.Fatalf("keepalive after SetKeepalive = %v %d", iv, fails)
	}

	jump := &host.Target{Name: "jump", Params: host.Params{User: "juser"}}
	target := &host.Target{Name: "box", Params: host.Params{User: "buser"}, Hops: []*host.Target{jump}}
	secrets := &refSecrets{svc: svc, hops: []*host.Target{jump, target}, stage: "ssh"}
	secret, err := secrets.Resolve(context.Background(), refName(1, vault.KindToken, "mfa"))
	if err != nil || string(secret) != "secret-token" {
		t.Fatalf("Resolve = %q %v", secret, err)
	}
	if calls := resolver.recorded(); len(calls) != 1 || calls[0] != "box/token/ssh" {
		t.Fatalf("resolver calls = %v", calls)
	}
	for _, bad := range []string{
		"invalid",
		"9" + refSep + "password" + refSep + "pw",
		"-1" + refSep + "password" + refSep + "pw",
	} {
		if _, err := secrets.Resolve(context.Background(), bad); err == nil {
			t.Fatalf("Resolve(%q) unexpectedly succeeded", bad)
		}
	}
	resolver.fn = func(host.Target, cred.Request) ([]byte, error) { return nil, errors.New("vault locked") }
	if _, err := secrets.Resolve(context.Background(), refName(0, vault.KindPassword, "pw")); err == nil || !strings.Contains(err.Error(), "hop 0 (jump)") {
		t.Fatalf("Resolve error = %v, want hop context", err)
	}

	// credentialList keeps only the configured kinds in the documented order.
	refs := credentialList(config.CredentialRefs{PrivateKey: "k", Password: "p", MFA: "m"})
	if strings.Join(refs, ",") != "private_key:k,password:p,mfa:m" {
		t.Fatalf("credentialList = %v", refs)
	}
	if got := credentialList(config.CredentialRefs{}); got != nil {
		t.Fatalf("empty credentialList = %v", got)
	}

	// poolKey encodes hops, user and permissions.
	key := poolKey(&host.Target{
		Address: "127.0.0.1",
		Params: host.Params{
			Port:        2222,
			User:        "buser",
			Permissions: config.Permissions{Sudo: true, AgentForward: true},
		},
		Hops: []*host.Target{{Name: "jump", Params: host.Params{User: "juser"}}},
	}, policy.ClientInfo{})
	if key.Address != "127.0.0.1" || key.Port != 2222 || key.User != "buser" || key.Path != "jump/juser" {
		t.Fatalf("poolKey = %+v", key)
	}
	if key.Permissions == "" || !strings.Contains(key.Permissions, `"sudo":true`) || !strings.Contains(key.Permissions, `"agent_forward":true`) {
		t.Fatalf("poolKey permissions = %q", key.Permissions)
	}
	if plain := poolKey(&host.Target{Address: "10.0.0.1", Params: host.Params{User: "u"}}, policy.ClientInfo{}); plain.Permissions != "" {
		t.Fatalf("plain poolKey permissions = %q", plain.Permissions)
	}

	// decide without an engine allows; requestFor falls back to the address.
	bare := New(Options{})
	if d := bare.decide(policy.ClientInfo{}, target, nil); d.Effect != policy.Allow {
		t.Fatalf("decide(nil policy) = %+v", d)
	}
	req := bare.requestFor(&host.Target{Address: "10.1.2.3", Params: host.Params{User: "u"}, Groups: []string{"g"}}, policy.ClientInfo{Kind: "cli"}, []string{"password:p", "mfa:m"})
	if req.Host.Name != "10.1.2.3" || req.Action != policy.ActionSessionOpen || req.Identity != "u" || req.Credential != "password:p,mfa:m" || len(req.Host.Groups) != 1 {
		t.Fatalf("requestFor = %+v", req)
	}
	if named := bare.requestFor(&host.Target{Name: "n", Address: "10.1.2.3"}, policy.ClientInfo{}, nil); named.Host.Name != "n" || named.Credential != "" {
		t.Fatalf("requestFor named = %+v", named)
	}
}

func TestCoverageConnectAgentSocket(t *testing.T) {
	svc := New(Options{})
	if sock, err := svc.agentSocket("/tmp/agent.sock"); err != nil || sock != "/tmp/agent.sock" {
		t.Fatalf("absolute agent socket = %q %v", sock, err)
	}
	if _, err := svc.agentSocket("relative/sock"); err == nil || !strings.Contains(err.Error(), "unsupported agent reference") {
		t.Fatalf("relative agent socket = %v", err)
	}
	t.Setenv("SSH_AUTH_SOCK", "")
	for _, ref := range []string{"default", "SSH_AUTH_SOCK"} {
		if _, err := svc.agentSocket(ref); err == nil || !strings.Contains(err.Error(), "SSH_AUTH_SOCK is empty") {
			t.Fatalf("agent %q without env = %v", ref, err)
		}
	}
	t.Setenv("SSH_AUTH_SOCK", "/tmp/env-agent.sock")
	for _, ref := range []string{"default", "SSH_AUTH_SOCK"} {
		if sock, err := svc.agentSocket(ref); err != nil || sock != "/tmp/env-agent.sock" {
			t.Fatalf("agent %q = %q %v", ref, sock, err)
		}
	}
}

func TestCoverageConnectAnswerer(t *testing.T) {
	resolver := &coverageResolver{fn: func(_ host.Target, req cred.Request) ([]byte, error) {
		switch req.Kind {
		case vault.KindToken:
			return []byte("123456"), nil
		default:
			return []byte("interactive-pass"), nil
		}
	}}
	svc := New(Options{Creds: resolver})
	hops := []*host.Target{{Name: "box", CredentialRefs: config.CredentialRefs{Interactive: "ia", MFA: "mfa"}}}
	ans := svc.answerer(0, hops)
	out, err := ans.Answer(context.Background(), "welcome", []string{"Password: ", "Verification code: ", "Banner echo"}, []bool{false, false, true})
	if err != nil {
		t.Fatalf("Answer: %v", err)
	}
	want := []string{"interactive-pass", "123456", ""}
	if strings.Join(out, "|") != strings.Join(want, "|") {
		t.Fatalf("Answer = %v, want %v", out, want)
	}
	calls := resolver.recorded()
	if len(calls) != 2 || calls[0] != "box/keyboard_interactive/mfa" || calls[1] != "box/token/mfa" {
		t.Fatalf("credential calls = %v", calls)
	}

	// Without an MFA reference a second non-echoing prompt fails.
	noMFA := []*host.Target{{Name: "box", CredentialRefs: config.CredentialRefs{Interactive: "ia"}}}
	if _, err := svc.answerer(0, noMFA).Answer(context.Background(), "", []string{"Password: ", "Verification code: "}, []bool{false, false}); err == nil || !strings.Contains(err.Error(), "no credential for question") {
		t.Fatalf("Answer without MFA = %v", err)
	}

	// Resolver errors propagate unchanged.
	resolver.fn = func(host.Target, cred.Request) ([]byte, error) { return nil, errors.New("vault locked") }
	if _, err := svc.answerer(0, hops).Answer(context.Background(), "", []string{"Password: "}, []bool{false}); err == nil || !strings.Contains(err.Error(), "vault locked") {
		t.Fatalf("Answer resolver error = %v", err)
	}

	// An all-echo prompt list needs no credentials.
	resolver.fn = nil
	resolver.mu.Lock()
	resolver.calls = nil
	resolver.mu.Unlock()
	out, err = svc.answerer(0, hops).Answer(context.Background(), "", []string{"User: "}, []bool{true})
	if err != nil || len(out) != 1 || out[0] != "" || len(resolver.recorded()) != 0 {
		t.Fatalf("Answer echo-only = %v %v calls=%v", out, err, resolver.recorded())
	}
}

func TestCoverageConnectSSHXOptions(t *testing.T) {
	resolver := &coverageResolver{fn: func(_ host.Target, req cred.Request) ([]byte, error) {
		if req.Kind == vault.KindToken {
			return []byte("certificate-bytes"), nil
		}
		return []byte("x"), nil
	}}
	var confirmed []sshx.HostKeyChallenge
	svc := New(Options{
		Creds:             resolver,
		KnownHostsFile:    "/tmp/known_hosts",
		Timeout:           3 * time.Second,
		Keepalive:         30 * time.Second,
		KeepaliveFailures: 2,
		ConfirmHostKey: func(_ context.Context, ch sshx.HostKeyChallenge) error {
			confirmed = append(confirmed, ch)
			return nil
		},
	})
	t.Setenv("SSH_AUTH_SOCK", "/tmp/default-agent.sock")
	jump := &host.Target{
		Name: "jump", Address: "10.0.0.1",
		Params:         host.Params{Port: 2200, User: "juser"},
		CredentialRefs: config.CredentialRefs{Password: "jump-pw"},
	}
	target := &host.Target{
		Name: "box", Address: "127.0.0.1",
		Params: host.Params{Port: 2222, User: "buser"},
		CredentialRefs: config.CredentialRefs{
			PrivateKey: "id-key", KeyPassphrase: "key-pass", Certificate: "cert",
			Agent: "default", Password: "pw", Interactive: "ia", MFA: "mfa",
		},
		Hops: []*host.Target{jump},
	}
	opts, err := svc.sshxOptions(context.Background(), target)
	if err != nil {
		t.Fatalf("sshxOptions: %v", err)
	}
	if opts.KnownHostsFile != "/tmp/known_hosts" || opts.Timeout != 3*time.Second || opts.Keepalive != 30*time.Second || opts.KeepaliveFailures != 2 || opts.Logger == nil {
		t.Fatalf("options not propagated: %+v", opts)
	}
	if len(opts.Jumps) != 1 || len(opts.Jumps[0].Auth) != 1 || opts.Jumps[0].Auth[0].Type != sshx.AuthPassword {
		t.Fatalf("jump auth = %+v", opts.Jumps)
	}
	if opts.Jumps[0].Host != "10.0.0.1" || opts.Jumps[0].Port != 2200 || opts.Jumps[0].User != "juser" {
		t.Fatalf("jump target = %+v", opts.Jumps[0])
	}
	if opts.Target.Host != "127.0.0.1" || opts.Target.Port != 2222 || opts.Target.User != "buser" {
		t.Fatalf("final target = %+v", opts.Target)
	}
	auth := opts.Target.Auth
	if len(auth) != 5 {
		t.Fatalf("final auth methods = %d: %+v", len(auth), auth)
	}
	if auth[0].Type != sshx.AuthPublicKey || auth[0].CredentialRef != refName(1, vault.KindPrivateKey, "id-key") || auth[0].PassphraseRef != refName(1, vault.KindKeyPassphrase, "key-pass") {
		t.Fatalf("publickey auth = %+v", auth[0])
	}
	if auth[1].Type != sshx.AuthCertificate || string(auth[1].Certificate) != "certificate-bytes" {
		t.Fatalf("certificate auth = %+v", auth[1])
	}
	if auth[2].Type != sshx.AuthAgent || auth[2].AgentSocket != "/tmp/default-agent.sock" {
		t.Fatalf("agent auth = %+v", auth[2])
	}
	if auth[3].Type != sshx.AuthPassword || auth[3].CredentialRef != refName(1, vault.KindPassword, "pw") {
		t.Fatalf("password auth = %+v", auth[3])
	}
	if auth[4].Type != sshx.AuthKeyboardInteractive || auth[4].Interactive == nil || auth[4].CredentialRef != refName(1, vault.KindKeyboardInteractive, "ia") {
		t.Fatalf("interactive auth = %+v", auth[4])
	}
	calls := resolver.recorded()
	if len(calls) != 1 || calls[0] != "box/token/ssh" {
		t.Fatalf("certificate resolver calls = %v", calls)
	}
	if opts.HostKeyConfirm == nil {
		t.Fatal("ConfirmHostKey was not wrapped")
	}
	if err := opts.HostKeyConfirm(sshx.HostKeyChallenge{Host: "127.0.0.1", Port: 2222}); err != nil || len(confirmed) != 1 {
		t.Fatalf("wrapped confirm = %v, confirmed=%v", err, confirmed)
	}

	// Certificate resolution errors surface as CREDENTIAL_LOCKED.
	resolver.fn = func(host.Target, cred.Request) ([]byte, error) { return nil, errors.New("locked") }
	if _, err := svc.sshxOptions(context.Background(), target); !errors.Is(err, errcode.ErrCredentialLocked) {
		t.Fatalf("certificate resolve error = %v", err)
	}

	// Unsupported agent references and missing env sockets fail before dialing.
	for _, ref := range []string{"relative-agent", "default-empty"} {
		bad := &host.Target{Name: "bad", Address: "127.0.0.1", CredentialRefs: config.CredentialRefs{Agent: ref}}
		if ref == "default-empty" {
			t.Setenv("SSH_AUTH_SOCK", "")
			bad.CredentialRefs.Agent = "default"
		}
		if _, err := svc.sshxOptions(context.Background(), bad); !errors.Is(err, errcode.ErrCredentialLocked) {
			t.Fatalf("agent ref %q error = %v", ref, err)
		}
	}

	// Without callbacks and with no hops the options stay minimal.
	plain := New(Options{Creds: resolver})
	resolver.fn = nil
	solo := &host.Target{Name: "solo", Address: "192.0.2.10", Params: host.Params{Port: 22, User: "solo"}, CredentialRefs: config.CredentialRefs{Password: "pw"}}
	opts, err = plain.sshxOptions(context.Background(), solo)
	if err != nil {
		t.Fatalf("sshxOptions(solo): %v", err)
	}
	if opts.HostKeyConfirm != nil || len(opts.Jumps) != 0 || len(opts.Target.Auth) != 1 {
		t.Fatalf("solo options = %+v", opts)
	}
}

func TestCoverageConnectConnectionStateAndExec(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "u", Password: "p"}}})
	raw, err := sshx.Dial(context.Background(), sshx.Options{
		Target:         sshx.Target{Host: "127.0.0.1", Port: srv.Port(), User: "u", Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "pw"}}},
		Secrets:        sshx.MapSecrets{"pw": "p"},
		KnownHostsFile: env.KnownHostsFile(),
		Timeout:        5 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial fixture: %v", err)
	}
	conn := &Connection{Conn: raw}
	if conn.Release() != nil {
		t.Fatal("Release on unpooled connection failed")
	}
	if conn.Release() != nil {
		t.Fatal("second Release must be a no-op")
	}
	if conn.Close() != nil {
		t.Fatal("Close after Release must be a no-op")
	}
	if _, err := conn.Exec(context.Background(), "true", nil); !errors.Is(err, errcode.ErrSessionExpired) {
		t.Fatalf("Exec after Release = %v", err)
	}
	if _, err := conn.StartExec(context.Background(), "true", nil); !errors.Is(err, errcode.ErrSessionExpired) {
		t.Fatalf("StartExec after Release = %v", err)
	}

	// A held connection can start a background process and close explicitly.
	raw2, err := sshx.Dial(context.Background(), sshx.Options{
		Target:         sshx.Target{Host: "127.0.0.1", Port: srv.Port(), User: "u", Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "pw"}}},
		Secrets:        sshx.MapSecrets{"pw": "p"},
		KnownHostsFile: env.KnownHostsFile(),
		Timeout:        5 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial fixture 2: %v", err)
	}
	held := &Connection{Conn: raw2}
	proc, err := held.StartExec(context.Background(), "whoami", nil)
	if err != nil {
		t.Fatalf("StartExec on held connection: %v", err)
	}
	res, err := proc.Wait()
	if err != nil || strings.TrimSpace(res.Stdout) != "u" {
		t.Fatalf("StartExec result = %+v %v", res, err)
	}
	if err := held.Close(); err != nil {
		t.Fatalf("Close held connection: %v", err)
	}
	if err := held.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}
