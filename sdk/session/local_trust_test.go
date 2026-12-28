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
