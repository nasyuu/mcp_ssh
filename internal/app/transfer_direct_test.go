package app_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"mssh/internal/app"
	"mssh/internal/approval"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/sshtest"
	"mssh/internal/vault"
)

// directFixture is two isolated SSH servers addressed by the daemon: the
// source authenticates with a password, the destination only accepts the
// private key held by the daemon's vault, which the direct channel must reach
// through agent forwarding instead of copying it to either host (Q89).
type directFixture struct {
	fixture          *fixture
	srcEnv, dstEnv   *sshtest.Env
	srcSrv, dstSrv   *sshtest.Server
	srcHome, dstHome string
	keyPEM           []byte
	keyBody          string
}

func newDirectFixture(t *testing.T, extra string) *directFixture {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(block)
	srcEnv := sshtest.NewEnv(t)
	dstEnv := sshtest.NewEnv(t)
	srcSrv := srcEnv.Start(t, sshtest.Options{
		Hostname: "src",
		Users:    []sshtest.User{{Name: "ops", Password: "src-pass"}},
	})
	dstSrv := dstEnv.Start(t, sshtest.Options{
		Hostname: "dst",
		Users:    []sshtest.User{{Name: "ops", PublicKey: sshPub}},
	})
	dataDir := t.TempDir()
	writeFile(t, dataDir, "config.yaml", `
version: 1
mode: operations
credential_store:
  backend: file
hosts:
  - name: src
    address: 127.0.0.1
    port: `+strconv.Itoa(srcSrv.Port())+`
    user: ops
    credentials:
      password: src-pw
  - name: dst
    address: 127.0.0.1
    port: `+strconv.Itoa(dstSrv.Port())+`
    user: ops
    credentials:
      private_key: dst-key
`+extra)
	lines := append(srcEnv.KnownHostsLines(), dstEnv.KnownHostsLines()...)
	writeFile(t, dataDir, "known_hosts", strings.Join(lines, "\n")+"\n")
	ctx := context.Background()
	st, err := vault.Open(ctx, dataDir, vault.BackendFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Unlock(ctx, []byte(masterPass)); err != nil {
		t.Fatal(err)
	}
	if err := st.Put(ctx, vault.Ref{Name: "src-pw", Kind: vault.KindPassword, Target: "src", User: "ops", Stage: "ssh"}, []byte("src-pass")); err != nil {
		t.Fatal(err)
	}
	if err := st.Put(ctx, vault.Ref{Name: "dst-key", Kind: vault.KindPrivateKey, Target: "dst", User: "ops", Stage: "ssh"}, keyPEM); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	loader := config.NewLoader(config.LoaderOptions{DataDir: dataDir})
	cfg, err := config.NewManager(config.ManagerOptions{Loader: loader})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	// The fixture's shared ssh shim forces password authentication for
	// interactive second-hop tests; the source side of a direct transfer needs
	// the real client so the forwarded agent can satisfy the destination's
	// public-key policy.
	sshPath, err := exec.LookPath("ssh")
	if err != nil {
		t.Fatal(err)
	}
	writeBin(t, srcEnv, "ssh", "#!/bin/sh\nexec "+testShellQuote(sshPath)+" \"$@\"\n")
	return &directFixture{
		fixture: &fixture{env: srcEnv, srv: srcSrv, dataDir: dataDir, cfg: cfg,
			human: policy.ClientInfo{Kind: "cli", Name: "tester", Human: true},
			agent: policy.ClientInfo{Kind: "mcp", Name: "agent-a"}},
		srcEnv: srcEnv, dstEnv: dstEnv, srcSrv: srcSrv, dstSrv: dstSrv,
		srcHome: filepath.Join(srcEnv.Root(), "home", "ops"),
		dstHome: filepath.Join(dstEnv.Root(), "home", "ops"),
		keyPEM:  keyPEM, keyBody: strings.Split(string(keyPEM), "\n")[1],
	}
}

func testShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func writeBin(t *testing.T, env *sshtest.Env, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(env.Root(), "bin", name), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func unlockDirect(t *testing.T, df *directFixture) *app.App {
	t.Helper()
	a := openApp(t, df.fixture)
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	return a
}

func directRequest(src, dst string) app.TransferCopyRequest {
	return app.TransferCopyRequest{
		Source:      app.Target{Host: "src", Path: src},
		Destination: app.Target{Host: "dst", Path: dst},
		Protocol:    "direct",
	}
}

func directStages(dstDir string) []string {
	matches, _ := filepath.Glob(filepath.Join(dstDir, ".mssh-direct-*"))
	return matches
}

func agentDirs(env *sshtest.Env) []string {
	matches, _ := filepath.Glob(filepath.Join(env.Root(), "mssh-agent-*"))
	return matches
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func assertNoCredentialLeak(t *testing.T, needles []string, roots ...string) {
	t.Helper()
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil || info.Size() > 1<<20 {
				return nil
			}
			data, rerr := os.ReadFile(p)
			if rerr != nil {
				return nil
			}
			for _, needle := range needles {
				if needle != "" && bytes.Contains(data, []byte(needle)) {
					t.Errorf("credential material %q leaked to %s", needle, p)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestDirectTransferNeedsOwnApprovalAndUsesForwardedAgent(t *testing.T) {
	df := newDirectFixture(t, "")
	ctx := context.Background()
	a := unlockDirect(t, df)
	payload := bytes.Repeat([]byte("direct-payload-"), 512)
	sum := sha256.Sum256(payload)
	src := filepath.Join(df.srcHome, "direct in.bin")
	if err := os.WriteFile(src, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(src, 0o640); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(df.dstHome, "direct out.bin")
	req := directRequest(src, dst)
	req.PreserveMode = true

	// The baseline still allows file.transfer for operations; direct transfer
	// is a different action and must queue its own approval (Q89, Q91, Q96).
	_, err := a.Files().TransferCopy(ctx, df.fixture.agent, req)
	var need *app.ApprovalRequiredError
	if !errors.As(err, &need) || need.ApprovalID == "" {
		t.Fatalf("first direct call error = %v, want approval required", err)
	}
	if need.Item.Action != "file.direct_transfer" {
		t.Fatalf("approval action = %q, want file.direct_transfer", need.Item.Action)
	}
	if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
		t.Fatalf("destination exists before approval: %v", serr)
	}
	if _, err := a.Approvals().Decide(ctx, need.ApprovalID, approval.Approver{ID: "boss", Human: true}, true, "ok"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	req.ApprovalID = need.ApprovalID
	res, err := a.Files().TransferCopy(ctx, df.fixture.agent, req)
	if err != nil {
		t.Fatalf("direct transfer: %v", err)
	}
	if res.Result.Bytes != int64(len(payload)) || res.Result.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("direct result = %+v", res.Result)
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("destination content mismatch: %v", err)
	}
	if st, err := os.Stat(dst); err != nil || st.Mode().Perm() != 0o640 {
		t.Fatalf("preserved mode = %v (%v), want 0640", st.Mode().Perm(), err)
	}

	// Replaying the consumed approval must fail before touching a new target.
	replay := directRequest(src, filepath.Join(df.dstHome, "replayed.bin"))
	replay.ApprovalID = need.ApprovalID
	if _, err := a.Files().TransferCopy(ctx, df.fixture.agent, replay); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("approval replay error = %v, want PERMISSION_DENIED", err)
	}
	if _, serr := os.Stat(filepath.Join(df.dstHome, "replayed.bin")); !os.IsNotExist(serr) {
		t.Fatalf("replayed transfer created a file: %v", serr)
	}

	// The private key and source password must never be written to either
	// host, and the forwarded agent socket must be removed after the session.
	assertNoCredentialLeak(t, []string{"BEGIN OPENSSH PRIVATE KEY", df.keyBody, "src-pass"}, df.srcEnv.Root(), df.dstEnv.Root())
	waitUntil(t, "agent socket cleanup", func() bool { return len(agentDirs(df.srcEnv)) == 0 })
	if stages := directStages(df.dstHome); len(stages) != 0 {
		t.Fatalf("staging files left behind: %v", stages)
	}
}

func TestDirectTransferAuthorisesEachEndpointSeparately(t *testing.T) {
	ctx := context.Background()
	srcName := "direct-auth-src.bin"
	dstName := "direct-auth-dst.bin"

	t.Run("destination deny is final after source approval", func(t *testing.T) {
		df := newDirectFixture(t, `
policies:
  - name: deny-dst-direct
    effect: deny
    match:
      actions: [file.direct_transfer]
      hosts: [dst]
`)
		a := unlockDirect(t, df)
		src := filepath.Join(df.srcHome, srcName)
		if err := os.WriteFile(src, []byte("must-not-arrive"), 0o600); err != nil {
			t.Fatal(err)
		}
		var asked int
		a.SetConfirmHuman(func(_ context.Context, _ policy.ClientInfo, subj app.Subject) (bool, error) {
			asked++
			if subj.Action != "file.direct_transfer" {
				t.Errorf("confirmed action = %q", subj.Action)
			}
			return true, nil
		})
		dst := filepath.Join(df.dstHome, dstName)
		_, err := a.Files().TransferCopy(ctx, df.fixture.human, directRequest(src, dst))
		if errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("destination deny error = %v, want PERMISSION_DENIED", err)
		}
		if asked != 1 {
			t.Fatalf("human confirmations = %d, want 1 (source only)", asked)
		}
		if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
			t.Fatalf("destination created despite deny: %v", serr)
		}
	})

	t.Run("source deny stops before any approval", func(t *testing.T) {
		df := newDirectFixture(t, `
policies:
  - name: deny-src-direct
    effect: deny
    match:
      actions: [file.direct_transfer]
      hosts: [src]
`)
		a := unlockDirect(t, df)
		src := filepath.Join(df.srcHome, srcName)
		if err := os.WriteFile(src, []byte("must-not-leave"), 0o600); err != nil {
			t.Fatal(err)
		}
		var asked int
		a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) {
			asked++
			return true, nil
		})
		dst := filepath.Join(df.dstHome, dstName)
		_, err := a.Files().TransferCopy(ctx, df.fixture.human, directRequest(src, dst))
		if errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("source deny error = %v, want PERMISSION_DENIED", err)
		}
		if asked != 0 {
			t.Fatalf("human confirmations = %d, want 0", asked)
		}
		if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
			t.Fatalf("destination created despite deny: %v", serr)
		}
	})
}

