package files

import (
	"context"
	"io"
	"path"
	"strings"
)

// ListOptions controls directory listing (Q77/Q78).
type ListOptions struct {
	Recursive     bool `json:"recursive,omitempty"`
	MaxDepth      int  `json:"max_depth,omitempty"`
	Limit         int  `json:"limit,omitempty"`
	Offset        int  `json:"offset,omitempty"`
	IncludeHidden bool `json:"include_hidden,omitempty"`
}

// ListResult is a page of directory entries.
type ListResult struct {
	Path      string  `json:"path"`
	Entries   []Entry `json:"entries"`
	Total     int     `json:"total"`
	Truncated bool    `json:"truncated,omitempty"`
}

// List enumerates p, optionally recursively, with depth and page limits and
// without following symlinks (Q78).
func List(ctx context.Context, fsys FS, p string, opt ListOptions) (ListResult, error) {
	limit := opt.Limit
	if limit <= 0 {
		limit = 500
	}
	if limit > 5000 {
		limit = 5000
	}
	if opt.Offset < 0 {
		opt.Offset = 0
	}
	maxDepth := opt.MaxDepth
	if maxDepth < 0 {
		maxDepth = 0
	}
	if maxDepth > 8 {
		maxDepth = 8
	}
	res := ListResult{Path: p, Entries: []Entry{}}
	seen := 0
	var walk func(dir string, depth int) error
	walk = func(dir string, depth int) error {
		entries, err := fsys.ReadDir(ctx, dir)
		if err != nil {
			if depth == 0 {
				return err
			}
			return nil
		}
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !opt.IncludeHidden && strings.HasPrefix(e.Name, ".") {
				continue
			}
			seen++
			if seen > opt.Offset && len(res.Entries) < limit {
				res.Entries = append(res.Entries, e)
			} else if seen > opt.Offset {
				res.Truncated = true
			}
			if opt.Recursive && e.Kind == KindDir && depth < maxDepth {
				if err := walk(e.Path, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(p, 0); err != nil {
		return res, err
	}
	res.Total = seen
	return res, nil
}

// CopyOptions controls CopyFile.
type CopyOptions struct {
	MaxBytes     int64 `json:"-"`
	Overwrite    bool  `json:"overwrite,omitempty"`
	PreserveMode bool  `json:"preserve_mode,omitempty"`
	PreserveTime bool  `json:"preserve_time,omitempty"`
}

// CopyFile streams a file from one FS to another (local or remote) with a
// size limit and optional metadata preservation (Q77, Q85, Q87).
func CopyFile(ctx context.Context, from FS, fromPath string, to FS, toPath string, opt CopyOptions) (int64, error) {
	st, err := from.Stat(ctx, fromPath, true)
	if err != nil {
		return 0, err
	}
	if st.Kind != KindFile {
		return 0, ErrNotRegular
	}
	if !opt.Overwrite {
		if _, err := to.Stat(ctx, toPath, false); err == nil {
			return 0, ErrConflict
		}
	}
	rc, err := from.OpenRead(ctx, fromPath)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rc.Close() }()
	var r io.Reader = rc
	if opt.MaxBytes > 0 {
		r = io.LimitReader(rc, opt.MaxBytes+1)
	}
	mode := st.ModeBits
	wo := WriteOptions{Sync: true}
	if opt.PreserveMode && mode != 0 {
		wo.Mode = mode
	} else {
		wo.Mode = 0o644
	}
	n, err := to.Write(ctx, toPath, r, wo)
	if err != nil {
		return n, err
	}
	if opt.MaxBytes > 0 && n > opt.MaxBytes {
		_ = to.Remove(ctx, toPath, false)
		return n, ErrLimit
	}
	if opt.PreserveTime {
		_ = to.Chtimes(ctx, toPath, st.ModTime, st.ModTime)
	}
	return n, nil
}

// Exists reports whether p exists under the FS roots.
func Exists(ctx context.Context, fsys FS, p string) (bool, error) {
	_, err := fsys.Stat(ctx, p, false)
	if err != nil {
		if isNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// Glob is a small helper matching base names against patterns.
func Glob(name string, patterns []string) bool { return matchesGlob(name, patterns) }

// Join joins path elements with forward slashes.
func Join(elem ...string) string { return path.Join(elem...) }
