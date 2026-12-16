package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/apply"
	"github.com/Dynatrace/dtctl/internal/config"
)

func writeFMApplyFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "feature.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

const fmApplyFeatureYAML = "key: new-checkout\nname: Renamed\ndescription: ''\ntype: RELEASE\nstatus: ACTIVE\n" +
	"variants: [{key: off, name: off, displayOrder: 0}, {key: on, name: on, displayOrder: 1}]\nflags: []\nowner: ''\nmaintainers: []\nversion: 3\n"

func TestFMApplyFeature_SafetyLevelsAndDryRun(t *testing.T) {
	path := writeFMApplyFile(t, fmApplyFeatureYAML)

	srv := newFMFeatureServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteMine, newApplyFMTestCmd(), "feature", "-f", path)
	require.Error(t, err)
	require.Empty(t, srv.puts)

	// A dry run reads and sends nothing, so it needs no safety level.
	out, err := runFMWrite(t, srv, config.SafetyLevelReadOnly, newApplyFMTestCmd(), "feature", "-f", path, "--dry-run")
	require.NoError(t, err)
	require.Empty(t, srv.puts)
	require.Contains(t, out, `"dryRun": true`)
	require.Contains(t, out, "Renamed")

	_, err = runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newApplyFMTestCmd(), "feature", "-f", path)
	require.NoError(t, err)
	require.Len(t, srv.puts, 1)
	require.Equal(t, "PUT", srv.puts[0]["_method"])
	require.Equal(t, "Renamed", srv.puts[0]["name"])
}

func TestFMApplyFeatureTargeting_NeedsAStage(t *testing.T) {
	path := writeFMApplyFile(t, "targeting: {rules: []}\n")
	srv := newFMWriteServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newApplyFMTestCmd(), "feature-targeting", "new-checkout", "-f", path)
	require.ErrorContains(t, err, "--stage is required")
	require.Empty(t, srv.puts)
}

// Typed apply runs the configured apply hooks like untyped apply: a failing
// pre-apply hook blocks the write, and a hook the host does not allow fails
// the command rather than being skipped.
func TestFMApplyFeature_RunsApplyHooks(t *testing.T) {
	path := writeFMApplyFile(t, fmApplyFeatureYAML)
	rejecting := func(c *config.Config) { c.Preferences.Hooks.PreApply = "false" }

	srv := newFMFeatureServer(t)
	_, err := runFMWriteWith(t, srv, config.SafetyLevelReadWriteAll, rejecting, newApplyFMTestCmd(), "feature", "-f", path)
	var rejected *apply.HookRejectedError
	require.True(t, errors.As(err, &rejected), "err = %v", err)
	require.Empty(t, srv.puts)

	_, err = runFMWriteWith(t, srv, config.SafetyLevelReadWriteAll, rejecting, newApplyFMTestCmd(), "feature", "-f", path, "--no-hooks")
	require.NoError(t, err)
	require.Len(t, srv.puts, 1)

	// The hook gets the kind as its resource type argument.
	kindCheck := func(c *config.Config) {
		c.Preferences.Hooks.PreApply = `sh -c 'test "$0" = feature-management/feature'`
	}
	_, err = runFMWriteWith(t, srv, config.SafetyLevelReadWriteAll, kindCheck, newApplyFMTestCmd(), "feature", "-f", path)
	require.NoError(t, err)
	require.Len(t, srv.puts, 2)

	prev := SetCapabilities(Capabilities{})
	t.Cleanup(func() { SetCapabilities(prev) })
	_, err = runFMWriteWith(t, srv, config.SafetyLevelReadWriteAll, rejecting, newApplyFMTestCmd(), "feature", "-f", path)
	var capErr *CapabilityError
	require.True(t, errors.As(err, &capErr), "err = %v", err)
	require.Len(t, srv.puts, 2)
}

// A split in an applied file is a validation error, as it is on create.
func TestFMApplyFeatureTargeting_SplitIsAValidationError(t *testing.T) {
	path := writeFMApplyFile(t, "enabled: true\ntargeting: {rules: [{serve: [{variantKey: on, percentage: 50}, {variantKey: off, percentage: 50}]}]}\n")
	srv := newFMWriteServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newApplyFMTestCmd(), "feature-targeting", "new-checkout", "-s", "production", "-f", path, "--force")
	require.ErrorContains(t, err, "variant splits aren't supported")
	require.Equal(t, "validation_error", errorToDetail(context.Background(), err).Code)
	require.Empty(t, srv.puts)
}

// newApplyFMTestCmd is a fresh apply fm group whose leaves have --dry-run,
// bound as dryRunCommands binds the singleton's.
func newApplyFMTestCmd() *cobra.Command {
	c := newApplyFMCmd()
	for _, leaf := range c.Commands() {
		leaf.Flags().BoolVar(&gFlags.dryRun, "dry-run", false, dryRunUsage)
	}
	return c
}

// A dry run of either typed apply passes CheckSafety's exemption in a readonly
// context and sends no write; the same run without it is refused.
func TestFMApply_DryRunGoesThroughCheckSafety(t *testing.T) {
	path := writeFMApplyFile(t, fmApplyFeatureYAML)
	srv := newFMFeatureServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadOnly, newApplyFMTestCmd(), "feature", "-f", path)
	require.Error(t, err)
	require.Empty(t, srv.puts)

	tpath := writeFMApplyFile(t, "enabled: true\ntargeting: {rules: []}\n")
	tsrv := newFMWriteServer(t)
	_, err = runFMWrite(t, tsrv, config.SafetyLevelReadOnly, newApplyFMTestCmd(), "feature-targeting", "new-checkout", "-s", "production", "-f", tpath, "--dry-run", "--force")
	require.NoError(t, err)
	require.Empty(t, tsrv.puts)
	_, err = runFMWrite(t, tsrv, config.SafetyLevelReadOnly, newApplyFMTestCmd(), "feature-targeting", "new-checkout", "-s", "production", "-f", tpath, "--force")
	require.Error(t, err)
	require.Empty(t, tsrv.puts)

	for _, c := range []*cobra.Command{applyFMFeatureCmd, applyFMFeatureTargetingCmd} {
		require.Contains(t, dryRunCommands, c, c.Name())
	}
}
