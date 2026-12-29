package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSubscribeRejectsUnavailableResource(t *testing.T) {
	s := &Server{}
	err := s.handleSubscribe(context.Background(), &mcp.SubscribeRequest{Params: &mcp.SubscribeParams{URI: "mssh://captures/c-1/summary"}})
	if err == nil {
		t.Fatal("subscription to an unavailable resource was accepted")
	}
	for _, uri := range []string{URIHosts, "mssh://sessions/s-1", "mssh://tasks/t-1/output"} {
		if !validSubscriptionURI(uri) {
			t.Fatalf("valid URI %q rejected", uri)
		}
	}
	if validSubscriptionURI("mssh://sessions/") || validSubscriptionURI("mssh://tasks/t-1") || validSubscriptionURI(strings.Replace(URIHosts, "mssh", "http", 1)) {
		t.Fatal("invalid subscription URI accepted")
	}
}
