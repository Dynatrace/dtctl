package cmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/resources/livedebugger"
	"github.com/Dynatrace/dtctl/internal/safety"
)

type breakpointDeleteOps struct {
	deleteAll func(handler *livedebugger.Handler, workspaceID string) (map[string]interface{}, error)
	deleteOne func(handler *livedebugger.Handler, workspaceID, breakpointID string) (map[string]interface{}, error)
}

func defaultBreakpointDeleteOps() breakpointDeleteOps {
	return breakpointDeleteOps{
		deleteAll: func(handler *livedebugger.Handler, workspaceID string) (map[string]interface{}, error) {
			return handler.DeleteAllBreakpoints(workspaceID)
		},
		deleteOne: func(handler *livedebugger.Handler, workspaceID, breakpointID string) (map[string]interface{}, error) {
			return handler.DeleteBreakpoint(workspaceID, breakpointID)
		},
	}
}

var deleteBreakpointCmd = newDeleteBreakpointCmd()

func newDeleteBreakpointCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "breakpoint <id|filename:line>",
		Aliases: []string{"breakpoints", "bp"},
		Short:   "Delete Live Debugger breakpoint(s)",
		Long: `Delete Live Debugger breakpoints by mutable rule ID or by source location.

Examples:
  # Delete a single breakpoint by ID
  dtctl delete breakpoint 1232343453242

  # Delete all breakpoints found at a file and line
  dtctl delete breakpoint MyFile.java:1234

  # Delete all breakpoints in the current workspace
  dtctl delete breakpoint --all

  # Preview deletion without making changes
  dtctl delete breakpoint MyFile.java:1234 --dry-run
`,
		Args: validateDeleteBreakpointArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ops := defaultBreakpointDeleteOps()
			deleteAll, _ := cmd.Flags().GetBool("all")
			yes, _ := cmd.Flags().GetBool("yes")
			verbose := isDebugVerbose(cmdContext(cmd))

			cfg, err := loadConfig(cmdContext(cmd))
			if err != nil {
				return err
			}

			ctx, err := cfg.CurrentContextObj()
			if err != nil {
				return err
			}

			if err := checkDeleteBreakpointSafety(cmdContext(cmd), cfg); err != nil {
				return err
			}

			c, err := newClientFromConfig(cmdContext(cmd), cfg)
			if err != nil {
				return err
			}

			handler, err := livedebugger.NewHandler(c, ctx.Environment)
			if err != nil {
				return err
			}
			attachWorkspaceRulesRetryNotice(cmdContext(cmd), handler)

			workspaceResp, workspaceID, err := handler.GetOrCreateWorkspace(currentProjectPath())
			if err != nil {
				if verbose {
					_ = printGraphQLResponse(cmdContext(cmd), "getOrCreateWorkspaceV2", workspaceResp)
				}
				return err
			}
			if verbose {
				if err := printGraphQLResponse(cmdContext(cmd), "getOrCreateWorkspaceV2", workspaceResp); err != nil {
					return err
				}
			}

			workspaceRulesResp, err := handler.GetWorkspaceRules(workspaceID)
			if err != nil {
				if verbose {
					_ = printGraphQLResponse(cmdContext(cmd), "getWorkspaceRules", workspaceRulesResp)
				}
				return err
			}
			if verbose {
				if err := printGraphQLResponse(cmdContext(cmd), "getWorkspaceRules", workspaceRulesResp); err != nil {
					return err
				}
			}

			rows, err := extractBreakpointRows(workspaceRulesResp)
			if err != nil {
				return err
			}

			if deleteAll {
				return runDeleteAllBreakpointsWithOps(cmdContext(cmd), handler, workspaceID, rows, yes, verbose, ops)
			}

			identifier := args[0]
			if fileName, lineNumber, err := parseBreakpoint(identifier); err == nil {
				targets := findBreakpointRowsByLocation(rows, fileName, lineNumber)
				if len(targets) == 0 {
					return fmt.Errorf("no breakpoints found at %s:%d", fileName, lineNumber)
				}
				return runDeleteBreakpointRowsWithOps(cmdContext(cmd), handler, workspaceID, targets, yes, verbose, ops)
			}

			if row, ok := findBreakpointRowByID(rows, identifier); ok {
				return runDeleteBreakpointRowsWithOps(cmdContext(cmd), handler, workspaceID, []breakpointRow{row}, yes, verbose, ops)
			}

			return runDeleteBreakpointRowsWithOps(cmdContext(cmd), handler, workspaceID, []breakpointRow{{ID: identifier}}, yes, verbose, ops)
		},
	}
	c.Flags().Bool("all", false, "Delete all breakpoints in the current workspace")
	c.Flags().BoolP("yes", "y", false, "Skip confirmation prompt")
	markPrompts(c, "yes", "dry-run")
	markLiveDebuggerExperimental(c)
	return c
}

