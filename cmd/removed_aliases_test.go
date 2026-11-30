package cmd

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/pkg/client"
)

// TestRemovedAliasesPointToTheirCommand checks each alias removed in #851: it
// no longer resolves, and typing it names the command it used to reach rather
// than the closest spelling (`az` is one edit from `azure`).
func TestRemovedAliasesPointToTheirCommand(t *testing.T) {
	for key, to := range removedAliases {
		t.Run(key, func(t *testing.T) {
			verbName, alias, _ := strings.Cut(key, " ")
			verb, _, err := rootCmd.Find([]string{verbName})
			require.NoError(t, err)
			require.Equal(t, verbName, verb.Name())

			var target bool
			for _, sub := range verb.Commands() {
				require.False(t, sub.Name() == alias || slices.Contains(sub.Aliases, alias),
					"%s still resolves to %s", key, sub.CommandPath())
				target = target || sub.Name() == to
			}
			require.True(t, target, "%s points to %q, which is not a %s command", key, to, verbName)

			env := runRemovedAlias(t, verbName, alias, "x")
			require.Contains(t, env.Error.Message, "alias removed")
			require.Contains(t, env.Error.Suggestions, "dtctl "+verbName+" "+to+" x --agent")
		})
	}
}

// TestRemovedAliasCorrectionKeepsFlags runs real command lines: the hint must
// win over flag parsing (`create filter-segment -f` would otherwise fail on
// -f, `verify az` would print verify's help), and the runnable correction is
// the caller's argv with only the alias replaced, so --context and every other
// flag survive. Dropping --context would point a delete at the default
// environment.
func TestRemovedAliasCorrectionKeepsFlags(t *testing.T) {
	cases := []struct {
		argv []string
		want string
	}{
		{[]string{"--context", "staging", "delete", "filter-segment", "seg-1"},
			"dtctl --context staging delete segment seg-1 --agent"},
		{[]string{"delete", "--context=staging", "filter-segments", "seg-1", "-y"},
			"dtctl delete --context=staging segment seg-1 -y --agent"},
		{[]string{"create", "filter-segment", "-f", "segment.yaml"},
			"dtctl create segment -f segment.yaml --agent"},
		{[]string{"verify", "az", "dt.statistics.GenericForecastAnalyzer", "--context", "prod"},
			"dtctl verify analyzer dt.statistics.GenericForecastAnalyzer --context prod --agent"},
		{[]string{"-A", "get", "az"}, "dtctl -A get analyzers --agent"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.argv, " "), func(t *testing.T) {
			env := runRemovedAlias(t, tc.argv...)
			require.Contains(t, env.Error.Message, "alias removed")
			require.Equal(t, []string{tc.want}, env.Error.Suggestions[len(env.Error.Suggestions)-1:])
		})
	}
}

// TestRemovedAliasLeavesValidLinesAlone: the pre-scan only fires on the
// resource position, never on a flag value or a later argument that happens
// to spell a removed alias.
func TestRemovedAliasLeavesValidLinesAlone(t *testing.T) {
	for _, argv := range [][]string{
		{"get", "analyzers", "az"},
		{"get", "--output", "az", "analyzers"},
		{"get", "segments", "filter-segment"},
	} {
		require.Nil(t, removedAliasError(rootCmd, argv), "%v", argv)
	}
}

type removedAliasEnvelope struct {
	OK    bool `json:"ok"`
	Error struct {
		Code        string   `json:"code"`
		Message     string   `json:"message"`
		Suggestions []string `json:"suggestions"`
	} `json:"error"`
}

func runRemovedAlias(t *testing.T, argv ...string) removedAliasEnvelope {
	t.Helper()
	isolatedConfig(t, "contexts: []\n")
	var stdout, stderr bytes.Buffer
	code := Run(append(argv, "--agent"), RunOptions{Stdout: &stdout, Stderr: &stderr})
	require.Equal(t, client.ExitUsageError, code, "stdout=%s stderr=%s", stdout.String(), stderr.String())
	var env removedAliasEnvelope
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &env), "stdout=%s", stdout.String())
	require.False(t, env.OK)
	require.Equal(t, "unknown_command", env.Error.Code)
	return env
}
