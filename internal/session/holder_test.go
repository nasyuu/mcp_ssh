package session

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCheckTMUXModes(t *testing.T) {
	empty := t.TempDir()
	for _, mode := range []string{"", "off", "auto"} {
		if err := CheckTMUX(mode, empty); err != nil {
			t.Fatalf("mode %q without tmux: %v", mode, err)
		}
	}
	if err := CheckTMUX("required", empty); !errors.Is(err, ErrTMUXRequired) {
		t.Fatalf("required without tmux: %v", err)
	}
	withTMUX := t.TempDir()
	if err := os.WriteFile(filepath.Join(withTMUX, "tmux"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := CheckTMUX("required", withTMUX); err != nil {
		t.Fatalf("required with tmux: %v", err)
	}
	if err := CheckTMUX("sometimes", empty); err == nil {
		t.Fatal("unknown mode accepted")
	}
}
