package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mssh/internal/wire"
)

// Resource URIs served by the MCP adapter (Q159). Every read goes back through
// the daemon so permissions are re-checked on each access; the equivalent
// tools stay available for clients that do not consume resources.
const (
	URIHosts          = "mssh://hosts"
	URISessionPrefix  = "mssh://sessions/"
	URITaskOutputBase = "mssh://tasks/"
)

func (s *Server) registerResources() {
	s.mcp.AddResource(&mcp.Resource{
		URI:         URIHosts,
		Name:        "hosts",
		Description: "Authorised hosts with connection metadata (never secrets).",
		MIMEType:    "application/json",
	}, s.resourceHosts)
	s.mcp.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "mssh://sessions/{session_id}",
		Name:        "session",
		Description: "Current state, layers and control ownership of one session.",
		MIMEType:    "application/json",
	}, s.resourceSession)
	s.mcp.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: "mssh://tasks/{task_id}/output",
		Name:        "task output",
		Description: "Recent redacted output of one task.",
		MIMEType:    "application/json",
	}, s.resourceTaskOutput)
}

func jsonContents(uri string, v any) (*mcp.ReadResourceResult, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
		URI:      uri,
		MIMEType: "application/json",
		Text:     string(raw),
	}}}, nil
}

func (s *Server) resourceHosts(ctx context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	hosts, err := s.backend.HostList(ctx)
	if err != nil {
		return nil, err
	}
	if hosts == nil {
		hosts = []wire.HostInfo{}
	}
	return jsonContents(URIHosts, map[string]any{"hosts": hosts})
}

func (s *Server) resourceSession(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	id := strings.TrimPrefix(req.Params.URI, URISessionPrefix)
	if id == "" || strings.Contains(id, "/") {
		return nil, fmt.Errorf("unknown resource %q", req.Params.URI)
	}
	info, err := s.backend.SessionGet(ctx, id)
	if err != nil {
		return nil, err
	}
	return jsonContents(req.Params.URI, info)
}

func (s *Server) resourceTaskOutput(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
	rest := strings.TrimPrefix(req.Params.URI, URITaskOutputBase)
	if !strings.HasSuffix(rest, "/output") {
		return nil, fmt.Errorf("unknown resource %q", req.Params.URI)
	}
	id := strings.TrimSuffix(rest, "/output")
	if id == "" || strings.Contains(id, "/") {
		return nil, fmt.Errorf("unknown resource %q", req.Params.URI)
	}
	spec := wire.OutputSpec{Mode: "tail", Lines: 200}
	out, err := s.backend.TaskOutput(ctx, id, spec)
	if err != nil {
		return nil, err
	}
	return jsonContents(req.Params.URI, map[string]any{
		"task_id":   id,
		"output":    string(out.Bytes),
		"cursor":    out.NextCursor,
		"truncated": out.Truncated,
		"done":      out.Done,
	})
}

// resourceURI extracts the resource URI carried by a resource request.
func resourceURI(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "mssh" {
		return "", fmt.Errorf("unknown resource %q", raw)
	}
	return u.String(), nil
}

// eventURI maps a daemon event stream to the resource URI it updates.
func eventURI(stream string) string {
	switch {
	case strings.HasPrefix(stream, "task:"):
		return URITaskOutputBase + strings.TrimPrefix(stream, "task:") + "/output"
	case strings.HasPrefix(stream, "session:"):
		return URISessionPrefix + strings.TrimPrefix(stream, "session:")
	}
	return ""
}

func validSubscriptionURI(uri string) bool {
	if uri == URIHosts {
		return true
	}
	if id := strings.TrimPrefix(uri, URISessionPrefix); uri != id && id != "" && !strings.Contains(id, "/") {
		return true
	}
	if rest := strings.TrimPrefix(uri, URITaskOutputBase); rest != uri && strings.HasSuffix(rest, "/output") {
		id := strings.TrimSuffix(rest, "/output")
		return id != "" && !strings.Contains(id, "/")
	}
	return false
}

