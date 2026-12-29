package files

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"mssh/internal/errcode"
)

// EditOperation is one text or structured modification applied to a file
// (Q80, Q81). Operations run in order against the evolving content.
type EditOperation struct {
	// Type is replace, regex, insert, append, delete_lines, patch or overwrite.
	Type string `json:"type"`
	// Find/Replace for replace and regex; regex is the regular expression.
	Find    string `json:"find,omitempty"`
	Replace string `json:"replace,omitempty"`
	Regex   string `json:"regex,omitempty"`
	// All replaces every match; otherwise a single match is required.
	All bool `json:"all,omitempty"`
	// ExpectedMatches, when > 0, requires exactly that number of matches and
	// stops the edit otherwise (Q80).
	ExpectedMatches int `json:"expected_matches,omitempty"`
	// Line selects a 1-based line for insert/delete_lines.
	Line int `json:"line,omitempty"`
	// Count is the number of lines removed by delete_lines.
	Count int `json:"count,omitempty"`
	// Text is inserted or appended content.
	Text string `json:"text,omitempty"`
	// Patch is a unified diff applied against the current content.
	Patch string `json:"patch,omitempty"`
	// Content replaces the whole file for overwrite.
	Content string `json:"content,omitempty"`
}

// StructuredChange is one semantic change between two structured documents.
type StructuredChange struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"` // added, removed, changed
	Before any    `json:"before,omitempty"`
	After  any    `json:"after,omitempty"`
}

// EditRequest describes an atomic file edit (Q80–Q84).
type EditRequest struct {
	// ExpectedSHA256, when set, requires the current content to match.
	ExpectedSHA256 string          `json:"expected_sha256,omitempty"`
	Operations     []EditOperation `json:"operations,omitempty"`
	// Overwrite writes Content as the whole file (when Operations is empty).
	Overwrite bool   `json:"overwrite,omitempty"`
	Content   []byte `json:"-"`
	// Mode overrides the file mode for newly created files.
	Mode int `json:"mode,omitempty"`
	// Validate is an optional business-rule validator run before writing (Q84).
	Validate func([]byte) error `json:"-"`
	// Backup saves the previous content to History before replacing.
	Backup       bool     `json:"backup,omitempty"`
	History      *History `json:"-"`
	HistoryLabel string   `json:"history_label,omitempty"`
	// Redact masks sensitive values in the returned diff (Q93).
	Redact func(string) string `json:"-"`
	// MaxBytes bounds the file size read into memory.
	MaxBytes int64 `json:"-"`
	// IncludeChanges asks for a structured diff when the format is structured.
	IncludeChanges bool `json:"include_changes,omitempty"`
}

// EditResult reports what an edit did.
type EditResult struct {
	Path         string             `json:"path"`
	BeforeSHA256 string             `json:"before_sha256,omitempty"`
	AfterSHA256  string             `json:"after_sha256"`
	Bytes        int64              `json:"bytes"`
	BackupID     string             `json:"backup_id,omitempty"`
	Diff         string             `json:"diff"`
	Changes      []StructuredChange `json:"changes,omitempty"`
	Format       string             `json:"format,omitempty"`
	Created      bool               `json:"created,omitempty"`
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func validationErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrValidation, fmt.Sprintf(format, args...))
}

func detectNewlineStyle(text string) string {
	switch {
	case strings.Contains(text, "\r\n"):
		return "\r\n"
	case strings.Contains(text, "\r"):
		return "\r"
	default:
		return "\n"
	}
}

