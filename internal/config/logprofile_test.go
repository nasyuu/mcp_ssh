package config_test

import (
	"strings"
	"testing"

	"mssh/internal/config"
)

func validLogProfileConfig() config.Config {
	cfg := config.Defaults()
	cfg.Hosts = []config.Host{{Name: "node", Address: "127.0.0.1", LogProfiles: []string{"app"}}}
	cfg.LogProfiles = []config.LogProfile{{
		Name: "app", Kind: "file", Path: "/var/log/app.log", Format: "json", Timezone: "UTC",
	}}
	return cfg
}

func TestLogProfileValidationAcceptsValidConfig(t *testing.T) {
	if err := config.Validate(validLogProfileConfig(), "test"); err != nil {
		t.Fatalf("valid log profile config rejected: %v", err)
	}
}

func TestLogProfileValidationRejectsBadValues(t *testing.T) {
	cases := []struct {
		name string
		mut  func(cfg *config.Config)
		want string
	}{
		{"empty name", func(c *config.Config) { c.LogProfiles[0].Name = "" }, "log_profiles[0].name"},
		{"duplicate", func(c *config.Config) { c.LogProfiles = append(c.LogProfiles, c.LogProfiles[0]) }, "duplicate log profile"},
		{"unknown kind", func(c *config.Config) { c.LogProfiles[0].Kind = "gopher" }, "unknown log source kind"},
		{"command without command", func(c *config.Config) { c.LogProfiles[0].Kind = "command" }, "command log profiles require a command"},
		{"bad timezone", func(c *config.Config) { c.LogProfiles[0].Timezone = "Mars/Phobos" }, "unknown timezone"},
		{"empty path", func(c *config.Config) { c.LogProfiles[0].Paths = []string{""} }, "log path must not be empty"},
		{"unknown host ref", func(c *config.Config) { c.Hosts[0].LogProfiles = []string{"missing"} }, `unknown log profile "missing"`},
		{"unknown group ref", func(c *config.Config) { c.Groups = []config.Group{{Name: "g", LogProfiles: []string{"missing"}}} }, `unknown log profile "missing"`},
		{"unknown format", func(c *config.Config) { c.LogProfiles[0].Format = "xml" }, "unknown log format"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validLogProfileConfig()
			tc.mut(&cfg)
			err := config.Validate(cfg, "test")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate error = %v, want containing %q", err, tc.want)
			}
		})
	}
}
