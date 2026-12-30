// Package upgrade verifies a release package, backs up user data, replaces
// the installed binary and health-checks it, restoring the previous binary on
// failure (Q193). It works fully offline from a release directory.
package upgrade

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"mssh/internal/backup"
	"mssh/internal/errcode"
	"mssh/internal/release"
)

// Options configures Install and Rollback.
type Options struct {
	InstallDir     string
	DataDir        string
	Archive        string
	MetadataDir    string
	PublicKey      string
	AllowUnsigned  bool
	CurrentVersion string
	BackupDir      string
	Now            func() time.Time
	// HealthCheck verifies an installed binary; nil runs "<binary> version"
	// and expects the manifest version in its output.
	HealthCheck func(ctx context.Context, binary, version string) error
}

// Result reports a completed upgrade or rollback.
type Result struct {
	Version         string    `json:"version"`
	PreviousVersion string    `json:"previous_version,omitempty"`
	Binary          string    `json:"binary"`
	PreviousBinary  string    `json:"previous_binary,omitempty"`
	Backup          string    `json:"backup,omitempty"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type state struct {
	Version         string    `json:"version"`
	PreviousVersion string    `json:"previous_version"`
	Binary          string    `json:"binary"`
	PreviousBinary  string    `json:"previous_binary"`
	Backup          string    `json:"backup"`
	UpdatedAt       time.Time `json:"updated_at"`
}

func statePath(dataDir string) string { return filepath.Join(dataDir, "upgrade-state.json") }

func binaryName() string {
	if runtime.GOOS == "windows" {
		return "mssh.exe"
	}
	return "mssh"
}

func defaultHealth(ctx context.Context, binary, version string) error {
	cmd := exec.CommandContext(ctx, binary, "version")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("health check %s version failed: %v: %s", binary, err, strings.TrimSpace(string(out)))
	}
	if version != "" && !strings.Contains(string(out), version) {
		return fmt.Errorf("health check: binary reported %q, want version %s", strings.TrimSpace(string(out)), version)
	}
	return nil
}

// Install verifies the release metadata and archive, checks the archive
// binary, snapshots user data, swaps the binary and health-checks it.
func Install(ctx context.Context, opts Options) (Result, error) {
	if opts.InstallDir == "" || opts.DataDir == "" || opts.Archive == "" {
		return Result{}, errcode.New(errcode.CodeInvalidArgument, "install directory, data directory and archive are required")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.HealthCheck == nil {
		opts.HealthCheck = defaultHealth
	}
	metaDir := opts.MetadataDir
	if metaDir == "" {
		metaDir = filepath.Dir(opts.Archive)
	}
	manifestPath := filepath.Join(metaDir, release.ManifestName)
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		return Result{}, errcode.Wrap(errcode.CodeInvalidArgument, "cannot read release manifest", err)
	}
	if opts.PublicKey != "" {
		pub, err := release.LoadPublicKey(opts.PublicKey)
		if err != nil {
			return Result{}, errcode.Wrap(errcode.CodeInvalidArgument, "cannot load release public key", err)
		}
		sig, err := os.ReadFile(filepath.Join(metaDir, release.SignatureName))
		if err != nil {
			return Result{}, errcode.Wrap(errcode.CodeInvalidArgument, "release signature is required when a public key is configured", err)
		}
		decoded, err := release.DecodeSignature(sig)
		if err != nil || release.Verify(pub, manifestBytes, decoded) != nil {
			return Result{}, errcode.New(errcode.CodeInvalidArgument, "release signature verification failed")
		}
	} else if !opts.AllowUnsigned {
		return Result{}, errcode.New(errcode.CodeInvalidArgument, "release signature verification is required: pass --public-key (or --allow-unsigned to override)")
	}
	m, err := release.ParseManifest(manifestBytes)
	if err != nil {
		return Result{}, errcode.Wrap(errcode.CodeInvalidArgument, "invalid release manifest", err)
	}
	newVer, err := release.ParseVersion(m.Version)
	if err != nil {
		return Result{}, errcode.New(errcode.CodeInvalidArgument, err.Error())
	}
	if opts.CurrentVersion != "" {
		if cur, err := release.ParseVersion(opts.CurrentVersion); err == nil && newVer.Compare(cur) < 0 {
			return Result{}, errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("refusing downgrade from %s to %s; use rollback", opts.CurrentVersion, m.Version))
		}
	}
	archiveBase := filepath.Base(opts.Archive)
	if err := release.VerifyChecksums(metaDir, archiveBase); err != nil {
		return Result{}, errcode.New(errcode.CodeInvalidArgument, "archive checksum verification failed: "+err.Error())
	}
	archiveHash, archiveSize, err := release.HashFile(opts.Archive)
	if err != nil {
		return Result{}, errcode.Wrap(errcode.CodeInvalidArgument, "cannot hash release archive", err)
	}
	found := false
	for _, a := range m.Artifacts {
		if a.Name == archiveBase {
			found = true
			if a.SHA256 != archiveHash || (a.Size > 0 && a.Size != archiveSize) {
				return Result{}, errcode.New(errcode.CodeInvalidArgument, "archive does not match the release manifest")
			}
		}
	}
	if !found {
		return Result{}, errcode.New(errcode.CodeInvalidArgument, "archive "+archiveBase+" is not listed in the release manifest")
	}

	tempDir, err := os.MkdirTemp("", "mssh-upgrade-*")
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = os.RemoveAll(tempDir) }()
	extracted := filepath.Join(tempDir, binaryName())
	if err := extractBinary(opts.Archive, extracted); err != nil {
		return Result{}, errcode.Wrap(errcode.CodeInvalidArgument, "cannot extract binary from release archive", err)
	}
	if err := os.Chmod(extracted, 0o755); err != nil {
		return Result{}, err
	}
	if err := opts.HealthCheck(ctx, extracted, m.Version); err != nil {
		return Result{}, errcode.New(errcode.CodeUnavailable, "new binary failed health check: "+err.Error())
	}

	backupDir := opts.BackupDir
	if backupDir == "" {
		backupDir = backup.DefaultDir(opts.DataDir)
	}
	snap, err := backup.Create(ctx, backup.Options{DataDir: opts.DataDir, OutputDir: backupDir, Kind: backup.KindFull, Version: m.Version, Now: opts.Now})
	if err != nil {
		return Result{}, errcode.Wrap(errcode.CodeUnavailable, "upgrade backup failed: "+err.Error(), err)
	}
	installDir, err := filepath.Abs(opts.InstallDir)
	if err != nil {
		return Result{Backup: snap.Path}, err
	}
	binary := filepath.Join(installDir, binaryName())
	previous := binary + ".previous"
	if _, err := os.Stat(binary); err != nil {
		return Result{Backup: snap.Path}, errcode.Wrap(errcode.CodeUnavailable, "installed binary not found", err)
	}
	newTmp := binary + ".new"
	if err := copyExecutable(extracted, newTmp); err != nil {
		return Result{Backup: snap.Path}, errcode.Wrap(errcode.CodeUnavailable, "cannot stage new binary", err)
	}
	if err := os.Rename(binary, previous); err != nil {
		_ = os.Remove(newTmp)
		return Result{Backup: snap.Path}, errcode.Wrap(errcode.CodeUnavailable, "cannot move current binary aside", err)
	}
	if err := os.Rename(newTmp, binary); err != nil {
		_ = os.Rename(previous, binary)
		_ = os.Remove(newTmp)
		return Result{Backup: snap.Path}, errcode.Wrap(errcode.CodeUnavailable, "cannot install new binary", err)
	}
	if err := opts.HealthCheck(ctx, binary, m.Version); err != nil {
		_ = os.Remove(binary)
		_ = os.Rename(previous, binary)
		return Result{Backup: snap.Path}, errcode.New(errcode.CodeUnavailable, "installed binary failed health check; previous binary restored: "+err.Error())
	}
	st := state{Version: m.Version, PreviousVersion: opts.CurrentVersion, Binary: binary, PreviousBinary: previous, Backup: snap.Path, UpdatedAt: opts.Now().UTC()}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return Result{}, err
	}
	if err := os.WriteFile(statePath(opts.DataDir), data, 0o600); err != nil {
		_ = os.Remove(binary)
		_ = os.Rename(previous, binary)
		return Result{}, errcode.Wrap(errcode.CodeUnavailable, "cannot record upgrade state", err)
	}
	return Result{Version: m.Version, PreviousVersion: opts.CurrentVersion, Binary: binary, PreviousBinary: previous, Backup: snap.Path, UpdatedAt: st.UpdatedAt}, nil
}

// Rollback restores the binary saved by the last successful Install.
func Rollback(ctx context.Context, opts Options) (Result, error) {
	if opts.InstallDir == "" || opts.DataDir == "" {
		return Result{}, errcode.New(errcode.CodeInvalidArgument, "install directory and data directory are required")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.HealthCheck == nil {
		opts.HealthCheck = defaultHealth
	}
	data, err := os.ReadFile(statePath(opts.DataDir))
	if err != nil {
		return Result{}, errcode.New(errcode.CodeInvalidArgument, "no upgrade to roll back")
	}
	var st state
	if err := json.Unmarshal(data, &st); err != nil {
		return Result{}, errcode.Wrap(errcode.CodeInvalidArgument, "invalid upgrade state", err)
	}
	installDir, err := filepath.Abs(opts.InstallDir)
	if err != nil {
		return Result{}, err
	}
	binary := filepath.Join(installDir, binaryName())
	previous := binary + ".previous"
	if _, err := os.Stat(previous); err != nil {
		return Result{}, errcode.Wrap(errcode.CodeInvalidArgument, "previous binary is missing", err)
	}
	if err := opts.HealthCheck(ctx, previous, st.PreviousVersion); err != nil {
		return Result{}, errcode.New(errcode.CodeUnavailable, "previous binary failed health check: "+err.Error())
	}
	failed := binary + ".rollback-failed"
	if err := os.Rename(binary, failed); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Result{}, errcode.Wrap(errcode.CodeUnavailable, "cannot move current binary aside", err)
	}
	if err := os.Rename(previous, binary); err != nil {
		_ = os.Rename(failed, binary)
		return Result{}, errcode.Wrap(errcode.CodeUnavailable, "cannot restore previous binary", err)
	}
	if err := opts.HealthCheck(ctx, binary, st.PreviousVersion); err != nil {
		_ = os.Remove(binary)
		_ = os.Rename(failed, binary)
		return Result{}, errcode.New(errcode.CodeUnavailable, "restored binary failed health check: "+err.Error())
	}
	_ = os.Remove(failed)
	_ = os.Remove(statePath(opts.DataDir))
	return Result{Version: st.PreviousVersion, PreviousVersion: st.Version, Binary: binary, Backup: st.Backup, UpdatedAt: opts.Now().UTC()}, nil
}

func copyExecutable(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return os.Chmod(dst, 0o755)
}

func extractBinary(archive, dst string) error {
	if strings.HasSuffix(archive, ".zip") {
		zr, err := zip.OpenReader(archive)
		if err != nil {
			return err
		}
		defer func() { _ = zr.Close() }()
		for _, f := range zr.File {
			if filepath.Base(f.Name) != binaryName() || f.FileInfo().IsDir() {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return err
			}
			err = writeExtracted(dst, rc)
			_ = rc.Close()
			return err
		}
		return errors.New("archive does not contain " + binaryName())
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg || filepath.Base(hdr.Name) != binaryName() {
			continue
		}
		return writeExtracted(dst, tr)
	}
	return errors.New("archive does not contain " + binaryName())
}

func writeExtracted(dst string, r io.Reader) error {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
