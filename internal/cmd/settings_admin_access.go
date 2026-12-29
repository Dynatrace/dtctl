package cmd

import (
	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/auth"
	"github.com/Dynatrace/dtctl/internal/stability"
)

// settingsAdminAccessSince is the release that introduced the settings
// commands' --admin-access (#873).
const settingsAdminAccessSince = "0.49.0"

// addSettingsAdminAccessFlag declares --admin-access on a settings-object
// command: every Settings API objects call the command makes then sends
// adminAccess=true, which makes the API act as if the caller owned every
// object. Without it, a schema with owner-based access control (OpenPipeline
// pipelines, for one) lists only the objects the caller owns or was shared,
// and refuses to change the others — whatever the safety level, which only
// gates what dtctl itself will attempt.
func addSettingsAdminAccessFlag(c *cobra.Command) {
	c.Flags().Bool("admin-access", false,
		"act on every settings object of the schema, not only those you own or were shared; requires the "+auth.SettingsAdminScope+" scope and IAM permission")
	_ = c.Flags().SetAnnotation("admin-access", adminScopeAnnotation, []string{auth.SettingsAdminScope})
	stability.MarkFlag(c, "admin-access", stability.Experimental, settingsAdminAccessSince)
}

// addApplyAdminAccessFlag declares apply's --admin-access, which reaches the
// Automation API for a workflow file and the Settings API for a settings
// object (apply refuses it for anything else). The annotation names both
// scopes, workflow first: adminAccessError picks the one the refusal is about.
// The flag dates from the workflow support (#700); settings joined in #873.
func addApplyAdminAccessFlag(c *cobra.Command) {
	c.Flags().Bool("admin-access", false,
		"act on a workflow or settings object you neither own nor were shared (workflows and settings objects only); requires the "+
			auth.WorkflowAdminScope+" (workflows) or "+auth.SettingsAdminScope+" (settings) scope and IAM permission")
	_ = c.Flags().SetAnnotation("admin-access", adminScopeAnnotation, []string{auth.WorkflowAdminScope, auth.SettingsAdminScope})
	stability.MarkFlag(c, "admin-access", stability.Experimental, workflowAdminAccessSince)
}
