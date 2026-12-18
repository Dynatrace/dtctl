package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/audit"
)

const auditTestToken = "dt0s16.SYNTHETIC.AUDITSECRET"

// auditSLOServer answers the SLO get and delete a `delete slo` sends.
func auditSLOServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"slo-1","name":"Synthetic SLO","version":"v1"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func auditConfig(env, safetyLevel, auditBlock string) string {
	return `apiVersion: v1
kind: Config
current-context: dev
contexts:
  - name: dev
    context:
      environment: ` + env + `
      token-ref: dev
      safety-level: ` + safetyLevel + `
tokens:
  - name: dev
    token: ` + auditTestToken + `
` + auditBlock
}

func readAuditEntries(t *testing.T, path string) []audit.Entry {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(raw), auditTestToken, "the audit log must never carry a token")
	var entries []audit.Entry
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var e audit.Entry
		require.NoError(t, json.Unmarshal([]byte(line), &e), "line: %s", line)
		entries = append(entries, e)
	}
	return entries
}

func TestAuditLogRecordsMutatingCommand(t *testing.T) {
	state := usageStateDir(t)
	srv := auditSLOServer(t)
	isolatedConfig(t, auditConfig(srv.URL, "readwrite-all", "audit-log:\n  enabled: true\n"))

	code, _, stderr := runUsageCLI(t, "delete", "slo", "slo-1", "-y", "--plain")
	require.Zero(t, code, stderr)

	path := filepath.Join(state, "dtctl", audit.FileName)
	fi, err := os.Stat(path)
	require.NoError(t, err)
	if os.PathSeparator == '/' {
		require.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
		di, err := os.Stat(filepath.Dir(path))
		require.NoError(t, err)
		require.Equal(t, os.FileMode(0o700), di.Mode().Perm())
	}

	entries := readAuditEntries(t, path)
	require.Len(t, entries, 1)
	e := entries[0]
	require.NotEmpty(t, e.Time)
	require.NotEmpty(t, e.Version)
	require.Equal(t, "dev", e.Context)
	require.Equal(t, "127.0.0.1", e.Host)
	require.Equal(t, "readwrite-all", e.SafetyLevel)
	require.Equal(t, []string{"delete"}, e.Operations)
	require.Equal(t, "delete slo", e.Command)
	require.Equal(t, []string{"delete", "slo", "slo-1", "-y", "--plain"}, e.Args)
	require.False(t, e.DryRun)
	require.False(t, e.AgentMode)
	require.Equal(t, "ok", e.Outcome)
	require.Zero(t, e.ExitCode)
}

func TestAuditLogRecordsRefusal(t *testing.T) {
	state := usageStateDir(t)
	srv := auditSLOServer(t)
	isolatedConfig(t, auditConfig(srv.URL, "readonly", "audit-log:\n  enabled: true\n"))

	code, _, _ := runUsageCLI(t, "delete", "slo", "slo-1", "-y", "--plain")
	require.NotZero(t, code)

	entries := readAuditEntries(t, filepath.Join(state, "dtctl", audit.FileName))
	require.Len(t, entries, 1)
	require.Equal(t, code, entries[0].ExitCode)
	require.NotEqual(t, "ok", entries[0].Outcome)
	require.Equal(t, "readonly", entries[0].SafetyLevel)
}

func TestAuditLogOffWritesNothing(t *testing.T) {
	state := usageStateDir(t)
	srv := auditSLOServer(t)
	isolatedConfig(t, auditConfig(srv.URL, "readwrite-all", ""))

	code, _, stderr := runUsageCLI(t, "delete", "slo", "slo-1", "-y", "--plain")
	require.Zero(t, code, stderr)
	_, err := os.Stat(state)
	require.True(t, os.IsNotExist(err), "audit log off must not create %s (err=%v)", state, err)
}

func TestAuditLogEnvOverridesConfig(t *testing.T) {
	state := usageStateDir(t)
	srv := auditSLOServer(t)
	path := filepath.Join(state, "dtctl", audit.FileName)

	isolatedConfig(t, auditConfig(srv.URL, "readwrite-all", "audit-log:\n  enabled: true\n"))
	t.Setenv(envAuditLog, "off")
	code, _, stderr := runUsageCLI(t, "delete", "slo", "slo-1", "-y", "--plain")
	require.Zero(t, code, stderr)
	_, err := os.Stat(path)
	require.True(t, os.IsNotExist(err))

	isolatedConfig(t, auditConfig(srv.URL, "readwrite-all", ""))
	t.Setenv(envAuditLog, "on")
	code, _, stderr = runUsageCLI(t, "delete", "slo", "slo-1", "-y", "--plain")
	require.Zero(t, code, stderr)
	require.Len(t, readAuditEntries(t, path), 1)
}

