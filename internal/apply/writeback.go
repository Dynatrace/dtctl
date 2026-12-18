package apply

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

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

	// A flow-style YAML file ({id: "", title: T}) starts with a brace too, but
	// only valid JSON is edited as JSON; the rest goes to the YAML editor,
	// which knows flow mappings.
	if isJSONContent(trimmed) && json.Valid(content) {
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

// injectIDIntoYAML gives the YAML document a top-level id. A missing id is
// inserted: as the first line of a block mapping, or as the first entry of a
// flow mapping ({id: <id>, ...}). An id that is empty or null ("id:",
// "id: \"\"", "id: ~", "id: null") is one the apply ignores, so it is filled
// in place, token for token: an anchor or a !!str tag in front of it and a
// comment after it stay where they are. Returns nil if the document already
// has an id, and an error, which the caller reports as a warning, when it
// cannot write one: a file it cannot parse, a top level that is no mapping,
// or an empty id spelled in a form it does not rewrite (a block scalar, a
// !!null tag).
func injectIDIntoYAML(content []byte, id string) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(content, &doc); err != nil {
		return nil, fmt.Errorf("cannot parse the file to add the id: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return insertYAMLIDLine(content, id), nil // empty document
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("the file's top level is not a mapping; add \"id: %s\" by hand", id)
	}
	scalar := yamlIDScalar(id)
	for i := 0; i+1 < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		if k.Kind != yaml.ScalarNode || k.Value != "id" {
			continue
		}
		if !yamlIsEmptyID(v) {
			return nil, nil // already has id
		}
		start, end, ok := yamlEmptyIDSpan(content, v)
		if !ok {
			return nil, fmt.Errorf("the file's id is empty, in a form write-back does not rewrite; set it to %s by hand", id)
		}
		var buf bytes.Buffer
		buf.Write(content[:start])
		if start == end && start > 0 && content[start-1] != ' ' && content[start-1] != '\t' {
			buf.WriteByte(' ') // "id:" becomes "id: <id>"
		}
		buf.WriteString(scalar)
		buf.Write(content[end:])
		return buf.Bytes(), nil
	}
	if root.Style&yaml.FlowStyle != 0 {
		off, ok := yamlByteOffset(content, root.Line, root.Column)
		if !ok || content[off] != '{' {
			return nil, fmt.Errorf("cannot locate the file's top-level mapping; add \"id: %s\" by hand", id)
		}
		entry := "id: " + scalar
		if len(root.Content) > 0 {
			entry += ", "
		}
		var buf bytes.Buffer
		buf.Write(content[:off+1])
		buf.WriteString(entry)
		buf.Write(content[off+1:])
		return buf.Bytes(), nil
	}
	return insertYAMLIDLine(content, id), nil
}

// insertYAMLIDLine inserts "id: <id>" as the first non-comment, non-blank line
// that is not a directive or the document start marker (an id above "---"
// would be a document of its own).
func insertYAMLIDLine(content []byte, id string) []byte {
	lines := strings.Split(string(content), "\n")
	insertAt := 0
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") && !strings.HasPrefix(trimmed, "%") && trimmed != "---" {
			insertAt = i
			break
		}
	}

	idLine := "id: " + yamlIDScalar(id)
	newLines := make([]string, 0, len(lines)+1)
	newLines = append(newLines, lines[:insertAt]...)
	newLines = append(newLines, idLine)
	newLines = append(newLines, lines[insertAt:]...)
	return []byte(strings.Join(newLines, "\n"))
}

// yamlIDScalar spells id as a YAML scalar: bare when it reads back as the same
// string (idiomatic, and what every server-assigned id is), double-quoted
// otherwise (an id that would read as a number, a boolean or null).
func yamlIDScalar(id string) string {
	if yamlPlainID.MatchString(id) {
		var n yaml.Node
		if err := yaml.Unmarshal([]byte(id), &n); err == nil && len(n.Content) == 1 {
			if s := n.Content[0]; s.Kind == yaml.ScalarNode && s.ShortTag() == "!!str" && s.Value == id {
				return id
			}
		}
	}
	quoted, _ := json.Marshal(id) // a JSON string is a YAML double-quoted scalar
	return string(quoted)
}

