package app_test

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/audit"
	"mssh/internal/errcode"
	"mssh/internal/session"
	"mssh/internal/transfer"
)

// switchedLayerPayload is a synthetic binary payload with NULs, newlines,
// ESC bytes and a distinctive marker so content leaks are easy to spot.
func switchedLayerPayload() []byte {
	payload := []byte("marker-switched-transfer-9f3a\x00binary\n")
	payload = append(payload, bytes.Repeat([]byte{0x00, 0xff, 0x7f, 0x80, '\n', '\r', 0x1b, 0x03}, 512)...)
	payload = append(payload, []byte("tail-marker-5c2e\n")...)
	return payload
}

func waitTransferJob(t *testing.T, a *app.App, id string, cond func(transfer.Job) bool, timeout time.Duration) transfer.Job {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		j, err := a.TransferJob(id)
		if err != nil {
			t.Fatal(err)
		}
		if cond(j) {
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for job: %+v", j)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func finishedJob(j transfer.Job) bool {
	return j.Status == transfer.StatusCompleted || j.Status == transfer.StatusFailed || j.Status == transfer.StatusCancelled
}

func TestSwitchedSessionTransferSync(t *testing.T) {
	f, a, sid := setupSwitchedEdit(t)
	ctx := t.Context()
	payload := switchedLayerPayload()
	sum := sha256Hex(t, payload)

	// Upload local -> switched layer.
	src := filepath.Join(t.TempDir(), "upload.bin")
	if err := os.WriteFile(src, payload, 0o640); err != nil {
		t.Fatal(err)
	}
	layerPath := switchedPath(t, f, "received.bin")
	res, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source:       app.Target{Path: src},
		Destination:  app.Target{Host: "node", Session: sid, User: "appuser", Path: layerPath},
		PreserveMode: true,
	})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	got, err := os.ReadFile(layerPath)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("upload content mismatch: %v", err)
	}
	if res.Result.SHA256 != sum || res.Result.Bytes != int64(len(payload)) || res.Result.DestPath != layerPath {
		t.Fatalf("upload result: %+v", res.Result)
	}
	if st, serr := os.Stat(layerPath); serr != nil || st.Mode().Perm() != 0o640 {
		t.Fatalf("upload mode: %v %v", st, serr)
	}
	if parts, _ := filepath.Glob(layerPath + ".mssh-part*"); len(parts) != 0 {
		t.Fatalf("upload left partial: %v", parts)
	}

	// Download switched layer -> local.
	download := filepath.Join(t.TempDir(), "download.bin")
	res, err = a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source:      app.Target{Host: "node", Session: sid, User: "appuser", Path: layerPath},
		Destination: app.Target{Path: download},
	})
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	got, err = os.ReadFile(download)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("download content mismatch: %v", err)
	}
	if res.Result.SHA256 != sum || res.Result.Bytes != int64(len(payload)) {
		t.Fatalf("download result: %+v", res.Result)
	}

	// Relay switched layer -> another switched-layer session.
	second, err := a.NewSession(ctx, app.SessionRequest{Spec: "node", Client: f.human, LoginProfile: "app"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sessions().AcquireControl(second.ID, f.human); err != nil {
		t.Fatal(err)
	}
	relayPath := switchedPath(t, f, "relayed.bin")
	res, err = a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source:      app.Target{Host: "node", Session: sid, User: "appuser", Path: layerPath},
		Destination: app.Target{Host: "node", Session: string(second.ID), User: "appuser", Path: relayPath},
	})
	if err != nil {
		t.Fatalf("relay: %v", err)
	}
	got, err = os.ReadFile(relayPath)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("relay content mismatch: %v", err)
	}
	if res.Result.SHA256 != sum {
		t.Fatalf("relay result: %+v", res.Result)
	}

	// Content must not leak into command history or the audit log.
	sess, err := a.Sessions().Get(session.ID(sid))
	if err != nil {
		t.Fatal(err)
	}
	marker := "marker-switched-transfer-9f3a"
	encodedMarker := base64.StdEncoding.EncodeToString([]byte(marker))
	recent := string(sess.Shell().Recent())
	if strings.Contains(recent, marker) || strings.Contains(recent, encodedMarker) {
		t.Fatalf("transfer content leaked into command history: %q", recent)
	}
	var auditBuf bytes.Buffer
	if err := a.Audit().Export(ctx, &auditBuf, audit.FormatJSON, audit.Filter{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(auditBuf.String(), marker) || strings.Contains(auditBuf.String(), encodedMarker) {
		t.Fatal("transfer content leaked into audit log")
	}
}

func TestSwitchedSessionTransferRequiresVerifiedLayer(t *testing.T) {
	f, a, sid := setupSwitchedEdit(t)
	ctx := t.Context()
	src := filepath.Join(t.TempDir(), "src.bin")
	if err := os.WriteFile(src, []byte("reject-marker\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dstPath := switchedPath(t, f, "rejected.bin")

	// Naming the SSH login user must not fall back to the login identity.
	_, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source:      app.Target{Path: src},
		Destination: app.Target{Host: "node", Session: sid, User: "ops", Path: dstPath},
	})
	if errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("wrong user: %v", err)
	}
	if _, statErr := os.Stat(dstPath); !os.IsNotExist(statErr) {
		t.Fatalf("wrong user wrote a file: %v", statErr)
	}

	// A login-layer session target naming any user is refused too.
	login, err := a.NewSession(ctx, app.SessionRequest{Spec: "node", Client: f.human})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sessions().AcquireControl(login.ID, f.human); err != nil {
		t.Fatal(err)
	}
	fallback := filepath.Join(f.env.Root(), "home", "ops", "login-fallback.bin")
	_, err = a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source:      app.Target{Path: src},
		Destination: app.Target{Host: "node", Session: string(login.ID), User: "ops", Path: fallback},
	})
	if errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("login-layer fallback: %v", err)
	}
	if _, statErr := os.Stat(fallback); !os.IsNotExist(statErr) {
		t.Fatalf("login-layer fallback wrote a file: %v", statErr)
	}

	// A relay whose destination cannot verify the layer user is refused at both ends.
	_, err = a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source:      app.Target{Host: "node", Session: sid, User: "appuser", Path: src},
		Destination: app.Target{Host: "node", Session: string(login.ID), User: "ops", Path: fallback},
	})
	if errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("both-end identity: %v", err)
	}

	// A symlinked destination path is refused by the layer probe.
	link := switchedPath(t, f, "link.bin")
	_ = os.Remove(link)
	if err := os.Symlink(src, link); err != nil {
		t.Fatal(err)
	}
	_, err = a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source:      app.Target{Path: src},
		Destination: app.Target{Host: "node", Session: sid, User: "appuser", Path: link},
	})
	if errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("symlink destination: %v", err)
	}

	// Revoking the lease blocks the transfer.
	a.Sessions().RevokeAllLeases("test")
	_, err = a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source:      app.Target{Path: src},
		Destination: app.Target{Host: "node", Session: sid, User: "appuser", Path: dstPath},
	})
	if errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("revoked lease: %v", err)
	}
	if _, statErr := os.Stat(dstPath); !os.IsNotExist(statErr) {
		t.Fatalf("revoked lease wrote a file: %v", statErr)
	}
}

