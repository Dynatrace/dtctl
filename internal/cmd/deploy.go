package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/auth"
	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/resources/resolver"
	"github.com/Dynatrace/dtctl/internal/resources/workflow"
	"github.com/Dynatrace/dtctl/internal/safety"
	"github.com/Dynatrace/dtctl/internal/stability"
)

// deployCmd represents the deploy command
var deployCmd = newDeployCmd()

func newDeployCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "deploy",
		Short: "Deploy drafts to make them live",
		Long:  `Deploy the draft of a resource, replacing its live version.`,
		RunE:  requireSubcommand,
	}
	stability.Mark(c, stability.Experimental, "0.50.0")
	return c
}

// deployWorkflowCmd deploys the draft of a workflow
var deployWorkflowCmd = newDeployWorkflowCmd()

func newDeployWorkflowCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "workflow <workflow-id-or-name>",
		Aliases: []string{"workflows", "wf"},
		Short:   "Deploy a workflow's draft",
		Long: `Deploy the draft of a workflow, making it the live workflow.

A draft that no longer validates is rejected with the field errors. Create
drafts with 'dtctl apply workflow -f <file> --draft'.

Examples:
  # Deploy by ID
  dtctl deploy workflow a1b2c3d4-e5f6-7890-abcd-ef1234567890

  # Deploy by name
  dtctl deploy workflow "My Workflow"

  # Show what would be deployed
  dtctl deploy workflow "My Workflow" --dry-run
`,
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, c, err := setupClient(cmdContext(cmd))
			if err != nil {
				return err
			}

			res := resolver.NewResolver(c).WithWorkflowAdminAccess(adminAccessRequested(cmd))
			workflowID, err := res.ResolveID(resolver.TypeWorkflow, args[0])
			if err != nil {
				return err
			}

			handler := workflow.NewHandler(c).WithAdminAccess(adminAccessRequested(cmd))

			// Ownership and title come from the workflow; the draft shares both.
			wf, err := handler.Get(workflowID)
			if err != nil {
				return err
			}

			currentUserID, _ := c.CurrentUserID()
			ownership := safety.DetermineOwnership(wf.Owner, currentUserID)
			if err := checkSafety(cmdContext(cmd), cfg, safety.OperationUpdate, ownership); err != nil {
				return err
			}

			if dryRun(cmdContext(cmd)) {
				// Read the draft: a deployed workflow without one is a 404, and
				// a preview that succeeds there would promise a deploy that fails.
				draft, err := handler.GetDraft(workflowID)
				if err != nil {
					return err
				}
				replaces := "nothing (first deploy)"
				if wf.IsDeployed {
					replaces = fmt.Sprintf("the live workflow %q", wf.Title)
				}
				report := newDryRunReport(cmd).
					Linef("Dry run: would deploy the draft of workflow %q", draft.Title).
					Field("Replaces", "%s", replaces).
					Field("Tasks", "%d", len(draft.Tasks))
				if by, _ := draft.ModificationInfo["lastModifiedBy"].(string); by != "" {
					report.Field("Last modified by", "%s", by)
				}
				if at, _ := draft.ModificationInfo["lastModifiedTime"].(string); at != "" {
					report.Field("Last modified", "%s", at)
				}
				return report.
					Linef("Run 'dtctl get workflow %s --draft' to see the full draft", workflowID).
					Detail("id", "%s", workflowID).
					Detail("title", "%s", draft.Title).
					Print()
			}

			deployed, err := handler.DeployDraft(workflowID)
			if err != nil {
				return err
			}

			if agentMode(cmdContext(cmd)) {
				printer := newPrinterCtx(cmdContext(cmd))
				if ap := enrichAgent(printer, "deploy", "workflow"); ap != nil {
					ap.SetSuggestions([]string{
						fmt.Sprintf("Run 'dtctl exec workflow %s' to run the deployed workflow", workflowID),
					})
				}
				return printer.Print(map[string]string{
					"id":     workflowID,
					"title":  deployed.Title,
					"status": "deployed",
				})
			}

			output.FprintSuccess(currentStderr(cmdContext(cmd)), "Workflow %q deployed", deployed.Title)
			return nil
		},
	}
	// As new as the command, so it inherits the command's tier.
	addApplyTypedAdminAccessFlag(c, "a workflow", auth.WorkflowAdminScope)
	stability.Mark(c, stability.Experimental, "0.50.0")
	markResolvesUser(c)
	return c
}

func init() {
	rootCmd.AddCommand(deployCmd)
	deployCmd.AddCommand(deployWorkflowCmd)
}
