// Package backup creates, verifies, lists and restores MSSH data archives
// (Q184). Regular backups never include credentials or client tokens;
// credential archives are independent and must be restored explicitly.
package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite" // registers the pure-Go sqlite database/sql driver

	"mssh/internal/config"
	"mssh/internal/errcode"
)

// FormatVersion is the archive manifest format understood by this build.
const FormatVersion = 1

// Kind selects what a backup contains.
type Kind string

// Backup kinds (Q184).
const (
	KindConfig      Kind = "config"
	KindProject     Kind = "project"
	KindData        Kind = "data"
	KindFull        Kind = "full"
	KindCredentials Kind = "credentials"
)

// ParseKind validates a kind name.
func ParseKind(s string) (Kind, error) {
	switch Kind(s) {
	case KindConfig, KindProject, KindData, KindFull, KindCredentials:
		return Kind(s), nil
	}
	return "", errcode.New(errcode.CodeInvalidArgument, "unknown backup kind "+s+" (want config, project, data, full or credentials)")
}

// FileEntry describes one archived file.
type FileEntry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Mode   string `json:"mode"`
	SHA256 string `json:"sha256"`
}

// Manifest is stored as manifest.json in every archive.
type Manifest struct {
	Format      int         `json:"format"`
	Kind        Kind        `json:"kind"`
	Version     string      `json:"version,omitempty"`
	CreatedAt   time.Time   `json:"created_at"`
	Credentials bool        `json:"credentials"`
	Files       []FileEntry `json:"files"`
}

// Options configures Create.
type Options struct {
	DataDir   string
	OutputDir string
	Kind      Kind
	Version   string
	Now       func() time.Time
}

// Result describes a created archive or restore.
type Result struct {
	Path      string    `json:"path"`
	Kind      Kind      `json:"kind"`
	CreatedAt time.Time `json:"created_at"`
	Files     int       `json:"files"`
	Bytes     int64     `json:"bytes"`
	Snapshot  string    `json:"snapshot,omitempty"`
}

// ArchiveInfo summarizes an archive found on disk.
type ArchiveInfo struct {
	Path      string    `json:"path"`
	Kind      Kind      `json:"kind"`
	CreatedAt time.Time `json:"created_at"`
	Files     int       `json:"files"`
	Bytes     int64     `json:"bytes"`
}

type scope struct {
	files []string
	dirs  []string
}

func scopeFor(kind Kind) scope {
	configFiles := []string{"config.yaml"}
	project := []string{"sessions", "checkpoints", "k8s-configmaps", "tasks", filepath.Join("files", "history")}
	data := []string{"state.db", "known_hosts", "audit", "bundles", "logs"}
	credentials := []string{"vault.enc", "clients"}
	var s scope
	add := func(paths []string) {
		s.files = append(s.files, paths...)
	}
	switch kind {
	case KindConfig:
		add(configFiles)
		s.dirs = config.ModularDirectories()
	case KindProject:
		add(project)
	case KindData:
		add(data)
	case KindFull:
		add(configFiles)
		s.dirs = config.ModularDirectories()
		add(project)
		add(data)
	case KindCredentials:
		add(credentials)
	}
	return s
}

// DefaultDir is the standard backup directory under the data directory.
func DefaultDir(dataDir string) string { return filepath.Join(dataDir, "backups") }

// Create writes an archive and returns its path and summary.
func Create(ctx context.Context, opts Options) (Result, error) {
	if opts.DataDir == "" {
		return Result{}, errcode.New(errcode.CodeInvalidArgument, "data directory is required")
	}
	kind, err := ParseKind(string(opts.Kind))
	if err != nil {
		return Result{}, err
	}
	if opts.OutputDir == "" {
		opts.OutputDir = DefaultDir(opts.DataDir)
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	dataDir, err := filepath.Abs(opts.DataDir)
	if err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(opts.OutputDir, 0o700); err != nil {
		return Result{}, errcode.Wrap(errcode.CodeUnavailable, "cannot create backup directory", err)
	}
	now := opts.Now().UTC()
	path, err := uniquePath(opts.OutputDir, "mssh-"+string(kind)+"-"+now.Format("20060102T150405Z"))
	if err != nil {
		return Result{}, err
	}
	tmpDir, err := os.MkdirTemp("", "mssh-backup-*")
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	entries, err := collect(ctx, dataDir, scopeFor(kind), tmpDir)
	if err != nil {
		return Result{}, err
	}
	m := Manifest{Format: FormatVersion, Kind: kind, Version: opts.Version, CreatedAt: now, Credentials: kind == KindCredentials, Files: entries}
	res, err := writeArchive(path, tmpDir, m)
	if err != nil {
		_ = os.Remove(path)
		return Result{}, err
	}
	res.Path = path
	return res, nil
}

func uniquePath(dir, base string) (string, error) {
	for i := 0; i < 1000; i++ {
		name := base + ".tar.gz"
		if i > 0 {
			name = fmt.Sprintf("%s-%d.tar.gz", base, i)
		}
		p := filepath.Join(dir, name)
		if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
			return p, nil
		} else if err != nil {
			return "", err
		}
	}
	return "", errcode.New(errcode.CodeUnavailable, "cannot allocate backup file name")
}

