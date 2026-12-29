package app_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/transfer"
)

// TestSwitchedSessionCloseoutLayerExit verifies that leaving the su layer
// returns to the explicitly named login layer only: a switched-layer user is
// refused after exit and the login identity is never used as a silent
// fallback (08.3 Q90).
func TestSwitchedSessionCloseoutLayerExit(t *testing.T) {
	f, a, sid := setupSwitchedEdit(t)
	ctx := t.Context()

	appFile := switchedPath(t, f, "closeout-exit.txt")
	if err := os.WriteFile(appFile, []byte("appuser-closeout\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	opsDir := filepath.Join(f.env.Root(), "home", "ops")
	if err := os.MkdirAll(opsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if real, rerr := filepath.EvalSymlinks(opsDir); rerr != nil {
		t.Fatal(rerr)
	} else {
		opsDir = real
	}
	opsFile := filepath.Join(opsDir, "closeout-shared.txt")
	if err := os.WriteFile(opsFile, []byte("ops-visible\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	preview := func(t *testing.T, target app.Target) error {
		t.Helper()
		_, err := a.Files().Preview(ctx, f.human, app.FilePreviewRequest{Target: target, Mode: "head"})
		return err
	}
	appUser := app.Target{Host: "node", Session: sid, User: "appuser", Path: appFile}
	opsTarget := app.Target{Host: "node", Session: sid, User: "appuser", Path: opsFile}
	if err := preview(t, appUser); err != nil {
		t.Fatalf("switched preview before exit: %v", err)
	}

	s, err := a.Sessions().Get(session.ID(sid))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ExitLayer(ctx); err != nil {
		t.Fatalf("exit layer: %v", err)
	}
	if layers := s.Layers(); len(layers) != 1 || layers[0].User != "ops" {
		t.Fatalf("after exit layers: %+v", layers)
	}
	// The switched user is refused; neither the appuser file nor a file the
	// login user can read is served under the old layer identity.
	if err := preview(t, appUser); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("switched preview after exit: %v", err)
	}
	if err := preview(t, opsTarget); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("switched preview of readable file after exit: %v", err)
	}
	// The explicit login-layer target still works without any layer user.
	// Session SFTP paths are relative to the login user's home.
	loginTarget := app.Target{Host: "node", Session: sid, Path: "/closeout-shared.txt"}
	if err := preview(t, loginTarget); err != nil {
		t.Fatalf("login-layer preview after exit: %v", err)
	}
	// A transfer naming appuser is refused and nothing is written.
	localSrc := filepath.Join(t.TempDir(), "local.bin")
	if err := os.WriteFile(localSrc, []byte("no-fallback-payload\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fallbackDest := filepath.Join(opsDir, "closeout-fallback.txt")
	_, err = a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source: app.Target{Path: localSrc}, Destination: app.Target{Host: "node", Session: sid, User: "appuser", Path: fallbackDest}, Overwrite: true,
	})
	if errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("switched transfer after exit: %v", err)
	}
	if _, serr := os.Stat(fallbackDest); !os.IsNotExist(serr) {
		t.Fatalf("fallback wrote destination: %v", serr)
	}

	// Re-entering the layer restores access under the verified identity.
	if err := s.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "appuser", CredentialRef: "app-pw"}); err != nil {
		t.Fatalf("re-enter layer: %v", err)
	}
	if err := preview(t, appUser); err != nil {
		t.Fatalf("switched preview after re-enter: %v", err)
	}

	// A layer change between approval confirmation and replacement refuses
	// the stale approval and leaves the content and directory untouched.
	const original = "closeout-original\n"
	if err := os.WriteFile(appFile, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	a.SetConfirmHuman(func(cctx context.Context, c policy.ClientInfo, _ app.Subject) (bool, error) {
		if err := s.ExitLayer(cctx); err != nil {
			return false, err
		}
		return c.Human, nil
	})
	_, err = a.Files().Edit(ctx, f.human, app.FileEditRequest{Target: appUser, Overwrite: true, Content: []byte("should-not-replace\n")})
	if err == nil {
		t.Fatal("stale layer approval replaced the file")
	}
	if b, rerr := os.ReadFile(appFile); rerr != nil || string(b) != original {
		t.Fatalf("stale layer approval changed file: %q %v", b, rerr)
	}
	if tmp, _ := filepath.Glob(filepath.Join(filepath.Dir(appFile), ".mssh-layer.*")); len(tmp) != 0 {
		t.Fatalf("stale layer approval leaked temp files: %v", tmp)
	}
	if layers := s.Layers(); len(layers) != 1 {
		t.Fatalf("layer not exited: %+v", layers)
	}
}

