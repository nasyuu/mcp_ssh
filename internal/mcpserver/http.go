package mcpserver

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// HTTPOptions configures the optional Streamable HTTP transport (Q170, Q237).
// The transport is disabled unless a listener address is supplied; it serves
// only the MCP endpoint behind a bearer token and never exposes daemon
// management, credentials or human approval endpoints.
type HTTPOptions struct {
	Addr     string
	Token    string
	CertFile string
	KeyFile  string
	Logger   *slog.Logger
}

// HTTPHandler returns the MCP-only Streamable HTTP handler. Every request
// must carry "Authorization: Bearer <token>"; unknown paths are 404.
func (s *Server) HTTPHandler(token string, logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s.mcp }, &mcp.StreamableHTTPOptions{Logger: logger})
	mux.Handle("/mcp", requireBearer(token, streamable))
	return mux
}

func requireBearer(token string, next http.Handler) http.Handler {
	want := []byte("Bearer " + token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := []byte(r.Header.Get("Authorization"))
		if token == "" || len(got) != len(want) || subtle.ConstantTimeCompare(got, want) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="mssh"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ServeHTTP runs the optional Streamable HTTP listener until ctx ends.
// Loopback listeners may use plain HTTP with a bearer token; any other bind
// address requires a TLS certificate and key.
func (s *Server) ServeHTTP(ctx context.Context, o HTTPOptions) error {
	if o.Addr == "" {
		return errors.New("mcpserver: streamable HTTP requires a listen address")
	}
	host, _, err := net.SplitHostPort(o.Addr)
	if err != nil {
		return fmt.Errorf("mcpserver: invalid HTTP listen address %q: %w", o.Addr, err)
	}
	if o.Token == "" {
		return errors.New("mcpserver: streamable HTTP requires a bearer token")
	}
	ip := net.ParseIP(host)
	loopback := host == "localhost" || (ip != nil && ip.IsLoopback())
	useTLS := o.CertFile != "" || o.KeyFile != ""
	if useTLS && (o.CertFile == "" || o.KeyFile == "") {
		return errors.New("mcpserver: both certificate and key are required for TLS")
	}
	if !loopback && !useTLS {
		return errors.New("mcpserver: streamable HTTP on a non-loopback address requires TLS (certificate and key)")
	}
	ln, err := net.Listen("tcp", o.Addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           s.HTTPHandler(o.Token, o.Logger),
		ReadHeaderTimeout: 10 * time.Second,
	}
	scheme := "http"
	if useTLS {
		scheme = "https"
	}
	if o.Logger != nil {
		o.Logger.Info("MCP Streamable HTTP listening", "url", scheme+"://"+ln.Addr().String()+"/mcp")
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	if useTLS {
		err = srv.ServeTLS(ln, o.CertFile, o.KeyFile)
	} else {
		err = srv.Serve(ln)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
