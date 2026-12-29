package transfer

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/bodgit/sevenzip"
	"github.com/dsnet/compress/bzip2"
	"github.com/ulikunitz/xz"

	"mssh/internal/files"
)

// Archive formats (Q95).
const (
	FormatTar    = "tar"
	FormatTarGz  = "tar.gz"
	FormatTarBz2 = "tar.bz2"
	FormatTarXz  = "tar.xz"
	FormatZip    = "zip"
	Format7z     = "7z"
)

// ArchiveSource is one path to pack.
type ArchiveSource struct {
	FS   files.FS
	Path string
	// Name overrides the archive entry prefix (default: base name of Path).
	Name string
}

// ArchiveOptions configures Pack.
type ArchiveOptions struct {
	// Format is explicit; when empty it is derived from the destination
	// extension. Supported creation formats: tar, tar.gz, tar.bz2, tar.xz,
	// zip. 7z extraction is supported, creation is not.
	Format    string
	MaxBytes  int64
	Overwrite bool
}

// ExtractOptions configures Extract.
type ExtractOptions struct {
	// MaxBytes bounds the total extracted size (0 = default 4 GiB).
	MaxBytes  int64
	MaxFiles  int
	Overwrite bool
	// StripComponents removes leading path components (default 0).
	StripComponents int
}

// ExtractResult summarises an extraction.
type ExtractResult struct {
	Format  string   `json:"format"`
	Entries int      `json:"entries"`
	Bytes   int64    `json:"bytes"`
	Files   []string `json:"files"`
}

// FormatFromName derives an archive format from a file name.
func FormatFromName(name string) string {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return FormatTarGz
	case strings.HasSuffix(lower, ".tar.bz2"), strings.HasSuffix(lower, ".tbz2"), strings.HasSuffix(lower, ".tbz"):
		return FormatTarBz2
	case strings.HasSuffix(lower, ".tar.xz"), strings.HasSuffix(lower, ".txz"):
		return FormatTarXz
	case strings.HasSuffix(lower, ".tar"):
		return FormatTar
	case strings.HasSuffix(lower, ".zip"):
		return FormatZip
	case strings.HasSuffix(lower, ".7z"):
		return Format7z
	}
	return ""
}

func normalizeFormat(f string) string {
	switch strings.ToLower(strings.TrimPrefix(f, ".")) {
	case "tgz":
		return FormatTarGz
	case "tbz2", "tbz":
		return FormatTarBz2
	case "txz":
		return FormatTarXz
	default:
		return strings.ToLower(f)
	}
}

