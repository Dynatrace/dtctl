package cmd

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/apply"
	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/suggest"
)

// Untyped apply refuses a Feature Management export, and a resource word
// such as `apply feature` (missing `fm`), before any request, naming the
// typed command instead of applying the file as whatever its fields suggest.
func TestApply_RefusesFeatureManagementFiles(t *testing.T) {
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(srv.Close)
	setupPlatformCmdTest(t, srv, "json")

	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
		return p
	}
	feature := write("f.yaml", "kind: feature-management/feature\nprojectKey: checkout\nkey: new-checkout\nname: New checkout\ntype: RELEASE\n")
	targeting := write("t.yaml", "kind: feature-management/feature-targeting\nprojectKey: checkout\nfeatureKey: new-checkout\nreleaseStageKey: staging\nenabled: true\n")
	multi := write("m.yaml", "type: dashboard\ncontent: {tiles: {}}\n---\nkind: feature-management/sdk-key\nkey: k\n")

	run := func(args ...string) error {
		c := newApplyCmd()
		c.SetArgs(args)
		c.SilenceUsage, c.SilenceErrors = true, true
		_, err := c.ExecuteC()
		return err
	}

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-f", feature}, "this is a Feature Management file (kind feature-management/feature); apply it with: dtctl apply fm feature -f " + feature},
		{[]string{"-f", feature, "--type", "RELEASE"}, "apply it with: dtctl apply fm feature -f " + feature},
		{[]string{"-f", targeting}, "apply it with: dtctl apply fm feature-targeting new-checkout --stage staging -f " + targeting},
		{[]string{"-f", multi}, "Feature Management sdk-key files can't be applied yet"},
	} {
		err := run(tc.args...)
		require.ErrorContains(t, err, tc.want, "%v", tc.args)
		var invalid *invalidInputError
		require.True(t, errors.As(err, &invalid), "%v: want a validation error, got %T", tc.args, err)
	}

	err := run("feature", "-f", feature)
	require.ErrorContains(t, err, `unknown resource type "feature"`)
	var cmdErr *suggest.CommandError
	require.True(t, errors.As(err, &cmdErr))
	require.Equal(t, []string{"dtctl apply fm feature -f " + feature}, cmdErr.Runnable)

	require.ErrorContains(t, run("bogus", "-f", feature), `unknown resource type "bogus"`)
	require.Zero(t, requests.Load(), "a refused file must not reach the API")
}

// Without the opt-in 'apply fm' does not exist, so the refusal names no
// command; with it, it names the typed apply.
func TestApply_FMFileRefusalFollowsTheOptIn(t *testing.T) {
	fileErr := &apply.FeatureManagementFileError{Kind: "feature-management/feature", File: "f.yaml"}
	t.Cleanup(func() { applyDevelopmentRegistration(nil) })

	applyDevelopmentRegistration(nil)
	err := fmFileRefusal(applyCmd, fileErr)
	require.EqualError(t, err, `unsupported resource kind "feature-management/feature": dtctl apply cannot apply this file`)
	var invalid *invalidInputError
	require.True(t, errors.As(err, &invalid))

	applyDevelopmentRegistration(map[string]bool{config.DevelopmentAll: true})
	require.ErrorContains(t, fmFileRefusal(applyCmd, fileErr), "apply it with: dtctl apply fm feature -f f.yaml")
}
