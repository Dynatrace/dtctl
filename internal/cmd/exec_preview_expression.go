package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/resources/workflow"
	"github.com/Dynatrace/dtctl/internal/safety"
	"github.com/Dynatrace/dtctl/internal/stability"
	sdkworkflow "github.com/Dynatrace/dtctl/sdk/api/workflow"
)

// execPreviewExpressionCmd evaluates a workflow expression.
var execPreviewExpressionCmd = newExecPreviewExpressionCmd()

func newExecPreviewExpressionCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "preview-expression [expression]",
		Args:  maximumNArgs(1),
		Short: "Evaluate a workflow expression against a workflow",
		Long: `Evaluate a Jinja expression in the context of a workflow, without running it.

The workflow (--workflow, YAML or JSON) supplies the context: its input and
tasks. Provide exactly one of the expression as a positional argument (a literal
string) or --file (parsed as YAML/JSON, so it can hold a structured value; a
plain template must be a YAML string). Failures are rejected with the details of
every failing path.

--expression-context (YAML or JSON) sets what the expression resolves against, so
expressions over task results or the triggering event can be checked with
realistic values. It is an object with any of:
  event        the event payload event() resolves against
  input        the workflow input input() resolves against (overrides the
               workflow's input)
  taskResults  results keyed by task name, replacing each task's sample result
Anything omitted falls back to the workflow definition.

Examples:
  # Evaluate an expression
  dtctl exec preview-expression '{{ input()["name"] }}' --workflow workflow.yaml

  # Evaluate in the context of one task
  dtctl exec preview-expression '{{ result("fetch") }}' --workflow workflow.yaml --task process

  # Evaluate a structured value
  dtctl exec preview-expression -f value.yaml --workflow workflow.yaml

  # Evaluate against values of your own instead of the samples; context.yaml:
  #   input:
  #     name: test
  #   taskResults:
  #     fetch:          # what the task "fetch" would return
  #       count: 3
  #   event:
  #     event.type: x
  dtctl exec preview-expression '{{ result("fetch").count }}' --workflow workflow.yaml \
    --task process --expression-context context.yaml`,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			file, _ := cmd.Flags().GetString("file")
			wfFile, _ := cmd.Flags().GetString("workflow")
			task, _ := cmd.Flags().GetString("task")
			exprCtxFile, _ := cmd.Flags().GetString("expression-context")

			if (len(args) > 0) == (file != "") {
				return &invalidInputError{err: fmt.Errorf("provide exactly one of: a positional expression or --file")}
			}
			if stdinFlags := countDash(file, wfFile, exprCtxFile); stdinFlags > 1 {
				return &invalidInputError{err: fmt.Errorf("only one of --file, --workflow and --expression-context can read stdin")}
			}

			var expression interface{}
			if file != "" {
				v, err := readStructuredFlag(ctx, "file", file)
				if err != nil {
					return err
				}
				expression = v
			} else {
				expression = args[0]
			}

			wf, err := readWorkflowFlag(ctx, wfFile)
			if err != nil {
				return err
			}
			wfJSON, err := json.Marshal(wf)
			if err != nil {
				return err
			}

			var exprCtx json.RawMessage
			if exprCtxFile != "" {
				v, err := readStructuredFlag(ctx, "expression-context", exprCtxFile)
				if err != nil {
					return err
				}
				if _, ok := v.(map[string]interface{}); !ok {
					return &invalidInputError{err: fmt.Errorf("--expression-context %q must hold an object with any of event, input and taskResults", exprCtxFile)}
				}
				if exprCtx, err = json.Marshal(v); err != nil {
					return err
				}
			}

			_, c, printer, err := setupWithSafetyAndPrinter(ctx, safety.OperationRead)
			if err != nil {
				return err
			}

			result, err := workflow.NewHandler(c).PreviewExpression(sdkworkflow.ExpressionPreviewRequest{
				Expression: expression,
				Workflow:   wfJSON,
				Task:       task,
				Context:    exprCtx,
			})
			if err != nil {
				return err
			}

			ap := enrichAgent(printer, "exec", "preview-expression")
			if ap != nil || structuredOutputRequested(ctx) {
				return printer.Print(result)
			}
			if s, ok := result.Value.(string); ok {
				fmt.Fprintln(currentStdout(ctx), s)
				return nil
			}
			enc := json.NewEncoder(currentStdout(ctx))
			enc.SetIndent("", "  ")
			return enc.Encode(result.Value)
		},
	}
	c.Flags().StringP("file", "f", "", `read the expression (YAML or JSON value) from a file ("-" for stdin)`)
	markFileFlag(c, "file", fileValuePath)
	c.Flags().String("workflow", "", `workflow file (YAML or JSON, "-" for stdin) that supplies the evaluation context (required)`)
	markFileFlag(c, "workflow", fileValuePath)
	c.Flags().String("task", "", "evaluate in the context of this task of the workflow")
	c.Flags().String("expression-context", "", `YAML/JSON file of values to resolve against instead of the samples: {event: {...}, input: {...}, taskResults: {<task>: <its result>}}, any key optional ("-" for stdin)`)
	markFileFlag(c, "expression-context", fileValuePath)
	rejectEmptyFlag(c, "file")
	rejectEmptyFlag(c, "expression-context")
	markFlagRequiredNonEmpty(c, "workflow")
	markSafetyOperation(c, safety.OperationRead)
	stability.Mark(c, stability.Experimental, "0.50.0")
	return c
}

// countDash counts the file flags that read stdin ("-").
func countDash(paths ...string) int {
	n := 0
	for _, p := range paths {
		if p == "-" {
			n++
		}
	}
	return n
}