// Pack writes the given files and directories into an archive at dstPath.
// Entries never contain absolute paths or "..": paths are stored relative to
// the packed root. Symbolic links are stored as links only when their target
// is relative and stays inside the archive root; otherwise Pack fails before
// writing (Q95).
func Pack(ctx context.Context, dstFS files.FS, dstPath string, sources []ArchiveSource, opt ArchiveOptions) (Result, error) {
	if len(sources) == 0 {
		return Result{}, fmt.Errorf("%w: no sources to archive", files.ErrValidation)
	}
	format := normalizeFormat(opt.Format)
	if format == "" {
		format = FormatFromName(dstPath)
	}
	if format == "" {
		return Result{}, fmt.Errorf("%w: cannot determine archive format from %q", files.ErrValidation, dstPath)
	}
	if format == Format7z {
		return Result{}, fmt.Errorf("%w: creating 7z archives is not supported (extraction is)", ErrUnsupported)
	}
	if !supportedCreate(format) {
		return Result{}, fmt.Errorf("%w: archive format %q", files.ErrValidation, format)
	}
	if _, err := dstFS.Stat(ctx, dstPath, false); err == nil && !opt.Overwrite {
		return Result{}, fmt.Errorf("%w: destination %s already exists", files.ErrConflict, dstPath)
	}
	if dir := dirOf(dstPath); dir != "" {
		if _, derr := dstFS.Stat(ctx, dir, true); isNotFound(derr) {
			if merr := dstFS.Mkdir(ctx, dir, true, 0o755); merr != nil && !errors.Is(merr, fs.ErrExist) {
				return Result{}, merr
			}
		}
	}
	items, err := collectSources(ctx, sources)
	if err != nil {
		return Result{}, err
	}
	tmpPath := dstPath + ".mssh-part-" + randomSuffix()
	written, sum, werr := writeArchive(ctx, dstFS, tmpPath, format, opt.MaxBytes, func(w io.Writer) error {
		return writeArchiveEntries(ctx, w, format, items)
	})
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

func supportedCreate(format string) bool {
	switch format {
	case FormatTar, FormatTarGz, FormatTarBz2, FormatTarXz, FormatZip:
		return true
	}
	return false
}

type archiveItem struct {
	name  string // archive entry path
	fs    files.FS
	path  string
	entry files.Entry
	link  string
}

func collectSources(ctx context.Context, sources []ArchiveSource) ([]archiveItem, error) {
	var items []archiveItem
	var walk func(wfs files.FS, p, name string) error
	walk = func(wfs files.FS, p, name string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entry, err := wfs.Stat(ctx, p, false)
		if err != nil {
			return err
		}
		name = cleanEntryName(name)
		if name == "" {
			return nil
		}
		switch entry.Kind {
		case files.KindDir:
			items = append(items, archiveItem{name: name + "/", fs: wfs, path: p, entry: entry})
			entries, rerr := wfs.ReadDir(ctx, p)
			if rerr != nil {
				return rerr
			}
			for _, child := range entries {
				if err := walk(wfs, path.Join(p, child.Name), path.Join(name, child.Name)); err != nil {
					return err
				}
			}
		case files.KindSymlink:
			target := entry.LinkTarget
			if target == "" {
				lt, lerr := wfs.Readlink(ctx, p)
				if lerr != nil {
					return lerr
				}
				target = lt
			}
			if strings.HasPrefix(target, "/") || !linkStaysInside(path.Dir(name), target) {
				return fmt.Errorf("%w: symbolic link %s -> %s escapes the archive root", files.ErrValidation, name, target)
			}
			items = append(items, archiveItem{name: name, fs: wfs, path: p, entry: entry, link: target})
		case files.KindFile:
			items = append(items, archiveItem{name: name, fs: wfs, path: p, entry: entry})
		}
		return nil
	}
	for _, src := range sources {
		name := src.Name
		if name == "" {
			name = path.Base(strings.TrimSuffix(src.Path, "/"))
		}
		if err := walk(src.FS, src.Path, name); err != nil {
			return nil, err
		}
	}
	return items, nil
}

func writeArchive(ctx context.Context, dstFS files.FS, dstPath, format string, maxBytes int64, fn func(w io.Writer) error) (int64, string, error) {
	pr, pw := io.Pipe()
	dstCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	type wr struct {
		n   int64
		err error
	}
	done := make(chan wr, 1)
	go func() {
		n, err := dstFS.Write(dstCtx, dstPath, pr, files.WriteOptions{Sync: true})
		if err != nil {
			_ = pr.CloseWithError(err)
		}
		done <- wr{n, err}
	}()
	// Limit the produced archive if requested.
	out := io.Writer(pw)
	var counter *countingWriter
	if maxBytes > 0 {
		counter = &countingWriter{w: pw, limit: maxBytes}
		out = counter
	}
	h := sha256.New()
	out = io.MultiWriter(out, h)
	comp, closeLayer, err := wrapWriter(out, format)
	if err != nil {
		_ = pw.CloseWithError(err)
		<-done
		return 0, "", err
	}
	werr := fn(comp)
	if werr == nil {
		werr = closeLayer()
	} else {
		_ = closeLayer()
	}
	if werr != nil {
		_ = pw.CloseWithError(werr)
	} else {
		_ = pw.Close()
	}
	res := <-done
	if werr != nil {
		return 0, "", werr
	}
	if res.err != nil {
		return 0, "", res.err
	}
	return res.n, fmt.Sprintf("%x", h.Sum(nil)), nil
}

type countingWriter struct {
	w     io.Writer
	limit int64
	n     int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	if c.n+int64(len(p)) > c.limit {
		return 0, fmt.Errorf("%w: archive exceeds %d bytes", files.ErrLimit, c.limit)
	}
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func wrapWriter(w io.Writer, format string) (io.Writer, func() error, error) {
	switch format {
	case FormatTar:
		return w, func() error { return nil }, nil
	case FormatTarGz:
		zw := gzip.NewWriter(w)
		return zw, zw.Close, nil
	case FormatTarBz2:
		zw, err := bzip2.NewWriter(w, &bzip2.WriterConfig{Level: bzip2.BestSpeed})
		if err != nil {
			return nil, nil, err
		}
		return zw, zw.Close, nil
	case FormatTarXz:
		zw, err := xz.NewWriter(w)
		if err != nil {
			return nil, nil, err
		}
		return zw, zw.Close, nil
	case FormatZip:
		return w, func() error { return nil }, nil
	}
	return nil, nil, fmt.Errorf("%w: archive format %q", files.ErrValidation, format)
}

func writeArchiveEntries(ctx context.Context, w io.Writer, format string, items []archiveItem) error {
	if format == FormatZip {
		zw := zip.NewWriter(w)
		for _, it := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			hdr := &zip.FileHeader{Name: it.name, Method: zip.Deflate}
			hdr.SetMode(it.entry.ModeBits)
			hdr.Modified = it.entry.ModTime
			var (
				writer io.Writer
				err    error
			)
			switch it.entry.Kind {
			case files.KindSymlink:
				hdr.SetMode(fs.ModeSymlink | 0o777)
				writer, err = zw.CreateHeader(hdr)
				if err == nil {
					_, err = writer.Write([]byte(it.link))
				}
			case files.KindDir:
				hdr.SetMode(fs.ModeDir | it.entry.ModeBits.Perm())
				_, err = zw.CreateHeader(hdr)
			default:
				writer, err = zw.CreateHeader(hdr)
				if err == nil {
					err = streamFile(ctx, it, writer)
				}
			}
			if err != nil {
				return err
			}
		}
		return zw.Close()
	}
	tw := tar.NewWriter(w)
	for _, it := range items {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr := &tar.Header{
			Name:    strings.TrimSuffix(it.name, "/"),
			Mode:    int64(it.entry.ModeBits.Perm()),
			ModTime: it.entry.ModTime,
		}
		switch it.entry.Kind {
		case files.KindDir:
			hdr.Typeflag = tar.TypeDir
			if hdr.Name == "" {
				hdr.Name = "."
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
		case files.KindSymlink:
			hdr.Typeflag = tar.TypeSymlink
			hdr.Linkname = it.link
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
		default:
			hdr.Typeflag = tar.TypeReg
			hdr.Size = it.entry.Size
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			if err := streamFile(ctx, it, tw); err != nil {
				return err
			}
		}
	}
	return tw.Close()
}

func streamFile(ctx context.Context, it archiveItem, w io.Writer) error {
	r, err := it.fs.OpenRead(ctx, it.path)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	_, err = io.Copy(w, r)
	return err
}

// --- extraction -----------------------------------------------------------

type extractedEntry struct {
	Name    string
	Dir     bool
	Symlink string
	Mode    fs.FileMode
	ModTime time.Time
	Size    int64
	Open    func() (io.ReadCloser, error)
}

type archiveStream interface {
	Next() (*extractedEntry, error)
	Close() error
}

// Extract unpacks srcFS:srcPath into the directory dstRoot on dstFS. The
// format is detected from the archive content, not its name. Path traversal,
// absolute names, escaping links and archives that exceed the size or file
// count limits are rejected; free space on the destination is checked before
// each file is written (Q95, Q96).
func Extract(ctx context.Context, srcFS files.FS, srcPath string, dstFS files.FS, dstRoot string, opt ExtractOptions) (*ExtractResult, error) {
	if opt.MaxBytes <= 0 {
		opt.MaxBytes = 4 << 30
	}
	if opt.MaxFiles <= 0 {
		opt.MaxFiles = 100000
	}
	rc, err := srcFS.OpenRead(ctx, srcPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	stream, format, err := openArchiveStream(rc, opt.MaxBytes)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	res := &ExtractResult{Format: format}
	var total int64
	if err := dstFS.Mkdir(ctx, dstRoot, true, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ent, nerr := stream.Next()
		if nerr == io.EOF {
			break
		}
		if nerr != nil {
			return nil, nerr
		}
		if ent == nil {
			continue
		}
		name := cleanEntryName(ent.Name)
		if opt.StripComponents > 0 {
			parts := strings.Split(name, "/")
			if len(parts) <= opt.StripComponents {
				continue
			}
			name = strings.Join(parts[opt.StripComponents:], "/")
		}
		if name == "" || name == "." {
			continue
		}
		res.Entries++
		if res.Entries > opt.MaxFiles {
			return nil, fmt.Errorf("%w: archive contains more than %d entries", files.ErrLimit, opt.MaxFiles)
		}
		dest := path.Join(dstRoot, name)
		if ent.Dir {
			if err := dstFS.Mkdir(ctx, dest, true, ent.Mode.Perm()|0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				return nil, err
			}
			continue
		}
		parent := path.Dir(dest)
		if err := dstFS.Mkdir(ctx, parent, true, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if ent.Symlink != "" {
			target := ent.Symlink
			if strings.HasPrefix(target, "/") || !linkStaysInside(path.Dir(name), target) {
				return nil, fmt.Errorf("%w: archive link %s -> %s escapes the destination", files.ErrValidation, name, target)
			}
			if _, serr := dstFS.Stat(ctx, dest, false); serr == nil && !opt.Overwrite {
				return nil, fmt.Errorf("%w: %s already exists", files.ErrConflict, dest)
			}
			_ = dstFS.Remove(ctx, dest, false)
			if err := dstFS.Symlink(ctx, target, dest); err != nil {
				return nil, err
			}
			res.Files = append(res.Files, name)
			continue
		}
		if ent.Size < 0 || ent.Size > opt.MaxBytes-total {
			return nil, fmt.Errorf("%w: extracted size exceeds %d bytes", files.ErrLimit, opt.MaxBytes)
		}
		if avail, ferr := dstFS.Free(ctx, dstRoot); ferr == nil && avail >= 0 && ent.Size > avail {
			return nil, fmt.Errorf("%w: insufficient space at destination (%d bytes available, need %d)", files.ErrLimit, avail, ent.Size)
		}
		if _, serr := dstFS.Stat(ctx, dest, false); serr == nil && !opt.Overwrite {
			return nil, fmt.Errorf("%w: %s already exists", files.ErrConflict, dest)
		}
		r, oerr := ent.Open()
		if oerr != nil {
			return nil, oerr
		}
		written, _, werr := writeStream(ctx, io.LimitReader(r, opt.MaxBytes-total+1), dstFS, dest, ent.Mode.Perm(), Options{MaxBytes: opt.MaxBytes - total})
		_ = r.Close()
		if werr != nil {
			_ = dstFS.Remove(ctx, dest, false)
			return nil, werr
		}
		total += written
		if total > opt.MaxBytes {
			_ = dstFS.Remove(ctx, dest, false)
			return nil, fmt.Errorf("%w: extracted size exceeds %d bytes", files.ErrLimit, opt.MaxBytes)
		}
		if ent.ModTime != (time.Time{}) {
			_ = dstFS.Chtimes(ctx, dest, ent.ModTime, ent.ModTime)
		}
		res.Bytes = total
		res.Files = append(res.Files, name)
	}
	return res, nil
}

// cleanEntryName normalises an archive entry name and rejects paths that
// would escape the extraction root.
func cleanEntryName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	hadTrailing := strings.HasSuffix(name, "/")
	clean := path.Clean("/" + name)
	clean = strings.TrimPrefix(clean, "/")
	if clean == "." {
		return ""
	}
	if clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
		return ""
	}
	if hadTrailing {
		return clean + "/"
	}
	return clean
}

// validateEntryName rejects an unsafe entry name with a descriptive error
// (used when we want extraction to fail rather than stop at a symlink).
func validateEntryName(name string) (string, error) {
	if strings.HasPrefix(name, "/") || strings.HasPrefix(name, "\\") {
		return "", fmt.Errorf("%w: absolute path %q in archive", files.ErrValidation, name)
	}
	for _, part := range strings.Split(strings.ReplaceAll(name, "\\", "/"), "/") {
		if part == ".." {
			return "", fmt.Errorf("%w: path traversal %q in archive", files.ErrValidation, name)
		}
	}
	clean := cleanEntryName(name)
	if clean == "" && strings.Trim(name, "./\\") != "" {
		return "", fmt.Errorf("%w: unsafe path %q in archive", files.ErrValidation, name)
	}
	return clean, nil
}

// linkStaysInside reports whether a relative link target resolves inside the
// archive root.
func linkStaysInside(dir, target string) bool {
	if path.IsAbs(target) {
		return false
	}
	joined := path.Clean(path.Join(dir, target))
	return joined != ".." && !strings.HasPrefix(joined, "../")
}

func openArchiveStream(r io.Reader, maxBytes int64) (archiveStream, string, error) {
	br := bufio.NewReaderSize(r, 32*1024)
	magic, _ := br.Peek(8)
	format := detectFormat(magic)
	switch format {
	case FormatTarGz:
		zr, err := gzip.NewReader(br)
		if err != nil {
			return nil, "", err
		}
		return &tarStream{tr: tar.NewReader(zr), close: zr.Close}, format, nil
	case FormatTarBz2:
		zr, err := bzip2.NewReader(br, nil)
		if err != nil {
			return nil, "", err
		}
		return &tarStream{tr: tar.NewReader(zr), close: func() error { return zr.Close() }}, format, nil
	case FormatTarXz:
		zr, err := xz.NewReader(br)
		if err != nil {
			return nil, "", err
		}
		return &tarStream{tr: tar.NewReader(zr), close: func() error { return nil }}, format, nil
	case FormatZip:
		data, err := readBounded(br, maxBytes)
		if err != nil {
			return nil, "", err
		}
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, "", err
		}
		return &zipStream{zr: zr}, format, nil
	case Format7z:
		data, err := readBounded(br, maxBytes)
		if err != nil {
			return nil, "", err
		}
		zr, err := sevenzip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, "", err
		}
		filesList := zr.File
		return &sevenzStream{zr: zr, files: filesList}, format, nil
	default:
		return &tarStream{tr: tar.NewReader(br), close: func() error { return nil }}, FormatTar, nil
	}
}

