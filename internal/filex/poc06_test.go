package filex_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"

	"mssh/internal/filex"
	"mssh/internal/sshtest"
	"mssh/internal/sshx"
	"mssh/internal/termx"
)

func pocRecord(t *testing.T, poc, item, status, detail string) {
	t.Helper()
	t.Logf("POC\t%s\t%s\t%s\t%s", poc, item, status, detail)
}

func dialOps(t *testing.T, env *sshtest.Env, srv *sshtest.Server) *sshx.Conn {
	t.Helper()
	conn, err := sshx.Dial(context.Background(), sshx.Options{
		Target:         sshx.Target{Host: "127.0.0.1", Port: srv.Port(), User: "ops", Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "secret://ops"}}},
		Secrets:        sshx.MapSecrets{"secret://ops": "ops-secret"},
		KnownHostsFile: env.KnownHostsFile(), Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func ownerUID(t *testing.T, c *sftp.Client, p string) uint32 {
	t.Helper()
	info, err := c.Stat(p)
	if err != nil {
		t.Fatalf("stat %s: %v", p, err)
	}
	st, ok := info.Sys().(*sftp.FileStat)
	if !ok {
		t.Fatalf("stat %s: no uid", p)
	}
	return st.UID
}

func localPath(env *sshtest.Env, remote string) string {
	return filepath.Join(env.Root(), strings.TrimPrefix(remote, "/"))
}

// POC-06: a transfer channel bound to the identity that produced it.
func TestPOC06_TransferChannel(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Hostname: "node-a", SFTPRoot: env.Root(),
		Users: []sshtest.User{{Name: "ops", Password: "ops-secret", Home: filepath.Join(env.Root(), "home", "ops")}},
		Su:    map[string]sshtest.SuProfile{"appuser": {Password: "app-secret", Home: filepath.Join(env.Root(), "home", "appuser"), Prompt: "[appuser@node-a]$ "}}})
	ctx := context.Background()
	// Remote paths are relative to the shared SFTP root (= env.Root()).
	opsHome := "/home/ops"
	appHome := "/home/appuser"
	if err := os.MkdirAll(filepath.Join(env.Root(), "home", "appuser"), 0o755); err != nil {
		t.Fatal(err)
	}

	conn := dialOps(t, env, srv)
	sftpC, err := filex.OpenSFTP(conn.Client())
	if err != nil {
		t.Fatalf("sftp: %v", err)
	}
	uid := ownerUID(t, sftpC, opsHome)
	ops := filex.NewChannel(filex.Identity{Host: "node-a", User: "ops", Stage: 0}, []string{opsHome}, sftpC)
	ops.UID = uid

	// 1. Own root: upload and download succeed and the content matches.
	n, err := ops.Upload(bytes.NewBufferString("hello from ops\n"), opsHome+"/note.txt")
	if err != nil || n == 0 {
		t.Fatalf("upload own root: n=%d err=%v", n, err)
	}
	got, err := os.ReadFile(localPath(env, opsHome+"/note.txt"))
	if err != nil || string(got) != "hello from ops\n" {
		t.Fatalf("uploaded content: %q %v", got, err)
	}
	var buf bytes.Buffer
	if _, err := ops.Download(opsHome+"/note.txt", &buf); err != nil || buf.String() != "hello from ops\n" {
		t.Fatalf("download: %q %v", buf.String(), err)
	}
	pocRecord(t, "06", "upload/download inside the identity's root", "PASS", "bytes=15 round-trip ok")

	// 2. Outside the roots: refused before any remote call.
	if _, err := ops.Upload(bytes.NewBufferString("x"), appHome+"/intrude.txt"); !errors.Is(err, filex.ErrPathNotAuthorized) {
		t.Fatalf("upload outside root: %v", err)
	}
	if _, err := ops.Upload(bytes.NewBufferString("x"), "relative/path"); !errors.Is(err, filex.ErrNotAbsolute) {
		t.Fatalf("relative path: %v", err)
	}
	if _, err := ops.Download(opsHome+"/../appuser/x", &buf); !errors.Is(err, filex.ErrPathNotAuthorized) {
		t.Fatalf("traversal: %v", err)
	}
	if _, err := os.Stat(localPath(env, appHome+"/intrude.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("file created outside root: %v", err)
	}
	pocRecord(t, "06", "path outside the authorised roots is refused", "PASS", "ErrPathNotAuthorized, no remote write")

	// 3. Owner check with the real remote stat: a channel whose identity
	//    does not own the directory is refused.
	other := filex.NewChannel(filex.Identity{Host: "node-a", User: "someone", Stage: 0}, []string{opsHome}, sftpC)
	other.UID = uid + 1
	if _, err := other.Upload(bytes.NewBufferString("x"), opsHome+"/foreign.txt"); !errors.Is(err, filex.ErrOwnerMismatch) {
		t.Fatalf("owner mismatch: %v", err)
	}
	pocRecord(t, "06", "directory owner ≠ channel identity → refused", "PASS", "ErrOwnerMismatch via sftp stat")

	// 4. After switching to the application user, the daemon opens a channel
	//    bound to that layer: writes land in the application user's home and
	//    the login user's channel cannot reach it.
	sh, err := termx.Open(ctx, termx.Options{Conn: dialOps(t, env, srv)})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sh.Close() }()
	if err := sh.Send([]byte("su appuser\n")); err != nil {
		t.Fatal(err)
	}
	if err := sh.WaitFor(ctx, []byte("Password:"), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := sh.Send([]byte("app-secret\n")); err != nil {
		t.Fatal(err)
	}
	if res, err := sh.Run(ctx, "whoami", termx.RunOptions{Timeout: 5 * time.Second}); err != nil || strings.TrimSpace(res.Output) != "appuser" {
		t.Fatalf("identity after su: %+v %v", res, err)
	}
	appSFTP, err := filex.OpenSFTP(dialOps(t, env, srv).Client())
	if err != nil {
		t.Fatal(err)
	}
	app := filex.NewChannel(filex.Identity{Host: "node-a", User: "appuser", Stage: 1}, []string{appHome}, appSFTP)
	app.UID = ownerUID(t, appSFTP, appHome)
	if _, err := app.Upload(bytes.NewBufferString("app data\n"), appHome+"/app.txt"); err != nil {
		t.Fatalf("app channel upload: %v", err)
	}
	if got, err := os.ReadFile(localPath(env, appHome+"/app.txt")); err != nil || string(got) != "app data\n" {
		t.Fatalf("app file: %q %v", got, err)
	}
	if _, err := ops.Upload(bytes.NewBufferString("x"), appHome+"/app.txt"); !errors.Is(err, filex.ErrPathNotAuthorized) {
		t.Fatalf("ops channel reached app home: %v", err)
	}
	pocRecord(t, "06", "channel bound to the switched identity writes to its home only", "PASS",
		"appuser#1 → app.txt ok; ops#0 → ErrPathNotAuthorized (fixture runs both layers as one OS uid; uid distinction proven by the owner check)")

	// 5. Closed channel / no channel: explicit refusal.
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Upload(bytes.NewBufferString("x"), appHome+"/app2.txt"); !errors.Is(err, filex.ErrNoChannel) {
		t.Fatalf("closed channel: %v", err)
	}
	var none *filex.Channel
	if _, err := none.Upload(bytes.NewBufferString("x"), appHome+"/app3.txt"); !errors.Is(err, filex.ErrNoChannel) {
		t.Fatalf("nil channel: %v", err)
	}
	pocRecord(t, "06", "no channel → explicit ErrNoChannel", "PASS", "closed and nil channel both refused")

	// 6. Server without the sftp subsystem: reported as a capability limit.
	nosftp := env.Start(t, sshtest.Options{Hostname: "node-c", Users: []sshtest.User{{Name: "ops", Password: "ops-secret"}}, DisableSFTP: true})
	connC := dialOps(t, env, nosftp)
	if _, err := filex.OpenSFTP(connC.Client()); !errors.Is(err, filex.ErrCapability) {
		t.Fatalf("disabled sftp: %v", err)
	}
	pocRecord(t, "06", "sftp subsystem disabled → ErrCapability", "PASS", "no silent failure")
}
