package connpool_test

import (
	"errors"
	"testing"
	"time"

	"mssh/internal/connpool"
	"mssh/internal/sshtest"
	"mssh/internal/sshx"
)

// dial opens a fixture connection with the fixture's own known_hosts file.
func dial(t *testing.T, env *sshtest.Env, srv *sshtest.Server, user string) *sshx.Conn {
	t.Helper()
	c, err := sshx.Dial(t.Context(), sshx.Options{
		Target:         sshx.Target{Host: "127.0.0.1", Port: srv.Port(), User: user, Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "pw"}}},
		Secrets:        sshx.MapSecrets{"pw": "pw"},
		KnownHostsFile: env.KnownHostsFile(),
		Timeout:        5 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return c
}

var errHealth = errors.New("unhealthy")

func TestAcquireSharesIdenticalKeyAndCountsHolders(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "pw"}}})
	p := connpool.New(connpool.Options{MaxIdle: 4, MaxPerHost: 4})
	key := connpool.Key{Address: "127.0.0.1", Port: srv.Port(), User: "ops"}
	c1 := dial(t, env, srv, "ops")
	if !p.Track(key, c1) {
		t.Fatal("track refused a fresh connection")
	}
	c2, ok := p.Acquire(key)
	if !ok || c2 != c1 {
		t.Fatalf("identical key must share the connection: %v %p %p", ok, c2, c1)
	}
	other := connpool.Key{Address: "127.0.0.1", Port: srv.Port(), User: "root"}
	if _, ok := p.Acquire(other); ok {
		t.Fatal("a different user must not acquire another user's connection")
	}
	p.Release(key, c1)
	p.Release(key, c1)
	if p.Len() != 1 {
		t.Fatalf("released connection stays available, len=%d", p.Len())
	}
	if _, ok := p.Acquire(key); !ok {
		t.Fatal("idle connection must be reusable")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.Acquire(key); ok {
		t.Fatal("closed pool must not hand out connections")
	}
}

func TestMiddleEntryIsReturnedNotItsNeighbour(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "pw"}, {Name: "dev", Password: "pw"}, {Name: "qa", Password: "pw"}}})
	p := connpool.New(connpool.Options{MaxIdle: 8, MaxPerHost: 8})
	keys := map[string]connpool.Key{}
	conns := map[string]*sshx.Conn{}
	for _, u := range []string{"ops", "dev", "qa"} {
		k := connpool.Key{Address: "127.0.0.1", Port: srv.Port(), User: u}
		c := dial(t, env, srv, u)
		if !p.Track(k, c) {
			t.Fatalf("track %s", u)
		}
		keys[u] = k
		conns[u] = c
	}
	// Acquire the middle entry repeatedly: the returned connection must be
	// the one that was tracked under that key (regression: a stale pointer
	// into the rearranged slice handed out a neighbour).
	for i := 0; i < 5; i++ {
		got, ok := p.Acquire(keys["dev"])
		if !ok || got != conns["dev"] {
			t.Fatalf("acquire #%d returned %p, want %p", i, got, conns["dev"])
		}
		p.Release(keys["dev"], got)
	}
	for _, u := range []string{"ops", "qa"} {
		if got, ok := p.Acquire(keys[u]); !ok || got != conns[u] {
			t.Fatalf("acquire %s returned %p, want %p", u, got, conns[u])
		}
	}
	_ = p.Close()
}

func TestPerHostLimitAndDeadConnections(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "pw"}, {Name: "dev", Password: "pw"}, {Name: "qa", Password: "pw"}, {Name: "sec", Password: "pw"}, {Name: "five", Password: "pw"}}})
	p := connpool.New(connpool.Options{MaxIdle: 8, MaxPerHost: 2})
	keys := []connpool.Key{}
	for _, u := range []string{"ops", "dev", "qa"} {
		k := connpool.Key{Address: "127.0.0.1", Port: srv.Port(), User: u}
		c := dial(t, env, srv, u)
		keys = append(keys, k)
		tracked := p.Track(k, c)
		if u == "qa" {
			if tracked {
				t.Fatal("per-host limit must refuse the third connection")
			}
			if _, err := c.NewSession(); err == nil {
				t.Fatal("refused connection must be closed")
			}
			continue
		}
		if !tracked {
			t.Fatalf("track %s", u)
		}
	}
	// The server goes away; the next acquisition must notice.
	srv.DropConnections()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && p.Len() > 0 {
		_, _ = p.Acquire(keys[0])
		time.Sleep(20 * time.Millisecond)
	}
	if p.Len() != 0 {
		t.Fatalf("dead connections kept: %d", p.Len())
	}
	_ = p.Close()
}

func TestIdleTimeoutAndHealthHook(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, shtOptions())
	now := time.Now()
	fail := false
	p := connpool.New(connpool.Options{MaxIdle: 4, IdleTimeout: time.Minute, Now: func() time.Time { return now }, Health: func(*sshx.Conn) error {
		if fail {
			return errHealth
		}
		return nil
	}})
	key := connpool.Key{Address: "127.0.0.1", Port: srv.Port(), User: "ops"}
	c := dial(t, env, srv, "ops")
	if !p.Track(key, c) {
		t.Fatal("track")
	}
	// A held connection is never idle-expired.
	now = now.Add(2 * time.Minute)
	if got, ok := p.Acquire(key); !ok || got != c {
		t.Fatal("held connection must survive the idle timeout")
	}
	// Both holds (Track and Acquire) are given up before the idle clock runs.
	p.Release(key, c)
	p.Release(key, c)
	now = now.Add(2 * time.Minute)
	if _, ok := p.Acquire(key); ok {
		t.Fatal("idle connection past the timeout must be discarded")
	}
	c = dial(t, env, srv, "ops")
	if !p.Track(key, c) {
		t.Fatal("track")
	}
	p.Release(key, c)
	fail = true
	if _, ok := p.Acquire(key); ok {
		t.Fatal("a connection failing the health check must be discarded")
	}
	if p.Len() != 0 {
		t.Fatalf("len=%d", p.Len())
	}
	_ = p.Close()
}

func shtOptions() sshtest.Options {
	return sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "pw"}}}
}

func TestStringRendersKeyWithoutSecrets(t *testing.T) {
	k := connpool.Key{Address: "10.0.0.1", Port: 2222, User: "ops", Path: "bastion/ops", Permissions: "{}"}
	if got := k.String(); got != "ops@10.0.0.1:2222 via [bastion/ops] perms {}" {
		t.Fatalf("string = %q", got)
	}
}
