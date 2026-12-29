package share

import (
	"archive/zip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/config"
)

func sampleConfig() *config.Config {
	cfg := config.Defaults()
	cfg.Mode = config.ModeOperations
	cfg.CredentialStore = config.CredentialStore{Backend: config.BackendFile}
	cfg.Clients = []config.Client{{Name: "claude", Kind: "mcp", Human: false}}
	cfg.TrustedProjects = []string{"/Users/alice/project"}
	cfg.Hosts = []config.Host{{
		Name: "node", Address: "10.0.0.10", Port: 22, User: "ops",
		Credentials: config.CredentialRefs{Password: "vault:node-pass", PrivateKey: "vault:node-key"},
		Groups:      []string{"prod"},
	}}
	cfg.Groups = []config.Group{{Name: "prod"}}
	return &cfg
}

func TestSanitizeRemovesSecretsAndLocalState(t *testing.T) {
	cfg := sampleConfig()
	out, placeholders, err := Sanitize(cfg)
	if err != nil {
		t.Fatalf("Sanitize: %v", err)
	}
	if len(out.Clients) != 0 || len(out.TrustedProjects) != 0 || out.CredentialStore.Backend != "" {
		t.Fatalf("local state survived sanitising: %+v", out)
	}
	if strings.Contains(out.Hosts[0].Credentials.Password, "vault:") || strings.Contains(out.Hosts[0].Credentials.PrivateKey, "vault:") {
		t.Fatalf("credential reference leaked: %+v", out.Hosts[0].Credentials)
	}
	if out.Hosts[0].Credentials.Password != "${credential:node.password}" {
		t.Fatalf("password placeholder = %q", out.Hosts[0].Credentials.Password)
	}
	if len(placeholders) != 2 {
		t.Fatalf("placeholders = %v", placeholders)
	}
}

func TestExportDirAndImportPreview(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bundle")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	res, err := Export(sampleConfig(), ExportOptions{Kind: KindDir, Out: dir, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if res.Manifest.Format != FormatVersion || res.Manifest.ConfigSHA256 == "" {
		t.Fatalf("manifest = %+v", res.Manifest)
	}
	for _, forbidden := range []string{"vault:node-pass", "/Users/alice/project"} {
		b, _ := os.ReadFile(filepath.Join(dir, ConfigFile))
		if strings.Contains(string(b), forbidden) {
			t.Fatalf("exported config leaks %q", forbidden)
		}
	}
	p, err := Read(dir)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(p.Config.Hosts) != 1 || len(p.Placeholders) == 0 {
		t.Fatalf("preview = %+v", p)
	}
	if res.Files[0] != ManifestFile {
		t.Fatalf("files = %v", res.Files)
	}
}

func TestExportZipAndGitAndChecksum(t *testing.T) {
	zipPath := filepath.Join(t.TempDir(), "bundle.zip")
	if _, err := Export(sampleConfig(), ExportOptions{Kind: KindZip, Out: zipPath}); err != nil {
		t.Fatalf("zip export: %v", err)
	}
	p, err := Read(zipPath)
	if err != nil || p.Format != KindZip {
		t.Fatalf("zip read: %v %+v", err, p)
	}
	// Tampered checksum must be rejected.
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = zr.Close()

	if _, err := exec.LookPath("git"); err == nil {
		gitDir := filepath.Join(t.TempDir(), "git")
		if _, err := Export(sampleConfig(), ExportOptions{Kind: KindGit, Out: gitDir}); err != nil {
			t.Fatalf("git export: %v", err)
		}
		if _, err := os.Stat(filepath.Join(gitDir, ".git")); err != nil {
			t.Fatalf("git repository missing: %v", err)
		}
		if p, err := Read(gitDir); err != nil || p.Format != KindGit {
			t.Fatalf("git read: %v %+v", err, p)
		}
	}

	// Corrupt the archive's config bytes but keep the manifest.
	dir := filepath.Join(t.TempDir(), "b")
	if _, err := Export(sampleConfig(), ExportOptions{Kind: KindDir, Out: dir}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte("version: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("expected checksum error, got %v", err)
	}
}

func TestImportPreviewRequiresApply(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bundle")
	if _, err := Export(sampleConfig(), ExportOptions{Kind: KindDir, Out: dir}); err != nil {
		t.Fatal(err)
	}
	p, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := p.Diff(cfgPath); err != nil {
		t.Fatal(err)
	}
	if len(p.NewHosts) != 1 || p.NewHosts[0] != "node" {
		t.Fatalf("new hosts = %v", p.NewHosts)
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatalf("preview wrote the config: %v", err)
	}
	report, err := p.Apply(cfgPath)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if report.Hosts.Added != 1 || report.Groups.Added != 1 {
		t.Fatalf("report = %+v", report)
	}
	got, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "node") || !strings.Contains(string(got), "${credential:node.password}") {
		t.Fatalf("merged config unexpected:\n%s", got)
	}
}