func checkDeleteBreakpointSafety(ctx context.Context, cfg *config.Config) error {
	return checkSafety(ctx, cfg, safety.OperationDelete, safety.OwnershipUnknown)
}

func validateDeleteBreakpointArgs(cmd *cobra.Command, args []string) error {
	deleteAll, _ := cmd.Flags().GetBool("all")
	if deleteAll {
		if len(args) != 0 {
			return fmt.Errorf("--all does not accept an identifier")
		}
		return nil
	}

	if len(args) != 1 {
		return exactArgs(1)(cmd, args)
	}

	return nil
}

func runDeleteAllBreakpoints(ctx context.Context, handler *livedebugger.Handler, workspaceID string, rows []breakpointRow, yes bool, verbose bool) error {
	return runDeleteAllBreakpointsWithOps(ctx, handler, workspaceID, rows, yes, verbose, defaultBreakpointDeleteOps())
}

func runDeleteAllBreakpointsWithOps(ctx context.Context, handler *livedebugger.Handler, workspaceID string, rows []breakpointRow, yes bool, verbose bool, ops breakpointDeleteOps) error {
	if len(rows) == 0 {
		return printBreakpointMessage(ctx, "delete", "No breakpoints found in the current workspace")
	}

	// A dry run deletes nothing, so it asks nothing, as the other deletes do.
	if dryRun(ctx) {
		return newDryRunReportCtx(ctx, "delete", "breakpoint").
			Linef("Dry run: would delete %d breakpoint(s) from the current workspace", len(rows)).
			Detail("count", "%d", len(rows)).
			Print()
	}

	if !yes && !plainMode(ctx) {
		confirmMsg := fmt.Sprintf("Delete ALL %d breakpoint(s) in the current workspace?", len(rows))
		if !confirm(ctx, confirmMsg) {
			return printBreakpointMessage(ctx, "delete", "Deletion cancelled")
		}
	}

	deleteResp, err := ops.deleteAll(handler, workspaceID)
	if err != nil {
		if verbose {
			_ = printGraphQLResponse(ctx, "deleteAllRulesFromWorkspaceV2", deleteResp)
		}
		return err
	}
	if verbose {
		if err := printGraphQLResponse(ctx, "deleteAllRulesFromWorkspaceV2", deleteResp); err != nil {
			return err
		}
	}

	deletedIDs, err := extractDeletedBreakpointIDs(deleteResp)
	if err != nil {
		return err
	}
	if len(deletedIDs) == 0 {
		return printBreakpointMessage(ctx, "delete", "Deleted 0 breakpoints")
	}

	return printBreakpointMessage(ctx, "delete", fmt.Sprintf("Deleted %d breakpoint(s)", len(deletedIDs)))
}

func runDeleteBreakpointRows(ctx context.Context, handler *livedebugger.Handler, workspaceID string, rows []breakpointRow, yes bool, verbose bool) error {
	return runDeleteBreakpointRowsWithOps(ctx, handler, workspaceID, rows, yes, verbose, defaultBreakpointDeleteOps())
}

