package cmd

import (
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/apply"
	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/stability"
	"github.com/Dynatrace/dtctl/internal/suggest"
	"github.com/Dynatrace/dtctl/internal/util/template"
)

// applyCmd represents the apply command
var applyCmd = newApplyCmd()

func newApplyCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "apply -f <file>",
		Short: "Apply a configuration to create or update resources",
		Long: `Apply a configuration to create or update resources from YAML or JSON files.

The apply command reads a resource definition from a file and applies it to the
Dynatrace environment. Resources are updated if they already exist (based on ID).

How it works:
  - If the file contains an 'id' field and that resource exists: UPDATE
  - If the file contains an 'id' field but resource doesn't exist: CREATE with that ID
  - If the file has no 'id' field: CREATE with auto-generated ID

This is similar to 'kubectl apply' - use it to keep resources in sync with their
file definitions. For round-trip workflows, use 'dtctl get <resource> -o yaml' to
export, edit, and apply back.

Idempotent local workflow (--write-id):
  Use --write-id on first apply to stamp the generated ID back into the source file.
  Every subsequent apply will then update in place automatically — no manual ID
  tracking required.

    dtctl apply -f dashboard.yaml --write-id   # creates, stamps id into file
    dtctl apply -f dashboard.yaml              # updates the same dashboard

  If you forgot --write-id on the first run, use --id to recover without creating
  a duplicate:

    dtctl apply -f dashboard.yaml --write-id --id <id-from-first-run>

Template-driven deployments (--id):
  Keep a reusable template file (no ID) and supply the target ID externally.
  Ideal for CI pipelines or deploying the same template to a known resource.

    dtctl apply -f template.yaml --id $DASHBOARD_ID

Template variables can be used with the --set flag for reusable configurations,
making it easy to deploy the same resource across multiple environments.

Supported resource types:
  - Workflows (automation)
  - Scheduling rules (automation)
  - Dashboards
  - Notebooks
  - Documents of any type (launchpad, custom app documents, e.g. acme:config)
  - SLOs
  - Grail buckets
  - Settings objects
  - Extension monitoring configurations

Naming the resource type (apply <type>):
  'dtctl apply -f' detects the resource type from the file's content. To name it
  instead, put the type before -f; the file is then applied as that type,
  without detection:

    dtctl apply dashboard -f dashboard.yaml
    dtctl apply workflow -f workflow.yaml --write-id

  Types: anomaly-detector, bucket, dashboard, document, notebook, segment,
  settings, slo, workflow. 'dtctl apply <type> --help' lists each one's flags.

Custom document types (--type):
  Documents exported with 'dtctl get document -o yaml' carry their "type" field
  and are detected automatically, so the export → edit → apply round-trip works
  for any document type. Use --type to apply a file that has no embedded type, or
  to force a specific type:

    dtctl get document acme-config -o yaml > doc.yaml   # includes "type"
    dtctl apply -f doc.yaml                              # updates, type auto-detected
    dtctl apply -f raw-content.json --type acme:config --id acme-config

  Use -o yaml (not -o json) for the round-trip: JSON output is wrapped in a
  result envelope that apply cannot read back; YAML is emitted as the plain
  document.

  Labels ride along in an exported document and are preserved on a round-trip
  apply. Override them with repeatable --label flags (this replaces the full
  set; labels cannot be cleared, only replaced):

    dtctl apply -f doc.yaml --label team-a --label env:prod

Markdown documents (--type markdown, or a .md file):
  The file is plain markdown, not YAML or JSON. It is uploaded unchanged as
  text/markdown. A new document is named by its first "# heading", else the file
  name. Pass --id to overwrite an existing markdown document; the name is kept.
  Use --type markdown when reading from stdin. A YAML or JSON file with
  "type: markdown" (as 'dtctl get document -o yaml' exports it) uploads its
  "content" string, and its id and name apply:

    dtctl apply -f strategy.md                               # create
    dtctl apply -f strategy.md --id <document-id>            # overwrite

Version history (--create-snapshot):
  Document updates overwrite content in place. Pass --create-snapshot to have the
  API keep the pre-update state as a snapshot first, so it stays recoverable with
  'dtctl history document' and 'dtctl restore document':

    dtctl apply -f doc.yaml --create-snapshot
    dtctl apply -f doc.yaml --create-snapshot --snapshot-description "before Q3 rework"

  The flag applies to documents only and is a no-op when the document is created
  rather than updated. The API keeps at most 50 snapshots per document and rejects
  more than 5 snapshots per document per minute, so avoid it in tight apply loops.

Version check (documents, --overwrite):
  A document exported with 'dtctl get <dashboard|notebook|document> -o yaml'
  carries the version it was exported at. Applying it updates the document only
  if that is still the live version; if someone changed the document since, the
  apply is refused (a conflict) rather than undoing their change. Export the
  document again and redo your edits, or pass --overwrite to replace the live
  version anyway:

    dtctl apply -f dashboard.yaml --overwrite

  To edit and apply the same file again, pass --write-version: after each
  successful write it sets the file's root "version" to the new one (only that
  value changes). Use it on a working copy, not on a file kept in git.

    dtctl apply -f dashboard.yaml --write-version

  Only an export's root "version" counts, also when --id aims the file at
  another document. A file without one, and a file that holds only the
  content, are applied over the live version, as before. A
  version belongs to one document in one environment: leave it out of files
  kept in git, used as templates with --id, or applied to several environments,
  since every apply writes a new version.

Array input (bulk apply):
  Files containing an array of resources (e.g., from 'dtctl get settings --schema ...
  -o yaml') are applied element-by-element. Partial failures do not abort the batch;
  successful results are printed and a summary error reports any failures.

Examples:
  # Create a new dashboard and stamp the ID back into the file
  dtctl apply -f dashboard.yaml --write-id

  # Update existing dashboard (file exported with 'get' command includes ID)
  dtctl get dashboard my-dash -o yaml > dashboard.yaml
  # Edit dashboard.yaml...
  dtctl apply -f dashboard.yaml  # Updates the existing dashboard

  # Forgot --write-id on first run? Recover without creating a duplicate:
  dtctl apply -f dashboard.yaml --write-id --id <id-from-first-run>

  # CI/scripting: apply template to a known target resource
  dtctl apply -f template.yaml --id $DASHBOARD_ID

  # Update a settings object
  dtctl get settings <objectId> -o yaml > setting.yaml
  # Edit setting.yaml (modify the 'value' field)...
  dtctl apply -f setting.yaml  # Updates the existing setting

  # Bulk update settings (round-trip from get --schema)
  dtctl get settings --schema builtin:rum.web.enablement -o yaml > rum-settings.yaml
  # Edit rum-settings.yaml (modify values for specific applications)...
  dtctl apply -f rum-settings.yaml  # Updates all settings in the file

  # Update a workflow or settings object you do not own (admin access;
  # workflows and settings objects only)
  dtctl apply -f workflow.yaml --admin-access

  # Apply with template variables
  dtctl apply -f dashboard.yaml --set environment=prod --set owner=team-a

  # Preview changes before applying
  dtctl apply -f notebook.yaml --dry-run

  # See what changed when updating
  dtctl apply -f dashboard.yaml --show-diff

  # Apply and get JSON output (for scripting/CI)
  dtctl apply -f dashboard.yaml -o json

  # Apply and get YAML output
  dtctl apply -f workflow.yaml -o yaml

  # Apply with wide table (includes URL for dashboards/notebooks)
  dtctl apply -f notebook.yaml -o wide

Note: The 'create' command always creates new resources. Use 'apply' to keep
resources in sync with their file definitions.
`,
		// A word after apply is refused, with a pointer to 'apply fm' when
		// it names a Feature Management resource.
		Args: func(cmd *cobra.Command, args []string) error {
			file, _ := cmd.Flags().GetString("file")
			if err := applyArgsError(cmd, args, file); err != nil {
				return err
			}
			return noArgs(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runApply(cmd, "")
		},
	}
	c.Flags().StringP("file", "f", "", "file containing resource definition, or - for stdin (required)")
	markFileFlag(c, "file", fileValuePath)
	c.Flags().StringArray("set", []string{}, "set template variable (key=value)")
	c.Flags().Bool("show-diff", false, "show diff of changes when updating existing resources")
	c.Flags().Bool("no-hooks", false, "skip pre-apply and post-apply hooks")
	c.Flags().String("id", "", "override or inject resource ID (use with --write-id to stamp ID into file)")
	c.Flags().Bool("write-id", false, "write the created resource ID back into the source file for idempotent future applies")
	markWritesTo(c, "write-id", "file")
	c.Flags().String("type", "", "document type (e.g. launchpad, acme:config); forces the file to be applied as a document of this type")
	c.Flags().StringArray("label", []string{}, "document classification label (repeatable); replaces the document's labels, overriding any in the payload (labels cannot be cleared, only replaced)")
	c.Flags().Bool("create-snapshot", false, "snapshot the document's current state before updating it, so the previous version stays available via 'dtctl history'/'dtctl restore' (documents only)")
	c.Flags().String("snapshot-description", "", "description for the snapshot created by --create-snapshot (max 128 characters)")
	c.Flags().Bool("write-version", false, "after a document is written, set the root \"version\" in the file to its new version, so the file can be applied again (documents only)")
	markWritesTo(c, "write-version", "file")
	c.Flags().Bool("overwrite", false, "update a document even if the file was exported at another version than the live one, replacing the changes made since (documents only)")
	addApplyAdminAccessFlag(c)
	stability.MarkStable(c)
	stability.MarkFlagStable(c, "overwrite")
	stability.MarkFlagStable(c, "write-version")
	markScopesInputDependent(c)
	markFlagRequiredNonEmpty(c, "file")
	return c
}

