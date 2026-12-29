package doctor_test

import (
	"context"
	"errors"
	"os"
	"testing"

	"mssh/internal/doctor"
	"mssh/internal/wire"
)

func TestCovMid2DoctorConfigErrorAndCredentialFailure(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := baseConfig()
	backend := &stubBackend{
		status: &wire.DaemonStatus{
			PID:         42,
			Version:     "1.0",
			DataDir:     dir,
			ConfigError: "reload failed: bad host",
		},
		credErr: errors.New("vault database corrupt"),
	}
	report := doctor.Run(context.Background(), doctor.Options{Backend: backend, Config: &cfg})
	configCheck := checkByID(t, report, "config")
	if configCheck.Status != doctor.StatusWarn || configCheck.Detail == "" {
		t.Fatalf("config check = %+v", configCheck)
	}
	credCheck := checkByID(t, report, "credentials")
	if credCheck.Status != doctor.StatusFail {
		t.Fatalf("credentials check = %+v", credCheck)
	}
}
