package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/resources/workflow"
	"github.com/Dynatrace/dtctl/internal/stability"
)

// followPollInterval is how often --follow polls for new log output.
var followPollInterval = 2 * time.Second

// logsCmd represents the logs command
var logsCmd = newLogsCmd()

func newLogsCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "logs",
		Short: "Print logs for resources",
		Long:  `Print logs for various resources.`,
	}
	stability.MarkStable(c)
	return c
}

// logsWorkflowExecutionCmd prints logs for a workflow execution
var logsWorkflowExecutionCmd = newLogsWorkflowExecutionCmd()

func newLogsWorkflowExecutionCmd() *cobra.Command {
	var allTaskLogs bool
	var followLogs bool
	var taskName string
	var tasksOnlyLogs bool
	c := &cobra.Command{
		Use:     "workflow-execution <execution-id>",
		Aliases: []string{"wfe"},
		Short:   "Print logs for a workflow execution",
		Long: `Print logs for a workflow execution or a specific task within it.

Examples:
  # Get execution log only (workflow-level log)
  dtctl logs workflow-execution <execution-id>
  dtctl logs wfe <execution-id>

  # Get all logs (workflow execution log + all task logs)
  dtctl logs wfe <execution-id> --all
  dtctl logs wfe <execution-id> -a

  # Get task logs only (all tasks with headers)
  dtctl logs wfe <execution-id> --tasks

  # Get logs for a specific task
  dtctl logs wfe <execution-id> --task <task-name>
  dtctl logs wfe <execution-id> -t <task-name>

  # Follow logs in real-time (stream until execution completes)
  dtctl logs wfe <execution-id> --follow
`,
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			executionID := args[0]

			// Validate flag combinations
			if allTaskLogs && tasksOnlyLogs {
				return fmt.Errorf("cannot use both --all and --tasks flags together")
			}
			if taskName != "" && (allTaskLogs || tasksOnlyLogs) {
				return fmt.Errorf("cannot use --task with --all or --tasks flags")
			}
			_, c, err := setupClient(cmdContext(cmd))
			if err != nil {
				return err
			}

			handler := workflow.NewExecutionHandler(c).WithAdminAccess(adminAccessRequested(cmd))

			if followLogs {
				if !currentCaps(cmdContext(cmd)).LongRunningStreams {
					return &CapabilityError{Feature: "log following"}
				}
				return followExecutionLogs(cmd.Context(), handler, executionID, taskName, allTaskLogs, tasksOnlyLogs)
			}

			if agentMode(cmdContext(cmd)) {
				return printExecutionLogsAgent(cmdContext(cmd), handler, executionID, taskName, allTaskLogs, tasksOnlyLogs)
			}

			var logs string
			// taskErr is a partial failure: some task logs could not be fetched.
			// The logs that were fetched are printed before it is returned.
			var taskErr *workflow.TaskLogError

			switch {
			case taskName != "":
				// Get logs for specific task
				logs, err = handler.GetTaskLog(executionID, taskName)
				if err != nil {
					return err
				}
			case allTaskLogs:
				// Get workflow execution log + all task logs
				logs, err = handler.GetCompleteExecutionLog(executionID)
				if err != nil && !errors.As(err, &taskErr) {
					return err
				}
			case tasksOnlyLogs:
				// Get task logs only (all tasks with headers)
				logs, err = handler.GetFullExecutionLog(executionID)
				if err != nil && !errors.As(err, &taskErr) {
					return err
				}
			default:
				// Get execution log only (workflow-level log)
				logs, err = handler.GetExecutionLog(executionID)
				if err != nil {
					return err
				}
			}

			// stdout carries the log and nothing else: an empty log is an
			// empty stdout, and the notice saying so is for the person.
			if logs == "" {
				fmt.Fprintln(currentStderr(cmdContext(cmd)), "No logs available.")
			} else {
				out := currentStdout(cmdContext(cmd))
				fmt.Fprint(out, logForTerminal(logs, writerIsTerminal(out)))
			}
			if taskErr != nil {
				return taskErr
			}
			return nil
		},
	}
	c.Flags().StringVarP(&taskName, "task", "t", "", "Get logs for a specific task")
	c.Flags().BoolVar(&followLogs, "follow", false, "Follow logs in real-time until execution completes")
	stability.MarkFlagStable(c, "follow")
	markLongRunningStreamFlag(c, "follow", "run the command without --follow and repeat it until "+
		"'dtctl get workflow-execution <id>' reports a terminal state")
	c.Flags().BoolVarP(&allTaskLogs, "all", "a", false, "Get all logs (workflow execution log + all task logs)")
	c.Flags().BoolVar(&tasksOnlyLogs, "tasks", false, "Get task logs only (all tasks with headers)")
	addWorkflowAdminAccessFlag(c)
	stability.MarkStable(c)
	rejectEmptyFlag(c, "task")
	return c
}