func init() {
	rootCmd.AddCommand(applyCmd)
}

// runApply is the body of `apply -f` and of every `apply <type> -f`. resource
// is the type the command line named, or "" to detect it from the file.
func runApply(cmd *cobra.Command, resource apply.ResourceType) error {
	file, _ := cmd.Flags().GetString("file")

	setFlags, _ := cmd.Flags().GetStringArray("set")
	dryRunFlag, _ := cmd.Flags().GetBool("dry-run")
	showDiff, _ := cmd.Flags().GetBool("show-diff")
	noHooks, _ := cmd.Flags().GetBool("no-hooks")
	overrideID, _ := cmd.Flags().GetString("id")
	writeID, _ := cmd.Flags().GetBool("write-id")
	docType, _ := cmd.Flags().GetString("type")
	// A .md file is a markdown document, unless the command line named a
	// resource that is not a document.
	if resource == "" || resource == apply.ResourceDocument {
		docType = inferDocumentType(docType, file)
	}
	labels, _ := cmd.Flags().GetStringArray("label")
	createSnapshot, _ := cmd.Flags().GetBool("create-snapshot")
	snapshotDescription, _ := cmd.Flags().GetString("snapshot-description")
	overwrite, _ := cmd.Flags().GetBool("overwrite")
	writeVersion, _ := cmd.Flags().GetBool("write-version")

	if err := validateSnapshotFlags(cmd); err != nil {
		return err
	}

	// --write-id rewrites the input file in place; a pipe has nothing to
	// write back to (and a file literally named "-" is not the input).
	if file == "-" && writeID {
		return &suggest.FlagError{Flag: "write-id", Message: "--write-id cannot be used with -f - (stdin): there is no file to write the ID back to; save the input to a file first"}
	}
	if file == "-" && writeVersion {
		return &suggest.FlagError{Flag: "write-version", Message: "--write-version cannot be used with -f - (stdin): there is no file to write the version back to; save the input to a file first"}
	}

	// Read the file
	fileData, err := readFileFlag(cmdContext(cmd), "file", file)
	if err != nil {
		return fmt.Errorf("failed to read file: %w", err)
	}

	// A Feature Management export belongs to 'apply fm': refuse it
	// before loading the config, so the error names the command. The
	// refusal looks for 'apply fm' under the apply group, which is the
	// parent of an 'apply <type>' command.
	if err := apply.DetectFeatureManagementFile(fileData, file); err != nil {
		group := cmd
		if resource != "" && cmd.Parent() != nil {
			group = cmd.Parent()
		}
		return fmFileRefusal(group, err)
	}

	// Parse template variables
	var templateVars map[string]interface{}
	if len(setFlags) > 0 {
		templateVars, err = template.ParseSetFlags(setFlags)
		if err != nil {
			return fmt.Errorf("invalid --set flag: %w", err)
		}
	}

	// Load configuration
	cfg, err := loadConfig(cmdContext(cmd))
	if err != nil {
		return err
	}

	c, err := newClientFromConfig(cmdContext(cmd), cfg)
	if err != nil {
		return err
	}

	// Create applier with safety checker (safety checks happen inside applier
	// with proper ownership determination for updates)
	applier := newApplier(cmdContext(cmd), c)
	// The source file is the --write-id writeback target (and hook
	// context) — it must be set regardless of whether hooks are
	// configured, or the id never lands back in the file.
	applier = applier.WithSourceFile(sourceName(file))
	if !dryRunFlag {
		checker, err := NewSafetyChecker(cfg)
		if err != nil {
			return err
		}
		applier = applier.WithSafetyChecker(checker)
	}

	// Configure pre-apply and post-apply hooks
	hooks, err := applyHooksFor(cmd, cfg, noHooks)
	if err != nil {
		return err
	}
	if hooks.pre != "" {
		applier = applier.WithPreApplyHook(hooks.pre)
	}
	if hooks.post != "" {
		applier = applier.WithPostApplyHook(hooks.post)
	}
	applier = applier.WithHookOutputs(hooks.out, hooks.out)

	// Apply the resource
	opts := apply.ApplyOptions{
		TemplateVars:        templateVars,
		DryRun:              dryRunFlag,
		ShowDiff:            showDiff,
		OverrideID:          overrideID,
		WriteID:             writeID,
		Type:                docType,
		Labels:              labels,
		CreateSnapshot:      createSnapshot,
		SnapshotDescription: snapshotDescription,
		Overwrite:           overwrite,
		WriteVersion:        writeVersion,
		AdminAccess:         adminAccessRequested(cmd),
		Resource:            resource,
	}

	results, applyErr := applier.Apply(fileData, opts)

	// For ListApplyError (partial batch failure), we still want to print
	// the successful results before returning the error.
	if applyErr != nil && len(results) == 0 {
		return applyErr
	}
	if len(results) == 0 {
		return fmt.Errorf("nothing was applied")
	}

	// Print structured output using the global -o flag.
	// The concrete type (DashboardApplyResult, WorkflowApplyResult, DryRunResult, etc.)
	// determines which columns/fields appear in the output.
	printer := newPrinterCtx(cmdContext(cmd))

	// Enrich agent output with apply-specific context
	resourceType := ""
	if base := extractApplyBase(results[0]); base != nil {
		resourceType = base.ResourceType
	}
	if ap := enrichAgent(printer, "apply", resourceType); ap != nil {
		ap.SetTotal(len(results))
		suggestions := buildApplySuggestions(results)
		ap.SetSuggestions(suggestions)
		// Forward any warnings from apply results
		var warnings []string
		for _, r := range results {
			if base := extractApplyBase(r); base != nil && len(base.Warnings) > 0 {
				warnings = append(warnings, base.Warnings...)
			}
		}
		if len(warnings) > 0 {
			ap.SetWarnings(warnings)
		}
	}

	if len(results) == 1 {
		if err := printer.Print(results[0]); err != nil {
			return err
		}
	} else {
		// Multiple results (e.g., connection list apply) — use list output
		items := make([]interface{}, len(results))
		for i, r := range results {
			items[i] = r
		}
		if err := printer.PrintList(items); err != nil {
			return err
		}
	}
	return applyErr
}

