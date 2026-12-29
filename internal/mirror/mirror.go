// Package mirror compares and synchronises directory trees between two file
// stores (Q94). Synchronisation is one-way (source → destination); there is
// no automatic bidirectional mode. Destination files are never deleted unless
// Delete is explicitly enabled (mirror mode). A plan can be previewed with
// DryRun and re-validated before execution: if the tree changed after the
// preview, Execute refuses with ErrStalePlan.
package mirror

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"mssh/internal/files"
	"mssh/internal/transfer"
)

// ErrStalePlan reports that the source or destination changed after a plan
// was produced.
var ErrStalePlan = errors.New("mirror: tree changed since the plan was produced")

// Options controls comparison and synchronisation.
type Options struct {
	Include      []string `json:"include,omitempty"`
	Exclude      []string `json:"exclude,omitempty"`
	Recursive    bool     `json:"recursive"`
	Delete       bool     `json:"delete,omitempty"`
	DryRun       bool     `json:"dry_run,omitempty"`
	PreserveMode bool     `json:"preserve_mode,omitempty"`
	PreserveTime bool     `json:"preserve_time,omitempty"`
	MaxBytes     int64    `json:"max_bytes,omitempty"`
	Symlinks     string   `json:"symlinks,omitempty"` // skip (default), reject, follow
}

// Change kinds.
const (
	KindAdd    = "add"
	KindUpdate = "update"
	KindDelete = "delete"
	KindMkdir  = "mkdir"
)

// Change is one difference between source and destination.
type Change struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Reason string `json:"reason,omitempty"`
	Size   int64  `json:"size,omitempty"`
}

// Summary is the outcome of Apply or a dry-run preview.
type Summary struct {
	Changes []Change `json:"changes"`
	Copied  int      `json:"copied"`
	Deleted int      `json:"deleted"`
	Mkdirs  int      `json:"mkdirs"`
	Bytes   int64    `json:"bytes"`
	DryRun  bool     `json:"dry_run"`
}

type treeEntry struct {
	entry files.Entry
	dir   bool
}

// Compare lists the changes needed to make dstRoot match srcRoot.
func Compare(ctx context.Context, srcFS files.FS, srcRoot string, dstFS files.FS, dstRoot string, opt Options) ([]Change, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opt.Symlinks == "" {
		opt.Symlinks = "skip"
	}
	switch opt.Symlinks {
	case "skip", "reject", "follow":
	default:
		return nil, fmt.Errorf("%w: unknown symlink policy %q", files.ErrValidation, opt.Symlinks)
	}
	srcTree := map[string]treeEntry{}
	if err := walk(ctx, srcFS, srcRoot, "", opt, srcTree); err != nil {
		return nil, err
	}
	dstTree := map[string]treeEntry{}
	if err := walk(ctx, dstFS, dstRoot, "", opt, dstTree); err != nil {
		return nil, err
	}
	var changes []Change
	// Source side: adds, updates, mkdirs.
	for rel, te := range srcTree {
		if !included(rel, opt) {
			continue
		}
		if te.dir {
			if de, ok := dstTree[rel]; !ok || !de.dir {
				changes = append(changes, Change{Path: rel, Kind: KindMkdir})
			}
			continue
		}
		de, ok := dstTree[rel]
		if !ok || de.dir {
			changes = append(changes, Change{Path: rel, Kind: KindAdd, Size: te.entry.Size})
			continue
		}
		if needsUpdate(te.entry, de.entry, opt) {
			changes = append(changes, Change{Path: rel, Kind: KindUpdate, Size: te.entry.Size, Reason: updateReason(te.entry, de.entry, opt)})
		}
	}
	// Destination side: deletes (mirror mode only).
	for rel, te := range dstTree {
		if _, ok := srcTree[rel]; ok {
			continue
		}
		if !opt.Delete {
			continue
		}
		if !included(rel, opt) {
			continue
		}
		if te.dir {
			// Prune only when the directory or its ancestors are excluded from
			// the source; still remove after children.
			changes = append(changes, Change{Path: rel, Kind: KindDelete, Reason: "directory"})
			continue
		}
		changes = append(changes, Change{Path: rel, Kind: KindDelete, Size: te.entry.Size})
	}
	sort.Slice(changes, func(i, j int) bool {
		if changes[i].Path != changes[j].Path {
			return changes[i].Path < changes[j].Path
		}
		return changes[i].Kind < changes[j].Kind
	})
	return changes, nil
}

