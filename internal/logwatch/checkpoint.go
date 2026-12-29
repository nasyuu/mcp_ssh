package logwatch

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Checkpoint returns a deep copy of the current positions.
func (w *Watcher) Checkpoint() Checkpoint {
	w.mu.Lock()
	defer w.mu.Unlock()
	cp := Checkpoint{Watch: w.watchName, SavedAt: w.nowTime(), Positions: map[string]Position{}}
	for k, p := range w.positions {
		cp.Positions[k] = *p
	}
	return cp
}

// Restore replaces the watcher positions from cp. Sources missing from cp
// start from the beginning.
func (w *Watcher) Restore(cp Checkpoint) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.positions = map[string]*Position{}
	clear(w.seen)
	w.seenFIFO = nil
	w.seenNext = 0
	for k, p := range cp.Positions {
		pc := p
		w.positions[k] = &pc
	}
}

// SaveCheckpoint writes cp to path atomically with 0600 permissions.
func (w *Watcher) SaveCheckpoint(path string) error {
	return WriteCheckpoint(path, w.Checkpoint())
}

// LoadCheckpoint reads a checkpoint from path and restores it.
func (w *Watcher) LoadCheckpoint(path string) error {
	cp, err := ReadCheckpoint(path)
	if err != nil {
		return err
	}
	w.Restore(cp)
	return nil
}

// WriteCheckpoint writes cp to path atomically (0600).
func WriteCheckpoint(path string, cp Checkpoint) error {
	if cp.SavedAt.IsZero() {
		cp.SavedAt = time.Now()
	}
	if cp.Positions == nil {
		cp.Positions = map[string]Position{}
	}
	b, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return fmt.Errorf("logwatch: encode checkpoint: %w", err)
	}
	b = append(b, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("logwatch: checkpoint dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".ckpt-*.tmp")
	if err != nil {
		return fmt.Errorf("logwatch: checkpoint temp: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("logwatch: checkpoint rename: %w", err)
	}
	return nil
}

// ReadCheckpoint reads and validates a checkpoint file.
func ReadCheckpoint(path string) (Checkpoint, error) {
	var cp Checkpoint
	b, err := os.ReadFile(path)
	if err != nil {
		return cp, err
	}
	if err := json.Unmarshal(b, &cp); err != nil {
		return cp, fmt.Errorf("logwatch: decode checkpoint: %w", err)
	}
	if cp.Positions == nil {
		cp.Positions = map[string]Position{}
	}
	for k, p := range cp.Positions {
		if p.Offset < 0 || p.Lines < 0 {
			return cp, fmt.Errorf("logwatch: checkpoint %s has negative position", k)
		}
	}
	return cp, nil
}

// ValidCheckpointName reports whether name is a safe checkpoint identifier.
func ValidCheckpointName(name string) bool {
	if name == "" || len(name) > 64 || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// TempCheckpointName returns a unique temporary checkpoint name (Q66).
func TempCheckpointName() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "tmp-" + time.Now().UTC().Format("20060102T150405") + "-" + hex.EncodeToString(b[:])
}

// ErrInvalidCheckpointName is returned for unsafe checkpoint names.
var ErrInvalidCheckpointName = errors.New("logwatch: invalid checkpoint name")

// CheckpointStore persists named and temporary checkpoints as files under Dir.
type CheckpointStore struct {
	Dir string
}

func (s CheckpointStore) path(name string) (string, error) {
	if !ValidCheckpointName(name) {
		return "", ErrInvalidCheckpointName
	}
	return filepath.Join(s.Dir, name+".json"), nil
}

// Save stores cp under name.
func (s CheckpointStore) Save(name string, cp Checkpoint) error {
	p, err := s.path(name)
	if err != nil {
		return err
	}
	return WriteCheckpoint(p, cp)
}

// Load reads the checkpoint named name.
func (s CheckpointStore) Load(name string) (Checkpoint, error) {
	p, err := s.path(name)
	if err != nil {
		return Checkpoint{}, err
	}
	return ReadCheckpoint(p)
}

// Delete removes a saved checkpoint.
func (s CheckpointStore) Delete(name string) error {
	p, err := s.path(name)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// List returns sorted checkpoint names stored under Dir.
func (s CheckpointStore) List() ([]string, error) {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		names = append(names, strings.TrimSuffix(e.Name(), ".json"))
	}
	sort.Strings(names)
	return names, nil
}
