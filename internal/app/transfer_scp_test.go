package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/errcode"
)

// newSCPFixture starts the isolated SSH fixture without its SFTP subsystem:
// the SCP channel must work on its own, not as a hidden SFTP alias (Q85).
func newSCPFixture(t *testing.T) (*fixture, *app.App) {
	t.Helper()
	f := newFixtureWithSFTP(t, "", "operations", true)
	a := openApp(t, f)
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	return f, a
}

func TestTransferSCPUploadDownloadWithAwkwardNames(t *testing.T) {
	f, a := newSCPFixture(t)
	ctx := context.Background()
	names := []string{
		"plain.bin",
		"name with space.txt",
		`quote'and"double.txt`,
		"br[ack]et.txt",
		"文件-üni.txt",
	}
	remoteDir := filepath.Join(f.env.Root(), "home", "ops", "scp dir")
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			payload := []byte("scp-payload-for-" + name + "-" + strings.Repeat("x", 70*1024))
			sum := sha256.Sum256(payload)
			src := filepath.Join(t.TempDir(), name)
			if err := os.WriteFile(src, payload, 0o640); err != nil {
				t.Fatal(err)
			}
			remote := filepath.Join(remoteDir, name)
			res, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
				Source:       app.Target{Path: src},
				Destination:  app.Target{Host: "node", Path: remote},
				PreserveMode: true,
				Protocol:     "scp",
			})
			if err != nil {
				t.Fatalf("scp upload: %v", err)
			}
			if res.Result.Bytes != int64(len(payload)) || res.Result.SHA256 != hex.EncodeToString(sum[:]) {
				t.Fatalf("upload result = %+v", res.Result)
			}
			hostPath := filepath.Join(remoteDir, name)
			got, err := os.ReadFile(hostPath)
			if err != nil || !bytes.Equal(got, payload) {
				t.Fatalf("uploaded content mismatch: %v", err)
			}
			if st, err := os.Stat(hostPath); err != nil || st.Mode().Perm() != 0o640 {
				t.Fatalf("preserved mode = %v (%v), want 0640", st.Mode().Perm(), err)
			}
			// A second copy without overwrite must not replace the file.
			if _, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
				Source:      app.Target{Path: src},
				Destination: app.Target{Host: "node", Path: remote},
				Protocol:    "scp",
			}); errcode.Code(err) != errcode.CodeFileConflict {
				t.Fatalf("existing destination error = %v, want FILE_CONFLICT", err)
			}

			dst := filepath.Join(t.TempDir(), "downloaded-"+name)
			down, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
				Source:      app.Target{Host: "node", Path: remote},
				Destination: app.Target{Path: dst},
				Protocol:    "scp",
			})
			if err != nil {
				t.Fatalf("scp download: %v", err)
			}
			if down.Result.Bytes != int64(len(payload)) {
				t.Fatalf("download bytes = %d", down.Result.Bytes)
			}
			back, err := os.ReadFile(dst)
			if err != nil || !bytes.Equal(back, payload) {
				t.Fatalf("downloaded content mismatch: %v", err)
			}
		})
	}
}

func TestTransferSCPOverJumpAndDeniedHop(t *testing.T) {
	ctx := context.Background()
	t.Run("allowed jump", func(t *testing.T) {
		jf := newJumpFixture(t, true, false, false, "")
		a := openApp(t, jf.fixture)
		if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
			t.Fatal(err)
		}
		payload := []byte("scp-through-jump")
		src := filepath.Join(t.TempDir(), "jump.bin")
		if err := os.WriteFile(src, payload, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Files().TransferCopy(ctx, jf.human, app.TransferCopyRequest{
			Source:      app.Target{Path: src},
			Destination: app.Target{Host: "node", Path: filepath.Join(jf.env.Root(), "home", "ops", "hop-scp.bin")},
			Protocol:    "scp",
		}); err != nil {
			t.Fatalf("scp across jump: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(jf.env.Root(), "home", "ops", "hop-scp.bin"))
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("remote scp destination = %q, %v", got, err)
		}
	})

	t.Run("denied jump hop", func(t *testing.T) {
		jf := newJumpFixture(t, true, false, false, `
policies:
  - name: deny-bastion
    effect: deny
    match:
      actions: [session.open]
      hosts: [bastion]
`)
		a := openApp(t, jf.fixture)
		if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(t.TempDir(), "denied.bin")
		if err := os.WriteFile(src, []byte("must-not-leave"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := a.Files().TransferCopy(ctx, jf.human, app.TransferCopyRequest{
			Source:      app.Target{Path: src},
			Destination: app.Target{Host: "node", Path: filepath.Join(jf.env.Root(), "home", "ops", "hop-denied-scp.bin")},
			Protocol:    "scp",
		})
		if errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("want PERMISSION_DENIED, got %v", err)
		}
		if _, serr := os.Stat(filepath.Join(jf.env.Root(), "home", "ops", "hop-denied-scp.bin")); !os.IsNotExist(serr) {
			t.Fatalf("destination created through denied hop: %v", serr)
		}
	})
}

func assertNoStage(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".mssh-part") {
			t.Fatalf("staging file leaked: %s", e.Name())
		}
	}
}

