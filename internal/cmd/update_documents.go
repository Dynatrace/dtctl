package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/apply"
	"github.com/Dynatrace/dtctl/internal/stability"
	"github.com/Dynatrace/dtctl/internal/suggest"
	"github.com/Dynatrace/dtctl/internal/util/template"
)

// updateDocumentCmd updates an existing document of any type from a file.
//
// It is the update-only counterpart to 'create document': it accepts the same
// --type + --id handling but fails instead of creating when the target document
// does not exist. For create-or-update semantics use 'dtctl apply' instead.
var updateDocumentCmd = newUpdateDocumentCmd()

func newUpdateDocumentCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "document -f <file> --id <id> [--type <type>]",
		Short: "Update an existing document of any type from a file",
		Long: `Update an existing document from a YAML or JSON file.

This is the update-only counterpart to 'create document'. It works for any
document type — dashboard, notebook, launchpad, or custom app documents such as
acme:config — and completes the round-trip that 'create document' starts:

  dtctl get document acme-config -o yaml > doc.yaml
  # edit doc.yaml...
  dtctl update document -f doc.yaml                # type + id read from the file

Use -o yaml (not -o json) for the export: JSON output is wrapped in a result
envelope that this command cannot read back; YAML is emitted as the plain
document.

Markdown documents (--type markdown, or a .md file) take plain markdown instead
of YAML or JSON. The file is uploaded unchanged as text/markdown and replaces
the document body; --id is required because the file carries no id. A YAML
file exported with 'dtctl get document -o yaml' carries its id and type, and
its "content" string becomes the body.

The document type is resolved from --type, falling back to the "type" field in
the payload. The target ID is resolved from --id, falling back to the "id" field
in the payload. Unlike 'apply', this command fails if the document does not
already exist, so a typo in the ID never silently creates a new document.

Labels are set with repeatable --label flags, or carried in the payload under a
"labels" array (as produced by 'dtctl get document -o yaml'). Providing labels
replaces the document's entire label set; omitting them leaves labels unchanged.
Labels cannot be cleared, only replaced.

A document exported with 'dtctl get document -o yaml' carries the version it was
exported at. If someone changed the document since, the update replaces their
change: it goes ahead, and warns with a diff of what it replaced. A future
release of dtctl will refuse such an update as a conflict. Pass --overwrite to
replace the live version on purpose, without the warning. The version counts
also when --id names the document. A file without a root "version" is written
over the live version. Pass --write-version to set the file's version to the
new one after each successful update, so you can edit and update the same file
again.

Updates overwrite the document's content in place. Pass --create-snapshot to keep
the pre-update state as a snapshot, recoverable via 'dtctl history document' and
'dtctl restore document'. The API keeps at most 50 snapshots per document and
allows at most 5 per document per minute.

Examples:
  # Round-trip update (type and id come from the exported file)
  dtctl update document -f doc.yaml

  # Update a custom document by explicit type and id
  dtctl update document -f content.json --type acme:config --id acme-config

  # Overwrite a markdown document with a .md file
  dtctl update document -f strategy.md --id <document-id>

  # Replace the document's labels
  dtctl update document -f doc.yaml --label team-a --label env:prod

  # Preview the change without applying it
  dtctl update document -f doc.yaml --dry-run

  # Show what changed
  dtctl update document -f doc.yaml --show-diff

  # Keep the previous content as a snapshot before overwriting it
  dtctl update document -f doc.yaml --create-snapshot

  # Replace the live version even if the document changed since the export
  dtctl update document -f doc.yaml --overwrite

  # Keep the file's version current, to edit and update it again
  dtctl update document -f doc.yaml --write-version

  # Snapshot with a description
  dtctl update document -f doc.yaml --create-snapshot --snapshot-description "before Q3 rework"

See also:
  dtctl create document --help   # create a new document of any type
  dtctl apply --help             # create-or-update semantics
`,
		Aliases: []string{"doc"},
		Args:    noArgs,
		RunE:    updateDocumentRunE,
	}
	c.Flags().StringP("file", "f", "", "file containing the document definition, or - for stdin (required)")
	markFileFlag(c, "file", fileValuePath)
	c.Flags().String("type", "", "document type (e.g. launchpad, acme:config); read from payload if not provided")
	c.Flags().String("id", "", "ID of the document to update; read from payload if not provided")
	c.Flags().StringArray("set", []string{}, "set template variable (key=value)")
	c.Flags().StringArray("label", []string{}, "classification label to set (repeatable); replaces the document's labels (cannot be cleared, only replaced). Falls back to labels in the payload")
	c.Flags().Bool("create-snapshot", false, "snapshot the document's current state before updating it, so the previous version stays available via 'dtctl history document'/'dtctl restore document'")
	c.Flags().String("snapshot-description", "", "description for the snapshot created by --create-snapshot (max 128 characters)")
	c.Flags().Bool("show-diff", false, "show a diff of the change")
	c.Flags().Bool("write-version", false, "after a document is written, set the root \"version\" in the file to its new version, so the file can be applied again")
	markWritesTo(c, "write-version", "file")
	c.Flags().Bool("overwrite", false, "replace the changes made to the document since the file's version without a warning; a future release will refuse such an update without it")
	stability.MarkStable(c)
	stability.MarkFlagStable(c, "overwrite")
	stability.MarkFlagStable(c, "write-version")
	markResolvesUser(c)
	markFlagRequiredNonEmpty(c, "file")
	return c
}

