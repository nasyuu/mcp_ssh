package release

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCovMid1VersionOrderingBoundaries(t *testing.T) {
	base, err := ParseVersion("1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"2.0.0", "1.3.0", "1.2.4"} {
		o, err := ParseVersion(s)
		if err != nil {
			t.Fatal(err)
		}
		if base.Compare(o) != -1 || o.Compare(base) != 1 {
			t.Errorf("Compare(%v, %s) = %d, want -1/1", base, s, base.Compare(o))
		}
	}
	pre, _ := ParseVersion("1.2.3-beta.1")
	rel, _ := ParseVersion("1.2.3")
	if pre.Compare(rel) != -1 || rel.Compare(pre) != 1 {
		t.Errorf("prerelease ordering wrong: %d %d", pre.Compare(rel), rel.Compare(pre))
	}
	other, _ := ParseVersion("1.2.3-beta.2")
	if pre.Compare(other) >= 0 {
		t.Errorf("prerelease string ordering wrong")
	}
}

func TestCovMid1HashFileErrors(t *testing.T) {
	if _, _, err := HashFile(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("HashFile missing should fail")
	}
	if _, _, err := HashFile(t.TempDir()); err == nil {
		t.Fatal("HashFile directory should fail")
	}
}

func TestCovMid1BuildManifestBranches(t *testing.T) {
	dir := t.TempDir()
	if _, err := BuildManifest(dir, "bad", "", time.Now()); err == nil {
		t.Fatal("invalid version should fail")
	}
	if _, err := BuildManifest(filepath.Join(dir, "missing"), "1.0.0", "", time.Now()); err == nil {
		t.Fatal("missing dir should fail")
	}
	if _, err := BuildManifest(dir, "1.0.0", "", time.Now()); err == nil {
		t.Fatal("empty dir should fail")
	}
	// A subdirectory is skipped; an unrelated file is skipped too.
	if err := os.MkdirAll(filepath.Join(dir, "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A dangling symlink with a package-shaped name fails hashing.
	if err := os.Symlink(filepath.Join(dir, "nowhere"), filepath.Join(dir, "mssh_1.0.0_linux_amd64.tar.gz")); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildManifest(dir, "1.0.0", "", time.Now()); err == nil {
		t.Fatal("dangling package symlink should fail")
	}
	if err := os.Remove(filepath.Join(dir, "mssh_1.0.0_linux_amd64.tar.gz")); err != nil {
		t.Fatal(err)
	}
	// A directory at the SBOM path makes the SBOM hash fail, leaving it empty.
	if err := os.MkdirAll(filepath.Join(dir, "sbom.cdx.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mssh_1.0.0_linux_amd64.tar.gz"), []byte("pkg"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := BuildManifest(dir, "1.0.0", "c", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if m.SBOM != "" {
		t.Errorf("SBOM hash should be empty, got %q", m.SBOM)
	}
	if len(m.Artifacts) != 1 || m.Artifacts[0].Kind != "tar.gz" {
		t.Errorf("artifacts = %+v", m.Artifacts)
	}
}

func TestCovMid1ManifestReadWriteBranches(t *testing.T) {
	dir := t.TempDir()
	if _, err := ReadManifest(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing manifest should fail")
	}
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, err := ReadManifest(write("bad.json", "{oops")); err == nil {
		t.Fatal("invalid JSON should fail")
	}
	if _, err := ReadManifest(write("fmt.json", `{"format":9,"version":"1.0.0"}`)); err == nil {
		t.Fatal("wrong format should fail")
	}
	if _, err := ReadManifest(write("ver.json", `{"format":1,"version":"x"}`)); err == nil {
		t.Fatal("invalid version should fail")
	}
	// WriteManifest into a missing directory surfaces the write error.
	if err := WriteManifest(filepath.Join(dir, "missing"), Manifest{Format: FormatVersion, Version: "1.0.0"}); err == nil {
		t.Fatal("WriteManifest into missing dir should fail")
	}
}

func TestCovMid1ChecksumBranches(t *testing.T) {
	dir := t.TempDir()
	if err := WriteChecksums(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("WriteChecksums missing dir should fail")
	}
	if err := VerifyChecksums(dir, ""); err == nil {
		t.Fatal("VerifyChecksums without SHA256SUMS should fail")
	}
	// Dangling symlink makes hashing fail during WriteChecksums.
	if err := os.Symlink(filepath.Join(dir, "nowhere"), filepath.Join(dir, "dangling.bin")); err != nil {
		t.Fatal(err)
	}
	if err := WriteChecksums(dir); err == nil {
		t.Fatal("WriteChecksums with dangling symlink should fail")
	}
	if err := os.Remove(filepath.Join(dir, "dangling.bin")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.bin"), []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Malformed line.
	if err := os.WriteFile(filepath.Join(dir, ChecksumsName), []byte("onlyonecolumn\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyChecksums(dir, ""); err == nil {
		t.Fatal("malformed checksum line should fail")
	}
	// Listed file is missing.
	if err := os.WriteFile(filepath.Join(dir, ChecksumsName), []byte(strings.Repeat("0", 64)+"  gone.bin\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyChecksums(dir, ""); err == nil {
		t.Fatal("missing listed file should fail")
	}
	// Requested name is not listed.
	if err := WriteChecksums(dir); err != nil {
		t.Fatal(err)
	}
	if err := VerifyChecksums(dir, "other.bin"); err == nil || !strings.Contains(err.Error(), "not listed") {
		t.Fatalf("unlisted name error = %v", err)
	}
	// A blank line is ignored and filtering by name skips other entries.
	if err := os.WriteFile(filepath.Join(dir, ChecksumsName), append([]byte("\n"), mustRead(t, filepath.Join(dir, ChecksumsName))...), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyChecksums(dir, "a.bin"); err != nil {
		t.Fatalf("filtered verify: %v", err)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCovMid1PrivateKeyEncodings(t *testing.T) {
	pub, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := LoadPrivateKey(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing private key should fail")
	}
	// Standard padded base64 of the seed.
	padded := base64.StdEncoding.EncodeToString(priv.Seed())
	got, err := ParsePrivateKey([]byte(padded))
	if err != nil || !got.Equal(priv) {
		t.Fatalf("padded base64 key: %v", err)
	}
	// Raw 32-byte seed.
	got, err = ParsePrivateKey(priv.Seed())
	if err != nil || !got.Equal(priv) {
		t.Fatalf("raw seed key: %v", err)
	}
	// PEM PKCS#8 Ed25519.
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	got, err = ParsePrivateKey(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	if err != nil || !got.Equal(priv) {
		t.Fatalf("PEM ed25519 key: %v", err)
	}
	// PEM PKCS#8 holds a non-Ed25519 key.
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecDER, err := x509.MarshalPKCS8PrivateKey(ec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParsePrivateKey(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecDER})); err == nil || !strings.Contains(err.Error(), "not an Ed25519") {
		t.Fatalf("non-Ed25519 PEM error = %v", err)
	}
	// Malformed PEM body.
	if _, err := ParsePrivateKey(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("junk")})); err == nil {
		t.Fatal("malformed PKCS8 body should fail")
	}
	// Unsupported text.
	if _, err := ParsePrivateKey([]byte("not a key")); err == nil {
		t.Fatal("garbage key should fail")
	}
	if _, err := LoadPrivateKey(filepath.Join(dir, "missing.pub")); err == nil {
		t.Fatal("missing public key should fail")
	}
	_ = pub
}

func TestCovMid1PublicKeyEncodingsAndVerify(t *testing.T) {
	pub, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := LoadPublicKey(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing public key should fail")
	}
	// Raw base64 without padding exercises the RawStdEncoding fallback.
	raw := base64.RawStdEncoding.EncodeToString(pub)
	got, err := ParsePublicKey([]byte(raw))
	if err != nil || !got.Equal(pub) {
		t.Fatalf("raw base64 public key: %v", err)
	}
	// PEM PKIX.
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	got, err = ParsePublicKey(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	if err != nil || !got.Equal(pub) {
		t.Fatalf("PEM public key: %v", err)
	}
	// PEM holds a non-Ed25519 key.
	rsaKey, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	rsaDER, err := x509.MarshalPKIXPublicKey(&rsaKey.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParsePublicKey(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: rsaDER})); err == nil || !strings.Contains(err.Error(), "not an Ed25519") {
		t.Fatalf("non-Ed25519 public PEM error = %v", err)
	}
	if _, err := ParsePublicKey(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("junk")})); err == nil {
		t.Fatal("malformed public PEM should fail")
	}
	if _, err := ParsePublicKey([]byte("!!!")); err == nil {
		t.Fatal("invalid base64 should fail")
	}
	if _, err := ParsePublicKey([]byte(base64.StdEncoding.EncodeToString([]byte("short")))); err == nil {
		t.Fatal("wrong-length public key should fail")
	}
	if err := Verify(ed25519.PublicKey{1}, nil, nil); err == nil {
		t.Fatal("wrong-length public key should not verify")
	}
	if err := Verify(pub, []byte("data"), Sign(priv, []byte("data"))); err != nil {
		t.Fatal(err)
	}
}

func TestCovMid1SBOMSkipsAndWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sbom.cdx.json")
	modules := []Module{
		{Path: "main/mod", Version: "v1.0.0", Main: true},
		{Path: "empty/mod", Version: ""},
		{Path: "devel/mod", Version: "(devel)"},
		{Path: "keep/b", Version: "v2.3.4"},
		{Path: "keep/a", Version: "v0.1.0"},
	}
	if err := WriteSBOM(path, "1.0.0", modules); err != nil {
		t.Fatal(err)
	}
	text := string(mustRead(t, path))
	for _, unwanted := range []string{"main/mod", "empty/mod", "devel/mod"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("SBOM included skipped module %q: %s", unwanted, text)
		}
	}
	if !strings.Contains(text, `"name": "keep/a"`) || !strings.Contains(text, `"version": "2.3.4"`) {
		t.Errorf("SBOM missing expected component:\n%s", text)
	}
	if strings.Index(text, "keep/a") > strings.Index(text, "keep/b") {
		t.Errorf("components not sorted:\n%s", text)
	}
	if err := WriteSBOM(filepath.Join(t.TempDir(), "missing", "sbom.json"), "1.0.0", nil); err == nil {
		t.Fatal("WriteSBOM into missing dir should fail")
	}
}
