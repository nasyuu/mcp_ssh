package release

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSemverParseAndCompare(t *testing.T) {
	v, err := ParseVersion("v1.2.3")
	if err != nil || v.Major != 1 || v.Minor != 2 || v.Patch != 3 {
		t.Fatalf("ParseVersion = %+v, %v", v, err)
	}
	if _, err := ParseVersion("1.2"); err == nil {
		t.Fatal("accepted invalid version")
	}
	a, _ := ParseVersion("v1.0.0-beta.1")
	b, _ := ParseVersion("1.0.0")
	c, _ := ParseVersion("1.0.1")
	cSame, _ := ParseVersion("1.0.1")
	if a.Compare(b) >= 0 || b.Compare(c) >= 0 || c.Compare(cSame) != 0 {
		t.Fatal("version ordering wrong")
	}
}

func TestManifestChecksumsAndSignature(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"mssh_1.0.0_linux_amd64.tar.gz", "mssh_1.0.0_darwin_arm64.tar.gz", "mssh_1.0.0_windows_amd64.zip"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("payload-"+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	built := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	if err := WriteSBOM(filepath.Join(dir, "sbom.cdx.json"), "1.0.0", []Module{{Path: "github.com/example/dep", Version: "v1.2.3"}, {Path: "mssh", Version: "(devel)", Main: true}}); err != nil {
		t.Fatal(err)
	}
	m, err := BuildManifest(dir, "1.0.0", "abc123", built)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Artifacts) != 3 || m.Artifacts[0].OS == "" || m.SBOM == "" || m.Commit != "abc123" {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	if err := WriteManifest(dir, m); err != nil {
		t.Fatal(err)
	}
	if err := WriteChecksums(dir); err != nil {
		t.Fatal(err)
	}
	if err := VerifyChecksums(dir, ""); err != nil {
		t.Fatal(err)
	}
	if err := VerifyChecksums(dir, "mssh_1.0.0_linux_amd64.tar.gz"); err != nil {
		t.Fatal(err)
	}
	// Tampering is detected.
	if err := os.WriteFile(filepath.Join(dir, "mssh_1.0.0_linux_amd64.tar.gz"), []byte("evil"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := VerifyChecksums(dir, "mssh_1.0.0_linux_amd64.tar.gz"); err == nil {
		t.Fatal("tampered artifact verified")
	}
	// Signature round trip.
	pub, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, ManifestName))
	sig := Sign(priv, data)
	if err := Verify(pub, data, sig); err != nil {
		t.Fatal(err)
	}
	if err := Verify(pub, append(data, '!'), sig); err == nil {
		t.Fatal("signature verified for modified data")
	}
	// Key encodings round-trip.
	if err := os.WriteFile(filepath.Join(dir, "key"), []byte(EncodePrivateKey(priv)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "key.pub"), []byte(EncodePublicKey(pub)), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadPrivateKey(filepath.Join(dir, "key"))
	if err != nil || !loaded.Equal(priv) {
		t.Fatalf("private key round trip: %v", err)
	}
	loadedPub, err := LoadPublicKey(filepath.Join(dir, "key.pub"))
	if err != nil || !loadedPub.Equal(pub) {
		t.Fatalf("public key round trip: %v", err)
	}
	parsed, err := ReadManifest(filepath.Join(dir, ManifestName))
	if err != nil || parsed.Version != "1.0.0" || len(parsed.Artifacts) != 3 {
		t.Fatalf("ReadManifest = %+v, %v", parsed, err)
	}
	sbom, _ := os.ReadFile(filepath.Join(dir, "sbom.cdx.json"))
	var doc map[string]any
	if err := json.Unmarshal(sbom, &doc); err != nil || doc["bomFormat"] != "CycloneDX" || !strings.Contains(string(sbom), "github.com/example/dep") {
		t.Fatalf("invalid SBOM: %s", sbom)
	}
}
