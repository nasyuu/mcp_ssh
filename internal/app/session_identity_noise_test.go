package app_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/termx"
	"mssh/internal/transfer"
)

// noisyIdentityProbe makes the interactive shell print the exact cosmetic
// diagnostic bash 3.2 sometimes emits for a child process group before the
// output of whoami and hostname. The combined identity probe then contains the
// diagnostic both in front of the first line and between real output lines.
const noisyIdentityProbe = `whoami() { printf 'sh: child setpgid (11 to 12): Operation not permitted\n'; command whoami "$@"; }
hostname() { printf 'sh: child setpgid (13 to 13): Operation not permitted\n'; command hostname "$@"; }`

// TestSessionIdentityProbeIgnoresInterleavedSetpgidNoise is the deterministic
// regression for the loaded-run identity failures (D2/D3) and for the upload
// cancellation cleanup that relies on the same identity check (D4).
func TestSessionIdentityProbeIgnoresInterleavedSetpgidNoise(t *testing.T) {
	f := newFixtureWithSFTP(t, "", "operations", false)
	a := openApp(t, f)
	ctx := t.Context()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	s, err := a.NewSession(ctx, app.SessionRequest{Spec: "node", Client: f.human})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := a.Sessions().Get(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sessions().AcquireControl(s.ID, f.human); err != nil {
		t.Fatal(err)
	}
	res, err := sess.Shell().Run(ctx, noisyIdentityProbe, termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("install noisy identity probe: %v %+v", err, res)
	}
	// Guard the fixture: the compound probe must really emit the diagnostic
	// between the identity lines (visible in the raw terminal history, even
	// though every Run result strips it now), otherwise this regression
	// proves nothing.
	probe, err := sess.Shell().Run(ctx, "whoami; hostname; pwd", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("identity probe: %v", err)
	}
	if strings.Contains(probe.Output, "setpgid") {
		t.Fatalf("Run output was not stripped: %q", probe.Output)
	}
	recent := strings.ReplaceAll(string(sess.Shell().Recent()), "\r", "")
	if !strings.Contains(recent, "ops\nsh: child setpgid") {
		t.Fatalf("fixture did not interleave the diagnostic in the raw terminal stream: %q", probe.Output)
	}

	payload := bytes.Repeat([]byte("0123456789abcdef"), 65536) // 1 MiB
	src := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(src, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(f.env.Root(), "home", "ops", "quiet-target")
	local := app.Target{Path: src}
	remote := app.Target{Host: "node", Session: string(s.ID), Path: "/quiet-target"}

	// The login-layer guard verifies the live identity. It must accept the
	// noisy but genuine identity instead of treating the diagnostic as host.
	if _, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{Source: local, Destination: remote}); err != nil {
		t.Fatalf("sync upload guarded by identity probe: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("uploaded content mismatch: %v", err)
	}

	// A running cancellation cleans the partial file only after the same
	// guard succeeds; a mis-parsed identity used to leave it behind and mark
	// the job "cleanup incomplete".
	r, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{Source: local, Destination: remote, Async: true, RateLimit: 131072, Overwrite: true})
	if err != nil || r.Job == nil {
		t.Fatalf("submit: %v", err)
	}
	id := r.Job.ID
	deadline := time.Now().Add(30 * time.Second)
	for {
		j, e := a.TransferJob(id)
		if e != nil {
			t.Fatal(e)
		}
		if j.Status == transfer.StatusFailed || j.Status == transfer.StatusCompleted {
			t.Fatalf("job ended before pause: %+v", j)
		}
		if j.Status == transfer.StatusRunning && j.Bytes >= 65536 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timeout waiting for a running upload")
		}
		time.Sleep(10 * time.Millisecond)
	}
	j, err := a.PauseTransferJob(id)
	if err != nil || j.Status != transfer.StatusPaused {
		t.Fatalf("pause: %+v %v", j, err)
	}
	parts, err := filepath.Glob(dst + ".mssh-part-*")
	if err != nil || len(parts) != 1 {
		t.Fatalf("paused upload partial: %v %v", parts, err)
	}
	j, err = a.CancelTransferJob(id)
	if err != nil || j.Status != transfer.StatusCancelled {
		t.Fatalf("cancel: %+v %v", j, err)
	}
	parts, err = filepath.Glob(dst + ".mssh-part-*")
	if err != nil || len(parts) != 0 || strings.Contains(j.Error, "cleanup incomplete") {
		t.Fatalf("cleanup after cancel: parts=%v err=%q job=%+v", parts, j.Error, j)
	}
}