// collect copies in-scope files into staging and returns manifest entries.
// state.db is snapshotted with VACUUM INTO so the copy is transactionally
// consistent even while the database is in WAL mode.
func collect(ctx context.Context, dataDir string, s scope, staging string) ([]FileEntry, error) {
	var entries []FileEntry
	seen := map[string]bool{}
	addFile := func(rel string, src string, info os.FileInfo) error {
		rel = filepath.ToSlash(rel)
		if seen[rel] {
			return nil
		}
		seen[rel] = true
		dst := filepath.Join(staging, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		sum, size, err := copyFileHash(ctx, src, dst, info.Mode().Perm())
		if err != nil {
			return err
		}
		entries = append(entries, FileEntry{Path: rel, Size: size, Mode: fmt.Sprintf("%04o", info.Mode().Perm()), SHA256: sum})
		return nil
	}
	for _, rel := range s.files {
		src := filepath.Join(dataDir, rel)
		fi, err := os.Lstat(src)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if rel == "state.db" {
			if !fi.Mode().IsRegular() {
				continue
			}
			dst := filepath.Join(staging, "state.db")
			if err := snapshotDB(ctx, src, dst); err != nil {
				return nil, err
			}
			info, err := os.Stat(dst)
			if err != nil {
				return nil, err
			}
			if err := os.Chmod(dst, 0o600); err != nil {
				return nil, err
			}
			sum, err := hashFile(dst)
			if err != nil {
				return nil, err
			}
			entries = append(entries, FileEntry{Path: "state.db", Size: info.Size(), Mode: "0600", SHA256: sum})
			continue
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if fi.Mode().IsRegular() {
			if err := addFile(rel, src, fi); err != nil {
				return nil, err
			}
			continue
		}
		if !fi.IsDir() {
			continue
		}
		err = filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type()&os.ModeSymlink != 0 {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			r, err := filepath.Rel(dataDir, p)
			if err != nil {
				return err
			}
			return addFile(r, p, info)
		})
		if err != nil {
			return nil, err
		}
	}
	for _, d := range s.dirs {
		// Mirror the loader's flat YAML sections. In particular, clients/
		// also contains JSON tokens that belong only in credential backups.
		dir := filepath.Join(dataDir, d)
		fi, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !fi.IsDir() {
			continue
		}
		files, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if ext := filepath.Ext(f.Name()); ext != ".yaml" && ext != ".yml" {
				continue
			}
			info, err := f.Info()
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if err := addFile(filepath.Join(d, f.Name()), filepath.Join(dir, f.Name()), info); err != nil {
				return nil, err
			}
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, nil
}

func snapshotDB(ctx context.Context, src, dst string) error {
	quoted := strings.ReplaceAll(filepath.ToSlash(dst), "'", "''")
	abs, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	path := filepath.ToSlash(abs)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return errcode.Wrap(errcode.CodeUnavailable, "cannot open database for snapshot", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, "VACUUM INTO '"+quoted+"'"); err != nil {
		return errcode.Wrap(errcode.CodeUnavailable, "cannot snapshot database", err)
	}
	return nil
}

func copyFileHash(ctx context.Context, src, dst string, mode os.FileMode) (string, int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode&0o700|0o600)
	if err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), ctxReader{ctx, in})
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeArchive(path, staging string, m Manifest) (Result, error) {
	manifest, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return Result{}, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return Result{}, errcode.Wrap(errcode.CodeUnavailable, "cannot create backup archive", err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	now := m.CreatedAt
	writeEntry := func(name string, mode int64, data []byte) error {
		hdr := &tar.Header{Name: name, Mode: mode, Size: int64(len(data)), ModTime: now, Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	cleanup := func(e error) (Result, error) {
		_ = tw.Close()
		_ = gz.Close()
		_ = f.Close()
		_ = os.Remove(path)
		return Result{}, e
	}
	if err := writeEntry("manifest.json", 0o600, manifest); err != nil {
		return cleanup(err)
	}
	var total int64
	for _, e := range m.Files {
		src := filepath.Join(staging, filepath.FromSlash(e.Path))
		data, err := os.ReadFile(src)
		if err != nil {
			return cleanup(err)
		}
		var mode int64 = 0o600
		if e.Mode != "" {
			if _, err := fmt.Sscanf(e.Mode, "%o", &mode); err != nil {
				mode = 0o600
			}
		}
		if err := writeEntry("data/"+e.Path, mode, data); err != nil {
			return cleanup(err)
		}
		total += int64(len(data))
	}
	if err := tw.Close(); err != nil {
		return cleanup(err)
	}
	if err := gz.Close(); err != nil {
		return cleanup(err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return Result{}, err
	}
	return Result{Kind: m.Kind, CreatedAt: m.CreatedAt, Files: len(m.Files), Bytes: total}, nil
}

// safeRel rejects absolute paths, traversal and reserved names.
func safeRel(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.ContainsRune(p, 0) {
		return fmt.Errorf("invalid archive path %q", p)
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(p)))
	if clean == "." || strings.HasPrefix(clean, "../") || clean == ".." || clean != filepath.ToSlash(p) {
		return fmt.Errorf("archive path %q escapes destination", p)
	}
	if clean == "manifest.json" || strings.HasPrefix(clean, "data/") {
		return fmt.Errorf("archive path %q is reserved", p)
	}
	return nil
}

// Verify checks archive structure and every file hash without touching the
// data directory.
func Verify(ctx context.Context, path string) (*Manifest, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, errcode.Wrap(errcode.CodeInvalidArgument, "not a gzip archive", err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	var m *Manifest
	type seenFile struct {
		sum  string
		size int64
	}
	seen := map[string]seenFile{}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "corrupt archive", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, errcode.New(errcode.CodeInvalidArgument, "archive contains unsupported entry "+hdr.Name)
		}
		if hdr.Name == "manifest.json" {
			var got Manifest
			if err := json.NewDecoder(io.LimitReader(tr, 4<<20)).Decode(&got); err != nil {
				return nil, errcode.New(errcode.CodeInvalidArgument, "invalid manifest: "+err.Error())
			}
			m = &got
			continue
		}
		if !strings.HasPrefix(hdr.Name, "data/") {
			// manifest may appear after files in foreign archives; reject unknown names.
			return nil, errcode.New(errcode.CodeInvalidArgument, "unexpected archive entry "+hdr.Name)
		}
		rel := strings.TrimPrefix(hdr.Name, "data/")
		if err := safeRel(rel); err != nil {
			return nil, errcode.New(errcode.CodeInvalidArgument, err.Error())
		}
		h := sha256.New()
		n, err := io.Copy(h, ctxReader{ctx, tr})
		if err != nil {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "cannot read archive entry", err)
		}
		seen[rel] = seenFile{sum: hex.EncodeToString(h.Sum(nil)), size: n}
	}
	if _, err := io.Copy(io.Discard, gz); err != nil {
		return nil, errcode.Wrap(errcode.CodeInvalidArgument, "corrupt archive trailer", err)
	}
	if m == nil {
		return nil, errcode.New(errcode.CodeInvalidArgument, "archive has no manifest")
	}
	if m.Format != FormatVersion {
		return nil, errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("unsupported backup format %d", m.Format))
	}
	if _, err := ParseKind(string(m.Kind)); err != nil {
		return nil, err
	}
	for _, e := range m.Files {
		if err := safeRel(e.Path); err != nil {
			return nil, errcode.New(errcode.CodeInvalidArgument, err.Error())
		}
		got, ok := seen[e.Path]
		if !ok {
			return nil, errcode.New(errcode.CodeInvalidArgument, "archive is missing "+e.Path)
		}
		if got.sum != e.SHA256 {
			return nil, errcode.New(errcode.CodeInvalidArgument, "checksum mismatch for "+e.Path)
		}
		if got.size != e.Size {
			return nil, errcode.New(errcode.CodeInvalidArgument, "size mismatch for "+e.Path)
		}
		delete(seen, e.Path)
	}
	if len(seen) > 0 {
		return nil, errcode.New(errcode.CodeInvalidArgument, "archive contains unlisted files")
	}
	return m, nil
}

