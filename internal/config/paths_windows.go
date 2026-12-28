//go:build windows

package config

import (
	"os"
	"path/filepath"
)

func init() { defaultSystemConfig = filepath.Join(os.Getenv("ProgramData"), "mssh", "config.yaml") }

var defaultSystemConfig string
