package apply

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// writeVersionToFile sets the root "version" of a YAML or JSON document file
// to version (see setRootVersion), so that the file can be applied again after
// the write that produced version.
func (a *Applier) writeVersionToFile(filename string, version int) error {
	if filename == "" {
		return fmt.Errorf("no source file to write the version back to")
	}
	// Through the vfs seam, as for --write-id.
	original, err := a.vfsEnv.ReadFile(filename)
	if err != nil {
		return fmt.Errorf("read %s: %w", filename, err)
	}
	updated, err := setRootVersion(original, version)
	if err != nil {
		return err
	}
	return a.vfsEnv.WriteFile(filename, updated, 0o644)
}

// applyVersionWriteBack writes version back into the source file under
// --write-version. A failure is a warning: the document is already written.
func (a *Applier) applyVersionWriteBack(opts ApplyOptions, version int, warnings *[]string) {
	if !opts.WriteVersion || opts.DryRun || version <= 0 || a.sourceFile == "" || a.sourceFile == StdinSourceFile {
		return
	}
	if err := a.writeVersionToFile(a.sourceFile, version); err != nil {
		a.stderrWarn(warnings, "could not write the version back to the file: %v", err)
		return
	}
	fmt.Fprintf(a.stderrW(), "Wrote version %d to %s\n", version, a.sourceFile)
}

// checkWriteVersion refuses --write-version where there is no single document
// version to write back, before anything is applied.
func checkWriteVersion(resourceType ResourceType, isArray bool, opts ApplyOptions) error {
	if !opts.WriteVersion {
		return nil
	}
	if !isDocument(resourceType) {
		return fmt.Errorf("--write-version applies to dashboards, notebooks and documents, not to a %s", resourceType)
	}
	if isArray {
		return fmt.Errorf("--write-version cannot be used with array input: there is no single version to write back")
	}
	return nil
}

// setRootVersion returns content with the root "version" set to version, or
// added when there is none. Only that value changes: the rest of the file,
// comments, key order and a nested "content.version" included, stays as
// written.
func setRootVersion(content []byte, version int) ([]byte, error) {
	// A YAML flow mapping starts with "{" too.
	if isJSONContent(bytes.TrimSpace(content)) && json.Valid(content) {
		return setRootVersionJSON(content, version)
	}
	return setRootVersionYAML(content, version)
}

// setRootVersionJSON replaces the value of the root object's "version" key, or
// inserts the key first in the object.
func setRootVersionJSON(content []byte, version int) ([]byte, error) {
	value := strconv.Itoa(version)
	dec := json.NewDecoder(bytes.NewReader(content))
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("parse JSON: %w", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, fmt.Errorf("the file is not a JSON object")
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("parse JSON: %w", err)
		}
		afterKey := int(dec.InputOffset())
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, fmt.Errorf("parse JSON: %w", err)
		}
		if key, _ := keyTok.(string); key != "version" {
			continue
		}
		end := int(dec.InputOffset())
		start := afterKey
		for start < end && strings.ContainsRune(" \t\r\n:", rune(content[start])) {
			start++
		}
		var out bytes.Buffer
		out.Write(content[:start])
		out.WriteString(value)
		out.Write(content[end:])
		return out.Bytes(), nil
	}

	// No version yet: insert it first, indented like the first key.
	idx := bytes.IndexByte(content, '{')
	entry := `"version": ` + value
	rest := bytes.TrimLeft(content[idx+1:], " \t\r\n")
	var insertion string
	if len(rest) == 0 || rest[0] == '}' {
		insertion = entry
	} else {
		insertion = "\n" + detectJSONIndent(content[idx+1:]) + entry + ","
	}
	var out bytes.Buffer
	out.Write(content[:idx+1])
	out.WriteString(insertion)
	out.Write(content[idx+1:])
	return out.Bytes(), nil
}

// setRootVersionYAML replaces the value of the root mapping's "version" key,
// or inserts a "version:" line before the mapping's first key. A value it
// cannot rewrite in place (a block scalar, a tagged or anchored value, a flow
// mapping) is an error rather than a guess.
func setRootVersionYAML(content []byte, version int) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(content, &doc); err != nil {
		return nil, fmt.Errorf("parse YAML: %w", err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("the file is not a YAML mapping")
	}
	root := doc.Content[0]
	if root.Style&yaml.FlowStyle != 0 || len(root.Content) == 0 {
		return nil, fmt.Errorf("the file's root mapping is not in block style")
	}
	value := strconv.Itoa(version)
	lines := strings.SplitAfter(string(content), "\n")

	for i := 0; i+1 < len(root.Content); i += 2 {
		key, v := root.Content[i], root.Content[i+1]
		if key.Value != "version" {
			continue
		}
		if v.Kind != yaml.ScalarNode || v.Anchor != "" ||
			v.Style&(yaml.LiteralStyle|yaml.FoldedStyle|yaml.TaggedStyle) != 0 || v.Line < 1 || v.Line > len(lines) {
			return nil, fmt.Errorf("the file's version is not a plain value that can be rewritten in place")
		}
		line := lines[v.Line-1]
		col := v.Column - 1
		if col < 0 || col > len(line) {
			return nil, fmt.Errorf("the file's version is not where its parser says")
		}
		end := scalarEnd(line, col, v.Style)
		if end < 0 {
			return nil, fmt.Errorf("the file's version is not a plain value that can be rewritten in place")
		}
		lines[v.Line-1] = line[:col] + value + line[end:]
		return []byte(strings.Join(lines, "")), nil
	}

	// No version yet: a line of its own before the first key, indented alike.
	first := root.Content[0]
	if first.Line < 1 || first.Line > len(lines) {
		return nil, fmt.Errorf("the file's first key is not where its parser says")
	}
	entry := strings.Repeat(" ", first.Column-1) + "version: " + value + "\n"
	out := make([]string, 0, len(lines)+1)
	out = append(out, lines[:first.Line-1]...)
	out = append(out, entry)
	out = append(out, lines[first.Line-1:]...)
	return []byte(strings.Join(out, "")), nil
}

// scalarEnd returns the index in line just past the one-line scalar that
// starts at col, or -1 when it does not end on this line.
func scalarEnd(line string, col int, style yaml.Style) int {
	rest := line[col:]
	switch {
	case style&yaml.DoubleQuotedStyle != 0:
		for i := 1; i < len(rest); i++ {
			switch rest[i] {
			case '\\':
				i++
			case '"':
				return col + i + 1
			}
		}
		return -1
	case style&yaml.SingleQuotedStyle != 0:
		for i := 1; i < len(rest); i++ {
			if rest[i] == '\'' {
				if i+1 < len(rest) && rest[i+1] == '\'' {
					i++
					continue
				}
				return col + i + 1
			}
		}
		return -1
	default:
		// A plain scalar runs to a comment or the end of the line.
		end := len(rest)
		if i := strings.Index(rest, " #"); i >= 0 {
			end = i
		}
		trimmed := strings.TrimRight(rest[:end], " \t\r\n")
		if trimmed == "" {
			return -1
		}
		return col + len(trimmed)
	}
}
