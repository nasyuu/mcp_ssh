// Package release implements the release manifest, checksums, optional
// Ed25519 signatures, semantic version handling and SBOM generation used by
// the packaging pipeline and offline upgrade verification (Q194).
package release

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ManifestName, ChecksumsName and SignatureName are the canonical metadata
// file names in a release directory.
const (
	ManifestName  = "manifest.json"
	ChecksumsName = "SHA256SUMS"
	SignatureName = "manifest.json.sig"
)

// Artifact describes one platform package in a release.
type Artifact struct {
	Name   string `json:"name"`
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	Kind   string `json:"kind"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest lists everything shipped in a release.
type Manifest struct {
	Format    int        `json:"format"`
	Version   string     `json:"version"`
	Commit    string     `json:"commit,omitempty"`
	BuiltAt   time.Time  `json:"built_at"`
	SBOM      string     `json:"sbom,omitempty"`
	Changelog string     `json:"changelog,omitempty"`
	Artifacts []Artifact `json:"artifacts"`
}

// FormatVersion is the manifest format understood by this build.
const FormatVersion = 1

// Semver is a parsed semantic version (MAJOR.MINOR.PATCH[-prerelease][+build]).
type Semver struct {
	Major, Minor, Patch int
	Pre                 string
	Raw                 string
}

var semverRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$`)

// ParseVersion validates and parses a semantic version.
func ParseVersion(s string) (Semver, error) {
	m := semverRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Semver{}, fmt.Errorf("invalid semantic version %q", s)
	}
	maj, _ := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	pat, _ := strconv.Atoi(m[3])
	return Semver{Major: maj, Minor: min, Patch: pat, Pre: m[4], Raw: s}, nil
}

// Compare orders two semantic versions. Prerelease versions sort before
// their corresponding release.
func (v Semver) Compare(o Semver) int {
	for _, pair := range [][2]int{{v.Major, o.Major}, {v.Minor, o.Minor}, {v.Patch, o.Patch}} {
		if pair[0] < pair[1] {
			return -1
		}
		if pair[0] > pair[1] {
			return 1
		}
	}
	if v.Pre == o.Pre {
		return 0
	}
	if v.Pre == "" {
		return 1
	}
	if o.Pre == "" {
		return -1
	}
	return strings.Compare(v.Pre, o.Pre)
}

// HashFile returns the lowercase hex SHA-256 of path.
func HashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// BuildManifest scans dir for platform package files and builds a manifest.
func BuildManifest(dir, version, commit string, builtAt time.Time) (Manifest, error) {
	if _, err := ParseVersion(version); err != nil {
		return Manifest{}, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return Manifest{}, err
	}
	m := Manifest{Format: FormatVersion, Version: version, Commit: commit, BuiltAt: builtAt.UTC()}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		osName, arch, ok := parsePackageName(name)
		if !ok {
			continue
		}
		hash, size, err := HashFile(filepath.Join(dir, name))
		if err != nil {
			return Manifest{}, err
		}
		kind := "tar.gz"
		if strings.HasSuffix(name, ".zip") {
			kind = "zip"
		}
		m.Artifacts = append(m.Artifacts, Artifact{Name: name, OS: osName, Arch: arch, Kind: kind, Size: size, SHA256: hash})
	}
	if len(m.Artifacts) == 0 {
		return Manifest{}, errors.New("no platform packages found in " + dir)
	}
	sort.Slice(m.Artifacts, func(i, j int) bool { return m.Artifacts[i].Name < m.Artifacts[j].Name })
	if _, err := os.Stat(filepath.Join(dir, "sbom.cdx.json")); err == nil {
		if hash, _, err := HashFile(filepath.Join(dir, "sbom.cdx.json")); err == nil {
			m.SBOM = hash
		}
	}
	m.Changelog = "CHANGELOG.md"
	return m, nil
}

var packageRe = regexp.MustCompile(`^mssh_([0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?)_([a-z0-9]+)_([a-z0-9]+)\.(tar\.gz|zip)$`)

func parsePackageName(name string) (osName, arch string, ok bool) {
	m := packageRe.FindStringSubmatch(name)
	if m == nil {
		return "", "", false
	}
	return m[2], m[3], true
}

// WriteManifest writes manifest.json into dir.
func WriteManifest(dir string, m Manifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, ManifestName), append(data, '\n'), 0o644)
}

// ReadManifest loads dir/manifest.json.
func ReadManifest(path string) (Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, err
	}
	return ParseManifest(data)
}

// ParseManifest decodes the exact manifest bytes supplied for verification.
func ParseManifest(data []byte) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("invalid release manifest: %w", err)
	}
	if m.Format != FormatVersion {
		return Manifest{}, fmt.Errorf("unsupported release manifest format %d", m.Format)
	}
	if _, err := ParseVersion(m.Version); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// WriteChecksums writes SHA256SUMS covering every file in dir except the
// checksum and signature files themselves.
func WriteChecksums(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || e.Name() == ChecksumsName || e.Name() == SignatureName {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		hash, _, err := HashFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s  %s\n", hash, name)
	}
	return os.WriteFile(filepath.Join(dir, ChecksumsName), []byte(b.String()), 0o644)
}

