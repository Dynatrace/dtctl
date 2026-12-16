package cmd

import (
	"context"
	"fmt"
	"reflect"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/apply"
	"github.com/Dynatrace/dtctl/internal/output"
)

// fmNoChangeSuggestion tells an agent that a write found nothing to do.
const fmNoChangeSuggestion = "nothing changed: the resource already was what the command asked for; " + fmNothingSentNote

// printFMWrite reports a write of one resource: a line on stderr in table
// view, then the resource through the printer. When nothing changed the line
// says so and the agent envelope carries a suggestion that does.
func printFMWrite(ctx context.Context, printer output.Printer, verb, resource, message string, changed bool, warnings []string, v any) error {
	fmReportLine(ctx, changed, message, warnings)
	if ap := enrichAgent(printer, verb, resource); ap != nil && !changed {
		ap.Context().Suggestions = append(ap.Context().Suggestions, fmNoChangeSuggestion)
	}
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Slice {
		return printer.PrintList(v)
	}
	return printer.Print(v)
}

// fmReportLine prints a write's result line on stderr in table view (a
// success line when it changed something, an info line when not), then its
// warnings in every view.
func fmReportLine(ctx context.Context, changed bool, message string, warnings []string) {
	stderr := currentStderr(ctx)
	if useFMTableView(ctx) {
		if changed {
			output.FprintSuccess(stderr, "%s", message)
		} else {
			output.FprintInfo(stderr, "%s", message)
		}
	}
	for _, w := range warnings {
		output.FprintWarning(stderr, "%s", w)
	}
}

// confirmFMDelete asks before an FM delete unless -y was given. Without a
// terminal to ask on (plain or agent mode) it refuses instead of deleting
// unasked, so a script states its intent with -y.
func confirmFMDelete(ctx context.Context, yes bool, what string) (bool, error) {
	if yes {
		return true, nil
	}
	if plainMode(ctx) || agentMode(ctx) {
		return false, fmt.Errorf("deleting %s cannot be undone; pass -y to confirm", what)
	}
	if !confirm(ctx, fmt.Sprintf("Delete %s? This cannot be undone.", what)) {
		output.FprintInfo(currentStderr(ctx), "Deletion cancelled")
		return false, nil
	}
	return true, nil
}

// confirmFMDataDeletion asks before a delete that takes data along with it
// (a project, a release stage, an SDK key): the user types name, as for a
// bucket, rather than answering y. what says what goes.
func confirmFMDataDeletion(ctx context.Context, yes bool, resourceType, name, what string) (bool, error) {
	if yes {
		return true, nil
	}
	if plainMode(ctx) || agentMode(ctx) {
		return false, fmt.Errorf("deleting %s cannot be undone; pass -y to confirm", what)
	}
	fmt.Fprintf(currentStderr(ctx), "Deleting %s.\n", what)
	if !confirmDataDeletion(ctx, resourceType, name) {
		output.FprintInfo(currentStderr(ctx), "Deletion cancelled")
		return false, nil
	}
	return true, nil
}

// fmDeleteLabel names a resource in a delete prompt: its key, and its
// display name when that differs, so a name that is also another resource's
// key can't hide which one goes.
func fmDeleteLabel(key, name string) string {
	if name == "" || name == key {
		return key
	}
	return fmt.Sprintf("%s (%q)", key, name)
}

// addFMYesFlag declares -y on an FM delete and the prompt it skips.
func addFMYesFlag(c *cobra.Command, yes *bool) {
	c.Flags().BoolVarP(yes, "yes", "y", false, "skip the confirmation prompt")
	markPrompts(c, "yes")
}

// changedAny reports whether any of the named flags was given.
func changedAny(cmd *cobra.Command, names ...string) bool {
	for _, n := range names {
		if cmd.Flags().Changed(n) {
			return true
		}
	}
	return false
}

// printFMDeleted reports a delete: a line on stderr in table view, and what
// was deleted under -o json|yaml and in the agent envelope.
func printFMDeleted(ctx context.Context, printer output.Printer, resource, message string, deleted map[string]string) error {
	if useFMTableView(ctx) {
		output.FprintSuccess(currentStderr(ctx), "%s", message)
		return nil
	}
	enrichAgent(printer, "delete", resource)
	return printer.Print(map[string]any{"deleted": deleted})
}

// fmUserIDWarnings warns about an owner or maintainer that is not a user id.
// The API takes any string, but the app resolves these to users, so a team
// name or an email is saved and then shown as an unknown user.
func fmUserIDWarnings(owner string, maintainers []string) []string {
	var bad []string
	for _, v := range append([]string{owner}, maintainers...) {
		if v = strings.TrimSpace(v); v != "" && !apply.IsUUID(v) {
			bad = append(bad, v)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("%s: not a user id; the Feature Management app expects owners and maintainers as user ids (UUIDs) and shows anything else as an unknown user. Find ids with 'dtctl get users'", strings.Join(bad, ", "))}
}