// applyFMResources are the Feature Management resources a caller may name
// after untyped apply when they meant 'apply fm', with the command that
// applies each. %[1]s is the file, %[2]s the feature.
var applyFMResources = map[string]string{
	"feature":            "dtctl apply fm feature -f %[1]s",
	"features":           "dtctl apply fm feature -f %[1]s",
	"feature-targeting":  "dtctl apply fm feature-targeting %[2]s --stage <releaseStageKey> -f %[1]s",
	"feature-targetings": "dtctl apply fm feature-targeting %[2]s --stage <releaseStageKey> -f %[1]s",
	"targeting":          "dtctl apply fm feature-targeting %[2]s --stage <releaseStageKey> -f %[1]s",
}

// applyArgsError refuses a positional argument to untyped apply, which
// detects the resource from the file and takes none. Cobra hands an apply
// with subcommands any word it does not recognize as an argument, so
// 'apply feature -f f.yaml' (missing 'fm') used to drop the word and apply
// the file as whatever its fields looked like.
func applyArgsError(cmd *cobra.Command, args []string, file string) error {
	if len(args) == 0 {
		return nil
	}
	if line, ok := applyFMResources[args[0]]; ok {
		if file == "" {
			file = "<file>"
		}
		feature := "<featureKey>"
		if len(args) > 1 {
			feature = quoteCommandArg(args[1])
		}
		line = fmt.Sprintf(line, file, feature)
		return &suggest.CommandError{
			Command:   args[0],
			Message:   fmt.Sprintf("unknown resource type %q: Feature Management files are applied with 'dtctl apply fm'", args[0]),
			UsageHint: "  " + line,
			Runnable:  []string{line},
		}
	}
	if dev := disabledDevelopmentChild(cmd, args[0]); dev != nil {
		return requireSubcommand(cmd, args)
	}
	if suggestion := suggest.FindClosest(args[0], collectSubcommands(cmd)); suggestion != nil {
		return requireSubcommand(cmd, args)
	}
	return &suggest.CommandError{
		Command:   args[0],
		Message:   fmt.Sprintf("unknown resource type %q: dtctl apply takes no arguments and detects the resource from the file", args[0]),
		UsageHint: "  dtctl apply -f <file>",
	}
}

