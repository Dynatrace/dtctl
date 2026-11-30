package stability

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// Below 1.0 the version number cannot announce a break, so the deprecation
// record is the whole notice a caller gets. These are the ways it can fail to
// be one.
func TestDeprecationLint(t *testing.T) {
	tests := []struct {
		name    string
		dep     Deprecation
		wantErr string
	}{
		{
			name: "a complete record two minors out",
			dep:  Deprecation{Since: "0.39.0", RemoveIn: "0.41.0", Replacement: "get workflows"},
		},
		{
			name: "further out than the window is fine",
			dep:  Deprecation{Since: "0.39.0", RemoveIn: "1.0.0"},
		},
		{
			name:    "no since-version",
			dep:     Deprecation{RemoveIn: "0.41.0"},
			wantErr: "deprecated without a since-version",
		},
		{
			name:    "no removal version",
			dep:     Deprecation{Since: "0.39.0"},
			wantErr: "deprecated without a remove-in version",
		},
		{
			name:    "removal in the very next release",
			dep:     Deprecation{Since: "0.39.0", RemoveIn: "0.40.0"},
			wantErr: "at least 2 minor releases after the deprecation",
		},
		{
			name:    "removal in the same release that deprecates it",
			dep:     Deprecation{Since: "0.39.0", RemoveIn: "0.39.0"},
			wantErr: "at least 2 minor releases after the deprecation",
		},
		{
			name:    "removal before the deprecation",
			dep:     Deprecation{Since: "0.41.0", RemoveIn: "0.39.0"},
			wantErr: "at least 2 minor releases after the deprecation",
		},
		{
			name:    "a patch bump is not a window",
			dep:     Deprecation{Since: "0.39.0", RemoveIn: "0.39.1"},
			wantErr: "at least 2 minor releases after the deprecation",
		},
		{
			name:    "an unparseable version",
			dep:     Deprecation{Since: "0.39", RemoveIn: "0.41.0"},
			wantErr: "deprecation versions must be X.Y.Z",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := &cobra.Command{Use: "dtctl"}
			child := &cobra.Command{Use: "get", RunE: func(*cobra.Command, []string) error { return nil }}
			MarkStable(child)
			Deprecate(child, tt.dep)
			root.AddCommand(child)

			var found []string
			for _, err := range Lint(root) {
				found = append(found, err.Error())
			}
			joined := strings.Join(found, "\n")

			if tt.wantErr == "" {
				require.Empty(t, found, "expected a clean lint")
				return
			}
			require.Contains(t, joined, tt.wantErr)
			require.Contains(t, joined, "get", "the problem must name the command")
		})
	}
}

// A deprecation records a removal date; it must not read as a demotion. The
// command stays stable and satisfies a stable floor right up to the removal.
func TestDeprecationDoesNotChangeTheTier(t *testing.T) {
	cmd := &cobra.Command{Use: "get"}
	MarkStable(cmd)
	Deprecate(cmd, Deprecation{Since: "0.39.0", RemoveIn: "0.41.0"})

	require.Equal(t, Stable, Of(cmd))
	require.Equal(t, Stable, Effective(cmd))
}

