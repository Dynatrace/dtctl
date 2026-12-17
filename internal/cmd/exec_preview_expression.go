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

Examples:
  # Evaluate an expression
  dtctl exec preview-expression '{{ input()["name"] }}' --workflow workflow.yaml

  # Evaluate in the context of one task
  dtctl exec preview-expression '{{ result("fetch") }}' --workflow workflow.yaml --task process

  # Evaluate a structured value
  dtctl exec preview-expression -f value.yaml --workflow workflow.yaml`,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			file, _ := cmd.Flags().GetString("file")
			wfFile, _ := cmd.Flags().GetString("workflow")
			task, _ := cmd.Flags().GetString("task")

			if (len(args) > 0) == (file != "") {
				return &invalidInputError{err: fmt.Errorf("provide exactly one of: a positional expression or --file")}
			}
			if file == "-" && wfFile == "-" {
				return &invalidInputError{err: fmt.Errorf("only one of --file and --workflow can read stdin")}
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

			_, c, printer, err := setupWithSafetyAndPrinter(ctx, safety.OperationRead)
			if err != nil {
				return err
			}

			result, err := workflow.NewHandler(c).PreviewExpression(sdkworkflow.ExpressionPreviewRequest{
				Expression: expression,
				Workflow:   wfJSON,
				Task:       task,
			})
			if err != nil {
				return err
			}

			ap := enrichAgent(printer, "exec", "preview-expression")
			if ap != nil || cmd.Root().PersistentFlags().Lookup("output").Changed || jqFilter(ctx) != "" {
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
	rejectEmptyFlag(c, "file")
	markFlagRequiredNonEmpty(c, "workflow")
	markSafetyOperation(c, safety.OperationRead)
	stability.Mark(c, stability.Experimental, "0.50.0")
	return c
}
