package cmd

import (
	"bytes"
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/pkg/stability"
)

// renamedCommands are the renames of #850: old path -> new path, with an
// argument that reaches the body. The old name stays as a deprecated alias
// until 0.50.0.
var renamedCommands = []struct {
	old, new string
	args     []string
}{
	{"get wfe-task-result", "get workflow-execution-task-result", []string{"exec-1", "--task", "t"}},
	{"edit setting", "edit settings", []string{"obj-1"}},
	{"describe hub-extensions", "describe hub-extension", []string{"ext-1"}},
	{"get aws monitoring", "get aws monitoring-configs", nil},
	{"get azure monitoring", "get azure monitoring-configs", nil},
	{"get gcp monitoring", "get gcp monitoring-configs", nil},
}

func findPath(t *testing.T, root *cobra.Command, path string) *cobra.Command {
	t.Helper()
	c, rest, err := root.Find(strings.Fields(path))
	require.NoError(t, err, path)
	require.Empty(t, rest, "%q does not resolve to a command", path)
	return c
}

func flagNames(c *cobra.Command) []string {
	var out []string
	c.LocalFlags().VisitAll(func(f *pflag.Flag) { out = append(out, f.Name) })
	sort.Strings(out)
	return out
}

// TestRenamedCommandsKeepTheirOldNameDeprecated pins each rename: the new name
// is the visible command, the old name a hidden copy with the same flags and a
// deprecation record naming the new path, and neither name resolves to the
// other's command through an alias.
func TestRenamedCommandsKeepTheirOldNameDeprecated(t *testing.T) {
	root := newCommandTree(withInvocation(context.Background(), &invocation{concurrent: true})).root
	for _, rc := range renamedCommands {
		t.Run(rc.old, func(t *testing.T) {
			newCmd := findPath(t, root, rc.new)
			oldCmd := findPath(t, root, rc.old)
			require.NotSame(t, newCmd, oldCmd)
			require.Equal(t, rc.new, stability.Path(newCmd, root))
			require.Equal(t, rc.old, stability.Path(oldCmd, root))

			require.False(t, newCmd.Hidden, "the new name is the one help shows")
			_, deprecated := stability.DeprecationOf(newCmd)
			require.False(t, deprecated)

			require.True(t, oldCmd.Hidden)
			d, ok := stability.DeprecationOf(oldCmd)
			require.True(t, ok, "%q has no deprecation record", rc.old)
			require.Equal(t, rc.new, d.Replacement)
			require.Empty(t, stability.Lint(oldCmd), "the record must pass the deprecation window")
			require.Equal(t, stability.Effective(newCmd), stability.Effective(oldCmd))
			require.Equal(t, flagNames(newCmd), flagNames(oldCmd), "the old name keeps every flag")

			oldName := strings.Fields(rc.old)[len(strings.Fields(rc.old))-1]
			require.NotContains(t, newCmd.Aliases, oldName)
		})
	}
}

// TestRenamedCommandsRefusedWithoutDeprecatedSurface checks that
// DTCTL_NO_DEPRECATED=1 refuses every old name before any request, naming the
// replacement, so one CI run finds all of them.
func TestRenamedCommandsRefusedWithoutDeprecatedSurface(t *testing.T) {
	isolatedConfig(t, safetyLevelConfig("https://env.example.invalid", "readwrite-all"))
	for _, rc := range renamedCommands {
		t.Run(rc.old, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			argv := append(append(strings.Fields(rc.old), rc.args...), "--no-agent")
			code := Run(argv, RunOptions{
				Stdout: &stdout, Stderr: &stderr,
				Env: map[string]string{"DTCTL_NO_DEPRECATED": "1"},
			})
			out := stdout.String() + stderr.String()
			require.NotZero(t, code, out)
			require.Contains(t, out, "accepts no deprecated surface")
			require.Contains(t, out, rc.new)
		})
	}
}

// TestRenamedCommandsReportTheReplacementsScopes: the catalog leaves hidden
// commands out, so without resolving the alias to its replacement the old name
// would report no scope requirement at all.
func TestRenamedCommandsReportTheReplacementsScopes(t *testing.T) {
	for _, rc := range renamedCommands {
		t.Run(rc.old, func(t *testing.T) {
			parse := func(path string) *ParseResult {
				res, err := Parse(append(strings.Fields(path), rc.args...), ParseOptions{})
				require.NoError(t, err, path)
				return res
			}
			oldRes, newRes := parse(rc.old), parse(rc.new)
			if !strings.HasSuffix(rc.new, "monitoring-configs") {
				// The cloud get commands have no catalog scope entry on
				// either name; the others must not lose theirs.
				require.NotEmpty(t, newRes.MinimumScopes, "the new name has a catalog entry")
				require.NotEqual(t, []string{"*"}, newRes.MaximumScopes, "the new name has a catalog entry")
			}
			require.Equal(t, newRes.MinimumScopes, oldRes.MinimumScopes)
			require.Equal(t, newRes.MaximumScopes, oldRes.MaximumScopes)
		})
	}
}