// A flag's deprecation is held to the same window as a command's, and the
// problem names the flag so the author knows which record to fix.
func TestFlagDeprecationLint(t *testing.T) {
	for _, tt := range []struct {
		name    string
		dep     Deprecation
		wantErr []string
	}{
		{name: "two minors out", dep: Deprecation{Since: "0.48.0", RemoveIn: "0.50.0", Replacement: "--new"}},
		{name: "one minor out", dep: Deprecation{Since: "0.48.0", RemoveIn: "0.49.0"}, wantErr: []string{"at least 2 minor releases"}},
		{name: "no removal version", dep: Deprecation{Since: "0.48.0"}, wantErr: []string{"without a remove-in version"}},
		{name: "no since-version", dep: Deprecation{RemoveIn: "0.50.0"}, wantErr: []string{"without a since-version"}},
		{
			// The record exists even with no versions in it, so the lint
			// sees it and rejects it rather than mistaking it for no record.
			name:    "an empty record",
			dep:     Deprecation{},
			wantErr: []string{"without a since-version", "without a remove-in version"},
		},
		{
			name:    "a replacement alone is still an empty schedule",
			dep:     Deprecation{Replacement: "--new"},
			wantErr: []string{"without a since-version", "without a remove-in version"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := &cobra.Command{Use: "dtctl"}
			child := &cobra.Command{Use: "get", RunE: func(*cobra.Command, []string) error { return nil }}
			child.Flags().String("old", "", "")
			MarkStable(child)
			DeprecateFlag(child, "old", tt.dep)
			root.AddCommand(child)

			_, ok := FlagDeprecationOf(child.Flags().Lookup("old"))
			require.True(t, ok, "DeprecateFlag always leaves a record")

			var found []string
			for _, err := range Lint(root) {
				found = append(found, err.Error())
			}
			if len(tt.wantErr) == 0 {
				require.Empty(t, found)
				return
			}
			joined := strings.Join(found, "\n")
			for _, want := range tt.wantErr {
				require.Contains(t, joined, want)
			}
			require.Contains(t, joined, "get --old", "the problem must name the flag")
		})
	}
}

// DeprecateFlag leaves a record the manifest renders, and also sets pflag's
// deprecation, which hides the flag from help, warns when it is used and is
// what DTCTL_NO_DEPRECATED refuses. The flag keeps its tier.
func TestDeprecateFlagRecordsAndMarks(t *testing.T) {
	root := &cobra.Command{Use: "dtctl"}
	child := &cobra.Command{Use: "get", RunE: func(*cobra.Command, []string) error { return nil }}
	child.Flags().String("old", "", "")
	child.Flags().String("new", "", "")
	MarkStable(child)
	DeprecateFlag(child, "old", Deprecation{Since: "0.48.0", RemoveIn: "0.50.0", Replacement: "--new"})
	root.AddCommand(child)

	f := child.Flags().Lookup("old")
	d, ok := FlagDeprecationOf(f)
	require.True(t, ok)
	require.Equal(t, Deprecation{Since: "0.48.0", RemoveIn: "0.50.0", Replacement: "--new"}, d)
	require.Equal(t, "since 0.48.0, removal planned in 0.50.0; use --new instead", f.Deprecated)
	require.True(t, f.Hidden)
	require.Equal(t, Stable, EffectiveFlag(child, "old"))
	require.Empty(t, Lint(root))

	_, ok = FlagDeprecationOf(child.Flags().Lookup("new"))
	require.False(t, ok, "an untouched flag has no record")

	manifest := Manifest(root)
	require.Regexp(t, `(?m)^  --old +stable  deprecated 0\.48\.0 → remove 0\.50\.0, use `+"`--new`"+`$`, manifest)

	// A missing flag is a silent no-op, as MarkFlag is.
	DeprecateFlag(child, "absent", Deprecation{Since: "0.48.0", RemoveIn: "0.50.0"})
}

// A renamed command keeps its old name as a hidden, deprecated copy built from
// the same constructor: same flags, same body, its own manifest line with the
// removal date, and nothing that resolves to the new name.
func TestDeprecatedAlias(t *testing.T) {
	ran := ""
	build := func() *cobra.Command {
		c := &cobra.Command{
			Use:     "monitoring-configs [id]",
			Aliases: []string{"monitoring-config"},
			RunE:    func(c *cobra.Command, _ []string) error { ran = c.CalledAs(); return nil },
		}
		c.Flags().Int("limit", 0, "")
		MarkStable(c)
		return c
	}
	root := &cobra.Command{Use: "dtctl"}
	get := &cobra.Command{Use: "get"}
	MarkStable(get)
	root.AddCommand(get)
	get.AddCommand(build(), DeprecatedAlias(build, "monitoring",
		Deprecation{Since: "0.48.0", RemoveIn: "0.50.0", Replacement: "get monitoring-configs"}))

	old, _, err := root.Find([]string{"get", "monitoring"})
	require.NoError(t, err)
	require.Equal(t, "monitoring [id]", old.Use)
	require.Empty(t, old.Aliases, "the old name must not claim the new name's aliases")
	require.True(t, old.Hidden)
	require.NotNil(t, old.Flags().Lookup("limit"), "the old name keeps every flag")
	d, ok := DeprecationOf(old)
	require.True(t, ok)
	require.Equal(t, "get monitoring-configs", d.Replacement)
	require.Equal(t, Stable, Effective(old), "a deprecation is not a demotion")

	require.Empty(t, Lint(root))
	manifest := Manifest(root)
	require.Contains(t, manifest, "get monitoring")
	require.Regexp(t, "(?m)^get monitoring +stable  deprecated 0\\.48\\.0 → remove 0\\.50\\.0, use `get monitoring-configs`$", manifest)
	require.Regexp(t, `(?m)^get monitoring-configs +stable$`, manifest)

	root.SetArgs([]string{"get", "monitoring", "--limit", "1"})
	require.NoError(t, root.Execute())
	require.Equal(t, "monitoring", ran)
}