// updateDocumentRunE updates a document by delegating to the shared applier with
// update-only semantics (RequireExisting). Reusing the applier keeps document
// content extraction, ownership-aware safety checks, dry-run, and diff rendering
// identical to 'apply'.
func updateDocumentRunE(cmd *cobra.Command, _ []string) error {
	file, _ := cmd.Flags().GetString("file")
	docType, _ := cmd.Flags().GetString("type")
	docType = inferDocumentType(docType, file)
	id, _ := cmd.Flags().GetString("id")
	setFlags, _ := cmd.Flags().GetStringArray("set")
	labels, _ := cmd.Flags().GetStringArray("label")
	dryRunFlag, _ := cmd.Flags().GetBool("dry-run")
	showDiff, _ := cmd.Flags().GetBool("show-diff")
	createSnapshot, _ := cmd.Flags().GetBool("create-snapshot")
	snapshotDescription, _ := cmd.Flags().GetString("snapshot-description")
	overwrite, _ := cmd.Flags().GetBool("overwrite")
	writeVersion, _ := cmd.Flags().GetBool("write-version")

	if err := validateSnapshotFlags(cmd); err != nil {
		return err
	}
	if file == "-" && writeVersion {
		return &suggest.FlagError{Flag: "write-version", Message: "--write-version cannot be used with -f - (stdin): there is no file to write the version back to; save the input to a file first"}
	}

	fileData, err := readFileFlag(cmdContext(cmd), "file", file)
	if err != nil {
		return fmt.Errorf("failed to read file: %w", err)
	}

	var templateVars map[string]interface{}
	if len(setFlags) > 0 {
		templateVars, err = template.ParseSetFlags(setFlags)
		if err != nil {
			return fmt.Errorf("invalid --set flag: %w", err)
		}
	}

	cfg, err := loadConfig(cmdContext(cmd))
	if err != nil {
		return err
	}
	c, err := newClientFromConfig(cmdContext(cmd), cfg)
	if err != nil {
		return err
	}

	// The file name tells a .md body from a JSON/YAML document that wraps one.
	applier := newApplier(cmdContext(cmd), c).WithSourceFile(sourceName(file))
	if !dryRunFlag {
		checker, err := NewSafetyChecker(cfg)
		if err != nil {
			return err
		}
		applier = applier.WithSafetyChecker(checker)
	}

	results, err := applier.Apply(fileData, apply.ApplyOptions{
		TemplateVars:        templateVars,
		DryRun:              dryRunFlag,
		ShowDiff:            showDiff,
		OverrideID:          id,
		Type:                docType,
		Labels:              labels,
		RequireExisting:     true,
		CreateSnapshot:      createSnapshot,
		SnapshotDescription: snapshotDescription,
		Overwrite:           overwrite,
		WriteVersion:        writeVersion,
	})
	if err != nil {
		return err
	}

	printer := newPrinterCtx(cmdContext(cmd))
	if ap := enrichAgent(printer, "update", "document"); ap != nil {
		forwardApplyWarnings(ap, results)
	}
	if len(results) == 1 {
		return printer.Print(results[0])
	}
	items := make([]interface{}, len(results))
	for i, r := range results {
		items[i] = r
	}
	return printer.PrintList(items)
}

// Declared stable: the invocation and output contract of this command is
// additive-only. Stable is never implied -- see AGENTS.md "Stability Tiers".