func detectFormat(magic []byte) string {
	switch {
	case len(magic) >= 2 && magic[0] == 0x1f && magic[1] == 0x8b:
		return FormatTarGz
	case bytes.HasPrefix(magic, []byte("BZh")):
		return FormatTarBz2
	case len(magic) >= 6 && bytes.Equal(magic[:6], []byte{0xfd, '7', 'z', 'X', 'Z', 0x00}):
		return FormatTarXz
	case bytes.HasPrefix(magic, []byte("PK\x03\x04")) || bytes.HasPrefix(magic, []byte("PK\x05\x06")):
		return FormatZip
	case len(magic) >= 6 && bytes.Equal(magic[:6], []byte{'7', 'z', 0xbc, 0xaf, 0x27, 0x1c}):
		return Format7z
	}
	return FormatTar
}

func readBounded(r io.Reader, maxBytes int64) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = 4 << 30
	}
	lr := io.LimitReader(r, maxBytes+1)
	data, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%w: archive exceeds %d bytes", files.ErrLimit, maxBytes)
	}
	return data, nil
}

type tarStream struct {
	tr    *tar.Reader
	close func() error
}

func (s *tarStream) Next() (*extractedEntry, error) {
	for {
		hdr, err := s.tr.Next()
		if err != nil {
			return nil, err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			name, verr := validateEntryName(hdr.Name)
			if verr != nil {
				return nil, verr
			}
			return &extractedEntry{Name: name, Dir: true, Mode: fs.FileMode(hdr.Mode) & fs.ModePerm, ModTime: hdr.ModTime}, nil
		case tar.TypeReg:
			name, verr := validateEntryName(hdr.Name)
			if verr != nil {
				return nil, verr
			}
			tr := s.tr
			return &extractedEntry{Name: name, Mode: fs.FileMode(hdr.Mode) & fs.ModePerm, ModTime: hdr.ModTime, Size: hdr.Size, Open: func() (io.ReadCloser, error) {
				return io.NopCloser(tr), nil
			}}, nil
		case tar.TypeSymlink:
			name, verr := validateEntryName(hdr.Name)
			if verr != nil {
				return nil, verr
			}
			return &extractedEntry{Name: name, Symlink: hdr.Linkname, Mode: fs.ModeSymlink | 0o777}, nil
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
			continue
		default:
			return nil, fmt.Errorf("%w: unsupported entry type %d for %q", files.ErrValidation, hdr.Typeflag, hdr.Name)
		}
	}
}

