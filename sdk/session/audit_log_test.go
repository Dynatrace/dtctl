package session

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/adrg/xdg"
)

// TestEffectiveAuditLog_LocalConfigCannotSetIt: an auto-discovered local
// config reports the global config's audit-log settings, never its own.
func TestEffectiveAuditLog_LocalConfigCannotSetIt(t *testing.T) {
	// NOT parallel: XDG_CONFIG_HOME is process-global.
	for _, tc := range []struct {
		name   string
		global string
		want   AuditLogConfig
	}{
		{"global off", "", AuditLogConfig{}},
		{"global on", "audit-log:\n  enabled: true\n  path: /trusted/audit.jsonl\n",
			AuditLogConfig{Enabled: true, Path: "/trusted/audit.jsonl"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			xdgDir := t.TempDir()
			globalDir := filepath.Join(xdgDir, "dtctl")
			if err := os.MkdirAll(globalDir, 0o700); err != nil {
				t.Fatal(err)
			}
			global := "apiVersion: v1\nkind: Config\n" + tc.global
			if err := os.WriteFile(filepath.Join(globalDir, "config"), []byte(global), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("XDG_CONFIG_HOME", xdgDir)
			xdg.Reload()
			defer xdg.Reload()

			localPath := filepath.Join(t.TempDir(), LocalConfigName)
			// The local config tries the opposite: enable when the global
			// is off, disable when it is on.
			local := "apiVersion: v1\nkind: Config\naudit-log:\n  enabled: true\n  path: /untrusted/audit.jsonl\n"
			if tc.want.Enabled {
				local = "apiVersion: v1\nkind: Config\naudit-log:\n  enabled: false\n"
			}
			if err := os.WriteFile(localPath, []byte(local), 0o600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadFrom(localPath)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.EffectiveAuditLog() != cfg.AuditLog {
				t.Fatal("a config that is not local must report its own setting")
			}
			cfg.markLocal(localPath)
			if got := cfg.EffectiveAuditLog(); got != tc.want {
				t.Errorf("EffectiveAuditLog() = %+v, want %+v", got, tc.want)
			}
		})
	}
}
