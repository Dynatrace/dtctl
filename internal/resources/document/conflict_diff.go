package document

import (
	"bytes"
	"encoding/json"

	"gopkg.in/yaml.v3"

	"github.com/Dynatrace/dtctl/internal/diff"
	"github.com/Dynatrace/dtctl/internal/util/format"
	sdkdocument "github.com/Dynatrace/dtctl/sdk/api/document"
)

// The size a conflict diff is cut to: it goes with an error message, where
// the first changes say what to look at, not every change.
const (
	conflictDiffLines   = 40
	conflictDiffWidth   = 160
	conflictDiffContext = 3
)

// ConflictDiff is the diff an update refused as a conflict shows: from the
// live content to the content the update would have written, so the lines
// marked - are the live version's and would be lost by --overwrite. The diff
// is cut to its first conflictDiffLines lines.
//
// JSON content is shown in as, the format the update was written in: YAML for
// a YAML file or edit, JSON for a JSON one. It is compared as data: its keys
// are sorted and laid out the same way on both sides, so key order and layout
// do not show as changes. In YAML a string of several lines, such as a
// markdown tile, is a block of its own lines, so a change to one of them
// shows as that line. Other text is compared as it is.
//
// It is empty when the contents are the same, or when either is not text.
func ConflictDiff(live, local []byte, as format.Format, liveLabel, localLabel string) string {
	liveText, ok := conflictText(live, as)
	if !ok {
		return ""
	}
	localText, ok := conflictText(local, as)
	if !ok {
		return ""
	}
	d := diff.Lines(liveText, localText, liveLabel, localLabel, conflictDiffContext)
	if d == "" {
		return ""
	}
	return diff.Trim(d, conflictDiffLines, conflictDiffWidth)
}

// conflictText returns content as ConflictDiff compares it: JSON laid out in
// format as with sorted keys, other text as it is. ok is false for bytes that
// are not text.
func conflictText(content []byte, as format.Format) (string, bool) {
	dec := json.NewDecoder(bytes.NewReader(content))
	dec.UseNumber()
	var v interface{}
	if err := dec.Decode(&v); err == nil && !dec.More() {
		if text, err := sortedText(v, as); err == nil {
			return text, true
		}
	}
	return string(content), sdkdocument.IsText(content)
}

// sortedText lays out v, decoded JSON with its numbers as json.Number, in
// format as with its keys sorted. In YAML a number keeps its JSON token, and
// a string of several lines is a literal block: yaml.v3 writes one so when
// the string is a Go value, not a node, which is also what sorts the keys.
func sortedText(v interface{}, as format.Format) (string, error) {
	var out bytes.Buffer
	if as == format.FormatYAML {
		data, err := format.YAMLNodeFromJSON(v)
		if err != nil {
			return "", err
		}
		enc := yaml.NewEncoder(&out)
		enc.SetIndent(2)
		if err := enc.Encode(data); err != nil {
			return "", err
		}
		if err := enc.Close(); err != nil {
			return "", err
		}
		return out.String(), nil
	}
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return out.String(), nil
}
