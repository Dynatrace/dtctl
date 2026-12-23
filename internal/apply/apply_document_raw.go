package apply

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Dynatrace/dtctl/internal/resources/document"
	"github.com/Dynatrace/dtctl/internal/safety"
	"github.com/Dynatrace/dtctl/internal/util/template"
)

// rawDocument is a raw document's body plus the metadata an envelope file
// (see document.ParseRawEnvelope) carries for it; a bare body carries none.
type rawDocument struct {
	content     []byte
	name        string
	description string

	// envelope says the file is an envelope, not the bare body; version is
	// its root "version" (nil when absent): the document version the file says
	// it updates (see fileVersion).
	envelope bool
	version  interface{}
}

// applyRawDocument creates or updates a document whose content is plain text
// (markdown). The body is uploaded unchanged with the type's own Content-Type
// instead of being parsed as JSON/YAML. The input is either the body itself or
// a JSON/YAML envelope whose "content" string is the body (an export from 'get
// document -o yaml'); the envelope's id, name, description and labels apply
// where no flag sets them. The target is --id (OverrideID), else the
// envelope's id; without either a new document is created. Hooks run as for
// any other document, with the body on the pre-apply hook's stdin.
func (a *Applier) applyRawDocument(data []byte, opts ApplyOptions) ([]ApplyResult, error) {
	docType := opts.Type
	if opts.WriteID {
		return nil, fmt.Errorf("--write-id cannot be used with %s documents; pass --id instead", docType)
	}
	if err := checkAdminAccess(ResourceDocument, opts); err != nil {
		return nil, err
	}

	if len(opts.TemplateVars) > 0 {
		rendered, err := template.RenderTemplate(string(data), opts.TemplateVars)
		if err != nil {
			return nil, fmt.Errorf("template rendering failed: %w", err)
		}
		data = []byte(rendered)
	}

	// `apply document` checks the input as it will be uploaded: after
	// template rendering, which can turn it into a list.
	if opts.Resource == ResourceDocument {
		if err := checkRawDocumentInput(data, a.sourceFile); err != nil {
			return nil, err
		}
	}

	doc := rawDocument{content: data}
	if !document.HasMarkdownExtension(a.sourceFile) {
		env, err := document.ParseRawEnvelope(data)
		if err != nil {
			return nil, fmt.Errorf("invalid %s document: %w", docType, err)
		}
		if env != nil {
			if env.Type != "" && env.Type != docType {
				return nil, fmt.Errorf("the file is a %s document, not a %s document", env.Type, docType)
			}
			doc = rawDocument{content: env.Content, name: env.Name, description: env.Description, envelope: true, version: env.Version}
			if opts.OverrideID == "" {
				opts.OverrideID = env.ID
			}
			if len(opts.Labels) == 0 {
				opts.Labels = env.Labels
			}
		}
	}
	if len(bytes.TrimSpace(doc.content)) == 0 {
		return nil, fmt.Errorf("%s document content is empty", docType)
	}
	// A bare body has no place for a version.
	if opts.WriteVersion && !doc.envelope {
		return nil, fmt.Errorf("--write-version needs a YAML or JSON file with a \"content\" key, as 'dtctl get document <id> -o yaml' writes it: a %s file is the body itself, with no place for a version", docType)
	}

	if err := a.runPreApplyHook(ResourceDocument, doc.content, opts); err != nil {
		return nil, err
	}

	result, err := a.writeRawDocument(doc, docType, opts)
	if err != nil {
		return nil, err
	}
	results := []ApplyResult{result}
	if !opts.DryRun {
		a.runPostApplyHook(ResourceDocument, results, opts)
	}
	return results, nil
}

