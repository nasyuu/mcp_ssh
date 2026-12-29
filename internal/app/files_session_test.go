package app_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"

	"mssh/internal/app"
	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/transfer"
)

func TestFileSessionCannotFallBack(t *testing.T) {
	f := newFixtureWithSFTP(t, "", "operations", false)
	a := openApp(t, f)
	ctx := t.Context()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	file := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(file, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(op string, err error) {
		t.Helper()
		if errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Errorf("%s: expected invalid target, got %v", op, err)
		}
	}
	for _, host := range []string{"", "localhost", "local"} {
		target := app.Target{Host: host, Session: "missing", Path: file}
		_, err := a.Files().Preview(ctx, who, app.FilePreviewRequest{Target: target, Mode: "head"})
		check("preview "+host, err)
	}
	_, err := a.Files().History(ctx, who, app.FileHistoryRequest{Target: app.Target{Host: "node", Session: " ", Path: file}})
	check("blank session", err)
	dest := app.Target{Session: "missing", Path: file + ".copy"}
	src := app.Target{Path: file}
	_, err = a.Files().TransferCopy(ctx, who, app.TransferCopyRequest{Source: src, Destination: dest, Async: true})
	check("async transfer", err)
	if len(a.TransferJobs("")) != 0 {
		t.Error("invalid job was queued")
	}
	dest.Path = file + ".moved"
	check("move", a.Files().Move(ctx, who, app.FileMoveRequest{From: src, To: dest}))
	if _, err := os.Stat(file); err != nil {
		t.Fatal("source changed")
	}
}

func TestSessionFileReadRequiresLiveLoginLease(t *testing.T) {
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
	file := filepath.Join(f.env.Root(), "home", "ops", "only-ops")
	if err := os.WriteFile(file, []byte("login-layer"), 0600); err != nil {
		t.Fatal(err)
	}
	target := app.Target{Host: "node", Session: string(s.ID), Path: "/only-ops"}
	read := func(who policy.ClientInfo, want string) {
		t.Helper()
		p, err := a.Files().Preview(ctx, who, app.FilePreviewRequest{Target: target, Mode: "head", Lines: 1})
		if errcode.Code(err) != want || (want != "" && p != nil) || (want == "" && (p == nil || p.Content != "login-layer")) {
			t.Fatalf("read: got %v, want %q", err, want)
		}
	}
	read(f.human, errcode.CodePermissionDenied)
	if _, err := a.Sessions().AcquireControl(s.ID, f.human); err != nil {
		t.Fatal(err)
	}
	read(f.human, "")
	read(policy.ClientInfo{Name: "another", Kind: "cli", Human: true}, errcode.CodePermissionDenied)
	target.Host = "other"
	read(f.human, errcode.CodePermissionDenied)
	target.Host = "node"
	resolved, err := a.Hosts().Resolve("node", host.Call{})
	if err != nil {
		t.Fatal(err)
	}
	called := false
	err = a.Sessions().ReadLoginFiles(ctx, s.ID, f.human, resolved, func(ch *sftp.Client) error {
		if _, err := ch.Stat("/only-ops"); err != nil {
			return err
		}
		called = true
		a.Sessions().RevokeAllLeases("test")
		return nil
	})
	if !called || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("lost lease during read: %v", err)
	}
	read(f.human, errcode.CodePermissionDenied)
	if _, err := a.Sessions().AcquireControl(s.ID, f.human); err != nil {
		t.Fatal(err)
	}
	a.SetConfirmHuman(func(_ context.Context, c policy.ClientInfo, _ app.Subject) (bool, error) { return c.Human, nil })
	if err := s.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "appuser", CredentialRef: "app-pw"}); err != nil {
		t.Fatal(err)
	}
	read(f.human, errcode.CodeCapabilityUnavailable)
}