func partialPaths(t *testing.T, dst string) []string {
	t.Helper()
	parts, err := filepath.Glob(dst + ".mssh-part-*")
	if err != nil {
		t.Fatal(err)
	}
	return parts
}

func TestSwitchedSessionTransferAsyncPauseResume(t *testing.T) {
	for _, direction := range []string{"upload", "download"} {
		t.Run(direction, func(t *testing.T) {
			f, a, sid := setupSwitchedEdit(t)
			ctx := t.Context()
			payload := bytes.Repeat([]byte("0123456789abcdef"), 4096) // 64 KiB
			payload = append(payload[:len(payload)-16], []byte("\x00marker-async\n")...)
			payload = payload[:64<<10]
			sum := sha256Hex(t, payload)

			layerPath := switchedPath(t, f, "async-"+direction+".bin")
			localPath := filepath.Join(t.TempDir(), "async-"+direction+".bin")
			var source, dest app.Target
			var dstOnDisk string
			if direction == "upload" {
				if err := os.WriteFile(localPath, payload, 0o600); err != nil {
					t.Fatal(err)
				}
				source = app.Target{Path: localPath}
				dest = app.Target{Host: "node", Session: sid, User: "appuser", Path: layerPath}
				dstOnDisk = layerPath
			} else {
				if err := os.WriteFile(layerPath, payload, 0o600); err != nil {
					t.Fatal(err)
				}
				source = app.Target{Host: "node", Session: sid, User: "appuser", Path: layerPath}
				dest = app.Target{Path: localPath}
				dstOnDisk = localPath
			}
			res, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
				Source: source, Destination: dest, Async: true, RateLimit: 16384,
			})
			if err != nil || res.Job == nil {
				t.Fatalf("submit: %v", err)
			}
			id := res.Job.ID
			// Wait for the second progress report: it is only observed after
			// the first 16 KiB or 32 KiB have been written to the partial.
			// Upload progress is reported before the rate limiter releases the
			// first 32 KiB, so wait for the second read to confirm that the
			// first chunk reached the partial file.
			threshold := int64(32768)
			if direction == "upload" {
				threshold = 65536
			}
			j := waitTransferJob(t, a, id, func(j transfer.Job) bool {
				return j.Bytes >= threshold || finishedJob(j)
			}, 30*time.Second)
			if j.Status != transfer.StatusRunning {
				t.Fatalf("job ended before pause: %+v", j)
			}
			paused, err := a.PauseTransferJob(id)
			if err != nil || paused.Status != transfer.StatusPaused {
				t.Fatalf("pause: %+v %v", paused, err)
			}
			parts := partialPaths(t, dstOnDisk)
			if len(parts) != 1 {
				t.Fatalf("missing isolated partial: %v", parts)
			}
			if st, serr := os.Stat(parts[0]); serr != nil || st.Size() == 0 || st.Size() >= int64(len(payload)) {
				t.Fatalf("unexpected partial size: %v %v", st, serr)
			}
			if _, err := os.Stat(dstOnDisk); !os.IsNotExist(err) {
				t.Fatalf("final path exists while paused: %v", err)
			}
			if _, err := a.ResumeTransferJob(id); err != nil {
				t.Fatal(err)
			}
			final := waitTransferJob(t, a, id, finishedJob, 40*time.Second)
			if final.Status != transfer.StatusCompleted {
				t.Fatalf("resume: %+v", final)
			}
			got, err := os.ReadFile(dstOnDisk)
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("content mismatch after resume: %v", err)
			}
			if sha256Hex(t, got) != sum {
				t.Fatal("digest mismatch")
			}
			if parts := partialPaths(t, dstOnDisk); len(parts) != 0 {
				t.Fatalf("resume left partial: %v", parts)
			}
		})
	}
}