// writeRawDocument sends a raw document: an update when the target id names an
// existing document of the same type, a create otherwise. A dry run makes the
// same lookup, so it reports the action (and refusal) the real run would.
func (a *Applier) writeRawDocument(doc rawDocument, docType string, opts ApplyOptions) (ApplyResult, error) {
	contentType := document.RawContentType(docType)
	id := opts.OverrideID
	handler := document.NewHandler(a.client)
	var warnings []string

	if id != "" {
		metadata, err := handler.GetMetadata(id)
		if err == nil {
			return a.updateRawDocument(handler, metadata, doc, docType, contentType, opts)
		}
		lookupErr := lookupError(docType, id, err)
		if opts.RequireExisting {
			if lookupErr == nil {
				return nil, fmt.Errorf("%s %q not found (use 'dtctl create document' to create it)", docType, id)
			}
			return nil, fmt.Errorf("cannot verify %s %q for update: %w", docType, id, err)
		}
		if lookupErr != nil {
			return nil, lookupErr
		}
		if isUUID(id) {
			// The Documents API rejects UUID-formatted IDs on create.
			id = ""
			a.stderrWarn(&warnings, "Creating new %s (UUID IDs cannot be reused across tenants)", docType)
		}
	} else if opts.RequireExisting {
		return nil, fmt.Errorf("cannot update %s without an id: provide --id", docType)
	}

	name := firstNonEmpty(doc.name, a.rawDocumentName(doc.content, docType))
	if opts.DryRun {
		return rawDryRunResult(ActionCreated, docType, id, name, "", warnings), nil
	}
	if err := a.checkSafety(safety.OperationCreate, safety.OwnershipUnknown); err != nil {
		return nil, err
	}
	result, err := handler.Create(document.CreateRequest{
		ID:          id,
		Name:        name,
		Type:        docType,
		Description: doc.description,
		Content:     doc.content,
		ContentType: contentType,
		Labels:      opts.Labels,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create %s: %w", docType, err)
	}
	resultID := firstNonEmpty(result.ID, id, "(ID not returned)")
	a.applyVersionWriteBack(opts, result.ID, result.Version, &warnings)
	return a.buildDocumentResult(ActionCreated, docType, resultID, firstNonEmpty(result.Name, name), result.Version, 0, warnings, opts.Labels), nil
}

// updateRawDocument overwrites the existing document metadata describes. The
// name changes only when an envelope names it; a bare body keeps the old one.
func (a *Applier) updateRawDocument(handler *document.Handler, metadata *document.DocumentMetadata, doc rawDocument, docType, contentType string, opts ApplyOptions) (ApplyResult, error) {
	id := metadata.ID
	if id == "" {
		id = opts.OverrideID
	}
	// A bare body carries no type of its own, so nothing else stops a markdown
	// file from replacing a dashboard's body.
	if metadata.Type != docType {
		return nil, fmt.Errorf("document %q is a %s, not a %s document: refusing to overwrite it with %s content", id, metadata.Type, docType, docType)
	}
	// An envelope exported at another version undoes the changes made since:
	// for now the update goes ahead, with a warning that a future release will
	// refuse it.
	version, hasVersion, versionWarning := lockVersion(true, doc.version, opts)
	stale := checkFileVersion(version, hasVersion, opts, docType, id, metadata, a.nameUser)
	if opts.DryRun {
		var warnings []string
		if versionWarning != "" {
			a.warn(&warnings, versionWarning)
		}
		if stale != nil {
			a.warn(&warnings, stale.Warning(true))
		}
		return rawDryRunResult(ActionUpdated, docType, id, firstNonEmpty(doc.name, metadata.Name), metadata.Name, warnings), nil
	}
	ownership := a.determineOwnership(metadata.Owner)
	if err := a.checkSafety(safety.OperationUpdate, ownership); err != nil {
		return nil, err
	}
	var warnings []string
	if versionWarning != "" {
		a.warn(&warnings, versionWarning)
	}
	if stale != nil {
		stale.addDiff(handler, doc.content, a.sourceFile, opts.inputFormat)
	}
	if opts.ShowDiff {
		if existing, err := handler.Get(id); err == nil {
			a.showLineDiff(string(existing.Content), string(doc.content), docType)
		}
	}
	result, err := handler.UpdateDocument(id, metadata.Version, document.UpdateRequest{
		Content:             doc.content,
		ContentType:         contentType,
		Name:                doc.name,
		Description:         doc.description,
		Labels:              opts.Labels,
		CreateSnapshot:      opts.CreateSnapshot,
		SnapshotDescription: opts.SnapshotDescription,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to apply %s: %w", docType, err)
	}
	if stale != nil {
		a.warnStale(&warnings, stale)
	}
	a.applyVersionWriteBack(opts, firstNonEmpty(result.ID, id), result.Version, &warnings)
	return a.buildDocumentResult(ActionUpdated, docType, firstNonEmpty(result.ID, id), firstNonEmpty(result.Name, doc.name, metadata.Name), result.Version, 0, warnings, opts.Labels), nil
}

// rawDryRunResult is the dry-run result for a raw document, the same type the
// JSON document path returns.
func rawDryRunResult(action, docType, id, name, existingName string, warnings []string) ApplyResult {
	return &DryRunResult{
		ApplyResultBase: ApplyResultBase{
			Action:       action,
			ResourceType: docType,
			ID:           id,
			Name:         name,
			Warnings:     warnings,
		},
		ExistingName: existingName,
	}
}

// rawDocumentName names a new raw document: the first "# heading", else the
// source file's base name, else "Untitled <type>". It matches 'create document'
// without --name.
func (a *Applier) rawDocumentName(data []byte, docType string) string {
	if name := document.MarkdownTitle(data); name != "" {
		return name
	}
	if a.sourceFile != "" && a.sourceFile != StdinSourceFile {
		base := filepath.Base(a.sourceFile)
		if name := strings.TrimSuffix(base, filepath.Ext(base)); name != "" {
			return name
		}
	}
	return fmt.Sprintf("Untitled %s", docType)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
