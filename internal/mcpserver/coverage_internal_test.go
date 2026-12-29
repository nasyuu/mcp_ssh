package mcpserver

import (
	"log/slog"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCoverageEventURIMapping(t *testing.T) {
	if got := eventURI("task:t-9"); got != URITaskOutputBase+"t-9/output" {
		t.Fatalf("task event URI = %q", got)
	}
	if got := eventURI("session:s-3"); got != URISessionPrefix+"s-3" {
		t.Fatalf("session event URI = %q", got)
	}
	if got := eventURI("hosts"); got != "" {
		t.Fatalf("unrelated event URI = %q, want empty", got)
	}
}

func TestCoverageDropSessionCleansSubscriptions(t *testing.T) {
	a := &mcp.ServerSession{}
	b := &mcp.ServerSession{}
	canceled := false
	done := make(chan struct{})
	s := &Server{
		subs: map[string]map[*mcp.ServerSession]struct{}{
			URIHosts:                         {a: {}, b: {}},
			URISessionPrefix + "s-1":         {a: {}},
			URITaskOutputBase + "t-1/output": {b: {}},
		},
		watchCancel: func() { canceled = true },
		watchDone:   done,
	}

	// Removing one session prunes only its URIs and keeps the watcher alive.
	s.dropSession(a)
	if _, ok := s.subs[URIHosts][a]; ok {
		t.Fatal("dropped session still subscribed to hosts")
	}
	if _, ok := s.subs[URIHosts][b]; !ok {
		t.Fatal("other session lost hosts subscription")
	}
	if _, ok := s.subs[URISessionPrefix+"s-1"]; ok {
		t.Fatal("empty URI was not pruned")
	}
	if _, ok := s.subs[URITaskOutputBase+"t-1/output"][b]; !ok {
		t.Fatal("other session lost task subscription")
	}
	if canceled || s.watchCancel == nil || s.watchDone == nil {
		t.Fatal("watcher stopped while subscriptions remained")
	}

	// Removing the last session cancels the watcher and clears its state.
	s.dropSession(b)
	if len(s.subs) != 0 {
		t.Fatalf("subs not empty after last drop: %+v", s.subs)
	}
	if !canceled {
		t.Fatal("watcher was not canceled after last session dropped")
	}
	if s.watchCancel != nil || s.watchDone != nil {
		t.Fatal("watcher state not cleared")
	}
}

func TestCoverageDropSessionWithoutWatcher(t *testing.T) {
	// A server with no subscriptions and no watcher is a safe no-op.
	s := &Server{}
	s.dropSession(&mcp.ServerSession{})
	if len(s.subs) != 0 || s.watchCancel != nil || s.watchDone != nil {
		t.Fatalf("unexpected state after no-op drop: %+v", s)
	}
}

func TestCoverageLoggerAccessor(t *testing.T) {
	s := &Server{log: slog.Default()}
	if s.Logger() != slog.Default() {
		t.Fatal("Logger did not return the configured logger")
	}
}
