package share

import (
	"strings"
	"testing"

	"mssh/internal/config"
)

func TestCovMid2ShareExportValidation(t *testing.T) {
	if _, err := Export(nil, ExportOptions{}); err == nil || !strings.Contains(err.Error(), "configuration is required") {
		t.Fatalf("nil config error = %v", err)
	}
	// An empty kind defaults to dir, then the missing output path is rejected.
	if _, err := Export(&config.Config{}, ExportOptions{}); err == nil || !strings.Contains(err.Error(), "output path is required") {
		t.Fatalf("missing output error = %v", err)
	}
	if _, err := Export(&config.Config{}, ExportOptions{Kind: "bogus", Out: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "unsupported bundle kind") {
		t.Fatalf("bogus kind error = %v", err)
	}
}
