package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/apply"
	"github.com/Dynatrace/dtctl/internal/auth"
	"github.com/Dynatrace/dtctl/internal/stability"
)

// applyTypedSince is the release that added `apply <type> -f`.
const applyTypedSince = "0.50.0"

// applyTypeSpec describes one `apply <type>` subcommand.
type applyTypeSpec struct {
	resource apply.ResourceType
	name     string   // the command name, as typed: apply <name>
	aliases  []string // other spellings, matching get/create where they exist
	noun     string   // the resource in prose: "a dashboard"
	example  string   // the file name the examples use

	// writeID marks the types whose apply writes a created resource's ID back
	// into the file (--write-id). The others identify a resource by a field
	// the file already carries, or have no write-back.
	writeID bool
	// document marks the document family: dashboards, notebooks and
	// documents of any type. They take --label and --create-snapshot.
	document bool
	// docType marks `apply document`, the one command that takes --type.
	docType bool
	// adminScope, when set, gives the type --admin-access, which needs this
	// scope.
	adminScope string
	// draft gives the type --draft: apply to the draft, not the live resource.
	draft bool
	// resolvesUser marks the types whose apply finds the current user (an
	// ownership check on update, or a detector's default actor).
	resolvesUser bool
	// scopesAny marks the types whose payload decides what is called with
	// the caller's token, as for `create` of the same type.
	scopesAny bool
}

// applyTypeSpecs are the `apply <type>` subcommands, one per
// apply.ExplicitResourceTypes entry (TestApplyTypedCoversExplicitResourceTypes).
var applyTypeSpecs = []applyTypeSpec{
	{resource: apply.ResourceAnomalyDetector, name: "anomaly-detector", aliases: []string{"anomaly-detectors", "ad"}, noun: "an anomaly detector", example: "detector.yaml", resolvesUser: true, scopesAny: true},
	{resource: apply.ResourceBucket, name: "bucket", aliases: []string{"buckets", "bkt"}, noun: "a Grail bucket", example: "bucket.yaml"},
	{resource: apply.ResourceDashboard, name: "dashboard", aliases: []string{"dashboards", "dash", "db"}, noun: "a dashboard", example: "dashboard.yaml", writeID: true, document: true, resolvesUser: true},
	{resource: apply.ResourceDocument, name: "document", aliases: []string{"documents", "doc"}, noun: "a document of any type", example: "doc.yaml", writeID: true, document: true, docType: true, resolvesUser: true},
	{resource: apply.ResourceNotebook, name: "notebook", aliases: []string{"notebooks", "nb"}, noun: "a notebook", example: "notebook.yaml", writeID: true, document: true, resolvesUser: true},
	{resource: apply.ResourceSegment, name: "segment", aliases: []string{"segments", "seg"}, noun: "a filter segment", example: "segment.yaml", resolvesUser: true},
	{resource: apply.ResourceSettings, name: "settings", aliases: []string{"setting"}, noun: "a settings object", example: "setting.yaml", adminScope: auth.SettingsAdminScope},
	{resource: apply.ResourceSLO, name: "slo", aliases: []string{"slos"}, noun: "an SLO", example: "slo.yaml"},
	{resource: apply.ResourceWorkflow, name: "workflow", aliases: []string{"workflows", "wf"}, noun: "a workflow", example: "workflow.yaml", writeID: true, adminScope: auth.WorkflowAdminScope, resolvesUser: true, draft: true},
}

// applyTypedCmds are the singleton tree's `apply <type>` subcommands.
var applyTypedCmds = newApplyTypedCmds()

// newApplyTypedCmds builds one `apply <type>` subcommand per applyTypeSpecs entry.
func newApplyTypedCmds() []*cobra.Command {
	cmds := make([]*cobra.Command, 0, len(applyTypeSpecs))
	for _, spec := range applyTypeSpecs {
		cmds = append(cmds, newApplyTypedCmd(spec))
	}
	return cmds
}

