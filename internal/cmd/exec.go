package cmd

import (
	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/commands"
	"github.com/Dynatrace/dtctl/internal/safety"
	"github.com/Dynatrace/dtctl/internal/stability"
)

// execCmd represents the exec command
var execCmd = newExecCmd()

func newExecCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "exec",
		Short: "Execute workflows, functions, analyzers, SLOs, and code-level profiling",
		Long: `Execute operations on the Dynatrace platform: run workflows, invoke
serverless functions, evaluate SLOs, chat with Davis CoPilot, preview
OpenPipeline processor definitions against sample records, or profile a
process at code level (which methods burn CPU, wait on locks or I/O, or
allocate memory).

For DQL queries, use 'dtctl query'.

Available operations:
  workflow (wf)           Trigger a workflow execution and poll for results
  function (fn, func)     Invoke an app function or run ad-hoc JavaScript
  analyzer                Run a Davis AI analyzer
  slo                     Evaluate a service-level objective
  copilot (chat)          Chat with Davis CoPilot interactively
  preview-processor       Preview an OpenPipeline processor against sample records
  preview-schedule-trigger  Preview the next executions of a workflow schedule
  preview-expression      Evaluate a workflow expression against a workflow
  profiling               Run a code-level profiling analysis (hotspots, memory; experimental)`,
		Example: `  # Execute a workflow and wait for completion
  dtctl exec workflow <workflow-id>

  # Execute a workflow with JSON input
  dtctl exec workflow <workflow-id> --input '{"foo":"bar", "baz":3}'

  # Invoke a serverless function
  dtctl exec function <app-id>/<function-name>

  # Evaluate an SLO
  dtctl exec slo <slo-id>

  # Chat with Davis CoPilot
  dtctl exec copilot "What happened in the last hour?"

  # Preview a processor definition against sample records
  dtctl exec preview-processor -f processor.json`,
		RunE: requireSubcommand,
	}
	stability.MarkStable(c)
	return c
}

func init() {
	rootCmd.AddCommand(execCmd)

	execCmd.AddCommand(execWorkflowCmd)
	execCmd.AddCommand(execFunctionCmd)
	execCmd.AddCommand(execAnalyzerCmd)
	execCmd.AddCommand(execCopilotCmd)
	execCmd.AddCommand(execSLOCmd)
	execCmd.AddCommand(execPreviewProcessorCmd)
	execCmd.AddCommand(execPreviewScheduleTriggerCmd)
	execCmd.AddCommand(execPreviewExpressionCmd)
	execCmd.AddCommand(execAPICmd)
	execCmd.AddCommand(execProfilingCmd)
}

// Declared stable: the invocation and output contract of this command is
// additive-only. Stable is never implied -- see AGENTS.md "Stability Tiers".
func init() {
}

// markSafetyOperation declares the operation c passes to the safety check, so
// `dtctl commands` reports it instead of its verb's default. `exec` is
// OperationCreate as a family, which told an agent in a readonly context that
// `exec analyzer` or `exec slo` would be refused when they only read (#827).
// Declare it in the constructor, next to the setupWithSafety call it mirrors;
// a command whose operation depends on its input (`exec api`, `exec function`)
// declares none and keeps the verb's. Guard: TestExecCatalogMatchesSafetyCalls.
func markSafetyOperation(c *cobra.Command, op safety.Operation) {
	setCommandAnnotation(c, commands.SafetyOperationAnnotation, catalogSafetyOp(op))
}

// catalogSafetyOp is op as the catalog spells it ("OperationRead").
func catalogSafetyOp(op safety.Operation) string {
	switch op {
	case safety.OperationRead:
		return "OperationRead"
	case safety.OperationCreate:
		return "OperationCreate"
	case safety.OperationUpdate:
		return "OperationUpdate"
	case safety.OperationDelete:
		return "OperationDelete"
	case safety.OperationDeleteBucket:
		return "OperationDeleteBucket"
	}
	panic("markSafetyOperation: unknown operation " + string(op))
}