func (s *tarStream) Close() error { return s.close() }

type zipStream struct {
	zr *zip.Reader
	i  int
}

func (s *zipStream) Next() (*extractedEntry, error) {
	if s.i >= len(s.zr.File) {
		return nil, io.EOF
	}
	f := s.zr.File[s.i]
	s.i++
	name, verr := validateEntryName(f.Name)
	if verr != nil {
		return nil, verr
	}
	mode := f.Mode()
	if mode&fs.ModeSymlink != 0 {
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, err := readBounded(rc, 64*1024)
		_ = rc.Close()
		if err != nil {
			return nil, err
		}
		return &extractedEntry{Name: name, Symlink: string(data), Mode: fs.ModeSymlink | 0o777}, nil
	}
	if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
		return &extractedEntry{Name: name, Dir: true, Mode: mode.Perm() | 0o700, ModTime: f.Modified}, nil
	}
	return &extractedEntry{Name: name, Mode: mode.Perm(), ModTime: f.Modified, Size: int64(f.UncompressedSize64), Open: f.Open}, nil
}

func (s *zipStream) Close() error { return nil }

type sevenzStream struct {
	zr    *sevenzip.Reader
	files []*sevenzip.File
	i     int
}

func (s *sevenzStream) Next() (*extractedEntry, error) {
	if s.i >= len(s.files) {
		return nil, io.EOF
	}
	f := s.files[s.i]
	s.i++
	name, verr := validateEntryName(f.Name)
	if verr != nil {
		return nil, verr
	}
	if f.FileInfo().IsDir() {
		return &extractedEntry{Name: name, Dir: true, Mode: f.Mode().Perm() | 0o700, ModTime: f.Modified}, nil
	}
	file := f
	return &extractedEntry{Name: name, Mode: f.Mode().Perm(), ModTime: f.Modified, Size: int64(f.UncompressedSize), Open: func() (io.ReadCloser, error) { return file.Open() }}, nil
}

func (s *sevenzStream) Close() error { return nil }