// ApplyEdits applies operations in order to content (Q80). Unexpected match
// counts abort the whole edit with ErrValidation so nothing is written.
func ApplyEdits(content []byte, ops []EditOperation) ([]byte, error) {
	if len(ops) == 0 {
		return content, nil
	}
	text := string(content)
	nl := detectNewlineStyle(text)
	work := strings.ReplaceAll(text, "\r\n", "\n")
	work = strings.ReplaceAll(work, "\r", "\n")

	for i, op := range ops {
		typ := strings.ToLower(strings.TrimSpace(op.Type))
		switch typ {
		case "replace":
			if op.Find == "" {
				return nil, validationErr("operation %d: replace requires find", i+1)
			}
			find := normalizeNL(op.Find)
			rep := normalizeNL(op.Replace)
			count := strings.Count(work, find)
			if err := checkMatchCount(i+1, "replace", count, op); err != nil {
				return nil, err
			}
			if op.All {
				work = strings.ReplaceAll(work, find, rep)
			} else if count == 1 || op.ExpectedMatches == 1 {
				work = strings.Replace(work, find, rep, 1)
			} else {
				work = strings.Replace(work, find, rep, 1)
			}
		case "regex":
			expr := op.Regex
			if expr == "" {
				expr = op.Find
			}
			if expr == "" {
				return nil, validationErr("operation %d: regex requires a pattern", i+1)
			}
			re, err := regexp.Compile(expr)
			if err != nil {
				return nil, validationErr("operation %d: invalid regex: %v", i+1, err)
			}
			loc := re.FindAllStringSubmatchIndex(work, -1)
			if err := checkMatchCount(i+1, "regex", len(loc), op); err != nil {
				return nil, err
			}
			if len(loc) == 0 {
				return nil, validationErr("operation %d: pattern matched nothing; stop before write", i+1)
			}
			rep := normalizeNL(op.Replace)
			if op.All {
				work = re.ReplaceAllString(work, rep)
			} else {
				first := loc[0]
				expanded := re.ExpandString(nil, rep, work, first)
				work = work[:first[0]] + string(expanded) + work[first[1]:]
			}
		case "insert":
			lines := splitLines(work)
			line := op.Line
			if line < 0 {
				return nil, validationErr("operation %d: line must be >= 0", i+1)
			}
			if line > len(lines)+1 {
				return nil, validationErr("operation %d: line %d is beyond the file (%d lines)", i+1, line, len(lines))
			}
			if line == 0 {
				line = len(lines) + 1
			}
			ins := splitLines(normalizeNL(op.Text))
			out := make([]string, 0, len(lines)+len(ins))
			out = append(out, lines[:line-1]...)
			out = append(out, ins...)
			out = append(out, lines[line-1:]...)
			work = strings.Join(out, "\n")
			if work != "" {
				work += "\n"
			}
		case "append":
			if work != "" && !strings.HasSuffix(work, "\n") {
				work += "\n"
			}
			work += normalizeNL(op.Text)
		case "delete_lines":
			lines := splitLines(work)
			start := op.Line
			if start < 1 || start > len(lines) {
				return nil, validationErr("operation %d: start line %d is outside the file", i+1, start)
			}
			count := op.Count
			if count <= 0 {
				count = 1
			}
			end := start + count
			if end > len(lines)+1 {
				return nil, validationErr("operation %d: range %d..%d is outside the file", i+1, start, start+count-1)
			}
			out := append(append([]string{}, lines[:start-1]...), lines[end-1:]...)
			work = strings.Join(out, "\n")
			if work != "" {
				work += "\n"
			}
		case "patch":
			if op.Patch == "" {
				return nil, validationErr("operation %d: patch is empty", i+1)
			}
			next, err := applyUnifiedPatch(work, normalizeNL(op.Patch))
			if err != nil {
				return nil, validationErr("operation %d: %v", i+1, err)
			}
			work = next
		case "overwrite":
			work = normalizeNL(op.Content)
		default:
			return nil, validationErr("operation %d: unknown operation type %q", i+1, op.Type)
		}
	}
	if nl != "\n" {
		work = strings.ReplaceAll(work, "\n", nl)
	}
	return []byte(work), nil
}

