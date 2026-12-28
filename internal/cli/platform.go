package cli

import (
	"errors"
	"os"
)

// Thin wrappers over the OS so tests can swap them if needed.

func environ() []string { return os.Environ() }

func readFile(path string) ([]byte, error) { return os.ReadFile(path) }

func mkdirAll(path string, perm os.FileMode) error { return os.MkdirAll(path, perm) }

func writeFile(path string, data []byte, perm os.FileMode) error {
	return os.WriteFile(path, data, perm)
}

func errorsAs(err error, target any) bool { return errors.As(err, target) }