func TestTransferSCPCancelCleansStageAndKeepsOriginal(t *testing.T) {
	ctx := context.Background()

	t.Run("upload keeps remote original", func(t *testing.T) {
		f, a := newSCPFixture(t)
		remoteDir := filepath.Join(f.env.Root(), "home", "ops", "scp-cancel")
		if err := os.MkdirAll(remoteDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(remoteDir, "keep.bin"), []byte("remote-original"), 0o644); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(t.TempDir(), "big.bin")
		big := bytes.Repeat([]byte("0123456789abcdef"), 256*1024)
		if err := os.WriteFile(src, big, 0o600); err != nil {
			t.Fatal(err)
		}
		cctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		_, err := a.Files().TransferCopy(cctx, f.human, app.TransferCopyRequest{
			Source:      app.Target{Path: src},
			Destination: app.Target{Host: "node", Path: filepath.Join(remoteDir, "keep.bin")},
			Overwrite:   true,
			RateLimit:   32 * 1024,
			Protocol:    "scp",
		})
		if err == nil {
			t.Fatal("cancelled upload should fail")
		}
		got, rerr := os.ReadFile(filepath.Join(remoteDir, "keep.bin"))
		if rerr != nil || string(got) != "remote-original" {
			t.Fatalf("original destination changed: %q, %v", got, rerr)
		}
		assertNoStage(t, remoteDir)
		if _, serr := os.Stat(filepath.Join(remoteDir, "keep.bin")); serr != nil {
			t.Fatalf("original destination removed: %v", serr)
		}
	})

	t.Run("download keeps local original", func(t *testing.T) {
		f, a := newSCPFixture(t)
		remoteDir := filepath.Join(f.env.Root(), "home", "ops", "scp-download-cancel")
		if err := os.MkdirAll(remoteDir, 0o755); err != nil {
			t.Fatal(err)
		}
		big := bytes.Repeat([]byte("fedcba9876543210"), 256*1024)
		if err := os.WriteFile(filepath.Join(remoteDir, "big.bin"), big, 0o600); err != nil {
			t.Fatal(err)
		}
		localDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(localDir, "keep.bin"), []byte("local-original"), 0o644); err != nil {
			t.Fatal(err)
		}
		cctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
		defer cancel()
		_, err := a.Files().TransferCopy(cctx, f.human, app.TransferCopyRequest{
			Source:      app.Target{Host: "node", Path: filepath.Join(remoteDir, "big.bin")},
			Destination: app.Target{Path: filepath.Join(localDir, "keep.bin")},
			Overwrite:   true,
			RateLimit:   32 * 1024,
			Protocol:    "scp",
		})
		if err == nil {
			t.Fatal("cancelled download should fail")
		}
		got, rerr := os.ReadFile(filepath.Join(localDir, "keep.bin"))
		if rerr != nil || string(got) != "local-original" {
			t.Fatalf("original local destination changed: %q, %v", got, rerr)
		}
		assertNoStage(t, localDir)
	})
}

func TestTransferSCPFailureKeepsOriginal(t *testing.T) {
	f, a := newSCPFixture(t)
	ctx := context.Background()
	remoteDir := filepath.Join(f.env.Root(), "home", "ops", "scp-failure")
	if err := os.MkdirAll(remoteDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(remoteDir, "target.bin"), []byte("keep-me"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{
		Source:      app.Target{Host: "node", Path: filepath.Join(remoteDir, "missing.bin")},
		Destination: app.Target{Path: filepath.Join(t.TempDir(), "target.bin")},
		Protocol:    "scp",
	})
	if err == nil {
		t.Fatal("missing SCP source should fail")
	}
	got, rerr := os.ReadFile(filepath.Join(remoteDir, "target.bin"))
	if rerr != nil || string(got) != "keep-me" {
		t.Fatalf("remote original changed: %q, %v", got, rerr)
	}
	assertNoStage(t, remoteDir)
}

func TestTransferSCPRejectsResumeAsyncAndSession(t *testing.T) {
	f, a := newSCPFixture(t)
	ctx := context.Background()
	src := filepath.Join(t.TempDir(), "x.bin")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, req := range map[string]app.TransferCopyRequest{
		"resume":  {Source: app.Target{Path: src}, Destination: app.Target{Host: "node", Path: filepath.Join(f.env.Root(), "home", "ops", "x.bin")}, Resume: true, Protocol: "scp"},
		"async":   {Source: app.Target{Path: src}, Destination: app.Target{Host: "node", Path: filepath.Join(f.env.Root(), "home", "ops", "x.bin")}, Async: true, Protocol: "scp"},
		"session": {Source: app.Target{Path: src}, Destination: app.Target{Host: "node", Path: "/x.bin", Session: "s-1"}, Protocol: "scp"},
	} {
		if _, err := a.Files().TransferCopy(ctx, f.human, req); err == nil {
			t.Fatalf("%s: unsupported scp option accepted", name)
		}
	}
}
