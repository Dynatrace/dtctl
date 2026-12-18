package cmd

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/config"
)

// `--token -` and `--client-secret -` read the secret from stdin, so it never
// reaches the process list or shell history (threat model I2).
func TestSecretFlagValue_ReadsStdin(t *testing.T) {
	var errOut bytes.Buffer
	ctx := withInvocation(context.Background(), &invocation{
		stdin:  strings.NewReader("dt0c01.SECRET\n"),
		stderr: &errOut,
	})
	got, err := secretFlagValue(ctx, "token", "-")
	if err != nil {
		t.Fatal(err)
	}
	if got != "dt0c01.SECRET" {
		t.Errorf("secret = %q, want the trimmed stdin", got)
	}
	if errOut.Len() != 0 {
		t.Errorf("stdin secret warned: %q", errOut.String())
	}

	ctx = withInvocation(context.Background(), &invocation{stdin: strings.NewReader("  \n")})
	if _, err := secretFlagValue(ctx, "token", "-"); err == nil {
		t.Error("empty stdin must be an error, not an empty secret")
	}
}

// A literal secret still works, with a warning; a ${VAR} reference is quiet.
func TestSecretFlagValue_WarnsOnLiteral(t *testing.T) {
	var errOut bytes.Buffer
	ctx := withInvocation(context.Background(), &invocation{stderr: &errOut})
	got, err := secretFlagValue(ctx, "client-secret", "s3cr3t")
	if err != nil || got != "s3cr3t" {
		t.Fatalf("got (%q, %v), want the literal back", got, err)
	}
	if !strings.Contains(errOut.String(), "--client-secret -") {
		t.Errorf("warning = %q, want it to name --client-secret -", errOut.String())
	}

	errOut.Reset()
	if _, err := secretFlagValue(ctx, "token", "${DT_API_TOKEN}"); err != nil {
		t.Fatal(err)
	}
	if errOut.Len() != 0 {
		t.Errorf("env reference warned: %q", errOut.String())
	}
}

// Without a keyring, set-credentials refuses to write a literal token into a
// discovered .dtctl.yaml, where it would sit in plaintext in the working tree
// (threat model I11). --global, a ${VAR} reference and an explicit config are
// still accepted.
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
	// A concurrent invocation carries its own root flags, so a --config left
	// in the process-level flags by another test does not leak in.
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
