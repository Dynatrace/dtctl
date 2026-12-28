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
		t.Errorf("TTL = %q, want empty (global sets none: built-in default)", got.TTL)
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

// A local config's TTL is replaced by the global config's even when it sets no
// dir: its spills always go to the managed cache, which that TTL prunes.
func TestEffectiveSpillConfig_LocalUsesGlobalTTL(t *testing.T) {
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
	if got := cfg.EffectiveSpillConfig().TTL; got != "2h" {
		t.Errorf("TTL = %q, want the global config's 2h", got)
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

const accountUUID = "00000000-0000-4000-8000-000000000001"

func TestEffectiveAccountSafetyLevel_LocalClamp(t *testing.T) {
	local := `apiVersion: v1
kind: Config
current-context: acct
contexts:
  - name: acct
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: unbound
      account-uuid: ` + accountUUID + `
      safety-level: dangerously-unrestricted
development:
  account: true
`
	t.Run("unbound account clamps to readonly", func(t *testing.T) {
		cfg := loadLocalUnderGlobal(t, `apiVersion: v1
kind: Config
current-context: other
contexts:
  - name: other
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: other
`, local)
		if got := cfg.EffectiveAccountSafetyLevel(accountUUID); got != SafetyLevelReadOnly {
			t.Errorf("level = %q, want %q", got, SafetyLevelReadOnly)
		}
		if cfg.enabledDevelopmentFeatures("")["account"] {
			t.Error("local development block enabled a development feature")
		}
	})
	t.Run("bound account clamps to the global level", func(t *testing.T) {
		cfg := loadLocalUnderGlobal(t, `apiVersion: v1
kind: Config
current-context: acct
contexts:
  - name: acct
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: unbound
      account-uuid: `+accountUUID+`
      safety-level: readwrite-mine
development:
  account: true
`, local)
		if got := cfg.EffectiveAccountSafetyLevel(accountUUID); got != SafetyLevelReadWriteMine {
			t.Errorf("level = %q, want %q", got, SafetyLevelReadWriteMine)
		}
		if !cfg.enabledDevelopmentFeatures("")["account"] {
			t.Error("global development opt-in must carry over to a local config")
		}
	})
}

// UUIDs are case-insensitive: a differently cased spelling of an account must
// not escape the strictest global level for it.
func TestEffectiveAccountSafetyLevel_CaseInsensitiveUUID(t *testing.T) {
	const upper = "00000000-0000-4000-8000-00000000ABCD"
	const lower = "00000000-0000-4000-8000-00000000abcd"
	global := `apiVersion: v1
kind: Config
current-context: strict
contexts:
  - name: strict
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: strict
      account-uuid: ` + upper + `
      safety-level: readonly
  - name: loose
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: loose
      account-uuid: ` + lower + `
      safety-level: dangerously-unrestricted
`
	local := `apiVersion: v1
kind: Config
current-context: acct
contexts:
  - name: acct
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: loose
      account-uuid: ` + lower + `
      safety-level: dangerously-unrestricted
`
	cfg := loadLocalUnderGlobal(t, global, local)
	for _, spelling := range []string{upper, lower, "00000000-0000-4000-8000-00000000AbCd"} {
		if got := cfg.EffectiveAccountSafetyLevel(spelling); got != SafetyLevelReadOnly {
			t.Errorf("EffectiveAccountSafetyLevel(%q) = %q, want %q", spelling, got, SafetyLevelReadOnly)
		}
	}
}

// Pruning keeps each context's results for that context's TTL. A trusted
// config reports its own TTLs; a local config reports the global config's,
// never its own, for its own contexts either.
func TestSpillRetentionTTLs(t *testing.T) {
	const global = `apiVersion: v1
kind: Config
spill:
  ttl: 72h
contexts:
  - name: a
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: a-token
      spill:
        ttl: 168h
  - name: b
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: b-token
`
	t.Run("trusted", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "config")
		if err := os.WriteFile(p, []byte(global), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadFrom(p)
		if err != nil {
			t.Fatal(err)
		}
		fallback, byContext := cfg.SpillRetentionTTLs()
		if fallback != "72h" {
			t.Errorf("fallback = %q, want 72h", fallback)
		}
		if len(byContext) != 2 || byContext["a"] != "168h" || byContext["b"] != "" {
			t.Errorf("byContext = %v, want a: 168h and b with none of its own", byContext)
		}
	})

	t.Run("local", func(t *testing.T) {
		cfg := loadLocalUnderGlobal(t, global, `apiVersion: v1
kind: Config
current-context: b
spill:
  ttl: 1s
contexts:
  - name: a
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: a-token
      spill:
        ttl: 1s
  - name: b
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: b-token
      spill:
        ttl: 1s
`)
		fallback, byContext := cfg.SpillRetentionTTLs()
		if fallback != "72h" {
			t.Errorf("fallback = %q, want the global 72h", fallback)
		}
		if len(byContext) != 2 || byContext["a"] != "168h" || byContext["b"] != "" {
			t.Errorf("byContext = %v, want the global a: 168h and b with none of its own", byContext)
		}
	})
}