// TestSwitchedSessionCloseoutReconnect verifies disconnect, reconnect without
// replaying deeper layers, re-entry and both-end refusal (08.3 Q90 Q96).
func TestSwitchedSessionCloseoutReconnect(t *testing.T) {
	f, a, sid := setupSwitchedEdit(t)
	ctx := t.Context()

	payload := switchedLayerPayload()
	payload = append(payload, bytes.Repeat(payload, 31)...)
	localSrc := filepath.Join(t.TempDir(), "reconnect.bin")
	if err := os.WriteFile(localSrc, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	dst := switchedPath(t, f, "closeout-reconnect.bin")
	res, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source: app.Target{Path: localSrc}, Destination: app.Target{Host: "node", Session: sid, User: "appuser", Path: dst},
		Overwrite: true, Async: true, RateLimit: 32 << 10, Label: "closeout-reconnect",
	})
	if err != nil || res.Job == nil {
		t.Fatalf("async submit: %v %+v", err, res)
	}
	jobID := res.Job.ID
	waitTransferJob(t, a, jobID, func(j transfer.Job) bool { return j.Status == transfer.StatusRunning }, 10*time.Second)

	s, err := a.Sessions().Get(session.ID(sid))
	if err != nil {
		t.Fatal(err)
	}
	f.srv.DropConnections()
	waitTransferJob(t, a, jobID, finishedJob, 15*time.Second)
	job, err := a.TransferJob(jobID)
	if err != nil || job.Status != transfer.StatusFailed {
		t.Fatalf("job after disconnect: %+v %v", job, err)
	}
	if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
		t.Fatalf("disconnect published destination: %v", serr)
	}
	deadline := time.Now().Add(10 * time.Second)
	for s.Status() != session.StatusReconnecting && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if s.Status() != session.StatusReconnecting {
		t.Fatalf("session did not enter reconnecting: %s", s.Status())
	}
	rep, err := a.Sessions().Reconnect(ctx, session.ID(sid), nil)
	if err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	if !rep.Reconnected || rep.ContextRestored || !strings.Contains(rep.Detail, "deeper layer") {
		t.Fatalf("reconnect report: %+v", rep)
	}
	if layers := s.Layers(); len(layers) != 1 || layers[0].User != "ops" {
		t.Fatalf("reconnect restored a deeper layer: %+v", layers)
	}
	// After reconnect the switched user is refused and nothing is written
	// even to a path the login user could write.
	_, err = a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source: app.Target{Path: localSrc}, Destination: app.Target{Host: "node", Session: sid, User: "appuser", Path: dst}, Overwrite: true,
	})
	if errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("switched transfer after reconnect: %v", err)
	}
	if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
		t.Fatalf("reconnect fallback wrote destination: %v", serr)
	}
	if _, err := a.Files().Edit(ctx, f.human, app.FileEditRequest{Target: app.Target{Host: "node", Session: sid, User: "appuser", Path: switchedPath(t, f, "closeout-edit.bin")}, Overwrite: true, Content: []byte("no\n")}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("switched edit after reconnect: %v", err)
	}
	if _, serr := os.Stat(switchedPath(t, f, "closeout-edit.bin")); !os.IsNotExist(serr) {
		t.Fatalf("reconnect fallback created file: %v", serr)
	}
	// The explicit login layer remains usable, without borrowing its identity.
	opsDir := filepath.Join(f.env.Root(), "home", "ops")
	if err := os.MkdirAll(opsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if real, rerr := filepath.EvalSymlinks(opsDir); rerr != nil {
		t.Fatal(rerr)
	} else {
		opsDir = real
	}
	loginDst := "/closeout-login.bin"
	if _, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source: app.Target{Path: localSrc}, Destination: app.Target{Host: "node", Session: sid, Path: loginDst}, Overwrite: true,
	}); err != nil {
		t.Fatalf("explicit login-layer transfer: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(opsDir, "closeout-login.bin")); err != nil || !bytes.Equal(b, payload) {
		t.Fatalf("login-layer content: %v", err)
	}

	// The failed job's pin predates the reconnect; resuming it must not
	// borrow the re-validated session.
	jb, rerr := a.ResumeTransferJob(jobID)
	if rerr == nil {
		if jb, err = a.TransferJob(jobID); err != nil {
			t.Fatal(err)
		}
		if !finishedJob(jb) {
			jb = waitTransferJob(t, a, jobID, finishedJob, 15*time.Second)
		}
		if jb.Status != transfer.StatusFailed {
			t.Fatalf("resumed stale job: %+v", jb)
		}
	}
	if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
		t.Fatalf("stale job wrote after reconnect: %v", serr)
	}

	// Re-entering layers with the bound credential restores the switched
	// identity and a fresh transfer verifies end to end.
	if err := s.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "appuser", CredentialRef: "app-pw"}); err != nil {
		t.Fatalf("re-enter after reconnect: %v", err)
	}
	sum := sha256Hex(t, payload)
	res2, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source: app.Target{Path: localSrc}, Destination: app.Target{Host: "node", Session: sid, User: "appuser", Path: dst}, Overwrite: true,
	})
	if err != nil || res2.Result.SHA256 != sum || res2.Result.Bytes != int64(len(payload)) {
		t.Fatalf("re-enter upload: %v %+v", err, res2)
	}
	if got, err := os.ReadFile(dst); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("re-enter content: %v", err)
	}
	// Both endpoints still refuse an unverified layer user after re-entry.
	badDst := switchedPath(t, f, "closeout-bad-endpoint.bin")
	if _, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source: app.Target{Host: "node", Session: sid, User: "appuser", Path: dst}, Destination: app.Target{Host: "node", Session: sid, User: "ops", Path: badDst}, Overwrite: true,
	}); err == nil {
		t.Fatal("relay accepted an unverified destination user")
	}
	if _, serr := os.Stat(badDst); !os.IsNotExist(serr) {
		t.Fatalf("refused relay wrote destination: %v", serr)
	}
}

