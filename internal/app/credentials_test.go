package app

import (
	"testing"

	"mssh/internal/config"
)

func TestCredentialUsesTemplates(t *testing.T) {
	cfg := &config.Config{LoginProfiles: []config.LoginProfile{{Steps: []config.LoginStep{{
		Send:     "${credential:item} ${credential:item2}",
		Branches: []config.ExpectBranch{{Credential: "item"}, {Send: "${credential:item}"}},
	}}}}}
	if got := credentialUses(cfg, "item"); got != 3 {
		t.Fatalf("got %d references, want 3", got)
	}
}
