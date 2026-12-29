// Package transfer moves files between endpoints through the in-process
// streaming relay (Q89): bytes flow source → daemon → destination, so no
// direct host-to-host channel is opened. Every copy enforces size limits,
// an optional rate limit, cancellation, overwrite rules and optional
// integrity verification (Q96).
package transfer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"

	"mssh/internal/files"
)

// Options controls one streamed copy.
type Options struct {
	// MaxBytes limits the copied size (0 = unlimited).
	MaxBytes int64
	// RateLimit throttles the stream in bytes per second (0 = unlimited).
	RateLimit int64
	// Overwrite allows replacing an existing destination.
	Overwrite bool
	// PreserveMode copies the source permission bits.
	PreserveMode bool
	// PreserveTime copies the source modification time.
	PreserveTime bool
	// Mode overrides the permission bits for the destination.
	Mode fs.FileMode
	// Progress is called after every chunk with bytes copied so far.
	Progress func(copied int64)
	// AllowDir is rejected by default; directories use archive or mirror.
	MaxChunk int
	// Resume keeps a deterministic partial file next to the destination and
	// continues from it after re-verifying the already-written prefix against
	// the source (Q87). A mismatching prefix is discarded and restarted.
	Resume bool
	// Retry is the number of additional attempts after a transient failure
	// (0 = no retry). With Resume the partial file is reused between attempts.
	Retry int
}

// Result describes a completed copy.
type Result struct {
	SourcePath  string `json:"source_path"`
	DestPath    string `json:"dest_path"`
	Bytes       int64  `json:"bytes"`
	SHA256      string `json:"sha256"`
	Overwritten bool   `json:"overwritten,omitempty"`
}

// ErrUnsupported reports an unavailable capability (for example 7z
// creation).
var ErrUnsupported = errors.New("transfer: unsupported operation")

// Copy streams one regular file from srcFS:srcPath to dstFS:dstPath. The
// destination is written to a temporary sibling and renamed into place only
// after a successful, complete transfer; on error or cancellation the
// temporary file is removed and an existing destination is untouched.
func Copy(ctx context.Context, srcFS files.FS, srcPath string, dstFS files.FS, dstPath string, opt Options) (Result, error) {
	attempts := opt.Retry + 1
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return Result{}, ctx.Err()
			case <-time.After(time.Duration(i) * 20 * time.Millisecond):
			}
		}
		res, err := copyOnce(ctx, srcFS, srcPath, dstFS, dstPath, opt)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if ctx.Err() != nil || errors.Is(err, files.ErrConflict) || errors.Is(err, files.ErrLimit) || errors.Is(err, files.ErrValidation) {
			break
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			break
		}
	}
	return Result{}, lastErr
}

func partialPath(dstPath string, resume bool) string {
	if resume {
		return dstPath + ".mssh-part"
	}
	return dstPath + ".mssh-part-" + randomSuffix()
}