// newApplyTypedCmd builds `apply <type> -f <file>`: `apply -f` with the
// resource type named on the command line instead of detected from the file.
func newApplyTypedCmd(spec applyTypeSpec) *cobra.Command {
	resource := spec.resource
	c := &cobra.Command{
		Use:     spec.name + " -f <file>",
		Aliases: spec.aliases,
		Short:   fmt.Sprintf("Apply a configuration to create or update %s", spec.noun),
		Long:    applyTypedLong(spec),
		Args:    noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runApply(cmd, resource)
		},
	}
	c.Flags().StringP("file", "f", "", "file containing resource definition, or - for stdin (required)")
	markFileFlag(c, "file", fileValuePath)
	c.Flags().StringArray("set", []string{}, "set template variable (key=value)")
	c.Flags().Bool("show-diff", false, "show diff of changes when updating existing resources")
	c.Flags().Bool("no-hooks", false, "skip pre-apply and post-apply hooks")
	if spec.writeID {
		c.Flags().String("id", "", "override or inject resource ID (use with --write-id to stamp ID into file)")
		c.Flags().Bool("write-id", false, "write the created resource ID back into the source file for idempotent future applies")
		markWritesTo(c, "write-id", "file")
	} else {
		c.Flags().String("id", "", "the ID of the resource to update, overriding any in the file")
	}
	if spec.docType {
		c.Flags().String("type", "", "document type (e.g. launchpad, acme:config) when the file has no \"type\" field, or to override it")
	}
	if spec.document {
		c.Flags().StringArray("label", []string{}, "document classification label (repeatable); replaces the document's labels, overriding any in the payload (labels cannot be cleared, only replaced)")
		c.Flags().Bool("create-snapshot", false, "snapshot the document's current state before updating it, so the previous version stays available via 'dtctl history'/'dtctl restore'")
		c.Flags().String("snapshot-description", "", "description for the snapshot created by --create-snapshot (max 128 characters)")
		c.Flags().Bool("write-version", false, "after a document is written, set the root \"version\" in the file to its new version, so the file can be applied again")
		markWritesTo(c, "write-version", "file")
		c.Flags().Bool("overwrite", false, "update a document even if the file was exported at another version than the live one, replacing the changes made since")
	}
	if spec.adminScope != "" {
		addApplyTypedAdminAccessFlag(c, spec.noun, spec.adminScope)
	}
	if spec.draft {
		c.Flags().Bool("draft", false, "create or update the workflow's draft instead of the live workflow; an unknown or missing id creates an undeployed workflow")
	}
	stability.Mark(c, stability.Experimental, applyTypedSince)
	if spec.scopesAny {
		markScopesAny(c)
	}
	if spec.resolvesUser {
		markResolvesUser(c)
	}
	markFlagRequiredNonEmpty(c, "file")
	return c
}

// addApplyTypedAdminAccessFlag declares --admin-access on an `apply <type>`
// that takes it. Unlike addApplyAdminAccessFlag it records no since-version of
// its own: the flag is as new as its command and inherits the command's tier.
func addApplyTypedAdminAccessFlag(c *cobra.Command, noun, scope string) {
	c.Flags().Bool("admin-access", false,
		"act on "+noun+" you neither own nor were shared; requires the "+scope+" scope and IAM permission")
	_ = c.Flags().SetAnnotation("admin-access", adminScopeAnnotation, []string{scope})
}

// applyTypedLong is the help text of `apply <type>`.
func applyTypedLong(spec applyTypeSpec) string {
	var b strings.Builder
	fmt.Fprintf(&b, `Apply a configuration to create or update %s from a YAML or JSON file.

This is 'dtctl apply -f' with the resource type named on the command line
instead of detected from the file's content: the file is applied as %s,
whatever fields it carries. Use it when detection picks the wrong type, or to
make a script state what it applies. 'dtctl apply -f' still detects the type.

How it works:
  - If the file identifies an existing resource: UPDATE
  - Otherwise: CREATE

Files containing an array are applied element by element, each as %s.
`, spec.noun, spec.noun, spec.noun)

	if spec.resource == apply.ResourceDashboard || spec.resource == apply.ResourceNotebook {
		fmt.Fprintf(&b, `
A document whose own "type" field names another kind is refused rather than
stored as a %s.
`, spec.name)
	}
	if spec.draft {
		b.WriteString(`
With --draft the file goes to the workflow's draft; the live workflow is left
as it is. The action is "created" when no draft existed before (also for a
workflow that is deployed), "updated" when an existing draft was replaced. An
unknown or missing id creates an undeployed workflow.
`)
	}
	if spec.docType {
		b.WriteString(`
The document type comes from --type, else from the file's "type" field. A .md
file, or --type markdown, is uploaded as a markdown document.
`)
	}

	fmt.Fprintf(&b, `
Examples:
  # Create or update %[1]s
  dtctl apply %[2]s -f %[3]s

%[4]s  # Preview the change, or show what an update changed
  dtctl apply %[2]s -f %[3]s --dry-run
  dtctl apply %[2]s -f %[3]s --show-diff

  # Apply a template to a known resource, with template variables
  dtctl apply %[2]s -f %[3]s --id <id> --set environment=prod
`, spec.noun, spec.name, spec.example, writeIDExample(spec))
	if spec.docType {
		b.WriteString(`
  # Apply a file without a "type" field as a custom document type
  dtctl apply document -f raw-content.json --type acme:config --id acme-config
`)
	}
	if spec.document {
		fmt.Fprintf(&b, `
  # Keep the previous version recoverable
  dtctl apply %s -f %s --create-snapshot
`, spec.name, spec.example)
	}
	return b.String()
}

// writeIDExample is the --write-id example of `apply <type>`, empty for a type
// without write-back.
func writeIDExample(spec applyTypeSpec) string {
	if !spec.writeID {
		return ""
	}
	return fmt.Sprintf(`  # Create, and stamp the generated ID back into the file
  dtctl apply %s -f %s --write-id

`, spec.name, spec.example)
}

func init() {
	for _, c := range applyTypedCmds {
		applyCmd.AddCommand(c)
	}
}
