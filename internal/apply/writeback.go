package apply

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// writeIDToFile injects the given id into the top of a YAML or JSON source file
// so that subsequent applies update in place instead of creating duplicates.
//
// For YAML files: inserts "id: <id>" as the first non-comment, non-blank line.
// For JSON files: inserts "id" as the first key inside the opening brace.
//
// If the file already contains an id field the function is a no-op (returns nil).
// Errors writing the file are returned but do NOT affect the already-completed apply.
func (a *Applier) writeIDToFile(filename, id string) error {
	_, err := a.writeIDToFileIfMissing(filename, id)
	return err
}

// writeIDToFileIfMissing is writeIDToFile that also reports whether it wrote:
// false when the file already had an id.
func (a *Applier) writeIDToFileIfMissing(filename, id string) (bool, error) {
	if filename == "" {
		return false, fmt.Errorf("no source file to write ID back to")
	}

	// Through the vfs seam: for embedded invocations the writeback lands in
	// the request's virtual filesystem, never on the host.
	original, err := a.vfsEnv.ReadFile(filename)
	if err != nil {
		return false, fmt.Errorf("read %s: %w", filename, err)
	}

	updated, err := injectIDIntoFileContent(original, id)
	if err != nil {
		return false, err
	}
	if updated == nil {
		// already has an id — nothing to do
		return false, nil
	}

	if err := a.vfsEnv.WriteFile(filename, updated, 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// injectIDIntoFileContent returns the file content with the id field injected,
// or nil if the file already contains an id field (no-op).
func injectIDIntoFileContent(content []byte, id string) ([]byte, error) {
	trimmed := bytes.TrimSpace(content)

	if isJSONContent(trimmed) {
		return injectIDIntoJSON(content, id)
	}
	return injectIDIntoYAML(content, id)
}

func isJSONContent(content []byte) bool {
	return len(content) > 0 && content[0] == '{'
}

// injectIDIntoJSON inserts "id": "<id>" as the first key in a JSON object, or
// fills a top-level "id" that is "" or null in place. Returns nil if the file
// already has an id.
func injectIDIntoJSON(content []byte, id string) ([]byte, error) {
	if start, end, ok := jsonEmptyIDValue(content); ok {
		quoted, err := json.Marshal(id)
		if err != nil {
			return nil, err
		}
		var buf bytes.Buffer
		buf.Write(content[:start])
		buf.Write(quoted)
		buf.Write(content[end:])
		return buf.Bytes(), nil
	}
	if jsonHasIDKey(content) {
		return nil, nil
	}

	// Find the opening brace
	idx := bytes.IndexByte(content, '{')
	if idx < 0 {
		return nil, fmt.Errorf("no opening brace found in JSON file")
	}

	idEntry := fmt.Sprintf(`"id": %q`, id)

	// Peek at what follows the brace to decide formatting
	rest := bytes.TrimLeft(content[idx+1:], " \t\r\n")
	var insertion string
	if len(rest) == 0 || rest[0] == '}' {
		// Empty object
		insertion = idEntry + "\n"
	} else {
		// Non-empty — detect indentation of first real key
		indent := detectJSONIndent(content[idx+1:])
		insertion = "\n" + indent + idEntry + ","
	}

	var buf bytes.Buffer
	buf.Write(content[:idx+1])
	buf.WriteString(insertion)
	buf.Write(content[idx+1:])
	return buf.Bytes(), nil
}

// injectIDIntoYAML inserts "id: <id>" as the first non-comment, non-blank line,
// or fills a top-level "id:" that is empty or null in place. Returns nil if the
// file already has an id.
func injectIDIntoYAML(content []byte, id string) ([]byte, error) {
	lines := strings.Split(string(content), "\n")
	if line, col, comment, ok := yamlEmptyIDLine(content); ok && line < len(lines) && col <= len(lines[line]) {
		// Keep what precedes the key on its line: indentation, or "--- ".
		idLine := lines[line][:col] + "id: " + id
		if comment != "" {
			idLine += " " + comment
		}
		lines[line] = idLine
		return []byte(strings.Join(lines, "\n")), nil
	}
	if yamlHasIDKey(content) {
		return nil, nil // already has id
	}

	// Find insertion point: first non-comment, non-blank line that is not a
	// directive or the document start marker (an id above "---" would be a
	// document of its own).
	insertAt := 0
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(trimmed, "%") && trimmed != "---" {
			insertAt = i
			break
		}
	}

	// Use bare YAML scalar (no quotes) — idiomatic and more readable.
	idLine := "id: " + id
	newLines := make([]string, 0, len(lines)+1)
	newLines = append(newLines, lines[:insertAt]...)
	newLines = append(newLines, idLine)
	newLines = append(newLines, lines[insertAt:]...)

	return []byte(strings.Join(newLines, "\n")), nil
}

// yamlHasIDKey checks whether the YAML document has a top-level "id" key. An
// "id:" nested anywhere else (a task input, a list item) is not the
// resource's identity, so it must not stop the write-back: the file would stay
// without an id and the next apply would create another resource. Like
// jsonHasIDKey, a document it cannot parse counts as having one, so a file
// that cannot be read is never rewritten.
func yamlHasIDKey(content []byte) bool {
	var doc yaml.Node
	if err := yaml.Unmarshal(content, &doc); err != nil {
		return true
	}
	root := &doc
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) == 0 {
			return false // empty document
		}
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return true
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if k := root.Content[i]; k.Kind == yaml.ScalarNode && k.Value == "id" {
			return true
		}
	}
	return false
}

