package cmd

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/config"
	sdkfm "github.com/Dynatrace/dtctl/sdk/api/featuremanagement"
)

// newFMFeatureServer answers feature reads and records feature writes.
func newFMFeatureServer(t *testing.T) *fmWriteServer {
	t.Helper()
	s := &fmWriteServer{}
	feature := `{"projectKey":"checkout","key":"new-checkout","name":"New checkout","description":"","variants":[{"key":"off","name":"off","displayOrder":0},{"key":"on","name":"on","displayOrder":1}],"flags":[],"owner":"","maintainers":[],"status":"ACTIVE","type":"RELEASE","version":3}`
	mux := http.NewServeMux()
	record := func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(feature))
			return
		}
		body, _ := io.ReadAll(r.Body)
		var sent map[string]any
		_ = json.Unmarshal(body, &sent)
		if sent == nil {
			sent = map[string]any{}
		}
		sent["_method"], sent["_path"] = r.Method, r.URL.Path
		s.puts = append(s.puts, sent)
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(feature))
	}
	mux.HandleFunc(sdkfm.BasePath+"/projects/checkout/features", record)
	mux.HandleFunc(sdkfm.BasePath+"/projects/checkout/features/new-checkout", record)
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func TestFMFeatureWrites_SafetyLevels(t *testing.T) {
	writes := [][]string{
		{"create", "feature", "new-checkout", "--name", "New checkout"},
		{"update", "feature", "new-checkout", "--remove-variant", "on"},
		{"delete", "feature", "new-checkout", "-y"},
	}
	groups := map[string]func() *cobra.Command{"create": newCreateFMCmd, "update": newUpdateFMCmd, "delete": newDeleteFMCmd}
	for _, w := range writes {
		srv := newFMFeatureServer(t)
		_, err := runFMWrite(t, &fmWriteServer{Server: srv.Server}, config.SafetyLevelReadWriteMine, groups[w[0]](), w[1:]...)
		require.Error(t, err, "%v at readwrite-mine", w)
		require.Empty(t, srv.puts)

		_, err = runFMWrite(t, srv, config.SafetyLevelReadWriteAll, groups[w[0]](), w[1:]...)
		require.NoError(t, err, "%v at readwrite-all", w)
		require.Len(t, srv.puts, 1, "%v", w)
	}
}

func TestFMUpdateFeature_OneKindOfChange(t *testing.T) {
	srv := newFMFeatureServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newUpdateFMCmd(), "feature", "new-checkout", "--owner", "x", "--status", "ARCHIVED")
	require.ErrorContains(t, err, "separate commands")
	_, err = runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newUpdateFMCmd(), "feature", "new-checkout")
	require.ErrorContains(t, err, "nothing to update")
	require.Empty(t, srv.puts)
}

func TestFMCreateFeature_FromFile(t *testing.T) {
	srv := newFMFeatureServer(t)
	path := filepath.Join(t.TempDir(), "feature.yaml")
	require.NoError(t, os.WriteFile(path, []byte("kind: feature-management/feature\nprojectKey: checkout\nkey: new-checkout\nname: New checkout\nversion: 7\nvariants: [{key: off, name: Off}]\n"), 0o600))
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newCreateFMCmd(), "feature", "-f", path)
	require.NoError(t, err)
	require.Len(t, srv.puts, 1)
	require.Equal(t, "new-checkout", srv.puts[0]["key"])
	require.NotContains(t, srv.puts[0], "version")
	require.NotContains(t, srv.puts[0], "kind")

	_, err = runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newCreateFMCmd(), "feature", "-f", path, "--name", "x")
	require.ErrorContains(t, err, "-f cannot be combined")
}

func TestFMDeleteFeature_NeedsYesWithoutATerminal(t *testing.T) {
	origPlain := plainMode(context.Background())
	t.Cleanup(func() { gFlags.plainMode = origPlain })
	gFlags.plainMode = true
	srv := newFMFeatureServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newDeleteFMCmd(), "feature", "new-checkout")
	require.ErrorContains(t, err, "pass -y to confirm")
	require.Empty(t, srv.puts)
}

// Each value flag is named after its key: --variant-value <variant>=<value>
// gives a new flag its values, --flag-value <flag>=<value> a new variant's.
func TestFMUpdateFeature_ValueFlagsNamedAfterTheirKey(t *testing.T) {
	srv := newFMFeatureServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newUpdateFMCmd(), "feature", "new-checkout",
		"--add-flag", "beta", "--variant-value", "off=false", "--variant-value", "on=true")
	require.NoError(t, err)
	require.Len(t, srv.puts, 1)
	flags := srv.puts[0]["flags"].([]any)
	require.Equal(t, map[string]any{"off": false, "on": true}, flags[0].(map[string]any)["variants"])

	_, err = runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newUpdateFMCmd(), "feature", "new-checkout",
		"--add-variant", "express", "--flag-value", "nope=1")
	require.ErrorContains(t, err, `invalid --flag-value "nope=1"`)
	require.Len(t, srv.puts, 1)
}

// --flag edits an existing flag's name or description; --flag-name and
// --flag-description go with exactly one of --flag and --add-flag.
func TestFMUpdateFeature_EditFlag(t *testing.T) {
	srv := newFMFeatureServer(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--flag", "beta", "--add-flag", "beta", "--flag-name", "Beta"}, "run them as separate commands"},
		{[]string{"--flag", "beta"}, "needs --flag-name or --flag-description"},
		{[]string{"--flag", "beta", "--flag-type", "STRING", "--flag-name", "Beta"}, "type can't change"},
		{[]string{"--flag", "beta", "--flag-name", ""}, "--flag-name can't be empty"},
		{[]string{"--flag-description", "x"}, "go with --flag <flag-key>"},
		{[]string{"--flag", "beta", "--flag-name", "Beta", "--owner", "x"}, "separate commands"},
		{[]string{"--flag", "beta", "--flag-name", "Beta", "--status", "ARCHIVED"}, "separate commands"},
		{[]string{"--flag", "beta", "--flag-name", "Beta"}, `has no flag "beta" (flags: none)`},
	} {
		_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newUpdateFMCmd(), append([]string{"feature", "new-checkout"}, tc.args...)...)
		require.ErrorContains(t, err, tc.want, "%v", tc.args)
	}
	require.Empty(t, srv.puts)
}
