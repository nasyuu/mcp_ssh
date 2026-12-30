// Command mssh-release builds, signs and verifies release metadata. It is a
// maintainer tool used by scripts/release.sh; the end-user mssh binary never
// embeds signing keys.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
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
		sigBytes, err := release.DecodeSignature(sig)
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
	m, err := release.ParseManifest(manifestBytes)
	if err != nil {
		return err
	}
	if len(m.Artifacts) == 0 {
		return fmt.Errorf("release manifest has no artifacts")
	}
	for _, a := range m.Artifacts {
		if !filepath.IsLocal(a.Name) || filepath.Base(a.Name) != a.Name {
			return fmt.Errorf("invalid artifact name %q", a.Name)
		}
		if err := release.VerifyChecksums(*dir, a.Name); err != nil {
			return err
		}
		hash, size, err := release.HashFile(filepath.Join(*dir, a.Name))
		if err != nil {
			return err
		}
		if hash != a.SHA256 || size != a.Size {
			return fmt.Errorf("artifact %s does not match release manifest", a.Name)
		}
	}
	if m.SBOM != "" {
		hash, _, err := release.HashFile(filepath.Join(*dir, "sbom.cdx.json"))
		if err != nil {
			return err
		}
		if hash != m.SBOM {
			return fmt.Errorf("SBOM does not match release manifest")
		}
	}
	fmt.Printf("manifest: OK (version %s, %d packages)\n", m.Version, len(m.Artifacts))
	return nil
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
	targets := []string{"./cmd/mssh", "./cmd/mcp-ssh"}
	if _, err := os.Stat(filepath.Join(*moduleDir, "cmd", "mssh")); err != nil {
		targets = []string{"./..."}
	}
	goArgs := append([]string{"list", "-deps", "-f", "{{if and .Module (not .Standard)}}{{.Module.Path}}\t{{.Module.Version}}{{end}}"}, targets...)
	cmd := exec.CommandContext(ctx, "go", goArgs...)
	cmd.Dir = *moduleDir
	cmd.Stderr = os.Stderr
	rawOut, err := cmd.Output()
	if err != nil {
		return err
	}
	seen := map[string]string{}
	for _, line := range strings.Split(string(rawOut), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		path, ver, ok := strings.Cut(line, "\t")
		if !ok || path == "" {
			continue
		}
		if _, exists := seen[path]; !exists {
			seen[path] = ver
		}
	}
	paths := make([]string, 0, len(seen))
	for p := range seen {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	modules := make([]release.Module, 0, len(paths))
	for _, p := range paths {
		modules = append(modules, release.Module{Path: p, Version: seen[p]})
	}
	if err := release.WriteSBOM(*out, *version, modules); err != nil {
		return err
	}
	fmt.Printf("SBOM written: %s (%d modules)\n", *out, len(modules))
	return nil
}
