package connpool_test

import (
	"testing"

	"mssh/internal/connpool"
	"mssh/internal/sshtest"
	"mssh/internal/sshx"
)

func TestCovMid1DefaultsAndHealthSetter(t *testing.T) {
	// Zero values select the documented defaults for both limits.
	_ = connpool.New(connpool.Options{MaxPerHost: 1})
	_ = connpool.New(connpool.Options{MaxIdle: 1})

	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "pw"}}})
	p := connpool.New(connpool.Options{MaxIdle: 4, MaxPerHost: 4})
	key := connpool.Key{Address: "127.0.0.1", Port: srv.Port(), User: "ops"}
	p.SetHealth(func(*sshx.Conn) error { return nil })
	p.SetHealth(nil)
	c := dial(t, env, srv, "ops")
	if !p.Track(key, c) {
		t.Fatal("Track healthy connection")
	}
	if got, ok := p.Acquire(key); !ok || got != c {
		t.Fatal("Acquire after SetHealth(nil)")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("second Close = %v, want nil", err)
	}
}

func TestCovMid1TrackRejectionsAndDuplicates(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "pw"}}})
	key := connpool.Key{Address: "127.0.0.1", Port: srv.Port(), User: "ops"}

	// Duplicate key is accepted without registering another entry.
	p := connpool.New(connpool.Options{MaxIdle: 4, MaxPerHost: 4})
	c := dial(t, env, srv, "ops")
	if !p.Track(key, c) {
		t.Fatal("first Track")
	}
	if !p.Track(key, c) {
		t.Fatal("duplicate Track should succeed")
	}
	if p.Len() != 1 {
		t.Fatalf("duplicate Track changed Len to %d", p.Len())
	}
	_ = p.Close()

	// nil connection is rejected.
	p2 := connpool.New(connpool.Options{})
	if p2.Track(key, nil) {
		t.Fatal("nil connection must be rejected")
	}

	// Closed transport is rejected and closed by Track.
	p3 := connpool.New(connpool.Options{})
	dead := dial(t, env, srv, "ops")
	if err := dead.Close(); err != nil {
		t.Fatal(err)
	}
	if p3.Track(key, dead) {
		t.Fatal("closed connection must be rejected")
	}

	// Unhealthy connection is rejected and closed.
	p4 := connpool.New(connpool.Options{Health: func(*sshx.Conn) error { return errHealth }})
	unhealthy := dial(t, env, srv, "ops")
	if p4.Track(key, unhealthy) {
		t.Fatal("unhealthy connection must be rejected")
	}
	if _, err := unhealthy.NewSession(); err == nil {
		t.Fatal("rejected unhealthy connection must be closed")
	}

	// Track after the pool is closed closes the connection.
	p5 := connpool.New(connpool.Options{})
	if err := p5.Close(); err != nil {
		t.Fatal(err)
	}
	late := dial(t, env, srv, "ops")
	if p5.Track(key, late) {
		t.Fatal("Track on closed pool must fail")
	}
	if _, err := late.NewSession(); err == nil {
		t.Fatal("connection refused by closed pool must be closed")
	}
}

func TestCovMid1MaxIdleEviction(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "pw"}, {Name: "dev", Password: "pw"}}})
	p := connpool.New(connpool.Options{MaxIdle: 1, MaxPerHost: 4})
	keyOps := connpool.Key{Address: "127.0.0.1", Port: srv.Port(), User: "ops"}
	keyDev := connpool.Key{Address: "127.0.0.1", Port: srv.Port(), User: "dev"}
	c1 := dial(t, env, srv, "ops")
	if !p.Track(keyOps, c1) {
		t.Fatal("track ops")
	}
	c2 := dial(t, env, srv, "dev")
	if !p.Track(keyDev, c2) {
		t.Fatal("track dev")
	}
	if p.Len() != 1 {
		t.Fatalf("Len = %d, want 1 after eviction", p.Len())
	}
	if _, ok := p.Acquire(keyOps); ok {
		t.Fatal("evicted connection must not be acquirable")
	}
	if _, err := c1.NewSession(); err == nil {
		t.Fatal("evicted connection must be closed")
	}
	if got, ok := p.Acquire(keyDev); !ok || got != c2 {
		t.Fatal("newest connection must survive")
	}
	_ = p.Close()
}

func TestCovMid1ReleaseDiscardBranches(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "pw"}, {Name: "dev", Password: "pw"}}})
	key := connpool.Key{Address: "127.0.0.1", Port: srv.Port(), User: "ops"}
	otherKey := connpool.Key{Address: "127.0.0.1", Port: srv.Port(), User: "dev"}

	p := connpool.New(connpool.Options{MaxIdle: 4, MaxPerHost: 4})
	c := dial(t, env, srv, "ops")
	if !p.Track(key, c) {
		t.Fatal("track")
	}
	other := dial(t, env, srv, "dev")
	// Unknown key and mismatched connection are ignored by Release.
	p.Release(otherKey, c)
	p.Release(key, other)
	if p.Len() != 1 {
		t.Fatalf("Len = %d after ignored releases", p.Len())
	}
	// Discard with a mismatched connection closes it but keeps the entry.
	p.Discard(key, other)
	if p.Len() != 1 {
		t.Fatalf("Len = %d after mismatched Discard", p.Len())
	}
	if _, ok := p.Acquire(key); !ok {
		t.Fatal("entry should still be acquirable")
	}
	// Discard matching connection removes the entry and closes it.
	p.Discard(key, c)
	if p.Len() != 0 {
		t.Fatalf("Len = %d after Discard", p.Len())
	}
	if _, err := c.NewSession(); err == nil {
		t.Fatal("discarded connection must be closed")
	}
	// Unknown-key Discard still closes the passed connection.
	stray := dial(t, env, srv, "ops")
	p.Discard(otherKey, stray)
	if _, err := stray.NewSession(); err == nil {
		t.Fatal("stray connection must be closed by Discard")
	}
	// Release after close closes the connection.
	c2 := dial(t, env, srv, "ops")
	if !p.Track(key, c2) {
		t.Fatal("track c2")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	p.Release(key, c2)
	if _, err := c2.NewSession(); err == nil {
		t.Fatal("released connection after close must be closed")
	}
}
