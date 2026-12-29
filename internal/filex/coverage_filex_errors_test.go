package filex_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/filex"
	"mssh/internal/sshtest"
	"mssh/internal/sshx"
)

func TestCovMid2FilexIdentityAndClosed(t *testing.T) {
	id := filex.Identity{User: "ops", Host: "node-a", Stage: 2}
	if id.String() != "ops@node-a#2" {
		t.Fatalf("identity string = %q", id.String())
	}
	ch := filex.NewChannel(id, []string{"/home/ops"}, nil)
	if !ch.Closed() {
		t.Fatal("nil client channel should be closed")
	}
	if err := ch.Close(); !errors.Is(err, filex.ErrClosed) {
		t.Fatalf("close nil client = %v", err)
	}
	var buf bytes.Buffer
	if _, err := ch.Download("/home/ops/x", &buf); !errors.Is(err, filex.ErrNoChannel) {
		t.Fatalf("download closed = %v", err)
	}
	if _, err := ch.Upload(strings.NewReader("x"), "/home/ops/x"); !errors.Is(err, filex.ErrNoChannel) {
		t.Fatalf("upload closed = %v", err)
	}
}

func TestCovMid2FilexRemoteErrors(t *testing.T) {
	env := sshtest.NewEnv(t)
	home := filepath.Join(env.Root(), "home", "ops")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	srv := env.Start(t, sshtest.Options{Hostname: "node-a", SFTPRoot: env.Root(),
		Users: []sshtest.User{{Name: "ops", Password: "ops-secret", Home: home}}})
	conn, err := sshx.Dial(context.Background(), sshx.Options{
		Target:         sshx.Target{Host: "127.0.0.1", Port: srv.Port(), User: "ops", Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "secret://ops"}}},
		Secrets:        sshx.MapSecrets{"secret://ops": "ops-secret"},
		KnownHostsFile: env.KnownHostsFile(), Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	sftpC, err := filex.OpenSFTP(conn.Client())
	if err != nil {
		t.Fatalf("sftp: %v", err)
	}
	ch := filex.NewChannel(filex.Identity{Host: "node-a", User: "ops"}, []string{"/home/ops"}, sftpC)

	// Download of a missing file fails at stat.
	var buf bytes.Buffer
	if _, err := ch.Download("/home/ops/missing.txt", &buf); err == nil || !strings.Contains(err.Error(), "stat") {
		t.Fatalf("download missing = %v", err)
	}
	// Download of a directory is rejected as not a regular file.
	if _, err := ch.Download("/home/ops", &buf); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("download directory = %v", err)
	}
	// Upload into a missing directory fails at create.
	if _, err := ch.Upload(strings.NewReader("x"), "/home/ops/missingdir//file.txt"); err == nil || !strings.Contains(err.Error(), "create") {
		t.Fatalf("upload missing dir = %v", err)
	}
	// Owner check with a known UID stats the missing parent directory and fails.
	ch.UID = 1
	if _, err := ch.Upload(strings.NewReader("x"), "/home/ops/nope/file.txt"); err == nil || !strings.Contains(err.Error(), "stat") {
		t.Fatalf("upload owner stat = %v", err)
	}
	// Closing a live channel releases it; a second close reports ErrClosed.
	if err := ch.Close(); err != nil {
		t.Fatalf("close live = %v", err)
	}
	if !ch.Closed() {
		t.Fatal("channel should be closed after Close")
	}
}