func TestSessionEditRequiresLoginLease(t *testing.T) {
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
	file := filepath.Join(f.env.Root(), "home", "ops", "lease-edit")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	req := app.FileEditRequest{Target: app.Target{Host: "node", Session: string(s.ID), Path: "/lease-edit"}, Overwrite: true, Content: []byte("updated")}
	edit := func(want, content string) {
		t.Helper()
		_, err := a.Files().Edit(ctx, f.human, req)
		if errcode.Code(err) != want {
			t.Fatalf("edit: got %v, want %q", err, want)
		}
		got, err := os.ReadFile(file)
		if err != nil || string(got) != content {
			t.Fatalf("file %q, err %v", got, err)
		}
	}
	edit(errcode.CodePermissionDenied, "original")
	if _, err := a.Sessions().AcquireControl(s.ID, f.human); err != nil {
		t.Fatal(err)
	}
	edit("", "updated")
	req.Content = []byte("forbidden")
	resolved, err := a.Hosts().Resolve("node", host.Call{})
	if err != nil {
		t.Fatal(err)
	}
	checks := 0
	err = a.Sessions().WithLoginFiles(ctx, s.ID, f.human, resolved, true, func(ch *sftp.Client, uid uint32, check func() error) error {
		fs, err := files.NewSFTP(ch, "node", "ops", []string{"/"}, uid)
		if err != nil {
			return err
		}
		fs.GuardStagedWrites(func() error {
			checks++
			if checks == 2 {
				a.Sessions().RevokeAllLeases("before rename")
			}
			return check()
		})
		_, err = files.EditFile(ctx, fs, req.Target.Path, files.EditRequest{Overwrite: true, Content: req.Content})
		return err
	})
	if checks != 2 || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("commit checks %d, got %v", checks, err)
	}
	temps, err := filepath.Glob(filepath.Join(filepath.Dir(file), ".mssh-tmp-*"))
	if err != nil || len(temps) != 0 {
		t.Fatalf("stage leaked: %v, %v", temps, err)
	}
	edit(errcode.CodePermissionDenied, "updated")
}

func TestSessionTransferBothDirections(t *testing.T) {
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
	local := app.Target{Path: filepath.Join(t.TempDir(), "source")}
	payload := "one\x00two\n"
	if err := os.WriteFile(local.Path, []byte(payload), 0600); err != nil {
		t.Fatal(err)
	}
	remote := app.Target{Host: "node", Session: string(s.ID), Path: "/uploaded"}
	upload := app.TransferCopyRequest{Source: local, Destination: remote}
	if _, err := a.Files().TransferCopy(ctx, f.human, upload); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("no lease: %v", err)
	}
	if _, err := a.Sessions().AcquireControl(s.ID, f.human); err != nil {
		t.Fatal(err)
	}
	up, err := a.Files().TransferCopy(ctx, f.human, upload)
	if err != nil {
		t.Fatal(err)
	}
	dst := app.Target{Path: local.Path + ".download"}
	download := app.TransferCopyRequest{Source: remote, Destination: dst}
	down, err := a.Files().TransferCopy(ctx, f.human, download)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(dst.Path)
	if err != nil || string(b) != payload || up.Result.SHA256 == "" || down.Result.SHA256 != up.Result.SHA256 {
		t.Fatal("round trip failed")
	}
	a.Sessions().RevokeAllLeases("test")
	download.Overwrite = true
	if _, err := a.Files().TransferCopy(ctx, f.human, download); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("revoked source: %v", err)
	}
}