func copyOnce(ctx context.Context, srcFS files.FS, srcPath string, dstFS files.FS, dstPath string, opt Options) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	entry, err := srcFS.Stat(ctx, srcPath, true)
	if err != nil {
		return Result{}, err
	}
	if entry.Kind != files.KindFile {
		return Result{}, fmt.Errorf("%w: source %s is not a regular file", files.ErrValidation, srcPath)
	}
	if opt.MaxBytes > 0 && entry.Size > opt.MaxBytes {
		return Result{}, fmt.Errorf("%w: file is %d bytes, limit is %d", files.ErrLimit, entry.Size, opt.MaxBytes)
	}
	_, existErr := dstFS.Stat(ctx, dstPath, false)
	existed := existErr == nil
	if existed && !opt.Overwrite {
		return Result{}, fmt.Errorf("%w: destination %s already exists", files.ErrConflict, dstPath)
	}
	if existErr != nil && !errors.Is(existErr, fs.ErrNotExist) && !isNotFound(existErr) {
		return Result{}, existErr
	}
	mode := opt.Mode
	if mode == 0 && opt.PreserveMode {
		mode = entry.ModeBits.Perm()
	}
	// Ensure the destination parent directory exists.
	dir := dirOf(dstPath)
	if dir != "" {
		if _, derr := dstFS.Stat(ctx, dir, true); isNotFound(derr) {
			if merr := dstFS.Mkdir(ctx, dir, true, 0o755); merr != nil && !errors.Is(merr, fs.ErrExist) {
				return Result{}, merr
			}
		}
	}
	tmpPath := partialPath(dstPath, opt.Resume)
	h := sha256.New()
	var offset int64
	appendMode := false
	if opt.Resume {
		if pe, perr := dstFS.Stat(ctx, tmpPath, false); perr == nil && pe.Kind == files.KindFile && pe.Size > 0 {
			if pe.Size <= entry.Size {
				ok, verr := verifyPrefix(ctx, srcFS, srcPath, dstFS, tmpPath, pe.Size)
				if verr == nil && ok {
					offset = pe.Size
					appendMode = offset > 0
					if offset == entry.Size {
						// The whole file is already in the part file; verify the
						// content digest and finish without re-streaming.
						if _, ierr := io.Copy(h, io.LimitReader(mustOpen(ctx, srcFS, srcPath), offset)); ierr == nil {
							if rerr := dstFS.Rename(ctx, tmpPath, dstPath); rerr != nil {
								return Result{}, rerr
							}
							if opt.PreserveTime && !entry.ModTime.IsZero() {
								_ = dstFS.Chtimes(ctx, dstPath, entry.ModTime, entry.ModTime)
							}
							return Result{SourcePath: srcPath, DestPath: dstPath, Bytes: offset, SHA256: hex.EncodeToString(h.Sum(nil)), Overwritten: existed}, nil
						}
					}
				}
			}
			if offset == 0 {
				_ = dstFS.Remove(ctx, tmpPath, false)
			}
		}
	}
	src, err := srcFS.OpenRead(ctx, srcPath)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = src.Close() }()
	if offset > 0 {
		if _, derr := io.Copy(h, io.LimitReader(src, offset)); derr != nil {
			return Result{}, derr
		}
	}
	streamOpt := opt
	if streamOpt.MaxBytes > 0 {
		streamOpt.MaxBytes -= offset
	}
	written, sum, werr := writeStreamFull(ctx, src, dstFS, tmpPath, mode, streamOpt, h, offset, appendMode)
	if werr != nil {
		if !opt.Resume {
			_ = dstFS.Remove(ctx, tmpPath, false)
		}
		return Result{}, werr
	}
	if opt.MaxBytes > 0 && written > opt.MaxBytes {
		_ = dstFS.Remove(ctx, tmpPath, false)
		return Result{}, fmt.Errorf("%w: copied %d bytes exceeds limit %d", files.ErrLimit, written, opt.MaxBytes)
	}
	if rerr := dstFS.Rename(ctx, tmpPath, dstPath); rerr != nil {
		if !opt.Resume {
			_ = dstFS.Remove(ctx, tmpPath, false)
		}
		return Result{}, rerr
	}
	if opt.PreserveTime && !entry.ModTime.IsZero() {
		_ = dstFS.Chtimes(ctx, dstPath, entry.ModTime, entry.ModTime)
	}
	return Result{SourcePath: srcPath, DestPath: dstPath, Bytes: written, SHA256: sum, Overwritten: existed}, nil
}

func mustOpen(ctx context.Context, f files.FS, p string) io.Reader {
	r, err := f.OpenRead(ctx, p)
	if err != nil {
		return strings.NewReader("")
	}
	return r
}

// verifyPrefix compares the first n bytes of the source with the part file.
func verifyPrefix(ctx context.Context, srcFS files.FS, srcPath string, dstFS files.FS, partPath string, n int64) (bool, error) {
	if n <= 0 {
		return true, nil
	}
	src, err := srcFS.OpenRead(ctx, srcPath)
	if err != nil {
		return false, err
	}
	defer func() { _ = src.Close() }()
	part, err := dstFS.OpenRead(ctx, partPath)
	if err != nil {
		return false, err
	}
	defer func() { _ = part.Close() }()
	hs := sha256.New()
	if _, err := io.CopyN(hs, src, n); err != nil {
		return false, err
	}
	hp := sha256.New()
	if _, err := io.CopyN(hp, part, n); err != nil {
		return false, err
	}
	return bytes.Equal(hs.Sum(nil), hp.Sum(nil)), nil
}

