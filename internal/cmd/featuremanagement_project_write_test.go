package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/config"
	sdkfm "github.com/Dynatrace/dtctl/sdk/api/featuremanagement"
)

// newFMResourceServer answers reads of paths with body and records every
// write to them, with its method and path under _method and _path.
func newFMResourceServer(t *testing.T, body string, paths ...string) *fmWriteServer {
	t.Helper()
	s := &fmWriteServer{}
	mux := http.NewServeMux()
	record := func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(body))
			return
		}
		b, _ := io.ReadAll(r.Body)
		var sent map[string]any
		_ = json.Unmarshal(b, &sent)
		if sent == nil {
			sent = map[string]any{}
		}
		sent["_method"], sent["_path"] = r.Method, r.URL.Path
		sent["_version"] = r.URL.Query().Get("optimistic-locking-version")
		s.puts = append(s.puts, sent)
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(body))
	}
	for _, p := range paths {
		mux.HandleFunc(sdkfm.BasePath+p, record)
	}
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

const fmProjectJSON = `{"key":"checkout","name":"Checkout","description":"","owner":"","maintainers":[],
 "settings":{"changeRequests":{"enabled":false},"retention":"P30D"},"version":7}`

func newFMProjectServer(t *testing.T) *fmWriteServer {
	return newFMResourceServer(t, fmProjectJSON, "/projects", "/projects/checkout")
}

func TestFMProjectWrites_SafetyLevels(t *testing.T) {
	writes := []struct {
		args    []string
		group   func() *cobra.Command
		allowed config.SafetyLevel
		refused config.SafetyLevel
	}{
		{[]string{"project", "checkout", "--name", "Checkout"}, newCreateFMCmd, config.SafetyLevelReadWriteAll, config.SafetyLevelReadWriteMine},
		{[]string{"project", "checkout", "--owner", "team"}, newUpdateFMCmd, config.SafetyLevelReadWriteAll, config.SafetyLevelReadWriteMine},
		{[]string{"project", "checkout", "-y"}, newDeleteFMCmd, config.SafetyLevelDangerouslyUnrestricted, config.SafetyLevelReadWriteAll},
	}
	for _, w := range writes {
		srv := newFMProjectServer(t)
		_, err := runFMWrite(t, srv, w.refused, w.group(), w.args...)
		require.Error(t, err, "%v at %s", w.args, w.refused)
		require.Empty(t, srv.puts)

		_, err = runFMWrite(t, srv, w.allowed, w.group(), w.args...)
		require.NoError(t, err, "%v at %s", w.args, w.allowed)
		require.Len(t, srv.puts, 1, "%v", w.args)
	}
}

func TestFMDeleteProject_RefusalNamesProjectsNotBuckets(t *testing.T) {
	srv := newFMProjectServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newDeleteFMCmd(), "project", "checkout", "-y")
	require.ErrorContains(t, err, "Feature Management project")
	require.NotContains(t, err.Error(), "bucket")
}

func TestFMUpdateProject_KeepsUnknownSettings(t *testing.T) {
	srv := newFMProjectServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newUpdateFMCmd(), "project", "checkout", "--change-requests")
	require.NoError(t, err)
	require.Len(t, srv.puts, 1)
	sent := srv.puts[0]
	require.Equal(t, "7", sent["_version"])
	settings := sent["settings"].(map[string]any)
	require.Equal(t, "P30D", settings["retention"])
	require.Equal(t, true, settings["changeRequests"].(map[string]any)["enabled"])

	// Asking for what the project already is sends nothing.
	srv = newFMProjectServer(t)
	_, err = runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newUpdateFMCmd(), "project", "checkout", "--change-requests=false")
	require.NoError(t, err)
	require.Empty(t, srv.puts)
}

func TestFMUserIDWarnings(t *testing.T) {
	id := "00000000-0000-4000-8000-000000000001"
	require.Empty(t, fmUserIDWarnings("", nil))
	require.Empty(t, fmUserIDWarnings(id, []string{id}))
	w := fmUserIDWarnings("checkout-team", []string{id, "someone@example.invalid"})
	require.Len(t, w, 1)
	require.Contains(t, w[0], "checkout-team, someone@example.invalid: not a user id")
	require.Contains(t, w[0], "dtctl get users")
}

func TestFMDeleteLabel(t *testing.T) {
	require.Equal(t, "checkout", fmDeleteLabel("checkout", ""))
	require.Equal(t, "checkout", fmDeleteLabel("checkout", "checkout"))
	require.Equal(t, `new-checkout ("Checkout")`, fmDeleteLabel("new-checkout", "Checkout"))
}

// TestConfirmFMDataDeletion guards the typed confirmation on project, stage
// and SDK key deletes: only the exact name goes ahead.
func TestConfirmFMDataDeletion(t *testing.T) {
	withBreakpointFlags(t, false, false)
	for answer, want := range map[string]bool{"checkout\n": true, "y\n": false, "Checkout\n": false, "": false} {
		var out, errOut bytes.Buffer
		ctx := withInvocation(context.Background(), &invocation{stdin: strings.NewReader(answer), stdout: &out, stderr: &errOut})
		ok, err := confirmFMDataDeletion(ctx, false, "project", "checkout", `project checkout ("Checkout") with everything in it`)
		require.NoError(t, err)
		require.Equal(t, want, ok, "answer %q", answer)
		require.Empty(t, out.String(), "the prompt belongs on stderr")
		require.Contains(t, errOut.String(), `project checkout ("Checkout") with everything in it`)
		require.Contains(t, errOut.String(), "Type the project name 'checkout'")
	}

	ok, err := confirmFMDataDeletion(context.Background(), true, "project", "checkout", "project checkout")
	require.NoError(t, err)
	require.True(t, ok, "-y skips the prompt")

	withBreakpointFlags(t, true, false)
	_, err = confirmFMDataDeletion(context.Background(), false, "project", "checkout", "project checkout")
	require.ErrorContains(t, err, "pass -y")
}
