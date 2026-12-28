package cmd

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/output"
)

func writeAged(t *testing.T, path string, age time.Duration) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-age)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// The scenario from #995: context a keeps results for 7 days, b sets no TTL
// (24h default). A run under b two days later prunes the shared cache; a's
// result survives and b's does not.
func TestSpillRetention_EachContextKeepsItsOwnTTL(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(p, []byte(`apiVersion: v1
kind: Config
current-context: b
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
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadFrom(p)
	if err != nil {
		t.Fatal(err)
	}
	opts, err := resolveSpillOptions(newSpillTestCmd(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	cache := t.TempDir()
	aResult := filepath.Join(cache, "a", "q-a.jsonl")
	bResult := filepath.Join(cache, "b", "q-b.jsonl")
	writeAged(t, aResult, 48*time.Hour)
	writeAged(t, bResult, 48*time.Hour)

	output.PruneSpills(cache, opts.PruneRetention())

	if !exists(aResult) {
		t.Error("a's 2-day-old result was pruned by a run under b; a keeps results for 168h")
	}
	if exists(bResult) {
		t.Error("b's 2-day-old result survived; b keeps results for the 24h default")
	}
}

func TestSpillRetention_Resolution(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(p, []byte(`apiVersion: v1
kind: Config
current-context: plain
spill:
  ttl: 72h
contexts:
  - name: plain
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: t
  - name: "prod eu/1"
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: t
      spill:
        ttl: 168h
  - name: "dup a"
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: t
      spill:
        ttl: 2h
  - name: dup-a
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: t
      spill:
        ttl: 10h
  - name: broken
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: t
      spill:
        ttl: soon
  - name: "inherits eu"
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: t
  - name: inherits-eu
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: t
      spill:
        ttl: 1h
  - name: stage
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: t
  - name: STAGE
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: t
      spill:
        ttl: 168h
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadFrom(p)
	if err != nil {
		t.Fatal(err)
	}
	r := spillRetention(cfg, time.Hour)

	if r.TTL != time.Hour {
		t.Errorf("TTL = %v, want the run's 1h", r.TTL)
	}
	if r.Fallback != 72*time.Hour {
		t.Errorf("Fallback = %v, want the top-level 72h (also for removed contexts)", r.Fallback)
	}
	// Partitions are keyed the way spills are written: SanitizeContextName.
	if got := r.Partitions[output.SanitizeContextName("prod eu/1")]; got != 168*time.Hour {
		t.Errorf("partition %q = %v, want 168h", output.SanitizeContextName("prod eu/1"), got)
	}
	// "dup a" and "dup-a" share a partition; it keeps the longer TTL.
	if got := r.Partitions["dup-a"]; got != 10*time.Hour {
		t.Errorf("shared partition dup-a = %v, want the longer 10h", got)
	}
	// A TTL that does not parse falls back, as does a context without one.
	if got := r.Partitions["broken"]; got != 72*time.Hour {
		t.Errorf("partition broken = %v, want the top-level 72h", got)
	}
	if got := r.Partitions["plain"]; got != 72*time.Hour {
		t.Errorf("partition plain = %v, want the top-level 72h", got)
	}
	// A context that inherits the top-level TTL counts in a shared partition:
	// "inherits eu" (72h, inherited) outlasts "inherits-eu" (1h).
	if got := r.Partitions["inherits-eu"]; got != 72*time.Hour {
		t.Errorf("shared partition inherits-eu = %v, want the inherited 72h", got)
	}
	// Names that differ only in case share a directory on a case-insensitive
	// filesystem, so they share a key, and it keeps the longer TTL.
	if got := r.Partitions[output.PartitionKey("stage")]; got != 168*time.Hour {
		t.Errorf("partition stage/STAGE = %v, want the longer 168h", got)
	}

	if r := spillRetention(nil, 5*time.Hour); r.TTL != 5*time.Hour || r.Fallback != output.DefaultSpillTTL || r.Partitions != nil {
		t.Errorf("nil config: %+v, want run TTL, default fallback, no partitions", r)
	}
}

// A run from a discovered .dtctl.yaml prunes with the global config's
// per-context TTLs; the local file's own TTLs are ignored.
func TestSpillRetention_LocalConfigUsesGlobalContextTTLs(t *testing.T) {
	projectDir, globalPath := chdirWithLocalConfig(t)
	if err := os.WriteFile(filepath.Join(projectDir, config.LocalConfigName), []byte(`apiVersion: v1
kind: Config
current-context: b
spill:
  ttl: 1s
contexts:
  - name: a
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: my-token
      spill:
        ttl: 1s
  - name: b
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: my-token
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(globalPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(globalPath, []byte(`apiVersion: v1
kind: Config
contexts:
  - name: a
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: my-token
      spill:
        ttl: 168h
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.IsLocal() {
		t.Fatal("fixture must load as a local config")
	}
	opts, err := resolveSpillOptions(newSpillTestCmd(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	cache := t.TempDir()
	aResult := filepath.Join(cache, "a", "q-a.jsonl")
	bOld := filepath.Join(cache, "b", "q-old.jsonl")
	bFresh := filepath.Join(cache, "b", "q-fresh.jsonl")
	writeAged(t, aResult, 48*time.Hour)
	writeAged(t, bOld, 48*time.Hour)
	writeAged(t, bFresh, time.Minute)

	output.PruneSpills(cache, opts.PruneRetention())

	if !exists(aResult) {
		t.Error("a's result was pruned; the global config keeps a's results for 168h")
	}
	if exists(bOld) {
		t.Error("b's 2-day-old result survived; b keeps results for the 24h default")
	}
	if !exists(bFresh) {
		t.Error("b's 1-minute-old result was pruned; the local ttl: 1s must be ignored")
	}
}
