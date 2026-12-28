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
  ttl: 1ns
contexts:
  - name: dev
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: dev-token
      spill:
        dir: ./results
        ttl: 1ns
        mode: auto
`)
	got := cfg.EffectiveSpillConfig()
	if got.Dir != "" {
		t.Errorf("Dir = %q, want empty (managed cache directory)", got.Dir)
	}
	if got.TTL != "" {
		t.Errorf("TTL = %q, want empty (built-in default)", got.TTL)
	}
	if got.Mode != "auto" {
		t.Errorf("Mode = %q, want the non-path settings kept", got.Mode)
	}
	if cfg.Spill.Dir != "/tmp/world-readable" {
		t.Errorf("raw Spill.Dir = %q, want retained for round-trip", cfg.Spill.Dir)
	}
	if cfg.Spill.TTL != "1ns" {
		t.Errorf("raw Spill.TTL = %q, want retained for round-trip", cfg.Spill.TTL)
	}
}

// A local config's TTL is dropped even when it sets no dir: its spills always
// go to the managed cache, which that TTL would prune.
func TestEffectiveSpillConfig_LocalTTLIgnoredWithoutDir(t *testing.T) {
	cfg := loadLocalUnderGlobal(t, `apiVersion: v1
kind: Config
spill:
  ttl: 2h
`, `apiVersion: v1
kind: Config
current-context: dev
spill:
  ttl: 1ns
contexts:
  - name: dev
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: dev-token
`)
	if got := cfg.EffectiveSpillConfig().TTL; got != "" {
		t.Errorf("TTL = %q, want empty (built-in default)", got)
	}
}

// Trusted configs (the global config, --config, DTCTL_CONFIG) keep their dir
// and TTL, top-level and per-context.
func TestEffectiveSpillConfig_TrustedKeepsDirAndTTL(t *testing.T) {
	const cfgYAML = `apiVersion: v1
kind: Config
current-context: dev
spill:
  dir: /srv/spill
  ttl: 2h
contexts:
  - name: dev
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: dev-token
      spill:
        ttl: 30m
`
	check := func(t *testing.T, cfg *Config) {
		t.Helper()
		if cfg.IsLocal() {
			t.Fatal("trusted config loaded as local")
		}
		got := cfg.EffectiveSpillConfig()
		if got.Dir != "/srv/spill" {
			t.Errorf("Dir = %q, want /srv/spill", got.Dir)
		}
		if got.TTL != "30m" {
			t.Errorf("TTL = %q, want the context's 30m", got.TTL)
		}
	}

	t.Run("global", func(t *testing.T) {
		xdgDir := filepath.Join(t.TempDir(), "xdg")
		if err := os.MkdirAll(filepath.Join(xdgDir, "dtctl"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(xdgDir, "dtctl", "config"), []byte(cfgYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(EnvConfig, "")
		t.Setenv("XDG_CONFIG_HOME", xdgDir)
		xdg.Reload()
		t.Cleanup(xdg.Reload)
		t.Chdir(t.TempDir()) // no .dtctl.yaml on the way up
		if FindLocalConfig() != "" {
			t.Skip("a .dtctl.yaml above the temp dir shadows the global config")
		}
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error: %v", err)
		}
		check(t, cfg)
	})

	// A file named like a local config is still trusted when named explicitly.
	explicitPath := func(t *testing.T) string {
		p := filepath.Join(t.TempDir(), LocalConfigName)
		if err := os.WriteFile(p, []byte(cfgYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Run("explicit --config", func(t *testing.T) {
		cfg, err := LoadFrom(explicitPath(t))
		if err != nil {
			t.Fatalf("LoadFrom() error: %v", err)
		}
		check(t, cfg)
	})

	t.Run("DTCTL_CONFIG", func(t *testing.T) {
		p := explicitPath(t)
		t.Setenv(EnvConfig, p)
		t.Chdir(filepath.Dir(p)) // the file would otherwise be auto-discovered
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() error: %v", err)
		}
		check(t, cfg)
	})
}
