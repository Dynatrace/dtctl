package cmd

import (
	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/resources/appengine"
	"github.com/Dynatrace/dtctl/internal/stability"
)

// getFunctionsCmd retrieves App Engine functions
var getFunctionsCmd = newGetFunctionsCmd()

func newGetFunctionsCmd() *cobra.Command {
	var getFunctionsAppFilter string
	c := &cobra.Command{
		Use:     "functions [app-id/function-name]",
		Aliases: []string{"function", "fn", "func"},
		Short:   "Get App Engine functions",
		Long: `Get app functions from installed apps.

Functions are serverless backend functions exposed by installed apps.
Each function can be invoked using 'dtctl exec function'.

Examples:
  # List all functions across all apps
  dtctl get functions

  # List functions for a specific app
  dtctl get functions --app dynatrace.automations

  # Get a specific function
  dtctl get function dynatrace.automations/execute-dql-query

  # Output as JSON
  dtctl get functions -o json

  # Wide output (shows resumable status)
  dtctl get functions -o wide
`,
		Args: maximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectFiltersWithID(cmd, args, "app", "limit"); err != nil {
				return err
			}
			_, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}

			handler := appengine.NewHandler(c)

			// Get specific function if app-id/function-name provided
			if len(args) > 0 {
				function, err := handler.GetFunction(args[0])
				if err != nil {
					return err
				}
				return printer.Print(function)
			}

			// List functions
			functions, err := handler.ListFunctions(getFunctionsAppFilter)
			if err != nil {
				return err
			}

			return printer.PrintList(functions)
		},
	}
	c.Flags().StringVar(&getFunctionsAppFilter, "app", "", "filter by app ID")
	stability.MarkStable(c)
	return c
}

func init() {
}

// Declared stable: the invocation and output contract of this command is
// additive-only. Stable is never implied -- see AGENTS.md "Stability Tiers".
func init() {
}
