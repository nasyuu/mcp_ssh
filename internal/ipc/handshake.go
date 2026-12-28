package ipc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"sync"

	"mssh/internal/peercred"
)

// PeerIdentity is the operating-system identity of the connected peer as
// reported by the kernel. OK is false on platforms without peer credentials.
type PeerIdentity = peercred.Identity

// Hello is sent by the client as the "hello" frame params.
type Hello struct {
	Protocol      int      `json:"protocol"`
	ClientVersion string   `json:"client_version"`
	ClientID      string   `json:"client_id"`
	Token         string   `json:"token"`
	Features      []string `json:"features,omitempty"`
	MaxFrame      int      `json:"max_frame"`
}

// Welcome is returned by the daemon as the "welcome" frame result after a
// successful handshake. When the handshake is rejected the welcome frame
// carries an Error instead.
type Welcome struct {
	Protocol      int      `json:"protocol"`
	ServerVersion string   `json:"server_version"`
	InstanceID    string   `json:"instance_id"`
	Features      []string `json:"features,omitempty"`
	MaxFrame      int      `json:"max_frame"`
}

// Authenticator decides whether a client may use the daemon. Implementations
// must be safe for concurrent use. A returned error is sent to the client as
// the welcome frame's Error; a non-*Error becomes UNAUTHORIZED.
type Authenticator interface {
	Authenticate(ctx context.Context, hello Hello, peer PeerIdentity) (Welcome, error)
}

// TokenAuthenticator authenticates clients by a shared secret registered in
// advance by the daemon. Tokens are 256-bit values drawn from crypto/rand and
// encoded as 64 lowercase hex characters; only their SHA-256 digest is kept.
type TokenAuthenticator struct {
	mu     sync.RWMutex
	tokens map[string][sha256.Size]byte
}

// NewTokenAuthenticator returns an authenticator with no registered clients.
func NewTokenAuthenticator() *TokenAuthenticator {
	return &TokenAuthenticator{tokens: make(map[string][sha256.Size]byte)}
}

// Register issues a new token for clientID, replacing any previous one, and
// returns it in plaintext. This is the only moment the token is visible.
func (a *TokenAuthenticator) Register(clientID string) string {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic("ipc: crypto/rand unavailable: " + err.Error())
	}
	token := hex.EncodeToString(raw[:])
	a.mu.Lock()
	if a.tokens == nil {
		a.tokens = make(map[string][sha256.Size]byte)
	}
	a.tokens[clientID] = sha256.Sum256([]byte(token))
	a.mu.Unlock()
	return token
}

// Revoke removes clientID. Subsequent handshakes with its token fail with
// UNAUTHORIZED. Revoking an unknown client is a no-op.
func (a *TokenAuthenticator) Revoke(clientID string) {
	a.mu.Lock()
	delete(a.tokens, clientID)
	a.mu.Unlock()
}

// Authenticate implements Authenticator with a constant-time digest compare.
// Unknown clients and wrong tokens yield the same error.
func (a *TokenAuthenticator) Authenticate(_ context.Context, hello Hello, _ PeerIdentity) (Welcome, error) {
	a.mu.RLock()
	want, ok := a.tokens[hello.ClientID]
	a.mu.RUnlock()
	got := sha256.Sum256([]byte(hello.Token))
	if !ok || hello.Token == "" || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
		return Welcome{}, protocolError(CodeUnauthorized, "client %q is not authorized", hello.ClientID)
	}
	return Welcome{}, nil
}

// newInstanceID returns a random 128-bit identifier encoded as hex.
func newInstanceID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic("ipc: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(raw[:])
}

// negotiateFeatures keeps the client features the server supports. A nil
// server set means "accept whatever the client offers".
func negotiateFeatures(client, server []string) []string {
	if server == nil {
		return client
	}
	supported := make(map[string]bool, len(server))
	for _, f := range server {
		supported[f] = true
	}
	var out []string
	for _, f := range client {
		if supported[f] {
			out = append(out, f)
		}
	}
	return out
}

// negotiatedFrame returns the frame limit both sides must honour: the
// smaller positive limit, clamped to [1, HardMaxFrame].
func negotiatedFrame(a, b int) int {
	switch {
	case a <= 0 && b <= 0:
		return DefaultMaxFrame
	case a <= 0:
		return clampFrame(b)
	case b <= 0:
		return clampFrame(a)
	}
	return clampFrame(min(a, b))
}

func clampFrame(n int) int {
	if n > HardMaxFrame {
		return HardMaxFrame
	}
	if n < 1 {
		return 1
	}
	return n
}
