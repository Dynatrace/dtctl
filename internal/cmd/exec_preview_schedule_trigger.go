package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/resources/workflow"
	"github.com/Dynatrace/dtctl/internal/safety"
	"github.com/Dynatrace/dtctl/internal/stability"
)

// execPreviewScheduleTriggerCmd previews the upcoming runs of a schedule.
var execPreviewScheduleTriggerCmd = newExecPreviewScheduleTriggerCmd()

func newExecPreviewScheduleTriggerCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "preview-schedule-trigger [schedule]",
		Args:  maximumNArgs(1),
		Short: "Preview the next executions of a workflow schedule",
		Long: `Preview when a workflow schedule would run next, without applying it.

Provide exactly one of the schedule as a positional YAML/JSON argument, --file,
or --workflow (the schedule is read from the workflow's trigger.schedule). An
invalid schedule is rejected with the Automation API's error details.

Examples:
  # Preview the schedule of a workflow file
  dtctl exec preview-schedule-trigger --workflow workflow.yaml

  # Preview a schedule file
  dtctl exec preview-schedule-trigger -f schedule.yaml

  # Preview inline
  dtctl exec preview-schedule-trigger '{"trigger":{"type":"interval","intervalMinutes":30},"timezone":"UTC"}'`,
		RunE: func(cmd *cobra.Command, args []string) error {
			schedule, err := resolveTriggerInput(cmd, args, "schedule", "schedule")
			if err != nil {
				return err
			}

			_, c, printer, err := setupWithSafetyAndPrinter(cmdContext(cmd), safety.OperationRead)
			if err != nil {
				return err
			}

			result, err := workflow.NewHandler(c).PreviewSchedule(schedule)
			if err != nil {
				return err
			}

			ap := enrichAgent(printer, "exec", "preview-schedule-trigger")
			if ap != nil || cmd.Root().PersistentFlags().Lookup("output").Changed || jqFilter(cmdContext(cmd)) != "" {
				return printer.Print(result)
			}
			for _, t := range result.NextExecutions {
				fmt.Fprintln(currentStdout(cmdContext(cmd)), t)
			}
			return nil
		},
	}
	addTriggerInputFlags(c, "schedule", "trigger.schedule")
	markSafetyOperation(c, safety.OperationRead)
	stability.Mark(c, stability.Experimental, "0.50.0")
	return c
}
