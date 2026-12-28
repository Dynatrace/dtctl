package apply

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Dynatrace/dtctl/internal/resources/document"
	"github.com/Dynatrace/dtctl/internal/safety"
	"github.com/Dynatrace/dtctl/internal/util/format"
	sdkdocument "github.com/Dynatrace/dtctl/sdk/api/document"
)

// applyDocument applies a document resource of any type (dashboard, notebook,
// or a custom type such as "launchpad" or "acme:config").
//
// docType is the concrete document type. When empty it is resolved from the
// payload's "type" field, allowing round-trip apply of documents exported with
// 'dtctl get document -o yaml'.
func (a *Applier) applyDocument(data []byte, docType string, det detected, opts ApplyOptions) (ApplyResult, error) {
	// Parse to check for ID and name
	doc, err := det.object(data)
	if err != nil {
		return nil, fmt.Errorf("failed to parse document JSON: %w", err)
	}

	// Resolve the document type from the payload when not supplied by the caller.
	if docType == "" {
		docType, _ = doc["type"].(string)
	}
	if docType == "" {
		return nil, fmt.Errorf("document type is required: use --type or include a \"type\" field in the payload")
	}

	// Extract and validate content - handle round-trippable format from 'get' command
	payload, content, err := extractDocumentPayload(data, doc, docType, isDocumentExport(doc, docType), true)
	if err != nil {
		return nil, err
	}
	contentData, name, description, validationWarnings := payload.Content, payload.Name, payload.Description, payload.Warnings

	// Labels come from --label flags (opts.Labels) when supplied; otherwise they
	// ride along in the exported document ('get document -o yaml') so a round-trip
	// apply preserves (and can update) them. An empty opts.Labels (the flag's
	// zero value when --label is absent) falls back to the payload.
	labels := opts.Labels
	if len(labels) == 0 {
		labels = extractDocumentLabels(doc)
	}

	// Show validation warnings on stderr and collect for result
	var resultWarnings []string
	for _, w := range validationWarnings {
		a.stderrWarn(&resultWarnings, "%s", w)
	}

	// Count tiles/sections for feedback
	tileCount := countItems(content, docType)

	handler := document.NewHandler(a.client)

	id, hasID := doc["id"].(string)
	if !hasID || id == "" {
		// No ID provided. Update semantics require a target ID.
		if opts.RequireExisting {
			return nil, fmt.Errorf("cannot update %s without an id: provide --id or include an \"id\" field", docType)
		}

		// No ID provided - create new document
		// Safety check for create operation
		if err := a.checkSafety(safety.OperationCreate, safety.OwnershipUnknown); err != nil {
			return nil, err
		}

		if name == "" {
			name = fmt.Sprintf("Untitled %s", docType)
		}

		result, err := handler.Create(document.CreateRequest{
			Name:        name,
			Type:        docType,
			Description: description,
			Content:     contentData,
			ContentType: payload.ContentType,
			Labels:      labels,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to create %s: %w", docType, err)
		}

		// Use name from input if result doesn't have it
		resultName := result.Name
		if resultName == "" {
			resultName = name
		}
		resultID := result.ID
		if resultID == "" {
			resultID = "(ID not returned)"
		}

		// File had no id field before this apply — stamp it back or hint.
		if resultID != "(ID not returned)" {
			a.applyWriteBack(a.sourceFile, resultID, docType, opts.WriteID, false, &resultWarnings)
		}
		a.applyVersionWriteBack(opts, result.ID, result.Version, &resultWarnings)

		return a.buildDocumentResult(ActionCreated, docType, resultID, resultName, result.Version, tileCount, resultWarnings, labels), nil
	}

	// Check if document exists
	metadata, err := handler.GetMetadata(id)
	if err != nil {
		// A nil lookupErr means the document is genuinely absent (404). Anything
		// else leaves existence unknown and must not reach create.
		lookupErr := lookupError(docType, id, err)

		// Update semantics: do not silently create a document that does not exist.
		if opts.RequireExisting {
			if lookupErr == nil {
				return nil, fmt.Errorf("%s %q not found (use 'dtctl create document' to create it)", docType, id)
			}
			return nil, fmt.Errorf("cannot verify %s %q for update: %w", docType, id, err)
		}

		if lookupErr != nil {
			return nil, lookupErr
		}

		// Document doesn't exist, create it
		// Safety check for create operation
		if err := a.checkSafety(safety.OperationCreate, safety.OwnershipUnknown); err != nil {
			return nil, err
		}

		if name == "" {
			name = fmt.Sprintf("Untitled %s", docType)
		}

		// The Documents API rejects UUID-formatted IDs during creation.
		// If the ID is a UUID (e.g., from an export), create without it and let the API generate a new ID.
		createID := id
		if isUUID(id) {
			createID = ""
			a.stderrWarn(&resultWarnings, "Creating new %s (UUID IDs cannot be reused across tenants)", docType)
		}

		result, err := handler.Create(document.CreateRequest{
			ID:          createID,
			Name:        name,
			Type:        docType,
			Description: description,
			Content:     contentData,
			ContentType: payload.ContentType,
			Labels:      labels,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to create %s: %w", docType, err)
		}

		// Use name from input if result doesn't have it
		resultName := result.Name
		if resultName == "" {
			resultName = name
		}
		resultID := result.ID
		if resultID == "" {
			resultID = id
		}

		// For the UUID case the API generated a fresh id — stamp it if requested.
		// For the non-UUID case the file already carries the id field, so neither
		// the write-back nor the hint is needed (applyWriteBack treats it as a no-op).
		fileAlreadyHasID := !isUUID(id) // non-UUID id was in the file and is preserved
		a.applyWriteBack(a.sourceFile, resultID, docType, opts.WriteID, fileAlreadyHasID, &resultWarnings)
		a.applyVersionWriteBack(opts, resultID, result.Version, &resultWarnings)

		return a.buildDocumentResult(ActionCreated, docType, resultID, resultName, result.Version, tileCount, resultWarnings, labels), nil
	}

	if err := checkStoredDocumentKind(opts, id, metadata.Type); err != nil {
		return nil, err
	}

	// Safety check for update operation - determine ownership from metadata
	ownership := a.determineOwnership(metadata.Owner)
	if err := a.checkSafety(safety.OperationUpdate, ownership); err != nil {
		return nil, err
	}

	// A file exported at another version undoes the changes made since. The
	// update below sends the live version, so this is the check that holds
	// the file to the version it was exported at: for now it goes ahead, with
	// a warning that a future release will refuse it.
	version, hasVersion, versionWarning := lockVersion(payload.Envelope, doc["version"], opts)
	if versionWarning != "" {
		a.warn(&resultWarnings, versionWarning)
	}
	stale := checkFileVersion(version, hasVersion, opts, docType, id, metadata, a.nameUser)
	if stale != nil {
		stale.addDiff(handler, contentData, a.sourceFile, opts.inputFormat)
	}

	// Show diff if requested
	if opts.ShowDiff {
		existingDoc, err := handler.Get(id)
		if err == nil && len(existingDoc.Content) > 0 {
			a.showJSONDiff(existingDoc.Content, contentData, docType)
		}
	}

	// Update the existing document (including metadata/labels if provided).
	result, err := handler.UpdateDocument(id, metadata.Version, document.UpdateRequest{
		Content:             contentData,
		ContentType:         uploadContentType(payload.ContentType),
		Name:                name,
		Description:         description,
		Labels:              labels,
		CreateSnapshot:      opts.CreateSnapshot,
		SnapshotDescription: opts.SnapshotDescription,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to apply %s: %w", docType, err)
	}
	if stale != nil {
		a.warnStale(&resultWarnings, stale)
	}

	// Use name from input/metadata if result doesn't have it
	resultName := result.Name
	if resultName == "" {
		resultName = name
	}
	if resultName == "" {
		resultName = metadata.Name
	}
	resultID := result.ID
	if resultID == "" {
		resultID = id
	}
	a.applyVersionWriteBack(opts, firstNonEmpty(result.ID, id), result.Version, &resultWarnings)

	return a.buildDocumentResult(ActionUpdated, docType, resultID, resultName, result.Version, tileCount, resultWarnings, labels), nil
}

// buildDocumentResult constructs the appropriate document result type based on docType.
// Custom document types (anything other than dashboard/notebook) map to the generic
// DocumentApplyResult so the emitted resourceType reflects the real type. labels are
// surfaced on the custom-document result so a round-trip apply confirms what was set.
// version is the document's version after the write (0 when unknown): the one a
// file must carry to be applied again.
func (a *Applier) buildDocumentResult(action, docType, id, name string, version, itemCount int, warnings, labels []string) ApplyResult {
	switch docType {
	case "notebook":
		return &NotebookApplyResult{
			ApplyResultBase: ApplyResultBase{
				Action:       action,
				ResourceType: "notebook",
				ID:           id,
				Name:         name,
				Warnings:     warnings,
			},
			URL:          a.documentURL(docType, id),
			Version:      version,
			SectionCount: itemCount,
		}
	case "dashboard":
		return &DashboardApplyResult{
			ApplyResultBase: ApplyResultBase{
				Action:       action,
				ResourceType: "dashboard",
				ID:           id,
				Name:         name,
				Warnings:     warnings,
			},
			URL:       a.documentURL(docType, id),
			Version:   version,
			TileCount: itemCount,
		}
	default:
		return &DocumentApplyResult{
			ApplyResultBase: ApplyResultBase{
				Action:       action,
				ResourceType: docType,
				ID:           id,
				Name:         name,
				Warnings:     warnings,
			},
			URL:     a.documentURL(docType, id),
			Version: version,
			Labels:  labels,
		}
	}
}

// extractDocumentLabels pulls a "labels" string array from a parsed document
// payload (as produced by 'dtctl get document -o json'). Non-string entries are
// skipped; nil is returned when no usable labels are present so the update path
// treats it as "no change".
func extractDocumentLabels(doc map[string]interface{}) []string {
	raw, ok := doc["labels"].([]interface{})
	if !ok {
		return nil
	}
	var labels []string
	for _, v := range raw {
		if s, ok := v.(string); ok && s != "" {
			labels = append(labels, s)
		}
	}
	return labels
}

// DocumentPayload is what a document file says to upload.
type DocumentPayload struct {
	Content     []byte
	ContentType string // empty means application/json
	Name        string
	Description string
	Warnings    []string
	// Envelope says the file wraps the content under "content", the shape
	// 'dtctl get document -o yaml' writes, so its root keys are the
	// document's: its "version" is the document version, and Content holds
	// none of them. Otherwise the whole file is the content, and its root
	// "version" is the content's own.
	Envelope bool
}

// ExtractDocumentPayload extracts the content of a document file. JSON content
// is taken from data as written, keeping key order. In order: an object under
// "content"; in a 'get document' export, a string "content" with a
// "contentType" (base64-decoded per contentEncoding), or any other "content"
// as JSON (null included); a dashboard/notebook body; otherwise the whole
// file, which is raw content -- unless it is an export, then an error.
func ExtractDocumentPayload(data []byte, doc map[string]interface{}, docType string) (DocumentPayload, error) {
	p, _, err := extractDocumentPayload(data, doc, docType, isDocumentExport(doc, docType), true)
	return p, err
}

// extractDocumentPayload is ExtractDocumentPayload that also returns the
// decoded form of the content, taken from doc, so that the content need not be
// decoded again to be counted (nil when the content is not an object). export
// says whether the file is a 'get document' export. Without
// withBytes it leaves Content empty, and spends nothing on extracting and
// compacting it.
func extractDocumentPayload(data []byte, doc map[string]interface{}, docType string, export, withBytes bool) (DocumentPayload, map[string]interface{}, error) {
	p := DocumentPayload{}
	p.Name, _ = doc["name"].(string)
	p.Description, _ = doc["description"].(string)

	// Check if this is a "get" output format with nested content
	if content, hasContent := doc["content"]; hasContent {
		contentMap, isMap := content.(map[string]interface{})
		if isMap {
			var rawContent []byte
			if withBytes {
				rawContent = rawJSONField(data, "content")
			}
			// Check for double-nested content (common mistake)
			if innerContent, hasInner := contentMap["content"]; hasInner {
				if inner, ok := innerContent.(map[string]interface{}); ok {
					p.Warnings = append(p.Warnings, "detected double-nested content (.content.content) - using inner content")
					contentMap = inner
					if withBytes {
						rawContent = rawJSONField(rawContent, "content")
					}
				}
			}

			// Validate structure based on document type
			if docType == "dashboard" {
				if _, hasTiles := contentMap["tiles"]; !hasTiles {
					p.Warnings = append(p.Warnings, "dashboard content has no 'tiles' field - dashboard may be empty")
				}
				if _, hasVersion := contentMap["version"]; !hasVersion {
					p.Warnings = append(p.Warnings, "dashboard content has no 'version' field")
				}
			} else if docType == "notebook" {
				if _, hasSections := contentMap["sections"]; !hasSections {
					p.Warnings = append(p.Warnings, "notebook content has no 'sections' field - notebook may be empty")
				}
			}

			p.Content = compactIf(withBytes, rawContent)
			p.Envelope = true
			return p, contentMap, nil
		}

		// Raw content may have "content" and "contentType" keys of its own,
		// so only an export is read this way.
		if export {
			p.Envelope = true
			if text, isString := content.(string); isString {
				if contentType, ok := doc["contentType"].(string); ok && contentType != "" {
					raw, err := decodeExportedContent(text, doc["contentEncoding"])
					if err != nil {
						return DocumentPayload{}, nil, err
					}
					// An update sends no content part for empty content, so
					// the stored content would stay as it is.
					if len(raw) == 0 {
						return DocumentPayload{}, nil, &format.InputError{
							Message: "input's content is empty; a document's content cannot be empty",
							Hint:    "put the document's content under the content key",
						}
					}
					p.Content, p.ContentType = raw, contentType
					return p, nil, nil
				}
			}
			if withBytes {
				p.Content = compactJSON(rawJSONField(data, "content"))
			}
			return p, nil, nil
		}
	}

	// No content field - the whole doc might be the content (direct format)
	// Check if it looks like dashboard/notebook content
	if docType == "dashboard" {
		if _, hasTiles := doc["tiles"]; hasTiles {
			// This is direct content format
			p.Content = compactIf(withBytes, data)
			return p, doc, nil
		}
	} else if docType == "notebook" {
		if _, hasSections := doc["sections"]; hasSections {
			// This is direct content format
			p.Content = compactIf(withBytes, data)
			return p, doc, nil
		}
	}

	// Falling through would store the export itself as the content.
	if export {
		return DocumentPayload{}, nil, &format.InputError{
			Message: "input is a 'dtctl get document' export with no content; dtctl would store the export itself as the document's content",
			Hint:    "put the document's content under a content key, or apply a file that holds only the content with --type",
		}
	}

	if docType == "dashboard" {
		p.Warnings = append(p.Warnings, "document has no 'content' or 'tiles' field - structure may be incorrect")
	} else if docType == "notebook" {
		p.Warnings = append(p.Warnings, "document has no 'content' or 'sections' field - structure may be incorrect")
	}

	// Fall back to using the whole document as content
	p.Content = compactIf(withBytes, data)
	return p, doc, nil
}

// compactIf is compactJSON(data) when the bytes are wanted, and nil otherwise.
func compactIf(want bool, data []byte) []byte {
	if !want {
		return nil
	}
	return compactJSON(data)
}

// isDocumentExport reports whether a file, applied as a document of docType,
// is 'get document' output, which always has type, owner and isPrivate. The id
// is not required: it is often removed to reuse an export, with --id naming
// the target.
//
// Nor is the version: 'get --no-version' leaves it out, and the docs say to
// keep it out of files in git. But without it those three fields are all that
// mark an export, and raw content applied with --type may have fields of
// those names of its own: read as an export, all of it but its "content"
// would be dropped. So a file without a version is an export only when its
// type is docType. An export's type is its document's, and docType comes from
// it unless --type names another, while the "type" of raw content is its
// own. A file with a version is an export whatever its type, as before.
//
// Raw content that still matches, with a string content and a contentType,
// is read as an export too; the two cannot be told apart.
func isDocumentExport(doc map[string]interface{}, docType string) bool {
	fileType, ok := doc["type"].(string)
	if !ok {
		return false
	}
	if _, ok := doc["owner"].(string); !ok {
		return false
	}
	if _, ok := doc["isPrivate"].(bool); !ok {
		return false
	}
	_, hasVersion := doc["version"]
	return hasVersion || fileType == docType
}

// decodeExportedContent returns exported string content as bytes.
func decodeExportedContent(text string, encoding interface{}) ([]byte, error) {
	if encoding != sdkdocument.ContentEncodingBase64 {
		return []byte(text), nil
	}
	raw, err := base64.StdEncoding.DecodeString(text)
	if err != nil {
		return nil, &format.InputError{Message: fmt.Sprintf(
			"input has contentEncoding base64 but its content is not valid base64: %v", err)}
	}
	return raw, nil
}

func uploadContentType(contentType string) string {
	if contentType == "" {
		return "application/json"
	}
	return contentType
}

// rawJSONField returns the raw bytes of a field of a JSON object, or nil if
// data is not an object or lacks the field. Unlike decoding into
// map[string]interface{} and re-marshalling, this keeps the field's nested
// key order intact.
func rawJSONField(data []byte, key string) []byte {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil
	}
	return fields[key]
}

// compactJSON strips insignificant whitespace from JSON without reordering
// keys. data is returned unchanged if it is not valid JSON.
func compactJSON(data []byte) []byte {
	var buf bytes.Buffer
	if err := json.Compact(&buf, data); err != nil {
		return data
	}
	return buf.Bytes()
}

// countDocumentItems counts tiles (for dashboards) or sections (for notebooks)
func countDocumentItems(contentData []byte, docType string) int {
	var content map[string]interface{}
	if err := json.Unmarshal(contentData, &content); err != nil {
		return 0
	}
	return countItems(content, docType)
}

// countItems counts tiles (for dashboards) or sections (for notebooks) in
// content already decoded. A dashboard keeps its tiles in an object keyed by
// tile id, and an older one in an array: either counts, as for create.
func countItems(content map[string]interface{}, docType string) int {
	switch docType {
	case "dashboard":
		return entries(content["tiles"])
	case "notebook":
		return entries(content["sections"])
	}
	return 0
}

// entries is the number of entries in v, a decoded JSON array or object, and
// 0 for any other value.
func entries(v interface{}) int {
	switch t := v.(type) {
	case []interface{}:
		return len(t)
	case map[string]interface{}:
		return len(t)
	}
	return 0
}

// itemName returns the item name for a document type: tiles for dashboards,
// sections for notebooks, and a generic "items" for custom document types
// (whose content shape is unknown).
func itemName(docType string) string {
	switch docType {
	case "dashboard":
		return "tiles"
	case "notebook":
		return "sections"
	default:
		return "items"
	}
}

// showJSONDiff displays a simple diff between two JSON documents
func (a *Applier) showJSONDiff(oldData, newData []byte, resourceType string) {
	oldText, oldOK := diffText(oldData)
	newText, newOK := diffText(newData)
	if !oldOK || !newOK {
		fmt.Fprintf(a.stderrW(), "\n(%s content is binary; diff not shown)\n\n", resourceType)
		return
	}

	a.showLineDiff(oldText, newText, resourceType)
}

// showLineDiff displays a simple line-by-line diff between two texts.
func (a *Applier) showLineDiff(oldText, newText, resourceType string) {
	oldLines := strings.Split(oldText, "\n")
	newLines := strings.Split(newText, "\n")

	fmt.Fprintf(a.stderrW(), "\n--- existing %s\n+++ new %s\n", resourceType, resourceType)

	// Simple line-by-line diff
	maxLines := len(oldLines)
	if len(newLines) > maxLines {
		maxLines = len(newLines)
	}

	changes := 0
	for i := 0; i < maxLines; i++ {
		var oldLine, newLine string
		if i < len(oldLines) {
			oldLine = oldLines[i]
		}
		if i < len(newLines) {
			newLine = newLines[i]
		}

		if oldLine != newLine {
			if oldLine != "" {
				fmt.Fprintf(a.stderrW(), "- %s\n", oldLine)
			}
			if newLine != "" {
				fmt.Fprintf(a.stderrW(), "+ %s\n", newLine)
			}
			changes++
		}
	}

	if changes == 0 && oldText != newText {
		fmt.Fprintln(a.stderrW(), "(content differs only in blank lines or a trailing newline)")
	} else if changes == 0 {
		fmt.Fprintln(a.stderrW(), "(no changes)")
	}
	fmt.Fprintln(a.stderrW())
}

// diffText returns content as text for --show-diff: JSON pretty-printed,
// other UTF-8 as it is. ok is false for bytes that are not text.
func diffText(data []byte) (string, bool) {
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, data, "", "  "); err == nil {
		return pretty.String(), true
	}
	return string(data), sdkdocument.IsText(data)
}

// documentURL returns the UI URL for a document
func (a *Applier) documentURL(docType, id string) string {
	// e.g., https://abc12345.apps.dynatrace.com -> https://abc12345.apps.dynatrace.com/ui/apps/dynatrace.dashboards/dashboard/<id>
	// Empty for custom document types, which have no known viewer app.
	return document.UIURL(a.baseURL, docType, id)
}

// dryRunDocument performs dry-run validation for a document of any type
// (dashboard, notebook, or a custom type).
func (a *Applier) dryRunDocument(docType string, data []byte, doc map[string]interface{}, export bool, opts ApplyOptions) (ApplyResult, error) {
	id, _ := doc["id"].(string)

	// Use the same extraction/validation logic as apply
	// A dry run sends nothing, so it needs the content's form, not its bytes.
	payload, content, err := extractDocumentPayload(data, doc, docType, export, false)
	if err != nil {
		return nil, err
	}
	name, warnings := payload.Name, payload.Warnings
	if name == "" {
		name = fmt.Sprintf("Untitled %s", docType)
	}

	// Count tiles/sections
	tileCount := countItems(content, docType)

	// Check if document exists to determine create vs update
	action := ActionCreated
	var existingName string
	if id != "" {
		handler := document.NewHandler(a.client)
		metadata, err := handler.GetMetadata(id)
		if err != nil {
			// Same rule as apply: only a 404 means create. Otherwise the dry run
			// would promise a create that the apply behind it refuses.
			if lookupErr := lookupError(docType, id, err); lookupErr != nil {
				return nil, lookupErr
			}
		} else {
			if err := checkStoredDocumentKind(opts, id, metadata.Type); err != nil {
				return nil, err
			}
			action = ActionUpdated
			existingName = metadata.Name
			// The preview warns of what the update would replace, as the
			// update itself does.
			version, hasVersion, versionWarning := lockVersion(payload.Envelope, doc["version"], opts)
			if versionWarning != "" {
				a.warn(&warnings, versionWarning)
			}
			if stale := checkFileVersion(version, hasVersion, opts, docType, id, metadata, a.nameUser); stale != nil {
				a.warn(&warnings, stale.Warning(true))
			}
		}
	}

	var url string
	if id != "" {
		url = a.documentURL(docType, id)
	}

	return &DryRunResult{
		ApplyResultBase: ApplyResultBase{
			Action:       action,
			ResourceType: docType,
			ID:           id,
			Name:         name,
			Warnings:     warnings,
		},
		URL:             url,
		ItemCount:       tileCount,
		ItemType:        itemName(docType),
		ExistingName:    existingName,
		ValidationWarns: warnings,
	}, nil
}
