package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"mssh/internal/app"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/sshtest"
	"mssh/internal/vault"
)

type jumpFixture struct {
	*fixture
	bastion *sshtest.Server
	node    *sshtest.Server
}

// newJumpFixture builds an isolated two-hop route: node is reachable only
// through the bastion jump host (Q91). Every server, key and credential is
// synthetic and lives under the test's temporary directory.
func newJumpFixture(t *testing.T, nodeDisableSFTP, nodeDisableExec, bastionDisableForwarding bool, extra string) *jumpFixture {
	t.Helper()
	env := sshtest.NewEnv(t)
	users := []sshtest.User{{Name: "ops", Password: "ops-pass"}}
	bastion := env.Start(t, sshtest.Options{Hostname: "bastion", Users: users, DisableForwarding: bastionDisableForwarding})
	node := env.Start(t, sshtest.Options{Hostname: "node", Users: users, DisableSFTP: nodeDisableSFTP, DisableExec: nodeDisableExec})
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, "config.yaml"), []byte(`
version: 1
mode: operations
credential_store:
  backend: file
hosts:
  - name: bastion
    address: 127.0.0.1
    port: `+strconv.Itoa(bastion.Port())+`
    user: ops
    credentials:
      password: bastion-pw
  - name: node
    address: 127.0.0.1
    port: `+strconv.Itoa(node.Port())+`
    user: ops
    jump: [bastion]
    credentials:
      password: node-pw
`+extra), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "known_hosts"), []byte(strings.Join(env.KnownHostsLines(), "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	seedVault(t, dataDir)
	st, err := vault.Open(context.Background(), dataDir, vault.BackendFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Unlock(context.Background(), []byte(masterPass)); err != nil {
		t.Fatal(err)
	}
	if err := st.Put(context.Background(), vault.Ref{Name: "bastion-pw", Kind: vault.KindPassword, Target: "bastion", User: "ops", Stage: "ssh"}, []byte("ops-pass")); err != nil {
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
	return &jumpFixture{
		fixture: &fixture{env: env, srv: node, dataDir: dataDir, cfg: cfg,
			human: policy.ClientInfo{Kind: "cli", Name: "tester", Human: true},
			agent: policy.ClientInfo{Kind: "mcp", Name: "agent-a"}},
		bastion: bastion,
		node:    node,
	}
}

func TestTransferRoutesVerifyEachHopChannel(t *testing.T) {
	ctx := context.Background()
	upload := func(t *testing.T, jf *jumpFixture, remote string) error {
		t.Helper()
		a := openApp(t, jf.fixture)
		if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(t.TempDir(), "payload.bin")
		if err := os.WriteFile(src, []byte("hop-transfer-payload"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := a.Files().TransferCopy(ctx, jf.human, app.TransferCopyRequest{
			Source:      app.Target{Path: src},
			Destination: app.Target{Host: "node", Path: remote},
		})
		return err
	}

	t.Run("sftp preferred across the jump hop", func(t *testing.T) {
		jf := newJumpFixture(t, false, false, false, "")
		if err := upload(t, jf, "/hop-sftp.bin"); err != nil {
			t.Fatalf("transfer across jump: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(jf.env.Root(), "home", "ops", "hop-sftp.bin"))
		if err != nil || string(got) != "hop-transfer-payload" {
			t.Fatalf("remote SFTP destination = %q, %v", got, err)
		}
	})

	t.Run("exec stream fallback when the final hop has no sftp", func(t *testing.T) {
		jf := newJumpFixture(t, true, false, false, "")
		dst := filepath.Join(jf.env.Root(), "home", "ops", "hop-exec.bin")
		if err := upload(t, jf, dst); err != nil {
			t.Fatalf("transfer across jump over exec: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil || string(got) != "hop-transfer-payload" {
			t.Fatalf("remote exec destination = %q, %v", got, err)
		}
	})

	t.Run("no channel on the final hop stops before writing", func(t *testing.T) {
		jf := newJumpFixture(t, true, true, false, "")
		dst := filepath.Join(jf.env.Root(), "home", "ops", "hop-none.bin")
		err := upload(t, jf, dst)
		if errcode.Code(err) != errcode.CodeCapabilityUnavailable {
			t.Fatalf("want CAPABILITY_UNAVAILABLE, got %v", err)
		}
		if !strings.Contains(err.Error(), "no authorised transfer channel at hop 2 (node)") {
			t.Fatalf("error should name the exhausted hop: %v", err)
		}
		if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
			t.Fatalf("no destination may exist when no channel is available: %v", serr)
		}
	})

	t.Run("relay hop without forwarding stops before writing", func(t *testing.T) {
		jf := newJumpFixture(t, false, false, true, "")
		dst := filepath.Join(jf.env.Root(), "home", "ops", "hop-nofwd.bin")
		if err := upload(t, jf, "/hop-nofwd.bin"); err == nil {
			t.Fatal("transfer must fail when the jump hop refuses forwarding")
		}
		if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
			t.Fatalf("destination must not be created through a refused relay: %v", serr)
		}
	})

	t.Run("unauthorised jump hop stops before dialling", func(t *testing.T) {
		jf := newJumpFixture(t, false, false, false, `
policies:
  - name: deny-bastion
    effect: deny
    match:
      actions: [session.open]
      hosts: [bastion]
`)
		dst := filepath.Join(jf.env.Root(), "home", "ops", "hop-denied.bin")
		err := upload(t, jf, "/hop-denied.bin")
		if errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("want PERMISSION_DENIED for the denied hop, got %v", err)
		}
		if _, serr := os.Stat(dst); !os.IsNotExist(serr) {
			t.Fatalf("destination must not be created through an unauthorised hop: %v", serr)
		}
	})
}
