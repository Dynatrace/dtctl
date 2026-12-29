package document

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Dynatrace/dtctl/internal/util/format"
)

// MarkdownContentType is the Content-Type used when uploading markdown
// documents. The body is sent unchanged, not wrapped in JSON.
const MarkdownContentType = "text/markdown"

// TypeMarkdown is the document type whose content is plain markdown text.
const TypeMarkdown = "markdown"

// IsRawType reports whether documents of docType hold plain text rather than a
// JSON object, so the input file must be uploaded byte for byte.
func IsRawType(docType string) bool {
	return docType == TypeMarkdown
}

// RawContentType returns the Content-Type to upload raw content of docType with.
func RawContentType(docType string) string {
	if docType == TypeMarkdown {
		return MarkdownContentType
	}
	return ""
}

// RawEnvelope is a raw-type document written as a JSON or YAML object rather
// than as the body itself: the shape 'dtctl get document -o yaml' prints, and
// the {"type":"markdown","content":"..."} wrapper people write by hand. The body
// is the "content" string.
type RawEnvelope struct {
	ID          string
	Name        string
	Type        string
	Description string
	Labels      []string
	Content     []byte
	// Version is the root "version" as written (nil when absent): the
	// document version the export was taken at.
	Version interface{}
}

// ParseRawEnvelope returns the envelope data holds, or nil when data is the
// body itself. data is an envelope when it decodes as a JSON or YAML object with
// a "content" key; plain markdown practically never does, and callers skip this
// for a .md file, whose name already says it is the body. A "content" that is
// not a string is an error: a raw document's body is text.
func ParseRawEnvelope(data []byte) (*RawEnvelope, error) {
	jsonData, err := format.ValidateAndConvert(data)
	if err != nil {
		return nil, nil
	}
	var obj map[string]interface{}
	if err := json.Unmarshal(jsonData, &obj); err != nil {
		return nil, nil // not an object: a scalar or list is body text
	}
	raw, ok := obj["content"]
	if !ok {
		return nil, nil
	}
	content, ok := raw.(string)
	if !ok {
		return nil, fmt.Errorf("\"content\" must be a string holding the document text, got %T", raw)
	}
	env := &RawEnvelope{Content: []byte(content)}
	env.ID, _ = obj["id"].(string)
	env.Name, _ = obj["name"].(string)
	env.Type, _ = obj["type"].(string)
	env.Description, _ = obj["description"].(string)
	env.Version = obj["version"]
	if labels, ok := obj["labels"].([]interface{}); ok {
		for _, l := range labels {
			if s, ok := l.(string); ok {
				env.Labels = append(env.Labels, s)
			}
		}
	}
	return env, nil
}

// RawTypeOf returns the payload's "type" when data is a JSON or YAML object
// whose type is a raw type, else "". It lets a file that names its own type
// (an export, a hand-written wrapper) take the raw path without --type.
func RawTypeOf(data []byte) string {
	jsonData, err := format.ValidateAndConvert(data)
	if err != nil {
		return ""
	}
	var obj struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(jsonData, &obj); err != nil || !IsRawType(obj.Type) {
		return ""
	}
	return obj.Type
}

// HasMarkdownExtension reports whether path names a markdown file (.md or
// .markdown, case-insensitive).
func HasMarkdownExtension(path string) bool {
	p := strings.ToLower(path)
	return strings.HasSuffix(p, ".md") || strings.HasSuffix(p, ".markdown")
}

// MarkdownTitle returns the text of the first level-1 ATX heading ("# Title")
// outside a fenced or indented code block, or "" if there is none. A closing
// sequence of "#" counts only when a space precedes it, so "# C#" stays "C#".
func MarkdownTitle(data []byte) string {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")) // UTF-8 BOM
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	fence := ""
	for sc.Scan() {
		raw := strings.TrimRight(sc.Text(), " \t\r")
		// Four spaces or a tab of indentation is an indented code block.
		if strings.HasPrefix(raw, "    ") || strings.HasPrefix(raw, "\t") {
			continue
		}
		line := strings.TrimLeft(raw, " ")
		if fence != "" {
			if strings.HasPrefix(line, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:3]
			continue
		}
		if line != "#" && !strings.HasPrefix(line, "# ") && !strings.HasPrefix(line, "#\t") {
			continue
		}
		title := strings.TrimSpace(line[1:])
		// Strip an optional closing sequence: spaces, then only "#".
		if j := strings.LastIndexAny(title, " \t"); j >= 0 && strings.Trim(title[j+1:], "#") == "" {
			title = strings.TrimSpace(title[:j])
		} else if strings.Trim(title, "#") == "" {
			title = ""
		}
		if title != "" {
			return title
		}
	}
	return ""
}
