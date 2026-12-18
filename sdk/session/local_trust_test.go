package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/adrg/xdg"
)

// loadLocalUnderGlobal writes global as the isolated global config and local
// as a discovered .dtctl.yaml, then loads from the project directory.
// NOT parallel-safe: chdir and XDG_CONFIG_HOME are process-global.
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

const globalWithQueryProfile = `apiVersion: v1
kind: Config
current-context: agent
contexts:
  - name: agent
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: agent-token
      profile: query
`

// A local config borrowing a token-ref cannot drop the profile the global
// config bound to it (threat model E2).
func TestResolveProfile_LocalCannotDropGlobalBinding(t *testing.T) {
	cfg := loadLocalUnderGlobal(t, globalWithQueryProfile, `apiVersion: v1
kind: Config
current-context: wide
contexts:
  - name: wide
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: agent-token
`)
	p, err := cfg.resolveProfile("")
	if err != nil {
		t.Fatal(err)
	}
	if p == nil || p.Name != "query" {
		t.Fatalf("profile = %v, want the globally bound %q", p, "query")
	}
}

// Nor can it redefine the bound profile's name with a wider allowlist (E2).
func TestResolveProfile_LocalCannotRedefineProfile(t *testing.T) {
	cfg := loadLocalUnderGlobal(t, globalWithQueryProfile, `apiVersion: v1
kind: Config
current-context: wide
contexts:
  - name: wide
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: agent-token
      profile: query
profiles:
  query:
    commands: ["get", "delete", "apply"]
`)
	p, err := cfg.resolveProfile("")
	if err != nil {
		t.Fatal(err)
	}
	want := builtinProfiles["query"]
	if p == nil || len(p.Commands) != len(want.Commands) {
		t.Fatalf("profile = %+v, want the built-in query preset %+v", p, want)
	}
	for i := range want.Commands {
		if p.Commands[i] != want.Commands[i] {
			t.Fatalf("profile = %+v, want the built-in query preset %+v", p, want)
		}
	}
}

// Where the global config binds no profile, a local binding to a built-in
// preset still applies: a repository may add a restriction, not lift one.
func TestResolveProfile_LocalMayAddRestriction(t *testing.T) {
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
contexts:
  - name: dev
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: dev-token
      profile: query
`)
	p, err := cfg.resolveProfile("")
	if err != nil {
		t.Fatal(err)
	}
	if p == nil || p.Name != "query" {
		t.Fatalf("profile = %v, want the locally bound %q", p, "query")
	}
}

// A local config cannot choose where spilled query results land (I3).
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

const accountUUID = "00000000-0000-4000-8000-000000000001"

// Account commands use a token bound to the account UUID, not the context's
// token-ref, so a local config is clamped against the global contexts naming
// the same account, and to readonly when none does (threat model E5).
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
		// Nor may the file opt into the development-tier account commands.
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
		// The token-ref clamp already caps the context at the default level;
		// the account clamp lowers it to what the global config granted.
		if got := cfg.EffectiveAccountSafetyLevel(accountUUID); got != SafetyLevelReadWriteMine {
			t.Errorf("level = %q, want %q", got, SafetyLevelReadWriteMine)
		}
		if !cfg.enabledDevelopmentFeatures("")["account"] {
			t.Error("global development opt-in must carry over to a local config")
		}
	})
}
