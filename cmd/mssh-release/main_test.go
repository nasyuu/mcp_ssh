package main

import (
	"encoding/base64"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/release"
)

func TestKeygenSignVerifyFlow(t *testing.T) {
	dir := t.TempDir()
	if err := cmdKeygen(nil); err == nil {
		t.Fatal("keygen without flags must fail")
	}
	if err := cmdKeygen([]string{"-bad"}); err == nil {
		t.Fatal("keygen bad flag must fail")
	}
	priv := filepath.Join(dir, "release.key")
	pub := filepath.Join(dir, "release.pub")
	if err := cmdKeygen([]string{"-private", priv, "-public", pub}); err != nil {
		t.Fatalf("keygen: %v", err)
	}
	st, err := os.Stat(priv)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("private key mode = %v, %v", st, err)
	}
	if err := cmdKeygen([]string{"-private", priv, "-public", pub}); err == nil {
		t.Fatal("keygen without -force must refuse existing keys")
	}
	if err := cmdKeygen([]string{"-private", priv, "-public", pub, "-force"}); err != nil {
		t.Fatalf("keygen force: %v", err)
	}

	input := filepath.Join(dir, "manifest.json")
	msg := []byte("hello release")
	if err := os.WriteFile(input, msg, 0o600); err != nil {
		t.Fatal(err)
	}
	sigPath := filepath.Join(dir, "manifest.json.sig")
	if err := cmdSign(nil); err == nil {
		t.Fatal("sign without flags must fail")
	}
	if err := cmdSign([]string{"-key", filepath.Join(dir, "missing.key"), "-in", input, "-out", sigPath}); err == nil {
		t.Fatal("sign with missing key must fail")
	}
	if err := cmdSign([]string{"-key", priv, "-in", filepath.Join(dir, "missing.json"), "-out", sigPath}); err == nil {
		t.Fatal("sign with missing input must fail")
	}
	if err := cmdSign([]string{"-key", priv, "-in", input, "-out", sigPath}); err != nil {
		t.Fatalf("sign: %v", err)
	}
	raw, err := os.ReadFile(sigPath)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := release.DecodeSignature(raw)
	if err != nil || len(decoded) != 64 {
		t.Fatalf("decodeSignature = %d bytes, %v", len(decoded), err)
	}
	key, err := release.LoadPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	if err := release.Verify(key, msg, decoded); err != nil {
		t.Fatalf("verify: %v", err)
	}
	// Invalid output directory on sign.
	if err := cmdSign([]string{"-key", priv, "-in", input, "-out", filepath.Join(dir, "missing", "sig")}); err == nil {
		t.Fatal("sign to missing dir must fail")
	}
}

func TestSignatureDecodingVariants(t *testing.T) {
	sig := make([]byte, 64)
	for i := range sig {
		sig[i] = byte(i)
	}
	for _, data := range [][]byte{
		[]byte(base64.StdEncoding.EncodeToString(sig) + "\r\n"),
		[]byte(base64.RawStdEncoding.EncodeToString(sig)),
		pem.EncodeToMemory(&pem.Block{Type: "SIGNATURE", Bytes: sig}),
	} {
		got, err := release.DecodeSignature(data)
		if err != nil || len(got) != 64 {
			t.Fatalf("release.DecodeSignature(%q) = %v, %v", data, got, err)
		}
	}
	if _, err := release.DecodeSignature([]byte("!!!")); err == nil {
		t.Fatal("invalid signature must fail")
	}
	if _, err := release.DecodeSignature([]byte(base64.StdEncoding.EncodeToString([]byte("short")))); err == nil {
		t.Fatal("short non-PEM signature must fail")
	}

}

