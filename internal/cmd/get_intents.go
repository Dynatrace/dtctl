package cmd

import (
	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/resources/appengine"
	"github.com/Dynatrace/dtctl/internal/stability"
)

// getIntentsCmd retrieves App Engine intents
var getIntentsCmd = newGetIntentsCmd()

func newGetIntentsCmd() *cobra.Command {
	var getIntentsAppFilter string
	c := &cobra.Command{
		Use:     "intents [app-id/intent-id]",
		Aliases: []string{"intent"},
		Short:   "Get App Engine intents",
		Long: `Get app intents from installed apps.

Intents enable inter-app communication by defining entry points
that apps expose for opening resources with contextual data.

Examples:
  # List all intents across all apps
  dtctl get intents

  # List intents for a specific app
  dtctl get intents --app dynatrace.distributedtracing

  # Get a specific intent
  dtctl get intent dynatrace.distributedtracing/view-trace

  # Output as JSON
  dtctl get intents -o json

  # Wide output (shows app ID and required properties)
  dtctl get intents -o wide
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

			handler := appengine.NewIntentHandler(c)

			// Get specific intent if app-id/intent-id provided
			if len(args) > 0 {
				intent, err := handler.GetIntent(args[0])
				if err != nil {
					return err
				}
				return printer.Print(intent)
			}

			// List intents
			intents, err := handler.ListIntents(getIntentsAppFilter)
			if err != nil {
				return err
			}

			return printer.PrintList(intents)
		},
	}
	c.Flags().StringVar(&getIntentsAppFilter, "app", "", "filter by app ID")
	stability.MarkStable(c)
	return c
}

func init() {
}

// Declared stable: the invocation and output contract of this command is
// additive-only. Stable is never implied -- see AGENTS.md "Stability Tiers".
func init() {
}
