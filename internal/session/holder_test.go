package session

import (
	"errors"
	"os/exec"
	"testing"
)

func TestCheckTMUXModes(t *testing.T) {
	orig := lookPath
	t.Cleanup(func() { lookPath = orig })
	lookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	for _, mode := range []string{"", "off", "auto"} {
		if err := CheckTMUX(mode); err != nil {
			t.Fatalf("mode %q without tmux: %v", mode, err)
		}
	}
	if err := CheckTMUX("required"); !errors.Is(err, ErrTMUXRequired) {
		t.Fatalf("required without tmux: %v", err)
	}
	lookPath = func(string) (string, error) { return "/usr/bin/tmux", nil }
	if err := CheckTMUX("required"); err != nil {
		t.Fatalf("required with tmux: %v", err)
	}
	if err := CheckTMUX("sometimes"); err == nil {
		t.Fatal("unknown mode accepted")
	}
}
