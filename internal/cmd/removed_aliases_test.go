package cmd

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/client"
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
		// Echoed values are shell-escaped: pasting the correction must not
		// run what a value spells, and an empty value stays one word.
		{[]string{"--context", "$(touch${IFS}/tmp/pwn)", "get", "az"},
			"dtctl --context '$(touch${IFS}/tmp/pwn)' get analyzers --agent"},
		{[]string{"--context", "", "describe", "set", "a;b"},
			"dtctl --context '' describe settings 'a;b' --agent"},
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

// TestRemovedAliasYieldsToSurfaceGuards: a profile, a blocked command or
// another surface mask answers before the hint, in Run and in Parse, so the
// hint never names a command the caller's surface hides.
func TestRemovedAliasYieldsToSurfaceGuards(t *testing.T) {
	queryProfile := map[string]string{"DTCTL_PROFILE": "query"}
	cases := []struct {
		name     string
		argv     []string
		opts     RunOptions
		wantCode string // "" = the alias hint is expected
	}{
		{"blocked verb", []string{"get", "az"},
			RunOptions{BlockedCommands: map[string]string{"get": "not here"}}, "unsupported_in_service"},
		{"masked verb", []string{"delete", "filter-segment", "seg-1"},
			RunOptions{Env: queryProfile}, "profile_blocked"},
		{"masked target", []string{"exec", "cp", "hello"},
			RunOptions{Env: queryProfile}, "unknown_command"},
		{"allowed target", []string{"get", "az"}, RunOptions{Env: queryProfile}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			isolatedConfig(t, "contexts: []\n")
			t.Setenv("DTCTL_PROFILE", "")
			var stdout bytes.Buffer
			opts := tc.opts
			opts.Stdout = &stdout
			opts.Stderr = &bytes.Buffer{}
			require.NotZero(t, Run(append(tc.argv, "--agent"), opts))
			var env removedAliasEnvelope
			require.NoError(t, json.Unmarshal(stdout.Bytes(), &env), stdout.String())

			_, perr := Parse(tc.argv, ParseOptions{Env: tc.opts.Env, BlockedCommands: tc.opts.BlockedCommands})
			var pe *ParseError
			require.ErrorAs(t, perr, &pe)

			if tc.wantCode == "" {
				require.Contains(t, env.Error.Message, "alias removed")
				require.Contains(t, pe.Message, "alias removed")
				return
			}
			require.Equal(t, tc.wantCode, env.Error.Code, env.Error.Message)
			require.NotContains(t, env.Error.Message, "alias removed")
			require.Equal(t, tc.wantCode, pe.Code, pe.Message)
			require.NotContains(t, pe.Message, "alias removed")
			for _, s := range append(env.Error.Suggestions, pe.Suggestions...) {
				require.NotContains(t, s, "copilot", "the hint must not name a masked command")
			}
		})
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

// TestRenamedCommandsPointToTheirNewName checks each command name #850
// replaced: the old name no longer resolves under its parent (no deprecated
// alias survives), the new name does, and typing the old one is answered
// with the caller's own line using the new name, flags kept, including under
// a provider (`get aws monitoring`) and with a flag only the old command had.
func TestRenamedCommandsPointToTheirNewName(t *testing.T) {
	for key, to := range renamedCommands {
		t.Run(key, func(t *testing.T) {
			words := strings.Fields(key)
			old := words[len(words)-1]
			parent, rest, err := rootCmd.Find(words[:len(words)-1])
			require.NoError(t, err)
			require.Empty(t, rest)
			require.Equal(t, strings.Join(words[:len(words)-1], " "), commandPathRelative(parent, rootCmd))

			var target bool
			for _, sub := range parent.Commands() {
				require.False(t, sub.Name() == old || slices.Contains(sub.Aliases, old),
					"%s still resolves to %s", key, sub.CommandPath())
				target = target || sub.Name() == to
			}
			require.True(t, target, "%s points to %q, which is not a %s command", key, to, parent.CommandPath())

			argv := append(slices.Clone(words), "x", "--context", "staging")
			env := runRemovedAlias(t, argv...)
			require.Contains(t, env.Error.Message, "renamed")
			want := "dtctl " + strings.Join(words[:len(words)-1], " ") + " " + to + " x --context staging --agent"
			require.Contains(t, env.Error.Suggestions, want)
		})
	}

	// A flag the parent does not know must not beat the hint.
	env := runRemovedAlias(t, "get", "wfe-task-result", "exec-1", "--task", "t1")
	require.Contains(t, env.Error.Suggestions,
		"dtctl get workflow-execution-task-result exec-1 --task t1 --agent")
}