func TestSessionAsyncDownloadLeaseEpoch(t *testing.T) { testSessionResume(t, "download") }
func TestSessionAsyncUploadLeaseEpoch(t *testing.T)   { testSessionResume(t, "upload") }
func TestSessionAsyncRelay(t *testing.T)              { testSessionResume(t, "relay") }
func testSessionResume(t *testing.T, direction string) {
	scenarios := []string{"valid", "corrupt", "revoked", "cancel", "cancel-revoked", "cancel-running"}
	if direction == "relay" {
		scenarios = []string{"valid", "release", "switch", "closed"}
	}
	for _, scenario := range scenarios {
		t.Run(scenario, func(t *testing.T) {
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
			if _, err := a.Sessions().AcquireControl(s.ID, f.human); err != nil {
				t.Fatal(err)
			}
			payload := bytes.Repeat([]byte("fixture\x00"), 16384)
			if err := os.WriteFile(filepath.Join(f.env.Root(), "home", "ops", "download"), payload, 0600); err != nil {
				t.Fatal(err)
			}
			revoke := scenario == "revoked"
			dst := filepath.Join(t.TempDir(), "out")
			source := app.Target{Host: "node", Session: string(s.ID), Path: "/download"}
			dest := app.Target{Path: dst}
			if direction == "upload" {
				source = app.Target{Path: filepath.Join(t.TempDir(), "src")}
				if err := os.WriteFile(source.Path, payload, 0600); err != nil {
					t.Fatal(err)
				}
				dest = app.Target{Host: "node", Session: string(s.ID), Path: "/" + scenario}
				dst = filepath.Join(f.env.Root(), "home", "ops", scenario)
			}
			var second *session.Session
			if direction == "relay" {
				second, err = a.NewSession(ctx, app.SessionRequest{Spec: "node", Client: f.human})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := a.Sessions().AcquireControl(second.ID, f.human); err != nil {
					t.Fatal(err)
				}
				dest = app.Target{Host: "node", Session: string(second.ID), Path: "/" + scenario}
				dst = filepath.Join(f.env.Root(), "home", "ops", scenario)
			}
			r, err := a.Files().TransferCopy(ctx, f.human, app.TransferCopyRequest{Source: source, Destination: dest, Async: true, RateLimit: 131072})
			if err != nil || r.Job == nil {
				t.Fatalf("submit: %v", err)
			}
			id := r.Job.ID
			wait := func(running bool) transfer.Job {
				t.Helper()
				for end := time.Now().Add(8 * time.Second); time.Now().Before(end); {
					j, e := a.TransferJob(id)
					if e != nil {
						t.Fatal(e)
					}
					if running && j.Bytes >= 65536 || j.Status == transfer.StatusCompleted || j.Status == transfer.StatusFailed {
						return j
					}
					time.Sleep(10 * time.Millisecond)
				}
				t.Fatal("timeout")
				return transfer.Job{}
			}
			wait(true)
			if scenario == "cancel-running" {
				j, err := a.CancelTransferJob(id)
				parts, _ := filepath.Glob(dst + ".mssh-part-*")
				if err != nil || j.Status != transfer.StatusCancelled || len(parts) != 0 {
					t.Fatalf("running cancellation: %v %v %v", j, parts, err)
				}
				return
			}
			if j, err := a.PauseTransferJob(id); err != nil || j.Status != transfer.StatusPaused {
				t.Fatalf("pause: %v %v", j, err)
			}
			parts, err := filepath.Glob(dst + ".mssh-part-*")
			if err != nil || len(parts) != 1 {
				t.Fatalf("missing isolated partial: %v %v", parts, err)
			}
			if strings.HasPrefix(scenario, "cancel") {
				other := dst + ".mssh-part-other"
				if err := os.WriteFile(other, []byte("other"), 0600); err != nil {
					t.Fatal(err)
				}
				lost := scenario == "cancel-revoked"
				if lost {
					a.Sessions().RevokeAllLeases("test")
				}
				j, err := a.CancelTransferJob(id)
				if err != nil || j.Status != transfer.StatusCancelled {
					t.Fatalf("cancel: %v %v", j, err)
				}
				_, statErr := os.Stat(parts[0])
				if lost != (statErr == nil) || lost != strings.Contains(j.Error, "cleanup incomplete") {
					t.Fatalf("unexpected cleanup: %v %v", statErr, j)
				}
				if got, err := os.ReadFile(other); err != nil || string(got) != "other" {
					t.Fatal("other job changed")
				}
				return
			}
			if scenario == "corrupt" {
				if err := os.WriteFile(parts[0], []byte("invalid-prefix"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if revoke {
				a.Sessions().RevokeAllLeases("test")
				if _, err := a.Sessions().AcquireControl(s.ID, f.human); err != nil {
					t.Fatal(err)
				}
			}
			switch scenario {
			case "release":
				if err := a.Sessions().ReleaseControl(second.ID, f.human); err != nil {
					t.Fatal(err)
				}
				if _, err := a.Sessions().AcquireControl(second.ID, f.human); err != nil {
					t.Fatal(err)
				}
			case "switch":
				a.SetConfirmHuman(func(_ context.Context, c policy.ClientInfo, _ app.Subject) (bool, error) { return c.Human, nil })
				if err := second.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "appuser", CredentialRef: "app-pw"}); err != nil {
					t.Fatal(err)
				}
			case "closed":
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := a.ResumeTransferJob(id); err != nil {
				t.Fatal(err)
			}
			j := wait(false)
			if second != nil {
				if err := second.Close(); err != nil {
					t.Fatal(err)
				}
			}
			got, err := os.ReadFile(dst)
			if revoke || scenario == "closed" || scenario == "switch" || scenario == "release" {
				if j.Status != transfer.StatusFailed || !os.IsNotExist(err) {
					t.Fatalf("stale job: %v %v", j, err)
				}
			} else if j.Status != transfer.StatusCompleted || !bytes.Equal(got, payload) {
				t.Fatalf("resume: %v %v", j, err)
			}
		})
	}
}

func TestSwitchedSessionPreview(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	ctx := t.Context()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	allow := true
	a.SetConfirmHuman(func(_ context.Context, c policy.ClientInfo, _ app.Subject) (bool, error) {
		return allow && c.Human, nil
	})
	s, err := a.NewSession(ctx, app.SessionRequest{Spec: "node", Client: f.human, LoginProfile: "app"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Sessions().AcquireControl(s.ID, f.human); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(f.env.Root(), "home", "appuser", "only app's.txt")
	const content = "switched-fixture"
	writeFile(t, filepath.Dir(p), filepath.Base(p), content)
	p, err = filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	req := app.FilePreviewRequest{Target: app.Target{Host: "node", Session: string(s.ID), User: "appuser", Path: p}, Mode: "head"}
	read := func(want string) {
		t.Helper()
		pv, err := a.Files().Preview(ctx, f.human, req)
		if errcode.Code(err) != want || (want != "" && pv != nil) || (want == "" && (pv == nil || pv.Content != content)) {
			t.Fatalf("preview got %v, want %q", err, want)
		}
	}
	allow = false
	read(errcode.CodePermissionDenied)
	allow = true
	read("")
	if bytes.Contains(s.Shell().Recent(), []byte("c3dpdGNoZWQtZml4dHVyZQ")) {
		t.Fatal("file content entered terminal replay")
	}
	writeFile(t, filepath.Dir(p), filepath.Base(p), "binary\x00fixture")
	pv, err := a.Files().Preview(ctx, f.human, req)
	if err != nil || !pv.Binary || pv.Content != "YmluYXJ5AGZpeHR1cmU=" {
		t.Fatalf("binary preview: %v", err)
	}
	writeFile(t, filepath.Dir(p), filepath.Base(p), strings.Repeat("a", (256<<10)+1))
	read(errcode.CodeInvalidArgument)
	writeFile(t, filepath.Dir(p), filepath.Base(p), content)
	req.Target.User = "ops"
	read(errcode.CodePermissionDenied)
	req.Target.User = "appuser"
	if err := os.Symlink(p, p+".link"); err != nil {
		t.Fatal(err)
	}
	req.Target.Path = p + ".link"
	read(errcode.CodePermissionDenied)
	req.Target.Path = p
	a.Sessions().RevokeAllLeases("test")
	read(errcode.CodePermissionDenied)
}
