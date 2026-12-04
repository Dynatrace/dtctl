package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// agentErrorOf decodes the agent envelope of a failed invocation.
func agentErrorOf(t *testing.T, out string) (code, message string) {
	t.Helper()
	var env struct {
		OK    bool `json:"ok"`
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(out)), &env), out)
	require.False(t, env.OK, out)
	return env.Error.Code, env.Error.Message
}

func writeInputFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

// A second YAML document used to be dropped silently; every file-reading
// command now refuses it with validation_error and exit code 1.
func TestMultiDocumentYAMLIsRefused(t *testing.T) {
	for _, argv := range [][]string{
		{"create", "document", "--type", "acme:notes"},
		{"create", "slo"},
		{"apply"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			newMockEnvironmentAt(t, "readwrite")
			// "config" in the name used to make the code config_error.
			path := writeInputFile(t, "config.yaml", "name: a\n---\nname: b\n")

			code, out := runCLI(t, append(argv, "-f", path, "--dry-run", "--agent")...)
			require.Equal(t, 1, code, out)
			errCode, msg := agentErrorOf(t, out)
			require.Equal(t, "validation_error", errCode, msg)
			require.Contains(t, msg, "input contains 2 YAML documents; only one is allowed")
		})
	}
}

// Input that is not one object fails every document command the same way:
// validation_error, exit code 1, one message, a hint naming no missing flag.
func TestDocumentInputThatIsNotAnObject(t *testing.T) {
	for _, tc := range []struct {
		argv    []string
		content string
		want    string
	}{
		{[]string{"create", "document", "--type", "acme:notes"}, "Just prose.\n", "(it is a string)"},
		{[]string{"update", "document", "--id", "doc-1"}, "k: v\n  b: [x\n", "(it parses as neither JSON nor YAML"},
		{[]string{"apply", "--type", "acme:notes"}, "- one\n- two\n", "(it is a list)"},
		{[]string{"apply"}, "Just prose.\n", "(it is a string)"},
	} {
		t.Run(strings.Join(tc.argv, " "), func(t *testing.T) {
			newMockEnvironmentAt(t, "readwrite")
			// Not .md: a markdown extension makes the input a raw markdown document.
			path := writeInputFile(t, "notes.txt", tc.content)

			code, out := runCLI(t, append(tc.argv, "-f", path, "--dry-run", "--agent")...)
			require.Equal(t, 1, code, out)
			errCode, msg := agentErrorOf(t, out)
			require.Equal(t, "validation_error", errCode, msg)
			require.Contains(t, msg, "input is not a JSON/YAML object "+tc.want)
			require.NotContains(t, out, "content-type")
		})
	}
}
