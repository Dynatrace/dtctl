package cmd

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/output"
)

// A discovered .dtctl.yaml cannot choose how long spilled results are kept:
// the managed cache is pruned with the global config's spill.ttl (or the
// built-in default), whatever the local file says, and the local spill.dir is
// ignored. Pruning still runs, so a user who only works inside projects does
// not accumulate results indefinitely.
func TestResolveSpillOptions_LocalConfigUsesGlobalTTL(t *testing.T) {
	const local = `apiVersion: v1
kind: Config
current-context: my-environment
spill:
  dir: ./results
  ttl: 1s
contexts:
  - name: my-environment
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: my-token
      spill:
        dir: ./results
        ttl: 1s
`
	cases := []struct {
		name      string
		globalTTL string // empty: the global config sets none
		wantTTL   time.Duration
		age       time.Duration
		wantKept  bool
	}{
		{"global TTL keeps what a local TTL would prune", "168h", 168 * time.Hour, 48 * time.Hour, true},
		{"global TTL prunes under a local config", "1h", time.Hour, 2 * time.Hour, false},
		{"global sets none: built-in default", "", output.DefaultSpillTTL, time.Hour, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			projectDir, globalPath := chdirWithLocalConfig(t)
			if err := os.WriteFile(filepath.Join(projectDir, config.LocalConfigName), []byte(local), 0o600); err != nil {
				t.Fatal(err)
			}
			global := "apiVersion: v1\nkind: Config\ncontexts:\n  - name: g\n    context:\n      environment: https://abc12345.apps.dynatrace.com\n      token-ref: my-token\n"
			if tc.globalTTL != "" {
				global += "spill:\n  ttl: " + tc.globalTTL + "\n"
			}
			if err := os.MkdirAll(filepath.Dir(globalPath), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(globalPath, []byte(global), 0o600); err != nil {
				t.Fatal(err)
			}

			cfg, err := config.Load()
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if !cfg.IsLocal() {
				t.Fatal("fixture must load as a local config")
			}
			opts, err := resolveSpillOptions(newSpillTestCmd(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			if opts.TTL != tc.wantTTL {
				t.Errorf("TTL = %v, want %v", opts.TTL, tc.wantTTL)
			}
			if opts.Dir != "" {
				t.Errorf("Dir = %q, want empty (managed cache), local spill.dir must be ignored", opts.Dir)
			}

			cache := t.TempDir()
			old := filepath.Join(cache, "old.jsonl")
			if err := os.WriteFile(old, []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			past := time.Now().Add(-tc.age)
			if err := os.Chtimes(old, past, past); err != nil {
				t.Fatal(err)
			}
			output.PruneOldSpills(cache, opts.TTL)
			_, statErr := os.Stat(old)
			if kept := statErr == nil; kept != tc.wantKept {
				t.Errorf("%s-old result kept = %v, want %v", tc.age, kept, tc.wantKept)
			}
		})
	}
}
