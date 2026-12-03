package cmd

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/pkg/config"
)

const fmReleaseStageJSON = `{"key":"qa","name":"QA","description":"","type":"STAGING","displayOrder":1,"color":"blue","version":3}`

func newFMReleaseStageServer(t *testing.T) *fmWriteServer {
	return newFMResourceServer(t, fmReleaseStageJSON, "/projects/checkout/release-stages", "/projects/checkout/release-stages/qa")
}

func TestFMReleaseStageWrites_SafetyLevels(t *testing.T) {
	writes := []struct {
		args             []string
		group            func() *cobra.Command
		allowed, refused config.SafetyLevel
	}{
		{[]string{"release-stage", "qa", "--name", "QA", "--type", "staging"}, newCreateFMCmd, config.SafetyLevelReadWriteAll, config.SafetyLevelReadWriteMine},
		{[]string{"release-stage", "qa", "--guarded"}, newUpdateFMCmd, config.SafetyLevelReadWriteAll, config.SafetyLevelReadWriteMine},
		{[]string{"release-stage", "qa", "-y"}, newDeleteFMCmd, config.SafetyLevelDangerouslyUnrestricted, config.SafetyLevelReadWriteAll},
	}
	for _, w := range writes {
		srv := newFMReleaseStageServer(t)
		_, err := runFMWrite(t, srv, w.refused, w.group(), w.args...)
		require.Error(t, err, "%v at %s", w.args, w.refused)
		require.Empty(t, srv.puts)

		_, err = runFMWrite(t, srv, w.allowed, w.group(), w.args...)
		require.NoError(t, err, "%v at %s", w.args, w.allowed)
		require.Len(t, srv.puts, 1, "%v", w.args)
	}
}

func TestFMUpdateReleaseStage_KeepsUnknownFields(t *testing.T) {
	srv := newFMReleaseStageServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newUpdateFMCmd(), "release-stage", "qa", "--guarded")
	require.NoError(t, err)
	require.Len(t, srv.puts, 1)
	require.Equal(t, "blue", srv.puts[0]["color"])
	require.Equal(t, true, srv.puts[0]["guarded"])
	require.Equal(t, "3", srv.puts[0]["_version"])
}

// --display-order counts from 1 and is sent as the API's 0-based
// displayOrder; there is no 0th position.
func TestFMReleaseStage_DisplayOrderCountsFromOne(t *testing.T) {
	srv := newFMReleaseStageServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newUpdateFMCmd(), "release-stage", "qa", "--display-order", "1")
	require.NoError(t, err)
	require.Len(t, srv.puts, 1)
	require.Equal(t, 0.0, srv.puts[0]["displayOrder"])

	srv = newFMReleaseStageServer(t)
	_, err = runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newUpdateFMCmd(), "release-stage", "qa", "--display-order", "2")
	require.NoError(t, err)
	require.Empty(t, srv.puts, "qa already is 2nd among its type")

	_, err = runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newCreateFMCmd(), "release-stage", "canary", "--name", "Canary", "--type", "production", "--display-order", "3")
	require.NoError(t, err)
	require.Len(t, srv.puts, 1)
	require.Equal(t, 2.0, srv.puts[0]["displayOrder"])

	_, err = runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newUpdateFMCmd(), "release-stage", "qa", "--display-order", "0")
	require.ErrorContains(t, err, "count from 1")
	require.Len(t, srv.puts, 1)
}