func TestDirectTransferRejectsUnsupportedRequests(t *testing.T) {
	df := newDirectFixture(t, "")
	ctx := context.Background()
	a := unlockDirect(t, df)
	local := filepath.Join(t.TempDir(), "local.bin")
	if err := os.WriteFile(local, []byte("local-only"), 0o600); err != nil {
		t.Fatal(err)
	}
	remoteSrc := filepath.Join(df.srcHome, "reject-src.bin")
	if err := os.WriteFile(remoteSrc, []byte("remote-source"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(df.dstHome, "reject-dst.bin")
	var asked int
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) {
		asked++
		return true, nil
	})
	cases := []struct {
		name string
		mod  func(*app.TransferCopyRequest)
	}{
		{"local source", func(r *app.TransferCopyRequest) { r.Source = app.Target{Path: local} }},
		{"same host", func(r *app.TransferCopyRequest) { r.Destination.Host = "src" }},
		{"session source", func(r *app.TransferCopyRequest) { r.Source.Session = "web-1" }},
		{"container destination", func(r *app.TransferCopyRequest) { r.Destination.Container = "web" }},
		{"pod destination", func(r *app.TransferCopyRequest) { r.Destination.Pod = "web-0" }},
		{"resume", func(r *app.TransferCopyRequest) { r.Resume = true }},
		{"retry", func(r *app.TransferCopyRequest) { r.Retry = 1 }},
		{"async", func(r *app.TransferCopyRequest) { r.Async = true }},
		{"max bytes", func(r *app.TransferCopyRequest) { r.MaxBytes = 1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := directRequest(remoteSrc, dst)
			tc.mod(&req)
			_, err := a.Files().TransferCopy(ctx, df.fixture.human, req)
			if errcode.Code(err) != errcode.CodeCapabilityUnavailable {
				t.Fatalf("error = %v, want CAPABILITY_UNAVAILABLE", err)
			}
			if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
				t.Fatalf("rejected transfer created destination: %v", serr)
			}
		})
	}
	if asked != 0 {
		t.Fatalf("human confirmations = %d, want 0 before validation", asked)
	}
}

