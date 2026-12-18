package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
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
	"github.com/Dynatrace/dtctl/internal/util/format"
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
				var liveRaw []byte
				if wf.IsDeployed {
					// Raw, so the comparison can decode its numbers exactly.
					if liveRaw, err = handler.GetRaw(workflowID); err != nil {
						return err
					}
				}
				return deployDryRun(cmd, workflowID, wf, liveRaw, draft)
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
func deployDryRun(cmd *cobra.Command, workflowID string, live *workflow.Workflow, liveRaw []byte, draft *workflow.Workflow) error {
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
		// Everything the deploy puts live, one setting a line, so the
		// preview shows the configuration and not only the task names.
		content, err := deployComparable(draft)
		if err != nil {
			return err
		}
		var leaves []deployLeaf
		collectDeployLeaves("", content, &leaves)
		report.Field("Goes live", "%d settings", len(leaves))
		for _, l := range leaves {
			report.Linef("  + %s: %s", l.path, deployPreviewValue(l.value))
		}
	} else {
		report.Field("Replaces", "the live workflow %q", live.Title)
		// The live workflow goes through the same struct as the draft, decoded
		// with exact numbers: compared raw, every field the struct drops or
		// omits when empty (throttle, guide, version, ...) reads as removed.
		dec := json.NewDecoder(bytes.NewReader(liveRaw))
		dec.UseNumber()
		var liveExact workflow.Workflow
		if err := dec.Decode(&liveExact); err != nil {
			return fmt.Errorf("parse live workflow: %w", err)
		}
		left, err := deployComparable(&liveExact)
		if err != nil {
			return err
		}
		right, err := deployComparable(draft)
		if err != nil {
			return err
		}
		result, err := diff.NewDiffer(diff.DiffOptions{Format: diff.DiffFormatSemantic, ExactNumbers: true}).Compare(left, right, "live", "draft")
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

// deployComparable is w as plain JSON values without its read-only
// fields. Numbers stay exact (json.Number, written canonically), so a change
// beyond float64 precision, 9007199254740992 to 9007199254740993, is a change.
func deployComparable(w *workflow.Workflow) (map[string]interface{}, error) {
	raw, err := json.Marshal(w)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]interface{}
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	for _, f := range deployReadOnlyFields {
		delete(m, f)
	}
	canonicalNumbers(m)
	return m, nil
}

// canonicalNumbers rewrites every json.Number in v in one spelling per value,
// so 1, 1.0 and 1e0, or 0.1 and 0.10, compare equal and only a different
// value is a change.
func canonicalNumbers(v interface{}) interface{} {
	switch t := v.(type) {
	case map[string]interface{}:
		for k, e := range t {
			t[k] = canonicalNumbers(e)
		}
	case []interface{}:
		for i, e := range t {
			t[i] = canonicalNumbers(e)
		}
	case json.Number:
		r, ok := new(big.Rat).SetString(t.String())
		if !ok {
			return t
		}
		if r.IsInt() {
			return json.Number(r.Num().String())
		}
		// A JSON number is a decimal literal, so its value has an exact
		// shortest decimal: 0.1, 0.10 and 1e-1 are all 0.1.
		return json.Number(format.ExactDecimal(r))
	}
	return v
}

// deployLeaf is one setting a first deploy puts live.
type deployLeaf struct {
	path  string
	value interface{}
}

// collectDeployLeaves flattens v into its settings, in key order: a non-empty
// object is descended into (paths spelled as the diff spells them,
// tasks.a.input.x), anything else, a list included, is one setting.
func collectDeployLeaves(path string, v interface{}, out *[]deployLeaf) {
	m, ok := v.(map[string]interface{})
	if !ok || len(m) == 0 {
		if path != "" {
			*out = append(*out, deployLeaf{path: path, value: v})
		}
		return
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p := k
		if path != "" {
			p = path + "." + k
		}
		collectDeployLeaves(p, m[k], out)
	}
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
