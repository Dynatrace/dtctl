package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/config"
)

func TestRefusePlaintextTokenInLocalConfig(t *testing.T) {
	dir, err := filepath.Abs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".dtctl.yaml"), []byte("apiVersion: v1\nkind: Config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	t.Setenv(config.EnvConfig, "")
	t.Setenv("DTCTL_DISABLE_KEYRING", "1")
	if config.IsKeyringAvailable() {
		t.Skip("keyring still reports available")
	}
	// Own root flags, so another test's --config does not leak in.
	ctx := withInvocation(context.Background(), &invocation{concurrent: true})

	err = refusePlaintextTokenInLocalConfig(ctx, false, "dt0c01.SECRET")
	var inv *invalidInputError
	if !errors.As(err, &inv) || !strings.Contains(err.Error(), "--global") {
		t.Fatalf("err = %v, want a refusal naming --global", err)
	}
	if err := refusePlaintextTokenInLocalConfig(ctx, true, "dt0c01.SECRET"); err != nil {
		t.Errorf("--global refused: %v", err)
	}
	if err := refusePlaintextTokenInLocalConfig(ctx, false, "${DT_API_TOKEN}"); err != nil {
		t.Errorf("env reference refused: %v", err)
	}
	t.Setenv(config.EnvConfig, filepath.Join(dir, ".dtctl.yaml"))
	if err := refusePlaintextTokenInLocalConfig(ctx, false, "dt0c01.SECRET"); err != nil {
		t.Errorf("explicit DTCTL_CONFIG refused: %v", err)
	}
}
