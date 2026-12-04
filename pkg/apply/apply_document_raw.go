package apply

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Dynatrace/dtctl/pkg/resources/document"
	"github.com/Dynatrace/dtctl/pkg/safety"
	"github.com/Dynatrace/dtctl/pkg/util/template"
)

// applyRawDocument creates or updates a document whose content is plain text
// (markdown). The file is uploaded unchanged with the type's own Content-Type
// instead of being parsed as JSON/YAML. The target is --id (OverrideID); without
// one a new document is created. Hooks run as for any other document, with the
// raw text on the pre-apply hook's stdin.
func (a *Applier) applyRawDocument(data []byte, opts ApplyOptions) ([]ApplyResult, error) {
	docType := opts.Type
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, fmt.Errorf("%s document content is empty", docType)
	}
	if opts.WriteID {
		return nil, fmt.Errorf("--write-id cannot be used with %s documents: the file has no id field to write to; pass --id instead", docType)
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

	if err := a.runPreApplyHook(ResourceDocument, data, opts); err != nil {
		return nil, err
	}

	result, err := a.writeRawDocument(data, docType, opts)
	if err != nil {
		return nil, err
	}
	results := []ApplyResult{result}
	a.runPostApplyHook(ResourceDocument, results, opts)
	return results, nil
}

// writeRawDocument sends a raw document: an update when --id names an existing
// document of the same type, a create otherwise.
func (a *Applier) writeRawDocument(data []byte, docType string, opts ApplyOptions) (ApplyResult, error) {
	name := a.rawDocumentName(data, docType)
	contentType := document.RawContentType(docType)
	id := opts.OverrideID

	if opts.DryRun {
		action := ActionCreated
		if id != "" {
			action = ActionUpdated
		}
		return a.buildDocumentResult(action, docType, id, name, 0, nil, opts.Labels), nil
	}

	handler := document.NewHandler(a.client)
	var warnings []string

	if id != "" {
		metadata, err := handler.GetMetadata(id)
		if err == nil {
			// The file carries no type of its own, so nothing else stops a
			// markdown file from replacing a dashboard's body.
			if metadata.Type != docType {
				return nil, fmt.Errorf("document %q is a %s, not a %s document: refusing to overwrite it with %s content", id, metadata.Type, docType, docType)
			}
			ownership := a.determineOwnership(metadata.Owner)
			if err := a.checkSafety(safety.OperationUpdate, ownership); err != nil {
				return nil, err
			}
			if opts.ShowDiff {
				if existing, err := handler.Get(id); err == nil {
					a.showLineDiff(string(existing.Content), string(data), docType)
				}
			}
			result, err := handler.UpdateDocument(id, metadata.Version, document.UpdateRequest{
				Content:             data,
				ContentType:         contentType,
				Labels:              opts.Labels,
				CreateSnapshot:      opts.CreateSnapshot,
				SnapshotDescription: opts.SnapshotDescription,
			})
			if err != nil {
				return nil, fmt.Errorf("failed to apply %s: %w", docType, err)
			}
			return a.buildDocumentResult(ActionUpdated, docType, firstNonEmpty(result.ID, id), firstNonEmpty(result.Name, metadata.Name), 0, nil, opts.Labels), nil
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

	if err := a.checkSafety(safety.OperationCreate, safety.OwnershipUnknown); err != nil {
		return nil, err
	}
	result, err := handler.Create(document.CreateRequest{
		ID:          id,
		Name:        name,
		Type:        docType,
		Content:     data,
		ContentType: contentType,
		Labels:      opts.Labels,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create %s: %w", docType, err)
	}
	resultID := firstNonEmpty(result.ID, id, "(ID not returned)")
	return a.buildDocumentResult(ActionCreated, docType, resultID, firstNonEmpty(result.Name, name), 0, warnings, opts.Labels), nil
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