func normalizeNL(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func checkMatchCount(opIndex int, kind string, count int, op EditOperation) error {
	if op.ExpectedMatches > 0 {
		if count != op.ExpectedMatches {
			return validationErr("operation %d (%s): expected %d match(es), found %d; stop before write", opIndex, kind, op.ExpectedMatches, count)
		}
		return nil
	}
	if op.All {
		if count == 0 {
			return validationErr("operation %d (%s): pattern matched nothing; stop before write", opIndex, kind)
		}
		return nil
	}
	if count == 0 {
		return validationErr("operation %d (%s): pattern matched nothing; stop before write", opIndex, kind)
	}
	if count > 1 {
		return validationErr("operation %d (%s): pattern matched %d times; pass all=true or expected_matches", opIndex, kind, count)
	}
	return nil
}

// applyUnifiedPatch applies a simple unified diff to text (normalised to LF).
func applyUnifiedPatch(text string, patch string) (string, error) {
	lines := splitLines(text)
	// Preserve a trailing newline if present.
	trailing := strings.HasSuffix(text, "\n")
	patched := make([]string, 0, len(lines))
	pos := 0
	pLines := strings.Split(patch, "\n")
	i := 0
	for i < len(pLines) {
		h := pLines[i]
		if !strings.HasPrefix(h, "@@") {
			i++
			continue
		}
		// @@ -old,count +new,count @@
		fields := strings.Fields(h)
		if len(fields) < 3 {
			return "", fmt.Errorf("malformed hunk header %q", h)
		}
		oldSpec := strings.TrimPrefix(fields[1], "-")
		oldParts := strings.Split(oldSpec, ",")
		oldStart, err := strconv.Atoi(oldParts[0])
		if err != nil {
			return "", fmt.Errorf("malformed hunk header %q", h)
		}
		oldCount := 1
		if len(oldParts) == 2 {
			oldCount, _ = strconv.Atoi(oldParts[1])
		}
		i++
		var hunk []string
		for i < len(pLines) && !strings.HasPrefix(pLines[i], "@@") {
			hunk = append(hunk, pLines[i])
			i++
		}
		if oldCount == 0 {
			oldStart++ // pure insertion after line oldStart
		}
		target := oldStart - 1
		if target < pos || target > len(lines) {
			return "", fmt.Errorf("hunk at line %d is out of range", oldStart)
		}
		// Copy unchanged lines before the hunk.
		patched = append(patched, lines[pos:target]...)
		pos = target
		for _, hl := range hunk {
			if hl == "" {
				continue
			}
			switch hl[0] {
			case ' ':
				if pos >= len(lines) || lines[pos] != hl[1:] {
					return "", fmt.Errorf("hunk context mismatch at line %d", pos+1)
				}
				patched = append(patched, lines[pos])
				pos++
			case '-':
				if pos >= len(lines) || lines[pos] != hl[1:] {
					return "", fmt.Errorf("hunk removal mismatch at line %d", pos+1)
				}
				pos++
			case '+':
				patched = append(patched, hl[1:])
			case '\\':
				// "\ No newline at end of file": ignore.
			default:
				return "", fmt.Errorf("malformed hunk line %q", hl)
			}
		}
	}
	patched = append(patched, lines[pos:]...)
	out := strings.Join(patched, "\n")
	if trailing && out != "" {
		out += "\n"
	}
	return out, nil
}

// EditFile performs a conflict-checked, validated, backed-up atomic edit
// (Q80–Q84, Q93, Q96).
func EditFile(ctx context.Context, fsys FS, p string, req EditRequest) (EditResult, error) {
	res := EditResult{Path: p, Format: DetectFormat(p)}
	maxRead := req.MaxBytes
	if maxRead <= 0 {
		maxRead = HardMaxPreviewBytes
	}
	original, exists, err := readCurrent(ctx, fsys, p, maxRead)
	if err != nil {
		return res, err
	}
	if exists {
		res.BeforeSHA256 = sha256Hex(original)
		if req.ExpectedSHA256 != "" && !strings.EqualFold(req.ExpectedSHA256, res.BeforeSHA256) {
			return res, ErrConflict
		}
	} else if req.ExpectedSHA256 != "" {
		return res, ErrConflict
	}
	mode := os.FileMode(req.Mode)
	if exists {
		st, serr := fsys.Stat(ctx, p, true)
		if serr == nil && mode == 0 {
			mode = st.ModeBits
		}
	}
	if mode == 0 {
		mode = 0o644
	}

	var updated []byte
	if req.Overwrite || (len(req.Operations) == 0 && len(req.Content) > 0) {
		updated = req.Content
		if len(req.Operations) > 0 {
			updated, err = ApplyEdits(updated, req.Operations)
			if err != nil {
				return res, err
			}
		}
	} else if len(req.Operations) > 0 {
		updated, err = ApplyEdits(original, req.Operations)
		if err != nil {
			return res, err
		}
	} else if !exists {
		updated = req.Content
	} else {
		return res, validationErr("no edit operations supplied")
	}

	if err := ValidateSyntax(p, updated); err != nil {
		return res, err
	}
	if req.Validate != nil {
		if err := req.Validate(updated); err != nil {
			return res, validationErr("business validation failed: %v", err)
		}
	}

	// Diff and structured change preview are computed before writing.
	res.Diff = DiffText(string(original), string(updated), 3)
	if req.IncludeChanges || DetectFormat(p) != "" {
		res.Changes = StructuredChanges(original, updated, p)
	}
	if req.Redact != nil {
		res.Diff = req.Redact(res.Diff)
		for i := range res.Changes {
			if secretKey(res.Changes[i].Path) {
				if res.Changes[i].Before != nil {
					res.Changes[i].Before = "[redacted]"
				}
				if res.Changes[i].After != nil {
					res.Changes[i].After = "[redacted]"
				}
			}
		}
	}

	// Backup the original before replacing (Q82/Q83).
	if req.Backup && req.History != nil && exists {
		v, herr := req.History.Save(p, original, mode, req.HistoryLabel)
		if herr != nil {
			return res, fmt.Errorf("backup failed: %w", herr)
		}
		res.BackupID = v.ID
	}

	// Write to a temporary sibling, validate, then atomically replace.
	tmp := pathDir(p) + "/.mssh-tmp-" + randomToken()
	if _, err := fsys.Write(ctx, tmp, strings.NewReader(string(updated)), WriteOptions{Mode: mode, Sync: true}); err != nil {
		_ = fsys.Remove(ctx, tmp, false)
		return res, err
	}
	defer func() { _ = fsys.Remove(ctx, tmp, false) }()
	if exists {
		_ = fsys.Chmod(ctx, tmp, mode)
	}
	// Re-check for concurrent modification right before the rename.
	if exists {
		cur, _, cerr := readCurrent(ctx, fsys, p, maxRead)
		if cerr != nil {
			return res, cerr
		}
		if sha256Hex(cur) != res.BeforeSHA256 {
			return res, ErrConflict
		}
	}
	if err := fsys.Rename(ctx, tmp, p); err != nil {
		return res, err
	}
	res.AfterSHA256 = sha256Hex(updated)
	res.Bytes = int64(len(updated))
	res.Created = !exists
	return res, nil
}

func pathDir(p string) string {
	i := strings.LastIndex(p, "/")
	if i <= 0 {
		return "/"
	}
	return p[:i]
}

func randomToken() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// readCurrent reads the content of p; exists=false when p does not exist.
func readCurrent(ctx context.Context, fsys FS, p string, max int64) ([]byte, bool, error) {
	st, err := fsys.Stat(ctx, p, true)
	if err != nil {
		if isNotFound(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if st.Kind != KindFile {
		return nil, false, ErrNotRegular
	}
	data, err := ReadFile(ctx, fsys, p, max)
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	var ce *errcode.Error
	if errors.As(err, &ce) {
		return ce.Code == errcode.CodeNotFound
	}
	return os.IsNotExist(err)
}

// ParseChangesSerialized is a helper for tests to render changes as JSON.
func ParseChangesSerialized(changes []StructuredChange) string {
	b, _ := json.Marshal(changes)
	return string(b)
}