func TestReleaseManifestAndVerifyCommands(t *testing.T) {
	dir := t.TempDir()
	// Need a package-like file so BuildManifest finds an artifact.
	pkg := "mssh_1.0.0_linux_amd64.tar.gz"
	if err := os.WriteFile(filepath.Join(dir, pkg), []byte("package"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cmdManifest(nil); err == nil {
		t.Fatal("manifest without flags must fail")
	}
	if err := cmdManifest([]string{"-dir", dir, "-version", "bad"}); err == nil {
		t.Fatal("manifest invalid version must fail")
	}
	keyDir := t.TempDir()
	priv := filepath.Join(keyDir, "k")
	pub := filepath.Join(keyDir, "k.pub")
	if err := cmdKeygen([]string{"-private", priv, "-public", pub}); err != nil {
		t.Fatal(err)
	}
	if err := cmdManifest([]string{"-dir", dir, "-version", "1.0.0", "-commit", "abc", "-sign-key", priv}); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, release.ManifestName)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, release.SignatureName)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, release.ChecksumsName)); err != nil {
		t.Fatal(err)
	}

	if err := cmdVerify(nil); err == nil {
		t.Fatal("verify without flags must fail")
	}
	if err := cmdVerify([]string{"-dir", filepath.Join(dir, "missing")}); err == nil {
		t.Fatal("verify missing manifest must fail")
	}
	if err := cmdVerify([]string{"-dir", dir}); err != nil {
		t.Fatalf("verify without pub: %v", err)
	}
	if err := cmdVerify([]string{"-dir", dir, "-require-signature"}); err == nil {
		t.Fatal("verify required signature without pub must fail")
	}
	if err := cmdVerify([]string{"-dir", dir, "-public-key", filepath.Join(keyDir, "nope")}); err == nil {
		t.Fatal("verify missing pub must fail")
	}
	if err := cmdVerify([]string{"-dir", dir, "-public-key", pub}); err != nil {
		t.Fatalf("verify signed manifest: %v", err)
	}
	// Signature missing is an error when pub is supplied.
	sigPath := filepath.Join(dir, release.SignatureName)
	sig, _ := os.ReadFile(sigPath)
	if err := os.Remove(sigPath); err != nil {
		t.Fatal(err)
	}
	if err := cmdVerify([]string{"-dir", dir, "-public-key", pub}); err == nil || !strings.Contains(err.Error(), "signature required") {
		t.Fatalf("verify missing signature err = %v", err)
	}
	if err := cmdVerify([]string{"-dir", dir}); err != nil {
		t.Fatalf("verify without signature file: %v", err)
	}
	if err := os.WriteFile(sigPath, []byte("bad!"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cmdVerify([]string{"-dir", dir, "-public-key", pub}); err == nil {
		t.Fatal("verify invalid signature encoding must fail")
	}
	if err := os.WriteFile(sigPath, sig, 0o644); err != nil {
		t.Fatal(err)
	}
	// Wrong public key must fail signature verification.
	if err := cmdManifest([]string{"-dir", t.TempDir(), "-version", "1.0.0"}); err == nil {
		t.Fatal("manifest on empty dir must fail")
	}
	otherDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(otherDir, pkg), []byte("p2"), 0o644); err != nil {
		t.Fatal(err)
	}
	pub2 := filepath.Join(keyDir, "other.pub")
	priv2 := filepath.Join(keyDir, "other.key")
	if err := cmdKeygen([]string{"-private", priv2, "-public", pub2}); err != nil {
		t.Fatal(err)
	}
	if err := cmdVerify([]string{"-dir", dir, "-public-key", pub2}); err == nil {
		t.Fatal("verify with wrong key must fail")
	}
	// Corrupt the package and ensure checksum verification fails.
	if err := os.WriteFile(filepath.Join(dir, pkg), []byte("tampered"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cmdVerify([]string{"-dir", dir, "-public-key", pub}); err == nil {
		t.Fatal("verify tampered artifact must fail")
	}
	// Rebuilding an unsigned checksum list cannot supersede the signed manifest.
	if err := release.WriteChecksums(dir); err != nil {
		t.Fatal(err)
	}
	if err := cmdVerify([]string{"-dir", dir, "-public-key", pub}); err == nil {
		t.Fatal("verify accepted artifact not matching signed manifest")
	}
	// Rebuild manifest with signing key that does not exist.
	if err := cmdManifest([]string{"-dir", dir, "-version", "1.0.0", "-sign-key", filepath.Join(keyDir, "nope")}); err == nil {
		t.Fatal("manifest with missing signing key must fail")
	}
}

func TestSBOMCommand(t *testing.T) {
	if err := cmdSBOM(nil); err == nil {
		t.Fatal("sbom without flags must fail")
	}
	if err := cmdSBOM([]string{"-version", "1.0.0", "-out", filepath.Join(t.TempDir(), "sbom.json"), "-module-dir", filepath.Join(t.TempDir(), "missing")}); err == nil {
		t.Fatal("sbom with missing module dir must fail")
	}
	// Run against an isolated module so go list never touches the repository's
	// go.mod/go.sum during tests.
	moduleDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(moduleDir, "go.mod"), []byte("module example.test/sbom\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "sbom.json")
	if err := cmdSBOM([]string{"-version", "1.0.0", "-out", out, "-module-dir", moduleDir}); err != nil {
		t.Fatalf("sbom: %v", err)
	}
	data, err := os.ReadFile(out)
	if err != nil || len(data) == 0 {
		t.Fatalf("sbom output = %d bytes, %v", len(data), err)
	}
}