func TestAuditLogReadsAreNotRecorded(t *testing.T) {
	state := usageStateDir(t)
	srv := auditSLOServer(t)
	isolatedConfig(t, auditConfig(srv.URL, "readwrite-all", "audit-log:\n  enabled: true\n"))

	code, _, stderr := runUsageCLI(t, "get", "slo", "slo-1", "-o", "json", "--plain")
	require.Zero(t, code, stderr)
	_, err := os.Stat(state)
	require.True(t, os.IsNotExist(err), "a read must not be audited (err=%v)", err)
}

func TestAuditLogWriteFailureDoesNotFailTheCommand(t *testing.T) {
	usageStateDir(t)
	srv := auditSLOServer(t)
	// A directory where the log file should be: the append cannot open it.
	blocked := t.TempDir()
	isolatedConfig(t, auditConfig(srv.URL, "readwrite-all", "audit-log:\n  enabled: true\n  path: "+blocked+"\n"))

	code, _, stderr := runUsageCLI(t, "delete", "slo", "slo-1", "-y", "--plain")
	require.Zero(t, code, stderr)
	require.Equal(t, 1, strings.Count(stderr, "warning: audit log not written"), stderr)
}

func TestAuditLogNeedsHostCapability(t *testing.T) {
	state := usageStateDir(t)
	srv := auditSLOServer(t)
	isolatedConfig(t, auditConfig(srv.URL, "readwrite-all", "audit-log:\n  enabled: true\n"))
	t.Setenv(envAuditLog, "on")

	var stdout, stderr bytes.Buffer
	code := Run([]string{"delete", "slo", "slo-1", "-y", "--plain"},
		RunOptions{Stdout: &stdout, Stderr: &stderr, Capabilities: &Capabilities{}})
	require.Zero(t, code, stderr.String())
	_, err := os.Stat(state)
	require.True(t, os.IsNotExist(err), "no HostDiskAudit capability, no audit log (err=%v)", err)
}

func TestAuditArgsRedactsFlagValues(t *testing.T) {
	c := &cobra.Command{Use: "thing"}
	c.Flags().StringP("file", "f", "", "")
	markFileFlag(c, "file", fileValuePath)
	c.Flags().StringP("data", "d", "", "")
	c.Flags().String("client-secret", "", "")
	c.Flags().StringArray("set", nil, "")
	c.Flags().String("context", "", "")
	c.Flags().BoolP("yes", "y", false, "")

	got := auditArgs(c, []string{
		"create", "thing", "id-1",
		"-f", "manifest.yaml",
		"--client-secret", "S3CRET",
		"--set=token=S3CRET",
		"-dS3CRET",
		"-yd", "S3CRET",
		"--context=dev",
		"--", "--client-secret=literal",
	})
	require.Equal(t, []string{
		"create", "thing", "id-1",
		"-f", "manifest.yaml",
		"--client-secret=***",
		"--set=***",
		"-d", "***",
		"-y", "-d", "***",
		"--context=dev",
		"--client-secret=literal",
	}, got)
}

func TestConfigSetAuditLog(t *testing.T) {
	isolatedConfig(t, auditConfig("https://dev.example.invalid", "readonly", ""))

	code, _, stderr := runUsageCLI(t, "config", "set", "audit-log", "on")
	require.Zero(t, code, stderr)
	code, _, stderr = runUsageCLI(t, "config", "set", "audit-log.path", "/var/tmp/dtctl-audit.jsonl")
	require.Zero(t, code, stderr)
	code, _, _ = runUsageCLI(t, "config", "set", "audit-log", "maybe")
	require.NotZero(t, code)

	cfg, err := loadConfigRaw(t.Context())
	require.NoError(t, err)
	require.True(t, cfg.AuditLog.Enabled)
	require.Equal(t, "/var/tmp/dtctl-audit.jsonl", cfg.AuditLog.Path)
}
