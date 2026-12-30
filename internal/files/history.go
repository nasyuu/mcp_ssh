package files

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"mssh/internal/errcode"
)

// HistoryVersion describes one saved version of a file (Q83).
type HistoryVersion struct {
	ID      string    `json:"id"`
	Path    string    `json:"path"`
	SHA256  string    `json:"sha256"`
	Size    int64     `json:"size"`
	Mode    string    `json:"mode"`
	SavedAt time.Time `json:"saved_at"`
	Label   string    `json:"label,omitempty"`
}

// History stores versioned backups of edited files. Backups are protected:
// the directory is 0700 and every file is 0600, so sensitive content is not
// exposed to other local users (Q83).
type History struct {
	dir  string
	keep int
	now  func() time.Time
}

// NewHistory creates a history store rooted at dir. keep <= 0 keeps all
// versions; otherwise only the newest keep versions per path are retained.
func NewHistory(dir string, keep int) *History {
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "mssh-history")
	}
	return &History{dir: dir, keep: keep, now: time.Now}
}

// Dir returns the history directory.
func (h *History) Dir() string { return h.dir }

// Scope returns a view of this history store isolated under a deterministic
// subdirectory for scope (for example host and user identity), so identical
// absolute paths on different hosts never collide (Q83).
func (h *History) Scope(scope string) *History {
	if scope == "" {
		return h
	}
	sum := sha256.Sum256([]byte(scope))
	return &History{
		dir:  filepath.Join(h.dir, "s-"+hex.EncodeToString(sum[:8])),
		keep: h.keep,
		now:  h.now,
	}
}

func (h *History) pathDir(p string) string {
	sum := sha256.Sum256([]byte(p))
	return filepath.Join(h.dir, hex.EncodeToString(sum[:8]))
}

// Save stores content as a new version of p.
func (h *History) Save(p string, content []byte, mode os.FileMode, label string) (HistoryVersion, error) {
	dir := h.pathDir(p)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return HistoryVersion{}, err
	}
	_ = os.Chmod(dir, 0o700)
	var rb [4]byte
	_, _ = rand.Read(rb[:])
	now := h.now().UTC()
	v := HistoryVersion{
		ID:      now.Format("20060102T150405.000000000Z") + "-" + hex.EncodeToString(rb[:]),
		Path:    p,
		SHA256:  sha256Hex(content),
		Size:    int64(len(content)),
		Mode:    "0" + strings.TrimPrefix(itoa(int(mode.Perm())), ""),
		SavedAt: now,
		Label:   label,
	}
	v.Mode = formatOct(mode.Perm())
	meta, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return HistoryVersion{}, err
	}
	if err := os.WriteFile(filepath.Join(dir, v.ID+".json"), meta, 0o600); err != nil {
		return HistoryVersion{}, err
	}
	dataPath := filepath.Join(dir, v.ID+".data")
	if err := os.WriteFile(dataPath, content, 0o600); err != nil {
		return HistoryVersion{}, err
	}
	_ = os.Chmod(dataPath, 0o600)
	if h.keep > 0 {
		versions, _ := h.List(p)
		if len(versions) > h.keep {
			// versions is sorted newest-first (ID descending), so prune the tail.
			for _, old := range versions[h.keep:] {
				_ = os.Remove(filepath.Join(dir, old.ID+".json"))
				_ = os.Remove(filepath.Join(dir, old.ID+".data"))
			}
		}
	}
	return v, nil
}

func formatOct(m os.FileMode) string {
	const digits = "01234567"
	b := []byte{'0', '0', '0', '0'}
	for i := 3; i >= 0; i-- {
		b[i] = digits[(m>>uint(3*(3-i)))&7]
	}
	// b holds the four octal digits of the 12-bit permission number.
	return string(b)
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var buf [20]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}

// List returns versions of p newest first.
func (h *History) List(p string) ([]HistoryVersion, error) {
	dir := h.pathDir(p)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []HistoryVersion
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var v HistoryVersion
		if err := json.Unmarshal(raw, &v); err != nil {
			continue
		}
		if v.Path == p {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}

// Get returns the content of a stored version.
func (h *History) Get(p, id string) (HistoryVersion, []byte, error) {
	if strings.ContainsAny(id, "/\\") || id == "" {
		return HistoryVersion{}, nil, errcode.New(errcode.CodeInvalidArgument, "invalid history version id")
	}
	dir := h.pathDir(p)
	raw, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return HistoryVersion{}, nil, errcode.New(errcode.CodeNotFound, "history version not found")
		}
		return HistoryVersion{}, nil, err
	}
	var v HistoryVersion
	if err := json.Unmarshal(raw, &v); err != nil {
		return HistoryVersion{}, nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, id+".data"))
	if err != nil {
		return HistoryVersion{}, nil, err
	}
	return v, data, nil
}

// Restore reverts p to a stored version through EditFile, which validates,
// checks for concurrent changes, backs up the current content and replaces
// atomically (Q83).
func (h *History) Restore(ctx context.Context, fsys FS, p, id string, validate func([]byte) error) (EditResult, error) {
	_, content, err := h.Get(p, id)
	if err != nil {
		return EditResult{}, err
	}
	cur, exists, cerr := readCurrent(ctx, fsys, p, HardMaxPreviewBytes)
	if cerr != nil {
		return EditResult{}, cerr
	}
	req := EditRequest{
		Overwrite:      true,
		Content:        content,
		Validate:       validate,
		Backup:         exists,
		History:        h,
		HistoryLabel:   "pre-restore of " + id,
		IncludeChanges: true,
	}
	if exists {
		req.ExpectedSHA256 = sha256Hex(cur)
	}
	return EditFile(ctx, fsys, p, req)
}