func runDeleteBreakpointRowsWithOps(ctx context.Context, handler *livedebugger.Handler, workspaceID string, rows []breakpointRow, yes bool, verbose bool, ops breakpointDeleteOps) error {
	if len(rows) == 0 {
		return nil
	}

	// One report for every matching row: printing a message per row put one
	// agent envelope per breakpoint on stdout, which no caller can decode as a
	// single JSON value (#812).
	if dryRun(ctx) {
		report := newDryRunReportCtx(ctx, "delete", "breakpoint")
		ids := make([]string, 0, len(rows))
		for _, row := range rows {
			report.Linef("Dry run: would delete breakpoint %s (%s)", row.ID, formatBreakpointLocation(row))
			ids = append(ids, row.ID)
		}
		return report.
			Detail("ids", "%s", strings.Join(ids, ",")).
			Detail("count", "%d", len(rows)).
			Print()
	}

	if !yes && !plainMode(ctx) {
		if len(rows) == 1 {
			row := rows[0]
			if !confirmDeletion(ctx, "breakpoint", formatBreakpointLocation(row), row.ID) {
				return printBreakpointMessage(ctx, "delete", "Deletion cancelled")
			}
		} else {
			confirmMsg := fmt.Sprintf("Delete %d breakpoint(s) at %s?", len(rows), formatBreakpointLocation(rows[0]))
			if !confirm(ctx, confirmMsg) {
				return printBreakpointMessage(ctx, "delete", "Deletion cancelled")
			}
		}
	}

	deletedRows := make([]breakpointRow, 0, len(rows))
	failures := make([]string, 0)
	for _, row := range rows {
		deleteResp, err := ops.deleteOne(handler, workspaceID, row.ID)
		if err != nil {
			if verbose {
				_ = printGraphQLResponse(ctx, "deleteRuleV2", deleteResp)
			}
			failures = append(failures, fmt.Sprintf("%s (%s): %v", row.ID, formatBreakpointLocation(row), err))
			continue
		}
		if verbose {
			if err := printGraphQLResponse(ctx, "deleteRuleV2", deleteResp); err != nil {
				return err
			}
		}
		deletedRows = append(deletedRows, row)
	}

	if len(deletedRows) == 1 {
		if err := printBreakpointMessage(ctx, "delete", fmt.Sprintf("Deleted breakpoint %s (%s)", deletedRows[0].ID, formatBreakpointLocation(deletedRows[0]))); err != nil {
			return err
		}
	} else if len(deletedRows) > 1 {
		if err := printBreakpointMessage(ctx, "delete", fmt.Sprintf("Deleted %d breakpoint(s) at %s", len(deletedRows), formatBreakpointLocation(deletedRows[0]))); err != nil {
			return err
		}
	}

	if len(failures) > 0 {
		if len(deletedRows) > 0 {
			if err := printBreakpointMessage(ctx, "delete", fmt.Sprintf("Failed to delete %d breakpoint(s) after deleting %d successfully", len(failures), len(deletedRows))); err != nil {
				return err
			}
		}
		return fmt.Errorf("failed to delete breakpoint(s): %s", strings.Join(failures, "; "))
	}

	return nil
}

func findBreakpointRowsByLocation(rows []breakpointRow, fileName string, lineNumber int) []breakpointRow {
	matches := make([]breakpointRow, 0)
	for _, row := range rows {
		if row.Filename == fileName && row.Line == lineNumber {
			matches = append(matches, row)
		}
	}
	return matches
}

func findBreakpointRowByID(rows []breakpointRow, id string) (breakpointRow, bool) {
	for _, row := range rows {
		if row.ID == id {
			return row, true
		}
	}
	return breakpointRow{}, false
}

func extractDeletedBreakpointIDs(deleteResp map[string]interface{}) ([]string, error) {
	return livedebugger.ExtractDeletedRuleIDs(deleteResp)
}

func formatBreakpointLocation(row breakpointRow) string {
	if row.Filename == "" || row.Line <= 0 {
		return "unknown location"
	}
	return fmt.Sprintf("%s:%d", row.Filename, row.Line)
}

func init() {
	deleteCmd.AddCommand(deleteBreakpointCmd)
}
