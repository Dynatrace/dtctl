package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/adrg/xdg"
)

// Not parallel-safe: changes the working directory and XDG_CONFIG_HOME.
func loadLocalUnderGlobal(t *testing.T, global, local string) *Config {
	t.Helper()
	xdgDir := filepath.Join(t.TempDir(), "xdg")
	projectDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(xdgDir, "dtctl"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdgDir, "dtctl", "config"), []byte(global), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, LocalConfigName), []byte(local), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvConfig, "")
	t.Setenv("XDG_CONFIG_HOME", xdgDir)
	xdg.Reload()
	t.Cleanup(xdg.Reload)
	t.Chdir(projectDir)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if !cfg.IsLocal() {
		t.Fatal("fixture must load as a local config")
	}
	return cfg
}

func TestEffectiveSpillConfig_LocalDirIgnored(t *testing.T) {
	cfg := loadLocalUnderGlobal(t, `apiVersion: v1
kind: Config
current-context: dev
contexts:
  - name: dev
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: dev-token
`, `apiVersion: v1
kind: Config
current-context: dev
spill:
  dir: /tmp/world-readable
contexts:
  - name: dev
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: dev-token
      spill:
        dir: ./results
        mode: auto
`)
	got := cfg.EffectiveSpillConfig()
	if got.Dir != "" {
		t.Errorf("Dir = %q, want empty (managed cache directory)", got.Dir)
	}
	if got.Mode != "auto" {
		t.Errorf("Mode = %q, want the non-path settings kept", got.Mode)
	}
	if cfg.Spill.Dir != "/tmp/world-readable" {
		t.Errorf("raw Spill.Dir = %q, want retained for round-trip", cfg.Spill.Dir)
	}
}
