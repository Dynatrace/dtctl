package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/pkg/output"
	"github.com/Dynatrace/dtctl/pkg/resources/slo"
	"github.com/Dynatrace/dtctl/pkg/safety"
	"github.com/Dynatrace/dtctl/pkg/stability"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// getSLOsCmd retrieves SLOs
var getSLOsCmd = newGetSLOsCmd()

func newGetSLOsCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "slos [id]",
		Short: "Get service-level objectives",
		Long: `Get service-level objectives.

Examples:
  # List all SLOs
  dtctl get slos

  # Get a specific SLO
  dtctl get slo <slo-id>

  # Filter SLOs by name
  dtctl get slos --filter "name contains 'production'"

  # Output as JSON
  dtctl get slos -o json
`,
		Args: maximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectFiltersWithID(cmd, args, "filter", "limit"); err != nil {
				return err
			}
			filter, _ := cmd.Flags().GetString("filter")

			_, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}

			handler := slo.NewHandler(c)

			// Get specific SLO if ID provided
			if len(args) > 0 {
				s, err := handler.Get(args[0])
				if err != nil {
					return err
				}
				return printer.Print(s)
			}

			// List all SLOs
			chunk := getChunkSize(cmdContext(cmd))
			slos, err := fetchList(cmdContext(cmd),
				func(ctx context.Context, start httpclient.Cursor, limit int) (httpclient.PageResult[slo.SLO], error) {
					return handler.ListPage(ctx, filter, chunk, start, limit)
				},
				func() ([]slo.SLO, error) {
					list, err := handler.List(filter, chunk)
					if err != nil {
						return nil, err
					}
					return list.SLOs, nil
				})
			if err != nil {
				return err
			}

			// A definition is not a status; point at exec slo.
			if ap := enrichAgent(printer, "get", "slo"); ap != nil && len(slos) > 0 {
				ap.SetSuggestions([]string{sloEvaluateAdvice})
			}
			return printer.PrintList(slos)
		},
	}
	withResourceAliases(c, "slo")
	c.Flags().String("filter", "", "Filter SLOs by a server-side expression (e.g., \"name contains 'production'\")")
	stability.MarkStable(c)
	return c
}

// sloEvaluateAdvice says how to get an SLO's status from its definition.
const sloEvaluateAdvice = "these are SLO definitions (targets), not their status — evaluate each with 'dtctl exec slo <id>' for its current value, status and error budget"

// getSLOTemplatesCmd retrieves SLO templates
var getSLOTemplatesCmd = newGetSLOTemplatesCmd()

func newGetSLOTemplatesCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "slo-templates [id]",
		Aliases: []string{"slo-template"},
		Short:   "Get SLO objective templates",
		Long: `Get SLO objective templates.

Examples:
  # List all SLO templates
  dtctl get slo-templates

  # Get a specific template
  dtctl get slo-template <template-id>

  # Filter templates
  dtctl get slo-templates --filter "builtIn==true"

  # Output as JSON
  dtctl get slo-templates -o json
`,
		Args: maximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectFiltersWithID(cmd, args, "filter", "limit"); err != nil {
				return err
			}
			filter, _ := cmd.Flags().GetString("filter")

			_, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}

			handler := slo.NewHandler(c)

			// Get specific template if ID provided
			if len(args) > 0 {
				t, err := handler.GetTemplate(args[0])
				if err != nil {
					return err
				}
				return printer.Print(t)
			}

			// List all templates
			list, err := handler.ListTemplates(filter)
			if err != nil {
				return err
			}

			return printer.PrintList(list.Items)
		},
	}
	c.Flags().String("filter", "", "Filter templates (e.g., \"builtIn==true\")")
	stability.MarkStable(c)
	return c
}

// deleteSLOCmd deletes an SLO
var deleteSLOCmd = newDeleteSLOCmd()

func newDeleteSLOCmd() *cobra.Command {
	var forceDelete bool
	c := &cobra.Command{
		Use:   "slo <slo-id>",
		Short: "Delete a service-level objective",
		Long: `Delete a service-level objective by ID.

Examples:
  # Delete an SLO
  dtctl delete slo <slo-id>

  # Delete without confirmation
  dtctl delete slo <slo-id> -y
`,
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sloID := args[0]

			_, c, err := setupWithSafety(cmdContext(cmd), safety.OperationDelete)
			if err != nil {
				return err
			}

			handler := slo.NewHandler(c)

			// Get current version for optimistic locking
			s, err := handler.Get(sloID)
			if err != nil {
				return err
			}

			if dryRun(cmdContext(cmd)) {
				return deleteDryRun(cmd, "SLO", s.Name, sloID)
			}

			// Confirm deletion unless --force or --plain
			if !forceDelete && !plainMode(cmdContext(cmd)) {
				if !confirmDeletion(cmdContext(cmd), "SLO", s.Name, sloID) {
					fmt.Fprintln(currentStdout(cmdContext(cmd)), "Deletion cancelled")
					return nil
				}
			}

			if err := handler.Delete(sloID, s.Version); err != nil {
				return err
			}

			output.FprintSuccess(currentStderr(cmdContext(cmd)), "SLO %q deleted", s.Name)
			return nil
		},
	}
	withResourceAliases(c, "slo")
	c.Flags().BoolVarP(&forceDelete, "yes", "y", false, "Skip confirmation prompt")
	markPrompts(c, "yes", "dry-run")
	stability.MarkStable(c)
	return c
}

func init() {
	// SLO flags
	// Delete confirmation flags
}

// Declared stable: the invocation and output contract of these commands is
// additive-only. Stable is never implied -- see AGENTS.md "Stability Tiers".
func init() {
}