var yamlPlainID = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

// yamlIsEmptyID reports whether an id value is one the apply ignores: null,
// or an empty string.
func yamlIsEmptyID(v *yaml.Node) bool {
	if v.Kind != yaml.ScalarNode {
		return false
	}
	tag := v.ShortTag()
	return tag == "!!null" || tag == "!!str" && v.Value == ""
}

// yamlEmptyIDSpan is the byte range of the token that spells the empty id v:
// an empty quoted string, a null spelling (~, null), or, for a bare "id:", the empty range
// where the value goes. The node's position is where its properties start,
// so an anchor or a tag in front is stepped over and kept. A form it does not
// recognise reports false, so nothing is rewritten on a guess.
func yamlEmptyIDSpan(content []byte, v *yaml.Node) (start, end int, ok bool) {
	if v.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
		return 0, 0, false
	}
	if v.Style&yaml.TaggedStyle != 0 && v.ShortTag() != "!!str" {
		return 0, 0, false // "!!null" in front of the id would make it null again
	}
	i, ok := yamlByteOffset(content, v.Line, v.Column)
	if !ok {
		return 0, 0, false
	}
	props := false
	for {
		for i < len(content) && (content[i] == ' ' || content[i] == '\t') {
			i++
		}
		if i >= len(content) || content[i] != '&' && content[i] != '!' {
			break
		}
		props = true
		if bytes.HasPrefix(content[i:], []byte("!<")) {
			j := bytes.IndexByte(content[i:], '>')
			if j < 0 {
				return 0, 0, false
			}
			i += j + 1
			continue
		}
		for i < len(content) && !yamlTokenEnds(content, i) {
			i++
		}
	}
	switch {
	case v.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0:
		if bytes.HasPrefix(content[i:], []byte(`""`)) || bytes.HasPrefix(content[i:], []byte("''")) {
			return i, i + 2, true
		}
	case v.Value != "":
		// A null spelling: ~, null, Null, NULL.
		if e := i + len(v.Value); e <= len(content) && string(content[i:e]) == v.Value && yamlTokenEnds(content, e) {
			return i, e, true
		}
	default:
		// No token at all: "id:" or "id: &a". Without properties the value
		// must follow the key's colon ({id, t: 1} has none, and nothing
		// may be written there).
		if !yamlTokenEnds(content, i) {
			return 0, 0, false
		}
		if !props {
			j := i - 1
			for j >= 0 && (content[j] == ' ' || content[j] == '\t') {
				j--
			}
			if j < 0 || content[j] != ':' {
				return 0, 0, false
			}
		}
		return i, i, true
	}
	return 0, 0, false
}

// yamlTokenEnds reports whether a plain token ends before content[i]: at the
// end, a space, a line break, or a flow indicator.
func yamlTokenEnds(content []byte, i int) bool {
	if i >= len(content) {
		return true
	}
	switch content[i] {
	case ' ', '\t', '\r', '\n', ',', '}', ']':
		return true
	}
	return false
}

// yamlByteOffset converts yaml.v3's 1-based line and column, counted in
// characters, into a byte offset in content.
func yamlByteOffset(content []byte, line, col int) (int, bool) {
	if line < 1 || col < 1 {
		return 0, false
	}
	off := 0
	for l := 1; l < line; l++ {
		j := bytes.IndexByte(content[off:], '\n')
		if j < 0 {
			return 0, false
		}
		off += j + 1
	}
	for c := 1; c < col; c++ {
		if off >= len(content) || content[off] == '\n' {
			return 0, false
		}
		_, w := utf8.DecodeRune(content[off:])
		off += w
	}
	return off, off <= len(content)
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
