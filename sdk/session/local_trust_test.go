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

func TestResolveProfile_GlobalBindingFollowsHost(t *testing.T) {
	cfg := loadLocalUnderGlobal(t, `apiVersion: v1
kind: Config
current-context: wide
contexts:
  - name: wide
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: shared-token
      profile: investigate
  - name: narrow
    context:
      environment: https://xyz98765.apps.dynatrace.com
      token-ref: shared-token
      profile: query
`, `apiVersion: v1
kind: Config
current-context: local
contexts:
  - name: local
    context:
      environment: https://xyz98765.apps.dynatrace.com
      token-ref: shared-token
`)
	p, err := cfg.resolveProfile("")
	if err != nil {
		t.Fatal(err)
	}
	if p == nil || p.Name != "query" {
		t.Fatalf("profile = %v, want %q, bound to the local context's host", p, "query")
	}
}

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
