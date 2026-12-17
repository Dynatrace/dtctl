package cmd

import (
	"fmt"

	"github.com/Dynatrace/dtctl/internal/apply"
	"github.com/Dynatrace/dtctl/internal/output"
)

// extractApplyBase extracts the embedded ApplyResultBase from any ApplyResult
// concrete type using a type switch. Returns nil if the type is unrecognized.
func extractApplyBase(result apply.ApplyResult) *apply.ApplyResultBase {
	switch r := result.(type) {
	case *apply.WorkflowApplyResult:
		return &r.ApplyResultBase
	case apply.WorkflowApplyResult:
		return &r.ApplyResultBase
	case *apply.SchedulingRuleApplyResult:
		return &r.ApplyResultBase
	case apply.SchedulingRuleApplyResult:
		return &r.ApplyResultBase
	case *apply.DashboardApplyResult:
		return &r.ApplyResultBase
	case apply.DashboardApplyResult:
		return &r.ApplyResultBase
	case *apply.NotebookApplyResult:
		return &r.ApplyResultBase
	case apply.NotebookApplyResult:
		return &r.ApplyResultBase
	case *apply.DocumentApplyResult:
		return &r.ApplyResultBase
	case apply.DocumentApplyResult:
		return &r.ApplyResultBase
	case *apply.SLOApplyResult:
		return &r.ApplyResultBase
	case apply.SLOApplyResult:
		return &r.ApplyResultBase
	case *apply.BucketApplyResult:
		return &r.ApplyResultBase
	case apply.BucketApplyResult:
		return &r.ApplyResultBase
	case *apply.SettingsApplyResult:
		return &r.ApplyResultBase
	case apply.SettingsApplyResult:
		return &r.ApplyResultBase
	case *apply.ConnectionApplyResult:
		return &r.ApplyResultBase
	case apply.ConnectionApplyResult:
		return &r.ApplyResultBase
	case *apply.MonitoringConfigApplyResult:
		return &r.ApplyResultBase
	case apply.MonitoringConfigApplyResult:
		return &r.ApplyResultBase
	case *apply.ExtensionConfigApplyResult:
		return &r.ApplyResultBase
	case apply.ExtensionConfigApplyResult:
		return &r.ApplyResultBase
	case *apply.SegmentApplyResult:
		return &r.ApplyResultBase
	case apply.SegmentApplyResult:
		return &r.ApplyResultBase
	case *apply.AnomalyDetectorApplyResult:
		return &r.ApplyResultBase
	case apply.AnomalyDetectorApplyResult:
		return &r.ApplyResultBase
	default:
		return nil
	}
}

// buildApplySuggestions returns agent-mode suggestions based on apply results.
func buildApplySuggestions(results []apply.ApplyResult) []string {
	if len(results) == 0 {
		return nil
	}

	// A draft dry run (DryRunResult has no base here) says what the real run
	// would write: the draft, never the live workflow.
	if dr, ok := results[0].(*apply.DryRunResult); ok && dr.Draft {
		return []string{"Dry run: nothing was written. Run without --dry-run to write the draft; the live workflow is not changed"}
	}

	// Determine the action from the first result
	base := extractApplyBase(results[0])
	if base == nil {
		return nil
	}

	// A custom document type (markdown, launchpad, acme:config) is no resource
	// of its own: its commands are the generic document ones, filtered by type.
	resource, listCmd := base.ResourceType, base.ResourceType
	if _, ok := results[0].(*apply.DocumentApplyResult); ok {
		resource, listCmd = "document", fmt.Sprintf("documents --type %s", base.ResourceType)
	}

	// A draft is read, run and deployed with --draft; describe and history show
	// the live workflow.
	if wf, ok := results[0].(*apply.WorkflowApplyResult); ok && wf.Draft {
		return []string{
			fmt.Sprintf("Read the draft with 'dtctl get workflow %s --draft'", base.ID),
			fmt.Sprintf("Run it with 'dtctl exec workflow %s --draft'", base.ID),
			fmt.Sprintf("Make it live with 'dtctl deploy workflow %s'", base.ID),
		}
	}

	switch base.Action {
	case apply.ActionCreated:
		return []string{
			fmt.Sprintf("Created successfully. Verify with 'dtctl describe %s %s'", resource, base.ID),
			fmt.Sprintf("Monitor with 'dtctl get %s --watch'", listCmd),
		}
	case apply.ActionUpdated:
		return []string{
			fmt.Sprintf("Updated successfully. Review history with 'dtctl history %s %s'", resource, base.ID),
			"Compare with 'dtctl diff' to verify changes",
		}
	case apply.ActionUnchanged:
		return []string{
			"No changes detected. The resource is already up to date.",
		}
	default:
		return nil
	}
}

// forwardApplyWarnings puts the warnings of apply results, such as an update
// that replaced changes made to a document since its file's version, in the
// agent envelope's context.warnings.
func forwardApplyWarnings(ap *output.AgentPrinter, results []apply.ApplyResult) {
	var warnings []string
	for _, r := range results {
		if base := extractApplyBase(r); base != nil && len(base.Warnings) > 0 {
			warnings = append(warnings, base.Warnings...)
		}
	}
	if len(warnings) > 0 {
		ap.SetWarnings(warnings)
	}
}
