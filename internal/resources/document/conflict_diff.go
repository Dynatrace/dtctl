package document

import (
	"bytes"
	"encoding/json"

	"github.com/Dynatrace/dtctl/internal/diff"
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
// marked - are the live version's and would be lost by --overwrite. JSON is
// compared with its keys sorted and indented, so key order and layout do not
// show as changes. The diff is cut to its first conflictDiffLines lines.
//
// It is empty when the contents are the same, or when either is not text.
func ConflictDiff(live, local []byte, liveLabel, localLabel string) string {
	liveText, ok := conflictText(live)
	if !ok {
		return ""
	}
	localText, ok := conflictText(local)
	if !ok {
		return ""
	}
	d := diff.Lines(liveText, localText, liveLabel, localLabel, conflictDiffContext)
	if d == "" {
		return ""
	}
	return diff.Trim(d, conflictDiffLines, conflictDiffWidth)
}

// conflictText returns content as ConflictDiff compares it: JSON indented with
// sorted keys, other text as it is. ok is false for bytes that are not text.
func conflictText(content []byte) (string, bool) {
	dec := json.NewDecoder(bytes.NewReader(content))
	dec.UseNumber()
	var v interface{}
	if err := dec.Decode(&v); err == nil && !dec.More() {
		var out bytes.Buffer
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(v); err == nil {
			return out.String(), true
		}
	}
	return string(content), sdkdocument.IsText(content)
}