func TestDirectTransferKeepsExistingDestinationAndCleansStaging(t *testing.T) {
	df := newDirectFixture(t, "")
	ctx := context.Background()
	a := unlockDirect(t, df)
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })
	payload := []byte("new-direct-content")
	src := filepath.Join(df.srcHome, "overwrite.bin")
	if err := os.WriteFile(src, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(src, old, old); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(df.dstHome, "existing.bin")
	if err := os.WriteFile(dst, []byte("keep-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Files().TransferCopy(ctx, df.fixture.human, directRequest(src, dst)); errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("existing destination error = %v, want FILE_CONFLICT", err)
	}
	if got, err := os.ReadFile(dst); err != nil || string(got) != "keep-me" {
		t.Fatalf("existing destination changed: %q, %v", got, err)
	}
	if stages := directStages(df.dstHome); len(stages) != 0 {
		t.Fatalf("staging files after conflict: %v", stages)
	}

	req := directRequest(src, dst)
	req.Overwrite = true
	req.PreserveMode = true
	req.PreserveTime = true
	res, err := a.Files().TransferCopy(ctx, df.fixture.human, req)
	if err != nil {
		t.Fatalf("overwrite transfer: %v", err)
	}
	if !res.Result.Overwritten {
		t.Fatal("result does not report the overwrite")
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("overwritten content mismatch: %v", err)
	}
	st, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("preserved mode = %v, want 0600", st.Mode().Perm())
	}
	if diff := st.ModTime().Sub(old); diff < -time.Second || diff > time.Second {
		t.Fatalf("preserved time off by %v", diff)
	}
	if stages := directStages(df.dstHome); len(stages) != 0 {
		t.Fatalf("staging files after success: %v", stages)
	}
	waitUntil(t, "agent socket cleanup", func() bool { return len(agentDirs(df.srcEnv)) == 0 })
}