// Declared stable: the invocation and output contract of this command is
// additive-only. Stable is never implied -- see AGENTS.md "Stability Tiers".

// applyHooks are the pre- and post-apply hook commands an apply runs, and
// where their output goes.
type applyHooks struct {
	pre, post string
	// out takes hook stdout and stderr alike, so stdout carries only the
	// structured result (JSON, YAML or table) whatever the output mode, and
	// whether the hook succeeds or fails.
	out io.Writer
}

// applyHooksFor reads the configured apply hooks, none under --no-hooks.
// Hooks execute arbitrary configured commands, so a host that does not grant
// ApplyHooks refuses an apply that has one configured: silently skipping a
// validation hook would be worse.
func applyHooksFor(cmd *cobra.Command, cfg *config.Config, noHooks bool) (applyHooks, error) {
	h := applyHooks{out: currentStderr(cmdContext(cmd))}
	if noHooks {
		return h, nil
	}
	h.pre, h.post = cfg.GetPreApplyHook(), cfg.GetPostApplyHook()
	if (h.pre != "" || h.post != "") && !currentCaps(cmdContext(cmd)).ApplyHooks {
		return applyHooks{}, &CapabilityError{Feature: "apply hooks"}
	}
	return h, nil
}

// fmFileRefusal is untyped apply's answer to a Feature Management file. With
// the opt-in it names the typed command; without it 'apply fm' does not
// exist, so it refuses the file without pointing at a command this build
// hides.
func fmFileRefusal(applyGroup *cobra.Command, err error) error {
	var fmErr *apply.FeatureManagementFileError
	if errors.As(err, &fmErr) && disabledDevelopmentChild(applyGroup, fmGroupName) != nil {
		return &invalidInputError{err: fmt.Errorf("unsupported resource kind %q: dtctl apply cannot apply this file", fmErr.Kind)}
	}
	return &invalidInputError{err: err}
}
