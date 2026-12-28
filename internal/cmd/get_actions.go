package cmd

import (
	"fmt"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/resources/appengine"
	"github.com/Dynatrace/dtctl/internal/stability"
)

// actionsSince is the release that moved the action resource out of the
// development tier, once the registry's /actions API was released.
const actionsSince = "0.50.0"

var getActionsCmd = newGetActionsCmd()

func newGetActionsCmd() *cobra.Command {
	var (
		getActionsAppFilter string
		getActionsName      string
		getActionsFilter    string
	)
	c := &cobra.Command{
		Use:     "actions [app-id:action-name]",
		Aliases: []string{"action"},
		Short:   "Get App Engine actions",
		Long: `Get app actions from installed apps.

Actions are declared in an app's manifest and describe the operations the
app exposes, for example to workflow tasks.

--name is a whitespace-separated list of search terms, matched
case-insensitively against the app id and name and the action name, title and
description. Each additional term narrows the result further.

--filter is a raw AppRegistry filter expression on app.id and the action's
fields (action.<field>, nested paths included), sent to the API verbatim. Combined with
--name, an action must match both. Both are limited to 256 characters.

Examples:
  # List all actions across all apps
  dtctl get actions

  # List actions for a specific app
  dtctl get actions --app dynatrace.automations

  # Search actions -- each term must match, so terms narrow the result
  dtctl get actions --name jira
  dtctl get actions --name 'jira create'

  # Filter on action fields, nested ones included
  dtctl get actions --filter "not (action.tool.inputSchema is-empty)"
  dtctl get actions --filter "action.name starts-with 'jira-'"

  # Action fields are JSON-typed: quote the value, even for a boolean
  dtctl get actions --filter "action.stateful = 'true'"

  # Search and filter together
  dtctl get actions --name jira --filter "not (action.tool.inputSchema is-empty)"

  # Get a specific action
  dtctl get action dynatrace.automations:execute-dql-query

  # Output as JSON
  dtctl get actions -o json

  # Wide output (adds description, stateful and approval flags)
  dtctl get actions -o wide
`,
		Args: maximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateGetActionsInput(cmd, args); err != nil {
				return err
			}

			_, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}

			handler := appengine.NewHandler(c)

			if len(args) > 0 {
				action, err := handler.GetAction(args[0])
				if err != nil {
					return err
				}
				return printer.Print(action)
			}

			actions, err := handler.ListActions(appengine.ListActionsOptions{
				AppID:  getActionsAppFilter,
				Query:  getActionsName,
				Filter: getActionsFilter,
			})
			if err != nil {
				return err
			}

			return printer.PrintList(actions)
		},
	}
	c.Flags().StringVar(&getActionsAppFilter, "app", "", "filter by app ID")
	c.Flags().StringVar(&getActionsName, "name", "", "search terms, matched against action name, title, description and app id and name")
	c.Flags().StringVar(&getActionsFilter, "filter", "", "raw AppRegistry filter expression, e.g. \"not (action.tool.inputSchema is-empty)\"")
	stability.Mark(c, stability.Experimental, actionsSince)
	return c
}

// validateGetActionsInput rejects input the command would otherwise ignore or
// the API would refuse, naming the flag the user typed.
func validateGetActionsInput(cmd *cobra.Command, args []string) error {
	if err := rejectFiltersWithID(cmd, args, "app", "name", "filter", "limit"); err != nil {
		return err
	}
	limits := []struct {
		flag string
		max  int
	}{
		{"name", appengine.MaxActionQueryLength},
		{"filter", appengine.MaxActionFilterLength},
	}
	for _, l := range limits {
		value, _ := cmd.Flags().GetString(l.flag)
		if n := utf8.RuneCountInString(value); n > l.max {
			return fmt.Errorf("--%s is %d characters, the maximum is %d", l.flag, n, l.max)
		}
	}
	return nil
}