// VerifyChecksums verifies the named file (or every listed file when name is
// empty) against SHA256SUMS.
func VerifyChecksums(dir, name string) error {
	data, err := os.ReadFile(filepath.Join(dir, ChecksumsName))
	if err != nil {
		return err
	}
	found := false
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Fields(line)
		if len(parts) != 2 {
			return fmt.Errorf("malformed checksum line %q", line)
		}
		if !filepath.IsLocal(parts[1]) || filepath.Base(parts[1]) != parts[1] {
			return fmt.Errorf("invalid checksum file name %q", parts[1])
		}
		if name != "" && parts[1] != name {
			continue
		}
		found = true
		hash, _, err := HashFile(filepath.Join(dir, parts[1]))
		if err != nil {
			return err
		}
		if !strings.EqualFold(hash, parts[0]) {
			return fmt.Errorf("checksum mismatch for %s", parts[1])
		}
	}
	if name != "" && !found {
		return fmt.Errorf("%s is not listed in %s", name, ChecksumsName)
	}
	return nil
}

// GenerateKey creates a new Ed25519 key pair.
func GenerateKey() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

// EncodePrivateKey returns the standard base64 (no padding) of the 32-byte
// seed, matching the format accepted by LoadPrivateKey.
func EncodePrivateKey(priv ed25519.PrivateKey) string {
	return base64.RawStdEncoding.EncodeToString(priv.Seed())
}

// EncodePublicKey returns the standard base64 of the public key.
func EncodePublicKey(pub ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString(pub)
}

// LoadPrivateKey reads a signing key from base64 seed text, raw 32 bytes, or
// PEM PKCS#8.
func LoadPrivateKey(path string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParsePrivateKey(data)
}

// ParsePrivateKey parses the encodings accepted by LoadPrivateKey.
func ParsePrivateKey(data []byte) (ed25519.PrivateKey, error) {
	trimmed := strings.TrimSpace(string(data))
	if block, _ := pem.Decode(data); block != nil {
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		ed, ok := key.(ed25519.PrivateKey)
		if !ok {
			return nil, errors.New("not an Ed25519 private key")
		}
		return ed, nil
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(trimmed); err == nil && len(decoded) == ed25519.SeedSize {
		return ed25519.NewKeyFromSeed(decoded), nil
	}
	if decoded, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(decoded) == ed25519.SeedSize {
		return ed25519.NewKeyFromSeed(decoded), nil
	}
	if len(data) == ed25519.SeedSize {
		return ed25519.NewKeyFromSeed(data), nil
	}
	return nil, errors.New("unsupported Ed25519 private key encoding")
}

// LoadPublicKey reads a base64 Ed25519 public key.
func LoadPublicKey(path string) (ed25519.PublicKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParsePublicKey(data)
}

// ParsePublicKey parses base64 or PEM Ed25519 public key text.
func ParsePublicKey(data []byte) (ed25519.PublicKey, error) {
	if block, _ := pem.Decode(data); block != nil {
		key, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		ed, ok := key.(ed25519.PublicKey)
		if !ok {
			return nil, errors.New("not an Ed25519 public key")
		}
		return ed, nil
	}
	trimmed := strings.TrimSpace(string(data))
	decoded, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(trimmed)
	}
	if err != nil || len(decoded) != ed25519.PublicKeySize {
		return nil, errors.New("invalid Ed25519 public key encoding")
	}
	return ed25519.PublicKey(decoded), nil
}

// Sign signs data and returns the signature bytes.
func Sign(priv ed25519.PrivateKey, data []byte) []byte {
	return ed25519.Sign(priv, data)
}

// DecodeSignature reads the release tool's base64 text and accepts existing
// raw and PEM signature files. Raw signatures may include whitespace bytes.
func DecodeSignature(data []byte) ([]byte, error) {
	if len(data) == ed25519.SignatureSize {
		return data, nil
	}
	if block, rest := pem.Decode(data); block != nil && len(block.Bytes) == ed25519.SignatureSize && strings.TrimSpace(string(rest)) == "" {
		return block.Bytes, nil
	}
	text := strings.TrimSpace(string(data))
	for _, enc := range []*base64.Encoding{base64.StdEncoding.Strict(), base64.RawStdEncoding.Strict()} {
		if sig, err := enc.DecodeString(text); err == nil && len(sig) == ed25519.SignatureSize {
			return sig, nil
		}
	}
	return nil, errors.New("invalid signature encoding")
}

// Verify checks an Ed25519 signature.
func Verify(pub ed25519.PublicKey, data, sig []byte) error {
	if len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, data, sig) {
		return errors.New("signature verification failed")
	}
	return nil
}

// Module is one Go module recorded in the SBOM.
type Module struct {
	Path    string `json:"Path"`
	Version string `json:"Version"`
	Main    bool   `json:"Main"`
}

// WriteSBOM writes a minimal CycloneDX 1.5 JSON document describing the
// release and its Go modules.
func WriteSBOM(path, version string, modules []Module) error {
	type component struct {
		Type    string `json:"type"`
		Name    string `json:"name"`
		Version string `json:"version"`
	}
	doc := map[string]any{
		"bomFormat":   "CycloneDX",
		"specVersion": "1.5",
		"version":     1,
		"metadata": map[string]any{
			"timestamp": time.Now().UTC().Format(time.RFC3339),
			"component": map[string]any{"type": "application", "name": "mssh", "version": version},
		},
		"components": []component{},
	}
	comps := make([]component, 0, len(modules))
	for _, m := range modules {
		if m.Main || m.Version == "" || m.Version == "(devel)" {
			continue
		}
		comps = append(comps, component{Type: "library", Name: m.Path, Version: strings.TrimPrefix(m.Version, "v")})
	}
	sort.Slice(comps, func(i, j int) bool { return comps[i].Name < comps[j].Name })
	doc["components"] = comps
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}
