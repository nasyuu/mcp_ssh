package app_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/cred"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/sshtest"
	"mssh/internal/transfer"
	"mssh/internal/vault"
)

func TestCrossHostSessionRelay(t *testing.T) {
	for _, scenario := range []string{"success", "reconnect", "switch", "close", "revoke"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFixture(t, "")
			ctx := t.Context()
			root := t.TempDir()
			other := f.env.Start(t, sshtest.Options{Hostname: "sink", Users: []sshtest.User{{Name: "writer", Password: "sink-pass"}}, SFTPRoot: root})
			raw, err := os.ReadFile(filepath.Join(f.dataDir, "config.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, f.dataDir, "config.yaml", strings.Replace(string(raw), "login_profiles:", `  - name: sink
    address: 127.0.0.1
    port: `+strconv.Itoa(other.Port())+`
    user: writer
    credentials:
      password: sink-pw
login_profiles:`, 1))
			writeFile(t, f.dataDir, "known_hosts", strings.Join(f.env.KnownHostsLines(), "\n")+"\n")
			if err := f.cfg.Reload(ctx); err != nil {
				t.Fatal(err)
			}
			a := openApp(t, f)
			if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
				t.Fatal(err)
			}
			if err := a.Credentials().Store(ctx, vault.Ref{Name: "sink-pw", Kind: vault.KindPassword, Target: "sink", User: "writer", Stage: "ssh"}, []byte("sink-pass"), cred.StoreOptions{Bind: true}); err != nil {
				t.Fatal(err)
			}
			open := func(name string) *session.Session {
				s, err := a.NewSession(ctx, app.SessionRequest{Spec: name, Client: f.human})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := a.Sessions().AcquireControl(s.ID, f.human); err != nil {
					t.Fatal(err)
				}
				return s
			}
			src, dst := open("node"), open("sink")
			payload := bytes.Repeat([]byte("data"), 32768)
			writeFile(t, filepath.Join(f.env.Root(), "home", "ops"), "src", string(payload))
			writeFile(t, root, "dst", "original")
			res, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{Source: app.Target{Host: "node", Session: string(src.ID), Path: "/src"}, Destination: app.Target{Host: "sink", Session: string(dst.ID), Path: "/dst"}, Overwrite: true, Async: true, RateLimit: 131072})
			if err != nil {
				t.Fatal(err)
			}
			id := res.Job.ID
			wait := func(inFlight bool) transfer.Job {
				t.Helper()
				for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
					job, err := a.TransferJob(id)
					if err != nil {
						t.Fatal(err)
					}
					if job.Status == transfer.StatusFailed || job.Status == transfer.StatusCompleted || inFlight && job.Bytes > 0 {
						return job
					}
					time.Sleep(10 * time.Millisecond)
				}
				t.Fatal("timeout")
				return transfer.Job{}
			}
			if j := wait(true); j.Status != transfer.StatusRunning {
				t.Fatalf("not in flight: %v", j)
			}
			switch scenario {
			case "reconnect":
				if _, err := a.PauseTransferJob(id); err != nil {
					t.Fatal(err)
				}
				f.srv.DropConnections()
				for end := time.Now().Add(3 * time.Second); src.Status() == session.StatusReady && time.Now().Before(end); {
					time.Sleep(10 * time.Millisecond)
				}
				if src.Status() != session.StatusReconnecting {
					t.Fatal("no disconnect")
				}
				if _, err := a.Sessions().Reconnect(ctx, src.ID, nil); err != nil {
					t.Fatal(err)
				}
				if _, err := a.ResumeTransferJob(id); err != nil {
					t.Fatal(err)
				}
			case "switch":
				a.SetConfirmHuman(func(_ context.Context, c policy.ClientInfo, _ app.Subject) (bool, error) { return c.Human, nil })
				if err := src.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "appuser", CredentialRef: "app-pw"}); err != nil {
					t.Fatal(err)
				}
				if err := src.ExitLayer(ctx); err != nil {
					t.Fatal(err)
				}
			case "close":
				if err := src.Close(); err != nil {
					t.Fatal(err)
				}
			case "revoke":
				a.Sessions().RevokeAllLeases("test")
			}
			job := wait(false)
			got, err := os.ReadFile(filepath.Join(root, "dst"))
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "success" {
				if job.Status != transfer.StatusCompleted || !bytes.Equal(got, payload) {
					t.Fatalf("copy failed: %v", job)
				}
			} else if job.Status != transfer.StatusFailed || string(got) != "original" {
				t.Fatalf("unsafe publication: %v", job.Status)
			}
		})
	}
}
