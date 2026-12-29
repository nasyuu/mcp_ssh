package scp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"time"

	"mssh/internal/files"
)

// Runner moves file data over SCP source/sink sessions on one remote host.
// Receive writes the announced number of bytes to target through a sink;
// Send starts a source session and returns the single file it announces.
type Runner interface {
	Receive(ctx context.Context, target string, size int64, mode fs.FileMode, r io.Reader) (int64, error)
	Send(ctx context.Context, source string) (io.ReadCloser, error)
}

// FS exposes a remote host's files with SCP as the data channel. Every other
// operation (stat, mkdir, rename, chmod, remove) is delegated to the resolved
// base filesystem, so the authorised roots, symlink checks and session guards
// of that filesystem stay in force.
type FS struct {
	files.FS
	runner Runner
}

// NewFS wraps base with SCP data sessions.
func NewFS(base files.FS, runner Runner) *FS {
	return &FS{FS: base, runner: runner}
}

// OpenRead streams the remote file through an SCP source session.
func (f *FS) OpenRead(ctx context.Context, p string) (io.ReadCloser, error) {
	return f.runner.Send(ctx, p)
}

// Write stages one file through an SCP sink and verifies the stored bytes by
// reading them back with an SCP source session (SHA-256, Q87) before the
// caller may rename the stage into place.
func (f *FS) Write(ctx context.Context, p string, r io.Reader, opt files.WriteOptions) (int64, error) {
	if opt.Append {
		return 0, fmt.Errorf("%w: scp does not support append or resume", files.ErrUnavailable)
	}
	if !opt.HasSize || opt.Size < 0 {
		return 0, fmt.Errorf("%w: scp writes require the announced stream size", files.ErrUnavailable)
	}
	mode := opt.Mode
	if mode == 0 {
		mode = 0o644
	}
	digest := sha256.New()
	n, err := f.runner.Receive(ctx, p, opt.Size, mode.Perm(), io.TeeReader(r, digest))
	if err != nil {
		return n, err
	}
	if n != opt.Size {
		return n, fmt.Errorf("%w: scp wrote %d of %d bytes", files.ErrConflict, n, opt.Size)
	}
	back, err := f.runner.Send(ctx, p)
	if err != nil {
		return n, err
	}
	got := sha256.New()
	_, cerr := io.Copy(got, back)
	_ = back.Close()
	if cerr != nil {
		return n, cerr
	}
	if !bytes.Equal(digest.Sum(nil), got.Sum(nil)) {
		return n, fmt.Errorf("%w: scp read-back verification failed", files.ErrConflict)
	}
	if opt.Mode != 0 {
		if err := f.Chmod(ctx, p, opt.Mode); err != nil {
			return n, err
		}
	}
	return n, nil
}

// Remove delegates to the base filesystem. Cleanup after a cancelled transfer
// uses a caller context that is already cancelled, so the staged file's
// removal gets its own short-lived context instead of leaking the stage.
func (f *FS) Remove(ctx context.Context, p string, recursive bool) error {
	if recursive || ctx.Err() == nil {
		return f.FS.Remove(ctx, p, recursive)
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return f.FS.Remove(cleanup, p, false)
}