func included(rel string, opt Options) bool {
	name := "/" + rel
	if len(opt.Include) > 0 && !matchAny(name, opt.Include) {
		return false
	}
	if len(opt.Exclude) > 0 && matchAny(name, opt.Exclude) {
		return false
	}
	return true
}

func matchAny(name string, patterns []string) bool {
	for _, p := range patterns {
		// Match both the full path and the base name so that "*.log" works
		// at any depth.
		if ok, _ := path.Match(p, name); ok {
			return true
		}
		if ok, _ := path.Match(p, path.Base(name)); ok {
			return true
		}
		if files.Glob(name, []string{p}) {
			return true
		}
	}
	return false
}

func needsUpdate(src, dst files.Entry, opt Options) bool {
	if src.Size != dst.Size {
		return true
	}
	if !src.ModTime.IsZero() && !dst.ModTime.IsZero() {
		if src.ModTime.Truncate(time.Second).After(dst.ModTime.Truncate(time.Second)) {
			return true
		}
		if src.ModTime.Truncate(time.Second) != dst.ModTime.Truncate(time.Second) {
			return true
		}
	}
	if opt.PreserveMode && src.ModeBits.Perm() != dst.ModeBits.Perm() {
		return true
	}
	return false
}

func updateReason(src, dst files.Entry, opt Options) string {
	var parts []string
	if src.Size != dst.Size {
		parts = append(parts, "size")
	}
	if !src.ModTime.IsZero() && !dst.ModTime.IsZero() && src.ModTime.Truncate(time.Second) != dst.ModTime.Truncate(time.Second) {
		parts = append(parts, "mtime")
	}
	if opt.PreserveMode && src.ModeBits.Perm() != dst.ModeBits.Perm() {
		parts = append(parts, "mode")
	}
	if len(parts) == 0 {
		return "changed"
	}
	return strings.Join(parts, ",")
}

func walk(ctx context.Context, store files.FS, root, rel string, opt Options, out map[string]treeEntry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := root
	if rel != "" {
		dir = path.Join(root, rel)
	}
	st, err := store.Stat(ctx, dir, true)
	if err != nil {
		if rel == "" && (errors.Is(err, fs.ErrNotExist) || strings.Contains(err.Error(), "not found")) {
			return nil // destination root does not exist yet
		}
		return err
	}
	if st.Kind != files.KindDir {
		return fmt.Errorf("%w: %s is not a directory", files.ErrValidation, dir)
	}
	children, err := store.ReadDir(ctx, dir)
	if err != nil {
		return err
	}
	for _, c := range children {
		name := c.Name
		if name == "" {
			name = path.Base(c.Path)
		}
		childRel := name
		if rel != "" {
			childRel = rel + "/" + name
		}
		switch c.Kind {
		case files.KindDir:
			if !included(childRel, opt) {
				continue
			}
			out[childRel] = treeEntry{dir: true, entry: c}
			if opt.Recursive {
				if err := walk(ctx, store, root, childRel, opt, out); err != nil {
					return err
				}
			}
		case files.KindSymlink:
			switch opt.Symlinks {
			case "reject":
				return fmt.Errorf("%w: symlink %s is not allowed by policy", files.ErrValidation, childRel)
			case "skip":
				continue
			case "follow":
				followed, serr := store.Stat(ctx, path.Join(dir, name), true)
				if serr != nil {
					return serr
				}
				if followed.Kind == files.KindDir {
					// Do not follow directory links to avoid cycles.
					continue
				}
				out[childRel] = treeEntry{entry: followed}
			}
		case files.KindFile:
			out[childRel] = treeEntry{entry: c}
		}
	}
	return nil
}