// An empty record still gives pflag a message: pflag refuses an empty one,
// which would leave the flag recorded as deprecated but neither hidden nor
// warning.
func TestDeprecateFlagWithAnEmptyRecordStillMarks(t *testing.T) {
	cmd := &cobra.Command{Use: "get"}
	cmd.Flags().String("old", "", "")
	DeprecateFlag(cmd, "old", Deprecation{})
	f := cmd.Flags().Lookup("old")
	require.NotEmpty(t, f.Deprecated)
	require.True(t, f.Hidden)
}

// A bare MarkDeprecated warns and hides the flag but leaves no record, so the
// manifest would show it as plain stable and its removal would fail the
// compat check. The build refuses it.
func TestRawMarkDeprecatedOnAFlagFailsLint(t *testing.T) {
	root := &cobra.Command{Use: "dtctl"}
	root.PersistentFlags().String("legacy", "", "")
	_ = root.PersistentFlags().MarkDeprecated("legacy", "use --new instead")
	child := &cobra.Command{Use: "get", RunE: func(*cobra.Command, []string) error { return nil }}
	child.Flags().String("old", "", "")
	_ = child.Flags().MarkDeprecated("old", "use --new instead")
	MarkStable(child)
	root.AddCommand(child)

	var found []string
	for _, err := range Lint(root) {
		found = append(found, err.Error())
	}
	joined := strings.Join(found, "\n")
	require.Contains(t, joined, "get --old: deprecated with MarkDeprecated but has no deprecation record")
	require.Contains(t, joined, "(global) --legacy: deprecated with MarkDeprecated but has no deprecation record")
	require.Contains(t, joined, `stability.DeprecateFlag(cmd, "old"`)
}

// A deprecated global flag is hidden by pflag but still accepted by every
// command until it is removed, so the manifest keeps it in the (global) group
// with its record instead of dropping it -- which would read as a withdrawal.
// A command's own persistent flag is deprecated through the same call.
func TestDeprecatedPersistentFlagsStayInTheManifest(t *testing.T) {
	root := &cobra.Command{Use: "dtctl"}
	root.PersistentFlags().String("legacy", "", "")
	root.PersistentFlags().String("shim", "", "")
	_ = root.PersistentFlags().MarkHidden("shim")
	MarkFlagStable(root, "legacy")
	DeprecateFlag(root, "legacy", Deprecation{Since: "0.48.0", RemoveIn: "0.50.0"})

	group := &cobra.Command{Use: "get"}
	group.PersistentFlags().String("scope", "", "")
	MarkStable(group)
	DeprecateFlag(group, "scope", Deprecation{Since: "0.48.0", RemoveIn: "0.50.0"})
	root.AddCommand(group)

	require.NotEmpty(t, group.PersistentFlags().Lookup("scope").Deprecated)
	require.Empty(t, Lint(root))

	manifest := Manifest(root)
	require.Regexp(t, `(?m)^  --legacy +stable  deprecated 0\.48\.0 → remove 0\.50\.0  \(declared\)$`, manifest)
	require.Regexp(t, `(?m)^  --scope +stable  deprecated 0\.48\.0 → remove 0\.50\.0$`, manifest)
	require.NotContains(t, manifest, "--shim", "a hidden, undeprecated global flag stays out")
}