// CopyReader streams from an arbitrary reader into dstFS (used by archive
// extraction and relay tests).
func CopyReader(ctx context.Context, r io.Reader, dstFS files.FS, dstPath string, opt Options) (Result, error) {
	tmpPath := dstPath + ".mssh-part-" + randomSuffix()
	written, sum, werr := writeStream(ctx, r, dstFS, tmpPath, opt.Mode, opt)
	if werr != nil {
		_ = dstFS.Remove(ctx, tmpPath, false)
		return Result{}, werr
	}
	if rerr := dstFS.Rename(ctx, tmpPath, dstPath); rerr != nil {
		_ = dstFS.Remove(ctx, tmpPath, false)
		return Result{}, rerr
	}
	return Result{DestPath: dstPath, Bytes: written, SHA256: sum}, nil
}

type cappedReader struct {
	ctx      context.Context
	r        io.Reader
	limit    int64 // 0 = unlimited
	rate     int64
	start    time.Time
	total    int64
	progress func(int64)
}

func (c *cappedReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	if c.limit > 0 && c.total >= c.limit {
		// Prove whether more data remains: if so, exceed the limit.
		var one [1]byte
		n, err := c.r.Read(one[:])
		if n > 0 {
			return 0, fmt.Errorf("%w: copy exceeds limit of %d bytes", files.ErrLimit, c.limit)
		}
		if err == io.EOF {
			return 0, io.EOF
		}
		return 0, err
	}
	if c.limit > 0 && int64(len(p)) > c.limit-c.total {
		p = p[:c.limit-c.total]
	}
	if c.rate > 0 {
		// Throttle to roughly 64 KiB bursts.
		if len(p) > 64*1024 && len(p) > int(c.rate/4) {
			p = p[:max(1, min(len(p), int(c.rate/4)))]
		}
	}
	n, err := c.r.Read(p)
	if n > 0 {
		c.total += int64(n)
		if c.progress != nil {
			c.progress(c.total)
		}
		if c.rate > 0 {
			want := time.Duration(float64(c.total) / float64(c.rate) * float64(time.Second))
			if wait := want - time.Since(c.start); wait > 0 {
				select {
				case <-time.After(wait):
				case <-c.ctx.Done():
					return n, c.ctx.Err()
				}
			}
		}
	}
	return n, err
}

func writeStream(ctx context.Context, r io.Reader, dstFS files.FS, dstPath string, mode fs.FileMode, opt Options) (int64, string, error) {
	return writeStreamFull(ctx, r, dstFS, dstPath, mode, opt, sha256.New(), 0, false)
}

func writeStreamFull(ctx context.Context, r io.Reader, dstFS files.FS, dstPath string, mode fs.FileMode, opt Options, h io.Writer, offset int64, appendMode bool) (int64, string, error) {
	pr, pw := io.Pipe()
	dstCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type writeResult struct {
		n   int64
		err error
	}
	done := make(chan writeResult, 1)
	go func() {
		n, err := dstFS.Write(dstCtx, dstPath, pr, files.WriteOptions{Mode: mode, Sync: true, Append: appendMode})
		if err != nil {
			_ = pr.CloseWithError(err)
		}
		done <- writeResult{n, err}
	}()
	progress := opt.Progress
	var total int64
	if offset > 0 {
		if progress != nil {
			p, pr := progress, offset
			progress = func(copied int64) { p(pr + copied) }
		}
		total = offset
	}
	cr := &cappedReader{ctx: ctx, r: io.MultiReader(r), limit: opt.MaxBytes, rate: opt.RateLimit, start: time.Now(), progress: progress}
	buf := make([]byte, 32*1024)
	var copyErr error
	for {
		if err := ctx.Err(); err != nil {
			copyErr = err
			break
		}
		n, rerr := cr.Read(buf)
		if n > 0 {
			total += int64(n)
			_, _ = h.Write(buf[:n])
			if _, werr := pw.Write(buf[:n]); werr != nil {
				copyErr = werr
				break
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			copyErr = rerr
			break
		}
	}
	_ = pw.CloseWithError(copyErr)
	res := <-done
	if copyErr != nil {
		return total, "", copyErr
	}
	if res.err != nil {
		return total, "", res.err
	}
	if res.n != total-offset {
		return total, "", fmt.Errorf("transfer: short write: wrote %d of %d bytes", res.n, total-offset)
	}
	hh, ok := h.(interface{ Sum([]byte) []byte })
	if !ok {
		return total, "", errors.New("transfer: internal hash error")
	}
	return total, hex.EncodeToString(hh.Sum(nil)), nil
}

func randomSuffix() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNotFoundSentinel)
}

var errNotFoundSentinel = errors.New("not found")

func dirOf(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			if i == 0 {
				return "/"
			}
			return p[:i]
		}
	}
	return ""
}
