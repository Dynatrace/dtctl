package cmd

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/auth"
	"github.com/Dynatrace/dtctl/internal/diff"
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
				return deployDryRun(cmd, workflowID, wf, draft)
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

// deployDryRun previews a deploy: what the draft changes in the live workflow,
// field by field, or, on a first deploy, what goes live. The envelope's
// payload carries the whole draft, so an agent sees exactly what would be
// deployed without a second call.
func deployDryRun(cmd *cobra.Command, workflowID string, live, draft *workflow.Workflow) error {
	report := newDryRunReport(cmd).
		Linef("Dry run: would deploy the draft of workflow %q", draft.Title).
		Detail("id", "%s", workflowID).
		Detail("title", "%s", draft.Title)
	if raw, err := json.Marshal(draft); err == nil {
		report.Payload(raw)
	}
	if by, _ := draft.ModificationInfo["lastModifiedBy"].(string); by != "" {
		report.Field("Last modified by", "%s", by)
	}
	if at, _ := draft.ModificationInfo["lastModifiedTime"].(string); at != "" {
		report.Field("Last modified", "%s", at)
	}

	if !live.IsDeployed {
		report.Field("Replaces", "nothing (first deploy)")
		names := make([]string, 0, len(draft.Tasks))
		for name := range draft.Tasks {
			names = append(names, name)
		}
		sort.Strings(names)
		report.Field("Tasks", "%d (%s)", len(names), strings.Join(names, ", "))
		trigger := draft.TriggerType
		if trigger == "" {
			trigger = "none (runs on demand)"
		}
		report.Field("Trigger", "%s", trigger)
	} else {
		report.Field("Replaces", "the live workflow %q", live.Title)
		left, err := deployComparable(live)
		if err != nil {
			return err
		}
		right, err := deployComparable(draft)
		if err != nil {
			return err
		}
		result, err := diff.NewDiffer(diff.DiffOptions{Format: diff.DiffFormatSemantic}).Compare(left, right, "live", "draft")
		if err != nil {
			return err
		}
		if !result.HasChanges {
			report.Field("Changes", "none (the draft equals the live workflow)")
		} else {
			report.Field("Changes", "%d modified, %d added, %d removed",
				result.Summary.Modified, result.Summary.Added, result.Summary.Removed)
			for _, ch := range result.Changes {
				switch ch.Operation {
				case diff.ChangeOpAdd:
					report.Linef("  + %s: %s", ch.Path, deployPreviewValue(ch.NewValue))
				case diff.ChangeOpRemove:
					report.Linef("  - %s: %s", ch.Path, deployPreviewValue(ch.OldValue))
				default:
					report.Linef("  ~ %s: %s → %s", ch.Path, deployPreviewValue(ch.OldValue), deployPreviewValue(ch.NewValue))
				}
			}
		}
	}
	return report.
		Linef("Run 'dtctl get workflow %s --draft' to see the full draft", workflowID).
		Print()
}

// deployReadOnlyFields are the fields the server sets and a deploy does not
// change; they differ between a workflow and its draft without anything being
// deployed.
var deployReadOnlyFields = []string{"id", "isDeployed", "owner", "ownerType", "isPrivate", "triggerType", "modificationInfo", "lastExecution"}

// deployComparable is w as plain JSON values without its read-only fields. A
// draft is decoded with exact numbers and the live workflow is not, so both go
// through the same plain decode to compare equal where they are.
func deployComparable(w *workflow.Workflow) (map[string]interface{}, error) {
	raw, err := json.Marshal(w)
	if err != nil {
		return nil, err
	}
	var m map[string]interface{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	for _, f := range deployReadOnlyFields {
		delete(m, f)
	}
	return m, nil
}

// deployPreviewValue renders one changed value on a line: strings quoted,
// structures as compact JSON, cut at 200 characters (a script or a long query
// would drown the preview; the payload and 'get workflow --draft' have it
// whole).
func deployPreviewValue(v interface{}) string {
	var s string
	if str, ok := v.(string); ok {
		s = fmt.Sprintf("%q", str)
	} else {
		s = compactJSON(v)
	}
	const limit = 200
	if r := []rune(s); len(r) > limit {
		s = string(r[:limit]) + "…"
	}
	return s
}

func init() {
	rootCmd.AddCommand(deployCmd)
	deployCmd.AddCommand(deployWorkflowCmd)
}
