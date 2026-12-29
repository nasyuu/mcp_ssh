package files

import (
	"context"
	"path"
	"regexp"
	"strings"
)

// SearchOptions controls a bounded content search (Q78).
type SearchOptions struct {
	// Pattern is a plain text (or regex when Regex is set) to find.
	Pattern string `json:"pattern"`
	Regex   bool   `json:"regex,omitempty"`
	// IgnoreCase matches case-insensitively.
	IgnoreCase bool `json:"ignore_case,omitempty"`
	// MaxDepth limits directory recursion (0 = direct children only).
	MaxDepth int `json:"max_depth,omitempty"`
	// MaxResults caps the returned matches (default 100, max 1000).
	MaxResults int `json:"max_results,omitempty"`
	// Offset skips the first N matches for pagination.
	Offset int `json:"offset,omitempty"`
	// MaxFileBytes caps the size of a file that is searched (default 1MiB).
	MaxFileBytes int64 `json:"max_file_bytes,omitempty"`
	// Include and Exclude are glob patterns on the base name.
	Include []string `json:"include,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
	// IncludeHidden searches dot files and dot directories.
	IncludeHidden bool `json:"include_hidden,omitempty"`
}

// SearchMatch is one matching line.
type SearchMatch struct {
	Path   string `json:"path"`
	Line   int    `json:"line"`
	Column int    `json:"column,omitempty"`
	Text   string `json:"text"`
}

// SearchResult is a page of matches.
type SearchResult struct {
	Matches      []SearchMatch `json:"matches"`
	Total        int           `json:"total,omitempty"`
	Truncated    bool          `json:"truncated,omitempty"`
	FilesScanned int           `json:"files_scanned,omitempty"`
	MaxDepth     int           `json:"max_depth"`
}

// Search walks p and returns matching lines, skipping symlinks, binary
// files, oversized files and applying depth/size/page limits.
func Search(ctx context.Context, fsys FS, p string, opt SearchOptions) (SearchResult, error) {
	if opt.Pattern == "" {
		return SearchResult{}, validationErr("pattern is required")
	}
	pattern := opt.Pattern
	if !opt.Regex {
		pattern = regexp.QuoteMeta(pattern)
	}
	if opt.IgnoreCase {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return SearchResult{}, validationErr("invalid pattern: %v", err)
	}
	maxResults := opt.MaxResults
	if maxResults <= 0 {
		maxResults = 100
	}
	if maxResults > 1000 {
		maxResults = 1000
	}
	maxDepth := opt.MaxDepth
	if maxDepth < 0 {
		maxDepth = 0
	}
	if maxDepth > 8 {
		maxDepth = 8
	}
	if opt.Offset < 0 {
		opt.Offset = 0
	}
	maxFile := opt.MaxFileBytes
	if maxFile <= 0 {
		maxFile = 1 << 20
	}
	if maxFile > HardMaxPreviewBytes {
		maxFile = HardMaxPreviewBytes
	}
	res := SearchResult{MaxDepth: maxDepth}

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
			if matchesGlob(e.Name, opt.Exclude) {
				continue
			}
			full := path.Join(dir, e.Name)
			switch e.Kind {
			case KindSymlink:
				continue // never follow symlinks during search (Q78)
			case KindDir:
				if depth < maxDepth {
					if err := walk(full, depth+1); err != nil {
						return err
					}
				}
			case KindFile:
				if len(opt.Include) > 0 && !matchesGlob(e.Name, opt.Include) {
					continue
				}
				res.FilesScanned++
				data, err := ReadFile(ctx, fsys, full, maxFile)
				if err != nil {
					continue
				}
				text, _, binary := decodeText(data)
				if binary {
					continue
				}
				lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
				for i, line := range lines {
					loc := re.FindStringIndex(line)
					if loc == nil {
						continue
					}
					seen++
					if seen <= opt.Offset {
						continue
					}
					if len(res.Matches) >= maxResults {
						res.Truncated = true
						continue
					}
					res.Matches = append(res.Matches, SearchMatch{Path: full, Line: i + 1, Column: loc[0] + 1, Text: line})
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

func matchesGlob(name string, globs []string) bool {
	for _, g := range globs {
		if ok, _ := path.Match(g, name); ok {
			return true
		}
	}
	return false
}