func TestSwitchedSessionTransferAsyncCleanup(t *testing.T) {
	for _, scenario := range []string{"cancel", "corrupt", "revoked"} {
		t.Run(scenario, func(t *testing.T) {
			f, a, sid := setupSwitchedEdit(t)
			ctx := t.Context()
			payload := bytes.Repeat([]byte("abcdefgh01234567"), 4096) // 64 KiB
			src := filepath.Join(t.TempDir(), "src.bin")
			if err := os.WriteFile(src, payload, 0o600); err != nil {
				t.Fatal(err)
			}
			dst := switchedPath(t, f, "cleanup-"+scenario+".bin")
			res, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
				Source:      app.Target{Path: src},
				Destination: app.Target{Host: "node", Session: sid, User: "appuser", Path: dst},
				Async:       true, RateLimit: 16384,
			})
			if err != nil || res.Job == nil {
				t.Fatalf("submit: %v", err)
			}
			id := res.Job.ID
			j := waitTransferJob(t, a, id, func(j transfer.Job) bool {
				return j.Bytes >= 65536 || finishedJob(j)
			}, 30*time.Second)
			if j.Status != transfer.StatusRunning {
				t.Fatalf("job ended before pause: %+v", j)
			}
			if _, err := a.PauseTransferJob(id); err != nil {
				t.Fatal(err)
			}
			parts := partialPaths(t, dst)
			if len(parts) != 1 {
				t.Fatalf("missing isolated partial: %v", parts)
			}
			switch scenario {
			case "cancel":
				j, err := a.CancelTransferJob(id)
				if err != nil || j.Status != transfer.StatusCancelled {
					t.Fatalf("cancel: %+v %v", j, err)
				}
				if _, serr := os.Stat(parts[0]); !os.IsNotExist(serr) {
					t.Fatalf("cancel left partial: %v", serr)
				}
				if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
					t.Fatalf("cancel published a final file: %v", serr)
				}
			case "corrupt":
				if err := os.WriteFile(parts[0], []byte("invalid-prefix"), 0o600); err != nil {
					t.Fatal(err)
				}
				if _, err := a.ResumeTransferJob(id); err != nil {
					t.Fatal(err)
				}
				j := waitTransferJob(t, a, id, finishedJob, 40*time.Second)
				if j.Status != transfer.StatusCompleted {
					t.Fatalf("resume after corrupt prefix: %+v", j)
				}
				got, err := os.ReadFile(dst)
				if err != nil || !bytes.Equal(got, payload) {
					t.Fatalf("content mismatch after corrupt prefix: %v", err)
				}
				if parts := partialPaths(t, dst); len(parts) != 0 {
					t.Fatalf("resume left partial: %v", parts)
				}
			case "revoked":
				a.Sessions().RevokeAllLeases("test")
				if _, err := a.Sessions().AcquireControl(session.ID(sid), f.human); err != nil {
					t.Fatal(err)
				}
				if _, err := a.ResumeTransferJob(id); err != nil {
					t.Fatal(err)
				}
				j := waitTransferJob(t, a, id, finishedJob, 20*time.Second)
				if j.Status != transfer.StatusFailed {
					t.Fatalf("resume after revoke: %+v", j)
				}
				if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
					t.Fatalf("revoked resume published a final file: %v", serr)
				}
				// A failed (non-cancelled) resumable job keeps its private
				// partial for a later resume; the dead lease pin prevents the
				// layer from being reached again, so the final path stays absent.
				if _, serr := os.Stat(parts[0]); serr != nil || j.Error == "" {
					t.Fatalf("revoked resume state: %v %+v", serr, j)
				}
			}
		})
	}
}
