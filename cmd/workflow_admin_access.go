package cmd

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/pkg/auth"
	"github.com/Dynatrace/dtctl/pkg/config"
	"github.com/Dynatrace/dtctl/pkg/stability"
)

// workflowAdminAccessSince is the release that introduced the workflow
// commands' --admin-access (#700).
const workflowAdminAccessSince = "0.48.0"

// adminScopeAnnotation, on an --admin-access flag, names the scope the flag
// needs. A 403 on a run with the flag set is then rewritten by
// adminAccessError into one that names both gates.
const adminScopeAnnotation = "dtctl/admin-scope"

// addWorkflowAdminAccessFlag declares --admin-access on a workflow or
// workflow-execution command: every Automation API call the command makes then
// sends adminAccess=true, the API side of the Workflows app's "Workflow admin"
// mode. Without it the API answers a workflow the caller neither owns nor was
// shared with a 403 "Only workflow owner can perform this action" — whatever
// the safety level, which only gates what dtctl itself will attempt.
func addWorkflowAdminAccessFlag(c *cobra.Command) {
	c.Flags().Bool("admin-access", false,
		"act on any workflow in the environment, not only your own (Workflow admin mode); requires the "+auth.WorkflowAdminScope+" scope and IAM permission")
	_ = c.Flags().SetAnnotation("admin-access", adminScopeAnnotation, []string{auth.WorkflowAdminScope})
	stability.MarkFlag(c, "admin-access", stability.Experimental, workflowAdminAccessSince)
}

// workflowAdminAccess reports whether the command was run with --admin-access.
// It is false on a command that does not declare the flag.
func workflowAdminAccess(cmd *cobra.Command) bool {
	on, err := cmd.Flags().GetBool("admin-access")
	return err == nil && on
}

// adminAccessError rewrites the API's refusal of admin access ("Only admins
// can request admin access."), on a run with an annotated --admin-access set,
// into the error adminAccessDenied builds. Every other error passes through
// untouched, a 403 included: with the flag set, a token that lacks the
// operation's own scope (automation:workflows:write for edit or apply) still
// gets a 403, and admin-scope advice would point at the wrong fix.
//
// It is applied once, around every RunE (installScopePreflight), rather than by
// each command, so that a command's RunE stays its own function.
func adminAccessError(c *cobra.Command, err error) error {
	if err == nil || !isPermissionDenied(err) || !isAdminAccessRefusal(err) {
		return err
	}
	f := c.Flags().Lookup("admin-access")
	if f == nil || len(f.Annotations[adminScopeAnnotation]) == 0 {
		return err
	}
	if on, getErr := c.Flags().GetBool("admin-access"); getErr != nil || !on {
		return err
	}
	var cfg *config.Config
	if loaded, loadErr := loadConfig(cmdContext(c)); loadErr == nil {
		cfg = loaded
	}
	return adminAccessDenied(err, cfg, f.Annotations[adminScopeAnnotation][0], c.CommandPath()+" --admin-access")
}

// isAdminAccessRefusal reports whether a 403 is the API refusing the
// adminAccess parameter itself, as opposed to some other denial on a run that
// happened to send it. The Automation API says "Only admins can request admin
// access."; the Document API "Insufficient permissions to request
// admin-access", so the match ignores case and the hyphen.
func isAdminAccessRefusal(err error) bool {
	msg := strings.ToLower(strings.ReplaceAll(err.Error(), "-", " "))
	return strings.Contains(msg, "request admin access")
}
