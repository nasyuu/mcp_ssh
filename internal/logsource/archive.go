package logsource

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ArchiveRangeReader reads a bounded byte range of the decompressed content
// of a compressed log archive (Q58, Q75). It is implemented by local and
// command openers so log watching can follow archives incrementally without
// loading an entire archive into memory.
type ArchiveRangeReader interface {
	ReadArchiveRange(ctx context.Context, src Source, off int64, size int) ([]byte, error)
}

// IsCompressedSource reports whether src names a compressed archive, either
// by explicit flag or by its suffix.
func IsCompressedSource(src Source) bool {
	return src.Compressed || IsCompressedName(src.Path)
}

func archiveTool(src Source) (string, error) {
	if !IsCompressedSource(src) {
		return "", fmt.Errorf("logsource: source %s is not a compressed archive", src.Path)
	}
	low := strings.ToLower(src.Path)
	switch {
	case strings.HasSuffix(low, ".gz"):
		return "gzip", nil
	case strings.HasSuffix(low, ".bz2"):
		return "bzip2", nil
	case strings.HasSuffix(low, ".xz"):
		return "xz", nil
	default:
		return "", fmt.Errorf("logsource: unsupported compressed archive for %s", src.Path)
	}
}

func validateArchiveRangeArgs(ctx context.Context, off int64, size int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if off < 0 || size <= 0 || size > MaxRangeBytes {
		return fmt.Errorf("logsource: invalid archive range")
	}
	return nil
}

// ReadArchiveRange reads up to size decompressed bytes starting at off from a
// gzip archive beneath Root. Memory use is bounded by size: one extra byte is
// read to reach a clean EOF (and thus validate the gzip trailer) when the
// requested range touches the end of the archive, but the rest of the stream
// is never drained. A corrupt archive therefore never looks like a clean end
// of file.
func (o FileOpener) ReadArchiveRange(ctx context.Context, src Source, off int64, size int) ([]byte, error) {
	if err := validateArchiveRangeArgs(ctx, off, size); err != nil {
		return nil, err
	}
	if _, err := archiveTool(src); err != nil {
		return nil, err
	}
	if !strings.HasSuffix(strings.ToLower(src.Path), ".gz") {
		return nil, fmt.Errorf("logsource: local archive range supports gzip only")
	}
	rootPath := o.Root
	if rootPath == "" {
		rootPath = "."
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, fmt.Errorf("logsource: open root: %w", err)
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(filepath.FromSlash(src.Path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("logsource: gzip %s: %w", src.Path, err)
	}
	defer func() { _ = gz.Close() }()
	if off > 0 {
		if _, err := io.CopyN(io.Discard, gz, off); err != nil {
			if err == io.EOF {
				return nil, nil
			}
			return nil, fmt.Errorf("logsource: skip gzip %s: %w", src.Path, err)
		}
	}
	data, err := io.ReadAll(io.LimitReader(gz, int64(size)+1))
	if err != nil {
		return nil, fmt.Errorf("logsource: read gzip %s: %w", src.Path, err)
	}
	if len(data) > size {
		data = data[:size]
	}
	return data, nil
}

// archiveRangeCommand builds a shell command that extracts at most size
// decompressed bytes starting at off from a compressed file source. The
// pipeline is available on POSIX shells without relying on GNU head/tail
// byte options beyond the portable -c form.
func archiveRangeCommand(src Source, off int64, size int) (string, error) {
	if off < 0 || size <= 0 || size > MaxRangeBytes {
		return "", fmt.Errorf("logsource: invalid archive range")
	}
	switch src.Kind {
	case "file", "rotated", "":
	default:
		return "", fmt.Errorf("logsource: source kind %q cannot range-read an archive", src.Kind)
	}
	tool, err := archiveTool(src)
	if err != nil {
		return "", err
	}
	if src.Path == "" {
		return "", fmt.Errorf("logsource: archive source requires a path")
	}
	if err := safeArg(src.Path); err != nil {
		return "", err
	}
	path := ShellQuote(src.Path)
	// Verify the tools exist before running the pipeline so a missing tail or
	// head fails explicitly instead of being mistaken for end of archive.
	cmd := fmt.Sprintf("command -v %[1]s >/dev/null 2>&1 && command -v tail >/dev/null 2>&1 && command -v head >/dev/null 2>&1 || { echo 'logsource: required archive tool is missing' >&2; exit 127; }; %[1]s -dc -- %[2]s | tail -c +%[3]d | head -c %[4]d",
		tool, path, off+1, size)
	return cmd, nil
}

// ReadArchiveRange runs a bounded decompression pipeline through Runner. A
// short result is verified with the decompressor's integrity test so a
// damaged archive is reported as an error rather than a clean EOF.
func (o CommandOpener) ReadArchiveRange(ctx context.Context, src Source, off int64, size int) ([]byte, error) {
	if err := validateArchiveRangeArgs(ctx, off, size); err != nil {
		return nil, err
	}
	if o.Runner == nil {
		return nil, fmt.Errorf("logsource: command source requires a runner")
	}
	tool, err := archiveTool(src)
	if err != nil {
		return nil, err
	}
	cmd, err := archiveRangeCommand(src, off, size)
	if err != nil {
		return nil, err
	}
	out, err := o.Runner.Exec(ctx, cmd)
	if err != nil {
		return nil, err
	}
	if len(out) > size {
		return nil, fmt.Errorf("logsource: archive range exceeded requested size")
	}
	if len(out) == size {
		return out, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	testCmd := tool + " -t -- " + ShellQuote(src.Path)
	if _, err := o.Runner.Exec(ctx, testCmd); err != nil {
		return nil, fmt.Errorf("logsource: corrupt archive %s: %w", src.Path, err)
	}
	return out, nil
}