// handleSubscribe registers a resource subscription for one MCP session and
// starts the event watcher on first use. Updates are pushed as
// notifications/resources/updated; clients that miss notifications fall back
// to cursor-based polling (Q158).
func (s *Server) handleSubscribe(_ context.Context, req *mcp.SubscribeRequest) error {
	uri, err := resourceURI(req.Params.URI)
	if err != nil {
		return err
	}
	if !validSubscriptionURI(uri) {
		return fmt.Errorf("resource %q cannot be subscribed", uri)
	}
	s.subMu.Lock()
	defer s.subMu.Unlock()
	if s.subs == nil {
		s.subs = map[string]map[*mcp.ServerSession]struct{}{}
	}
	if s.subs[uri] == nil {
		s.subs[uri] = map[*mcp.ServerSession]struct{}{}
	}
	s.subs[uri][req.Session] = struct{}{}
	s.startWatcherLocked()
	return nil
}

func (s *Server) handleUnsubscribe(_ context.Context, req *mcp.UnsubscribeRequest) error {
	uri, err := resourceURI(req.Params.URI)
	if err != nil {
		return err
	}
	s.subMu.Lock()
	if sessions := s.subs[uri]; sessions != nil {
		delete(sessions, req.Session)
		if len(sessions) == 0 {
			delete(s.subs, uri)
		}
	}
	var cancel context.CancelFunc
	var done chan struct{}
	if len(s.subs) == 0 && s.watchCancel != nil {
		cancel, done = s.watchCancel, s.watchDone
		s.watchCancel, s.watchDone = nil, nil
	}
	s.subMu.Unlock()
	if cancel != nil {
		// Release subMu before cancelling and waiting to prevent AB-BA deadlock
		// with watchEvents acquiring subMu in hasSubscribers/notify/dropSession (CON-1).
		cancel()
		<-done
	}
	return nil
}

func (s *Server) startWatcherLocked() {
	if s.watchCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.watchCancel = cancel
	s.watchDone = done
	go s.watchEvents(ctx, done)
}

func (s *Server) stopWatcher() {
	s.subMu.Lock()
	cancel, done := s.watchCancel, s.watchDone
	s.watchCancel, s.watchDone = nil, nil
	s.subMu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// Close stops background subscriptions; Serve calls it on return.
func (s *Server) Close() { s.stopWatcher() }

func (s *Server) watchEvents(ctx context.Context, done chan struct{}) {
	defer func() {
		s.subMu.Lock()
		if s.watchDone == done {
			s.watchCancel, s.watchDone = nil, nil
		}
		s.subMu.Unlock()
		close(done)
	}()
	cursor := ""
	for {
		page, err := s.backend.Events(ctx, cursor, 200)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(500 * time.Millisecond):
			}
			continue
		}
		if page != nil {
			if page.Cursor != "" {
				cursor = page.Cursor
			}
			for _, ev := range page.Events {
				s.notifyResourceUpdate(ctx, eventURI(ev.Stream))
			}
		}
		if !s.hasSubscribers() {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (s *Server) hasSubscribers() bool {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	return len(s.subs) > 0
}

func (s *Server) notifyResourceUpdate(ctx context.Context, uri string) {
	if uri == "" {
		return
	}
	s.subMu.Lock()
	sessions := make([]*mcp.ServerSession, 0, len(s.subs[uri]))
	for ss := range s.subs[uri] {
		sessions = append(sessions, ss)
	}
	s.subMu.Unlock()
	for _, ss := range sessions {
		nctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := ss.NotifyResourceUpdated(nctx, &mcp.ResourceUpdatedNotificationParams{URI: uri})
		cancel()
		if err != nil {
			s.dropSession(ss)
		}
	}
}

func (s *Server) dropSession(ss *mcp.ServerSession) {
	s.subMu.Lock()
	defer s.subMu.Unlock()
	for uri, sessions := range s.subs {
		delete(sessions, ss)
		if len(sessions) == 0 {
			delete(s.subs, uri)
		}
	}
	if len(s.subs) == 0 {
		if s.watchCancel != nil && s.watchDone != nil {
			// The watcher may be the caller; only cancel, never block here.
			s.watchCancel()
		}
		s.watchCancel, s.watchDone = nil, nil
	}
}