// yamlEmptyIDLine finds a top-level "id:" whose value is empty or null
// ("id:", "id: \"\"", "id: ~", "id: null"): an id the apply ignores, so the
// write-back has to fill it, not leave it and not add a second key. It
// reports the key's 0-based line and column and the comment that follows on
// it. A flow mapping or a value on lines of its own is left alone.
func yamlEmptyIDLine(content []byte) (line, col int, comment string, ok bool) {
	var doc yaml.Node
	if err := yaml.Unmarshal(content, &doc); err != nil || doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return 0, 0, "", false
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode || root.Style&yaml.FlowStyle != 0 {
		return 0, 0, "", false
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		if k.Kind != yaml.ScalarNode || k.Value != "id" {
			continue
		}
		if v.Kind != yaml.ScalarNode || v.Value != "" && v.ShortTag() != "!!null" ||
			v.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 || v.Line != 0 && v.Line != k.Line {
			return 0, 0, "", false
		}
		if v.ShortTag() != "!!null" && v.ShortTag() != "!!str" {
			return 0, 0, "", false
		}
		comment = v.LineComment
		if comment == "" {
			comment = k.LineComment
		}
		return k.Line - 1, k.Column - 1, comment, true
	}
	return 0, 0, "", false
}

// jsonEmptyIDValue finds a top-level "id" whose value is "" or null and
// reports the byte range of that value.
func jsonEmptyIDValue(content []byte) (start, end int, ok bool) {
	dec := json.NewDecoder(bytes.NewReader(content))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return 0, 0, false
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return 0, 0, false
		}
		afterKey := int(dec.InputOffset())
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return 0, 0, false
		}
		if key, _ := keyTok.(string); key != "id" {
			continue
		}
		v := bytes.TrimSpace(value)
		if !bytes.Equal(v, []byte(`""`)) && !bytes.Equal(v, []byte("null")) {
			return 0, 0, false
		}
		end = int(dec.InputOffset())
		start = afterKey + bytes.Index(content[afterKey:end], v)
		return start, start + len(v), true
	}
	return 0, 0, false
}

// jsonHasIDKey checks whether the JSON object has a top-level "id" key.
// Uses proper JSON parsing to avoid false positives from string values that
// happen to contain the characters "id".
func jsonHasIDKey(content []byte) bool {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(content, &doc); err != nil {
		// Fall back to conservative behaviour: assume id is present so we don't
		// corrupt a file we can't parse.
		return true
	}
	_, ok := doc["id"]
	return ok
}

// detectJSONIndent returns the leading whitespace of the first real key after '{'.
func detectJSONIndent(afterBrace []byte) string {
	lines := bytes.Split(afterBrace, []byte("\n"))
	for _, line := range lines {
		trimmed := bytes.TrimLeft(line, " \t")
		if len(trimmed) > 0 {
			return string(line[:len(line)-len(trimmed)])
		}
	}
	return "  " // fallback: 2 spaces
}

// applyWriteBack either writes the resource ID back into the source file (when
// --write-id is set) or prints a recovery hint to stderr (when it is not).
// fileAlreadyHasID must be true when the source file already contained an "id"
// field before the apply — in that case neither the write-back nor the hint is
// needed, and the function is a no-op.
// If resourceID is empty the function is always a no-op.
func (a *Applier) applyWriteBack(sourceFile, resourceID, resourceType string, writeID bool, fileAlreadyHasID bool, warnings *[]string) {
	if sourceFile == StdinSourceFile {
		// Piped input: there is no file to write to or to name in a hint.
		return
	}
	if fileAlreadyHasID || resourceID == "" {
		// File already had an id, or the API didn't return one — nothing to do.
		return
	}
	if writeID {
		if wrote, err := a.writeIDToFileIfMissing(sourceFile, resourceID); err != nil {
			a.stderrWarn(warnings, "could not write ID back to file: %v", err)
		} else if wrote {
			fmt.Fprintf(a.stderrW(), "Wrote id %s to %s\n", resourceID, sourceFile)
		}
	} else {
		a.printWriteIDHint(sourceFile, resourceID, resourceType)
	}
}

// StdinSourceFile is the source-file name for input read from `apply -f -`.
// It appears in output and as the hooks' source-file argument, and is never
// a path: write-back and the write-back hint skip it.
const StdinSourceFile = "<stdin>"

// printWriteIDHint prints a stderr hint when a resource was created without --write-id.
// It suggests the exact command to recover without creating another duplicate.
func (a *Applier) printWriteIDHint(sourceFile, resourceID, resourceType string) {
	if sourceFile == "" {
		return
	}
	fmt.Fprintf(a.stderrW(),
		"Hint: to update this %s in future runs without creating duplicates:\n"+
			"  dtctl apply -f %s --write-id --id %s\n",
		resourceType, sourceFile, resourceID,
	)
}
