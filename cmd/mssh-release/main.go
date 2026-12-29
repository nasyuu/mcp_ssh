// Command mssh-release builds, signs and verifies release metadata. It is a
// maintainer tool used by scripts/release.sh; the end-user mssh binary never
// embeds signing keys.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"mssh/internal/release"
)

func main() {
	if len(os.Args) < 2 {
		fatalf("usage: mssh-release <keygen|sign|verify|manifest|sbom> [flags]")
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		err = cmdKeygen(os.Args[2:])
	case "sign":
		err = cmdSign(os.Args[2:])
	case "verify":
		err = cmdVerify(os.Args[2:])
	case "manifest":
		err = cmdManifest(os.Args[2:])
	case "sbom":
		err = cmdSBOM(os.Args[2:])
	default:
		err = fmt.Errorf("unknown subcommand %q", os.Args[1])
	}
	if err != nil {
		fatalf("%v", err)
	}
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "mssh-release: "+format+"\n", args...)
	os.Exit(1)
}

func cmdKeygen(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	priv := fs.String("private", "", "private key output (base64 seed, mode 0600)")
	pub := fs.String("public", "", "public key output (base64)")
	force := fs.Bool("force", false, "overwrite existing key files")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *priv == "" || *pub == "" {
		return fmt.Errorf("--private and --public are required")
	}
	if !*force {
		for _, p := range []string{*priv, *pub} {
			if _, err := os.Stat(p); err == nil {
				return fmt.Errorf("%s already exists (pass --force to overwrite)", p)
			}
		}
	}
	publicKey, privateKey, err := release.GenerateKey()
	if err != nil {
		return err
	}
	if err := os.WriteFile(*priv, []byte(release.EncodePrivateKey(privateKey)+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(*pub, []byte(release.EncodePublicKey(publicKey)+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s and %s\n", *priv, *pub)
	return nil
}

func cmdSign(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	key := fs.String("key", "", "Ed25519 private key file")
	in := fs.String("in", "", "file to sign")
	out := fs.String("out", "", "signature output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *key == "" || *in == "" || *out == "" {
		return fmt.Errorf("--key, --in and --out are required")
	}
	privKey, err := release.LoadPrivateKey(*key)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(*in)
	if err != nil {
		return err
	}
	sig := release.Sign(privKey, data)
	if err := os.WriteFile(*out, []byte(release.EncodePublicKey(sig)+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote signature %s\n", *out)
	return nil
}

func cmdVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	pub := fs.String("public-key", "", "Ed25519 public key file")
	dir := fs.String("dir", "", "release directory")
	requireSig := fs.Bool("require-signature", false, "fail when the manifest signature is missing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" {
		return fmt.Errorf("--dir is required")
	}
	manifestPath := filepath.Join(*dir, release.ManifestName)
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	sigPath := filepath.Join(*dir, release.SignatureName)
	if *pub != "" {
		publicKey, err := release.LoadPublicKey(*pub)
		if err != nil {
			return err
		}
		sig, err := os.ReadFile(sigPath)
		if err != nil {
			return fmt.Errorf("signature required: %w", err)
		}
		sigBytes, err := decodeSignature(sig)
		if err != nil {
			return err
		}
		if err := release.Verify(publicKey, manifestBytes, sigBytes); err != nil {
			return err
		}
		fmt.Println("signature: OK")
	} else if *requireSig {
		return fmt.Errorf("--public-key is required with --require-signature")
	} else if _, err := os.Stat(sigPath); err == nil {
		fmt.Println("signature: present (not verified: pass --public-key)")
	}
	m, err := release.ReadManifest(manifestPath)
	if err != nil {
		return err
	}
	for _, a := range m.Artifacts {
		if err := release.VerifyChecksums(*dir, a.Name); err != nil {
			return err
		}
	}
	fmt.Printf("manifest: OK (version %s, %d packages)\n", m.Version, len(m.Artifacts))
	return nil
}

// decodeSignature accepts base64 signatures (".sig" files), including
// base64-encoded PEM when produced by other tooling.
func decodeSignature(data []byte) ([]byte, error) {
	trimmed := string(data)
	var s string
	for len(trimmed) > 0 && (trimmed[len(trimmed)-1] == '\n' || trimmed[len(trimmed)-1] == '\r' || trimmed[len(trimmed)-1] == ' ') {
		trimmed = trimmed[:len(trimmed)-1]
	}
	s = trimmed
	// Release.Sign returns raw 64 bytes; store base64 in .sig files.
	if b, err := decodeBase64(s); err == nil && len(b) == 64 {
		return b, nil
	}
	if block, _ := pem.Decode(data); block != nil {
		return block.Bytes, nil
	}
	return nil, fmt.Errorf("invalid signature encoding")
}

func cmdManifest(args []string) error {
	fs := flag.NewFlagSet("manifest", flag.ContinueOnError)
	dir := fs.String("dir", "", "directory containing built packages")
	version := fs.String("version", "", "release version")
	commit := fs.String("commit", "", "git commit")
	signKey := fs.String("sign-key", "", "Ed25519 private key file for manifest.json.sig")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dir == "" || *version == "" {
		return fmt.Errorf("--dir and --version are required")
	}
	m, err := release.BuildManifest(*dir, *version, *commit, time.Now().UTC())
	if err != nil {
		return err
	}
	if err := release.WriteManifest(*dir, m); err != nil {
		return err
	}
	if err := release.WriteChecksums(*dir); err != nil {
		return err
	}
	if *signKey != "" {
		privKey, err := release.LoadPrivateKey(*signKey)
		if err != nil {
			return err
		}
		manifestBytes, err := os.ReadFile(filepath.Join(*dir, release.ManifestName))
		if err != nil {
			return err
		}
		sig := release.Sign(privKey, manifestBytes)
		if err := os.WriteFile(filepath.Join(*dir, release.SignatureName), []byte(release.EncodePublicKey(sig)+"\n"), 0o644); err != nil {
			return err
		}
	}
	fmt.Printf("manifest written: %d packages, version %s\n", len(m.Artifacts), m.Version)
	return nil
}

func cmdSBOM(args []string) error {
	fs := flag.NewFlagSet("sbom", flag.ContinueOnError)
	version := fs.String("version", "", "release version")
	out := fs.String("out", "", "output path")
	moduleDir := fs.String("module-dir", ".", "Go module directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *version == "" || *out == "" {
		return fmt.Errorf("--version and --out are required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "list", "-m", "-json", "all")
	cmd.Dir = *moduleDir
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	dec := json.NewDecoder(stdout)
	var modules []release.Module
	for {
		var m release.Module
		if err := dec.Decode(&m); err != nil {
			if err.Error() == "EOF" {
				break
			}
			return err
		}
		modules = append(modules, m)
	}
	if err := cmd.Wait(); err != nil {
		return err
	}
	if err := release.WriteSBOM(*out, *version, modules); err != nil {
		return err
	}
	fmt.Printf("SBOM written: %s (%d modules)\n", *out, len(modules))
	return nil
}

func decodeBase64(s string) ([]byte, error) {
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}