func realRsync(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("rsync")
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDirectTransferFailureCleansStagingWithoutReplay(t *testing.T) {
	df := newDirectFixture(t, "")
	ctx := context.Background()
	a := unlockDirect(t, df)
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })
	src := filepath.Join(df.srcHome, "failing.bin")
	if err := os.WriteFile(src, []byte("will-fail-after-copy"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(df.dstHome, "failing-out.bin")
	counter := filepath.Join(t.TempDir(), "rsync.calls")
	// The wrapper copies successfully and then reports a failure, as a dropped
	// connection or a remote disk error would after staging began.
	writeBin(t, df.srcEnv, "rsync", "#!/bin/sh\nprintf 'call\\n' >> "+testShellQuote(counter)+"\n"+testShellQuote(realRsync(t))+" \"$@\"\nexit 23\n")
	_, err := a.Files().TransferCopy(ctx, df.fixture.human, directRequest(src, dst))
	if err == nil {
		t.Fatal("direct transfer with failing rsync succeeded")
	}
	calls, rerr := os.ReadFile(counter)
	if rerr != nil || strings.Count(string(calls), "call") != 1 {
		t.Fatalf("rsync calls = %q (%v), want exactly one (no automatic replay)", calls, rerr)
	}
	if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
		t.Fatalf("failed transfer left a destination: %v", serr)
	}
	if stages := directStages(df.dstHome); len(stages) != 0 {
		t.Fatalf("staging files after failure: %v", stages)
	}
	waitUntil(t, "agent socket cleanup", func() bool { return len(agentDirs(df.srcEnv)) == 0 })
}

func TestDirectTransferSourceChangeIsRefused(t *testing.T) {
	df := newDirectFixture(t, "")
	ctx := context.Background()
	a := unlockDirect(t, df)
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })
	src := filepath.Join(df.srcHome, "changing.bin")
	if err := os.WriteFile(src, []byte("original-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(df.dstHome, "changing-out.bin")
	// Change the source after the pre-transfer digest was computed but before
	// rsync reads it; the post-transfer digest must refuse the result (Q87).
	writeBin(t, df.srcEnv, "rsync", "#!/bin/sh\nprintf 'changed' >> "+testShellQuote(src)+"\n"+testShellQuote(realRsync(t))+" \"$@\"\n")
	_, err := a.Files().TransferCopy(ctx, df.fixture.human, directRequest(src, dst))
	if errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("source change error = %v, want FILE_CONFLICT", err)
	}
	if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
		t.Fatalf("changed source still produced a destination: %v", serr)
	}
	if stages := directStages(df.dstHome); len(stages) != 0 {
		t.Fatalf("staging files after source change: %v", stages)
	}
}