// TestSwitchedSessionCloseoutCancel cancels a rate-limited sync transfer in
// flight and verifies that the destination is not published and the stage is
// removed while the verified layer remains usable (08.3 Q90).
func TestSwitchedSessionCloseoutCancel(t *testing.T) {
	f, a, sid := setupSwitchedEdit(t)
	ctx := t.Context()

	payload := switchedLayerPayload()
	localSrc := filepath.Join(t.TempDir(), "cancel.bin")
	if err := os.WriteFile(localSrc, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	dst := switchedPath(t, f, "closeout-cancel.bin")
	tctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		_, err := a.Files().TransferCopy(tctx, f.human, app.TransferCopyRequest{
			Source: app.Target{Path: localSrc}, Destination: app.Target{Host: "node", Session: sid, User: "appuser", Path: dst},
			Overwrite: true, RateLimit: 8 << 10,
		})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("transfer finished before cancellation: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled transfer succeeded")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("cancelled transfer did not stop")
	}
	leftover, _ := filepath.Glob(dst + "*")
	if len(leftover) != 0 {
		t.Fatalf("cancelled transfer left files: %v", leftover)
	}
	// The verified layer still works after the cancellation.
	smallSrc := filepath.Join(t.TempDir(), "after-cancel.bin")
	if err := os.WriteFile(smallSrc, []byte("after-cancel\x00binary\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	after := switchedPath(t, f, "closeout-after-cancel.bin")
	if _, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source: app.Target{Path: smallSrc}, Destination: app.Target{Host: "node", Session: sid, User: "appuser", Path: after}, Overwrite: true,
	}); err != nil {
		t.Fatalf("transfer after cancel: %v", err)
	}
	if got, err := os.ReadFile(after); err != nil || string(got) != "after-cancel\x00binary\n" {
		t.Fatalf("content after cancel: %v", err)
	}
}