// List returns archives in dir sorted by modification time (oldest first).
func List(dir string) ([]ArchiveInfo, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []ArchiveInfo
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".tar.gz") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		m, err := Verify(context.Background(), path)
		if err != nil {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		var bytes int64
		for _, f := range m.Files {
			bytes += f.Size
		}
		out = append(out, ArchiveInfo{Path: path, Kind: m.Kind, CreatedAt: m.CreatedAt, Files: len(m.Files), Bytes: bytes})
		_ = info
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// RestoreOptions configures Restore.
type RestoreOptions struct {
	Archive   string
	DataDir   string
	BackupDir string
	Version   string
	Now       func() time.Time
}

// Restore verifies the archive, takes a pre-restore snapshot of current data
// and only then replaces files. A failed verification or extraction leaves
// the data directory untouched (Q184).
func Restore(ctx context.Context, opts RestoreOptions) (Result, error) {
	if opts.Archive == "" || opts.DataDir == "" {
		return Result{}, errcode.New(errcode.CodeInvalidArgument, "archive and data directory are required")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.BackupDir == "" {
		opts.BackupDir = DefaultDir(opts.DataDir)
	}
	m, err := Verify(ctx, opts.Archive)
	if err != nil {
		return Result{}, err
	}
	staging, err := os.MkdirTemp("", "mssh-restore-*")
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	if err := extract(ctx, opts.Archive, staging); err != nil {
		return Result{}, err
	}
	// Snapshot before modifying the data directory.
	snap, err := Create(ctx, Options{DataDir: opts.DataDir, OutputDir: opts.BackupDir, Kind: KindFull, Version: opts.Version, Now: opts.Now})
	if err != nil {
		return Result{}, errcode.Wrap(errcode.CodeUnavailable, "pre-restore snapshot failed: "+err.Error(), err)
	}
	if err := os.MkdirAll(opts.DataDir, 0o700); err != nil {
		return Result{}, err
	}
	for _, e := range m.Files {
		src := filepath.Join(staging, filepath.FromSlash(e.Path))
		dst := filepath.Join(opts.DataDir, filepath.FromSlash(e.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return Result{Snapshot: snap.Path}, err
		}
		mode := os.FileMode(0o600)
		if e.Mode != "" {
			if _, err := fmt.Sscanf(e.Mode, "%o", &mode); err != nil {
				mode = 0o600
			}
		}
		info, err := os.Stat(src)
		if err != nil {
			return Result{Snapshot: snap.Path}, err
		}
		_ = info
		if err := atomicCopy(src, dst, mode); err != nil {
			return Result{Snapshot: snap.Path}, err
		}
	}
	if findEntry(m, "state.db") {
		for _, suffix := range []string{"-wal", "-shm"} {
			_ = os.Remove(filepath.Join(opts.DataDir, "state.db"+suffix))
		}
	}
	var total int64
	for _, e := range m.Files {
		total += e.Size
	}
	return Result{Path: opts.Archive, Kind: m.Kind, CreatedAt: opts.Now().UTC(), Files: len(m.Files), Bytes: total, Snapshot: snap.Path}, nil
}

func findEntry(m *Manifest, path string) bool {
	for _, e := range m.Files {
		if e.Path == path {
			return true
		}
	}
	return false
}

func extract(ctx context.Context, path, staging string) error {
	f, err := os.Open(path)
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
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg || hdr.Name == "manifest.json" {
			continue
		}
		rel := strings.TrimPrefix(hdr.Name, "data/")
		if !strings.HasPrefix(hdr.Name, "data/") {
			continue
		}
		dst := filepath.Join(staging, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, ctxReader{ctx, tr}); err != nil {
			_ = out.Close()
			return err
		}
		if err := out.Close(); err != nil {
			return err
		}
	}
}

func atomicCopy(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	tmp := dst + ".restore.tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode&0o700|0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Chmod(tmp, mode&0o700|0o600)
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