// followExecutionLogs streams logs in real-time until the execution completes
func followExecutionLogs(parentCtx context.Context, handler *workflow.ExecutionHandler, executionID, task string, allLogs, tasksOnly bool) error {
	// Compose with SIGINT/SIGTERM for graceful shutdown. stop() deregisters the
	// handler on return, so no goroutine or handler outlives the stream.
	ctx, stop := signal.NotifyContext(parentCtx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	out := currentStdout(parentCtx)
	tty := writerIsTerminal(out)
	var printed string
	// A task log that cannot be fetched mid-stream is warned about, once per
	// distinct failure, and the stream goes on: the fetch is retried on the
	// next poll. Only the final fetch decides the exit code.
	var lastWarning string
	warnTaskErr := func(err error) error {
		var taskErr *workflow.TaskLogError
		if !errors.As(err, &taskErr) {
			return err
		}
		if msg := taskErr.Error(); msg != lastWarning {
			output.FprintWarning(currentStderr(parentCtx), "%s", msg)
			lastWarning = msg
		}
		return nil
	}

	for {
		select {
		case <-ctx.Done():
			fmt.Fprintln(currentStderr(parentCtx), "\nLog streaming interrupted.")
			return nil
		default:
		}

		// Get current logs
		var logs string
		var err error

		switch {
		case task != "":
			logs, err = handler.GetTaskLog(executionID, task)
		case allLogs:
			logs, err = handler.GetCompleteExecutionLog(executionID)
		case tasksOnly:
			logs, err = handler.GetFullExecutionLog(executionID)
		default:
			logs, err = handler.GetExecutionLog(executionID)
		}

		if err := warnTaskErr(err); err != nil {
			return err
		}

		// Print only new content
		fmt.Fprint(out, logForTerminal(nextFollowChunk(printed, logs), tty))
		if !strings.HasPrefix(printed, logs) {
			printed = logs
		}

		// Check execution status
		exec, err := handler.Get(executionID)
		if err != nil {
			return err
		}

		// Check if execution is complete
		if isTerminalState(exec.State) {
			// Final log fetch to ensure we have everything. A plain fetch
			// error here is ignored, as the logs polled so far stand; a task
			// log still missing now is reported, because the stream is over.
			var finalErr error
			switch {
			case task != "":
				logs, _ = handler.GetTaskLog(executionID, task)
			case allLogs:
				logs, finalErr = handler.GetCompleteExecutionLog(executionID)
			case tasksOnly:
				logs, finalErr = handler.GetFullExecutionLog(executionID)
			default:
				logs, _ = handler.GetExecutionLog(executionID)
			}
			fmt.Fprint(out, logForTerminal(nextFollowChunk(printed, logs), tty))

			fmt.Fprintf(currentStderr(parentCtx), "\n--- Execution %s (state: %s) ---\n", executionID, exec.State)

			var taskErr *workflow.TaskLogError
			if errors.As(finalErr, &taskErr) {
				return taskErr
			}
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(followPollInterval):
		}
	}
}

// logForTerminal escapes control sequences in a log written to a terminal. A
// pipe or file gets the log byte for byte.
func logForTerminal(logs string, tty bool) string {
	if tty {
		return output.SanitizeTerminal(logs)
	}
	return logs
}

// nextFollowChunk returns what --follow prints when the log text it already
// printed is followed by a poll that returned logs. Usually logs extends
// printed and the chunk is the new tail. When an earlier part changed instead
// (a task log fetched after a failed poll, or a task whose state in its header
// moved on), the stream cannot take back what it printed, so the chunk
// restarts at the "=== " header of the section that changed. A poll that
// returned less text than was printed, but nothing different, prints nothing.
func nextFollowChunk(printed, logs string) string {
	if strings.HasPrefix(logs, printed) {
		return logs[len(printed):]
	}
	if strings.HasPrefix(printed, logs) {
		return ""
	}
	diverged := 0
	for diverged < len(printed) && diverged < len(logs) && printed[diverged] == logs[diverged] {
		diverged++
	}
	return logs[strings.LastIndex(logs[:diverged], "\n=== ")+1:]
}

// isTerminalState checks if the execution state is terminal
func isTerminalState(state string) bool {
	switch state {
	case "SUCCESS", "ERROR", "CANCELED", "CANCELLED":
		return true
	default:
		return false
	}
}

func init() {
	rootCmd.AddCommand(logsCmd)
	logsCmd.AddCommand(logsWorkflowExecutionCmd)
	// -f is reserved for --file in 1.0 (contrib breaking-changes/short-flag-f.md).
}

// taskLogEntry is one task's log in the agent-mode result of
// `logs workflow-execution`. Error is why the log could not be fetched; Log is
// then empty.
type taskLogEntry struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Log   string `json:"log"`
	Error string `json:"error,omitempty"`
}

// printExecutionLogsAgent prints the requested logs as one agent envelope. A
// task log that could not be fetched fails the command with the error
// envelope, whose result still carries every log that was fetched.
func printExecutionLogsAgent(ctx context.Context, handler *workflow.ExecutionHandler, executionID, task string, allLogs, tasksOnly bool) error {
	// "log" is the workflow execution log (default, --all) or the one task's
	// log (--task); "tasks" holds each task's log (--tasks, --all), with no
	// header lines in the data. An empty log is "", no tasks is [].
	result := map[string]any{}
	var taskErr *workflow.TaskLogError

	switch {
	case task != "":
		log, err := handler.GetTaskLog(executionID, task)
		if err != nil {
			return err
		}
		result["log"] = log
	default:
		if !tasksOnly {
			log, err := handler.GetExecutionLog(executionID)
			if err != nil {
				return err
			}
			result["log"] = log
		}
		if allLogs || tasksOnly {
			logs, err := handler.GetTaskLogs(executionID)
			if err != nil && !errors.As(err, &taskErr) {
				return err
			}
			tasks := make([]taskLogEntry, 0, len(logs))
			for _, l := range logs {
				entry := taskLogEntry{Name: l.Name, State: l.State, Log: l.Log}
				if l.Err != nil {
					entry.Error = l.Err.Error()
				}
				tasks = append(tasks, entry)
			}
			result["tasks"] = tasks
		}
	}

	if taskErr != nil {
		return &partialResultError{err: taskErr, result: result}
	}
	printer := newPrinterCtx(ctx)
	enrichAgent(printer, "logs", "workflow-execution")
	return printer.Print(result)
}

// Declared stable: the invocation and output contract of this command is
// additive-only. Stable is never implied -- see AGENTS.md "Stability Tiers".
