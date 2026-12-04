package document

import (
	"bufio"
	"bytes"
	"strings"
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
