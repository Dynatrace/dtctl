package cmd

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/auth"
	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/stability"
)

// workflowAdminAccessSince is the release that introduced the workflow
// commands' --admin-access (#700).
const workflowAdminAccessSince = "0.48.0"

// adminScopeAnnotation, on an --admin-access flag, names the scopes the flag
// may need: one per API it reaches (apply's names two). A 403 on a run with the
// flag set is then rewritten by adminAccessError into one that names both gates
// of the scope the refusal is about.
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

// adminAccessRequested reports whether the command was run with --admin-access.
// It is false on a command that does not declare the flag.
func adminAccessRequested(cmd *cobra.Command) bool {
	on, err := cmd.Flags().GetBool("admin-access")
	return err == nil && on
}

// adminAccessError rewrites the API's refusal of admin access, on a run with an
// annotated --admin-access set, into the error adminAccessDenied builds. Every
// other error passes through untouched, a 403 included: with the flag set, a
// token that lacks the operation's own scope (automation:workflows:write for
// edit or apply) still gets a 403, and admin-scope advice would point at the
// wrong fix.
//
// The annotation may name several scopes (apply's flag reaches the Automation
// and the Settings API); the error names the one the refusal is about.
//
// It is applied once, around every RunE (installScopePreflight), rather than by
// each command, so that a command's RunE stays its own function.
func adminAccessError(c *cobra.Command, err error) error {
	if err == nil || !isPermissionDenied(err) {
		return err
	}
	f := c.Flags().Lookup("admin-access")
	if f == nil || len(f.Annotations[adminScopeAnnotation]) == 0 {
		return err
	}
	if on, getErr := c.Flags().GetBool("admin-access"); getErr != nil || !on {
		return err
	}
	scope, refused := adminAccessRefusal(err, f.Annotations[adminScopeAnnotation])
	if !refused {
		return err
	}
	var cfg *config.Config
	if loaded, loadErr := loadConfig(cmdContext(c)); loadErr == nil {
		cfg = loaded
	}
	return adminAccessDenied(err, cfg, scope, c.CommandPath()+" --admin-access")
}

// adminAccessRefusal reports whether a 403 is the API refusing the adminAccess
// parameter itself, as opposed to some other denial on a run that happened to
// send it, and which of scopes the refusal is about. The Automation API says
// "Only admins can request admin access."; the Document API "Insufficient
// permissions to request admin-access", so that match ignores case and the
// hyphen, and names the first scope. The Settings API says "Missing permission
// settings:objects:admin", naming the scope itself.
func adminAccessRefusal(err error, scopes []string) (string, bool) {
	msg := strings.ToLower(err.Error())
	for _, scope := range scopes {
		if strings.Contains(msg, "missing permission "+strings.ToLower(scope)) {
			return scope, true
		}
	}
	if strings.Contains(strings.ReplaceAll(msg, "-", " "), "request admin access") {
		return scopes[0], true
	}
	return "", false
}