func TestDirectTransferCancelCleansStagingWithoutReplay(t *testing.T) {
	df := newDirectFixture(t, "")
	a := unlockDirect(t, df)
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })
	src := filepath.Join(df.srcHome, "cancel.bin")
	if err := os.WriteFile(src, []byte("honoured-cancel"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(df.dstHome, "cancel-out.bin")
	counter := filepath.Join(t.TempDir(), "rsync.calls")
	writeBin(t, df.srcEnv, "rsync", "#!/bin/sh\nprintf 'call\\n' >> "+testShellQuote(counter)+"\n"+testShellQuote(realRsync(t))+" \"$@\"\nexec sleep 30\n")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := a.Files().TransferCopy(ctx, df.fixture.human, directRequest(src, dst))
		done <- err
	}()
	waitUntil(t, "staging file before cancel", func() bool { return len(directStages(df.dstHome)) > 0 })
	cancel()
	select {
	case err := <-done:
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled transfer error = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelled transfer did not return")
	}
	if calls, err := os.ReadFile(counter); err != nil || strings.Count(string(calls), "call") != 1 {
		t.Fatalf("rsync calls = %q (%v), want exactly one", calls, err)
	}
	waitUntil(t, "staging cleanup after cancel", func() bool { return len(directStages(df.dstHome)) == 0 })
	if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
		t.Fatalf("cancelled transfer created destination: %v", serr)
	}
	waitUntil(t, "agent socket cleanup", func() bool { return len(agentDirs(df.srcEnv)) == 0 })
}

func TestDirectTransferConcurrentCopies(t *testing.T) {
	df := newDirectFixture(t, "")
	ctx := context.Background()
	a := unlockDirect(t, df)
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })

	t.Run("different destinations", func(t *testing.T) {
		type job struct{ src, dst, body string }
		jobs := []job{
			{filepath.Join(df.srcHome, "concurrent-a.bin"), filepath.Join(df.dstHome, "concurrent-a.bin"), strings.Repeat("alpha", 1024)},
			{filepath.Join(df.srcHome, "concurrent-b.bin"), filepath.Join(df.dstHome, "concurrent-b.bin"), strings.Repeat("bravo", 1024)},
		}
		for _, j := range jobs {
			if err := os.WriteFile(j.src, []byte(j.body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		var wg sync.WaitGroup
		errs := make(chan error, len(jobs))
		for _, j := range jobs {
			wg.Add(1)
			go func(j job) {
				defer wg.Done()
				_, err := a.Files().TransferCopy(ctx, df.fixture.human, directRequest(j.src, j.dst))
				errs <- err
			}(j)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("concurrent direct transfer: %v", err)
			}
		}
		for _, j := range jobs {
			got, err := os.ReadFile(j.dst)
			if err != nil || string(got) != j.body {
				t.Fatalf("concurrent destination %s mismatch: %v", j.dst, err)
			}
		}
	})

	t.Run("same destination without overwrite", func(t *testing.T) {
		srcA := filepath.Join(df.srcHome, "race-a.bin")
		srcB := filepath.Join(df.srcHome, "race-b.bin")
		bodyA := strings.Repeat("first", 1024)
		bodyB := strings.Repeat("second", 1024)
		if err := os.WriteFile(srcA, []byte(bodyA), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(srcB, []byte(bodyB), 0o600); err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(df.dstHome, "race-dst.bin")
		var wg sync.WaitGroup
		results := make(chan error, 2)
		for _, src := range []string{srcA, srcB} {
			wg.Add(1)
			go func(src string) {
				defer wg.Done()
				_, err := a.Files().TransferCopy(ctx, df.fixture.human, directRequest(src, dst))
				results <- err
			}(src)
		}
		wg.Wait()
		close(results)
		var okCount, conflictCount int
		for err := range results {
			switch {
			case err == nil:
				okCount++
			case errcode.Code(err) == errcode.CodeFileConflict:
				conflictCount++
			default:
				t.Fatalf("same-destination direct transfer: %v", err)
			}
		}
		if okCount != 1 || conflictCount != 1 {
			t.Fatalf("same-destination results: %d successes, %d conflicts; want 1 and 1", okCount, conflictCount)
		}
		got, err := os.ReadFile(dst)
		if err != nil || (string(got) != bodyA && string(got) != bodyB) {
			t.Fatalf("racing destination content is mixed or missing: %v", err)
		}
		if stages := directStages(df.dstHome); len(stages) != 0 {
			t.Fatalf("staging files after concurrent transfers: %v", stages)
		}
	})
	waitUntil(t, "agent socket cleanup", func() bool { return len(agentDirs(df.srcEnv)) == 0 })
}