// Apply computes the changes and executes them. With DryRun nothing is
// written and the summary only lists the changes.
func Apply(ctx context.Context, srcFS files.FS, srcRoot string, dstFS files.FS, dstRoot string, opt Options) (Summary, error) {
	changes, err := Compare(ctx, srcFS, srcRoot, dstFS, dstRoot, opt)
	if err != nil {
		return Summary{}, err
	}
	return applyChanges(ctx, srcFS, srcRoot, dstFS, dstRoot, changes, opt)
}

// Plan is a previewed synchronisation that may be approved before execution.
type Plan struct {
	Changes []Change
	Options Options
}

// Preview builds a plan without writing anything.
func Preview(ctx context.Context, srcFS files.FS, srcRoot string, dstFS files.FS, dstRoot string, opt Options) (Plan, error) {
	opt.DryRun = true
	changes, err := Compare(ctx, srcFS, srcRoot, dstFS, dstRoot, opt)
	if err != nil {
		return Plan{}, err
	}
	return Plan{Changes: changes, Options: opt}, nil
}

// Execute re-validates the plan against the current trees before applying
// it. If the trees changed since Preview, ErrStalePlan is returned and the
// caller must produce and approve a new plan (Q97).
func Execute(ctx context.Context, plan Plan, srcFS files.FS, srcRoot string, dstFS files.FS, dstRoot string) (Summary, error) {
	current, err := Compare(ctx, srcFS, srcRoot, dstFS, dstRoot, plan.Options)
	if err != nil {
		return Summary{}, err
	}
	if !sameChanges(plan.Changes, current) {
		return Summary{}, ErrStalePlan
	}
	opt := plan.Options
	opt.DryRun = false
	return applyChanges(ctx, srcFS, srcRoot, dstFS, dstRoot, current, opt)
}

func sameChanges(a, b []Change) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func applyChanges(ctx context.Context, srcFS files.FS, srcRoot string, dstFS files.FS, dstRoot string, changes []Change, opt Options) (Summary, error) {
	sum := Summary{Changes: changes, DryRun: opt.DryRun}
	if opt.DryRun {
		return sum, nil
	}
	// 1. Create directories first (shallowest first).
	for _, ch := range changes {
		if ch.Kind != KindMkdir {
			continue
		}
		if err := dstFS.Mkdir(ctx, path.Join(dstRoot, ch.Path), true, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return sum, err
		}
		sum.Mkdirs++
	}
	// 2. Copy adds and updates.
	for _, ch := range changes {
		if ch.Kind != KindAdd && ch.Kind != KindUpdate {
			continue
		}
		srcPath := path.Join(srcRoot, ch.Path)
		dstPath := path.Join(dstRoot, ch.Path)
		copt := transfer.Options{
			MaxBytes:     opt.MaxBytes,
			Overwrite:    ch.Kind == KindUpdate,
			PreserveMode: opt.PreserveMode,
			PreserveTime: opt.PreserveTime,
		}
		res, err := transfer.Copy(ctx, srcFS, srcPath, dstFS, dstPath, copt)
		if err != nil {
			return sum, fmt.Errorf("sync %s: %w", ch.Path, err)
		}
		sum.Copied++
		sum.Bytes += res.Bytes
	}
	// 3. Deletes (deepest first) only in mirror mode.
	if opt.Delete {
		deletes := make([]Change, 0)
		for _, ch := range changes {
			if ch.Kind == KindDelete {
				deletes = append(deletes, ch)
			}
		}
		sort.Slice(deletes, func(i, j int) bool {
			di := strings.Count(deletes[i].Path, "/")
			dj := strings.Count(deletes[j].Path, "/")
			if di != dj {
				return di > dj
			}
			return deletes[i].Path > deletes[j].Path
		})
		for _, ch := range deletes {
			target := path.Join(dstRoot, ch.Path)
			recursive := ch.Reason == "directory"
			if err := dstFS.Remove(ctx, target, recursive); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return sum, fmt.Errorf("delete %s: %w", ch.Path, err)
			}
			sum.Deleted++
		}
	}
	return sum, nil
}
