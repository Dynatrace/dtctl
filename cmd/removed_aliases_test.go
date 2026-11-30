package cmd

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/pkg/suggest"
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

			err = requireSubcommand(verb, []string{alias, "x"})
			var cmdErr *suggest.CommandError
			require.True(t, errors.As(err, &cmdErr), "got %v", err)
			require.Contains(t, cmdErr.Message, "alias removed")
			require.NotNil(t, cmdErr.Suggestion)
			require.Equal(t, to, cmdErr.Suggestion.Value)
			require.Equal(t, []string{"dtctl " + verbName + " " + to + " x"}, cmdErr.Runnable)
		})
	}
}
