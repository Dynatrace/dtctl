package output

import (
	"fmt"
	"strings"
)

// snapshotTableColumns defines the columns shown in table/CSV output when --decode-snapshots is active.
// Order matters: columns are displayed in this order.
var snapshotTableColumns = []string{
	"timestamp",
	"snapshot.id",
	"snapshot.message",
	"code.filepath",
	"code.function",
	"code.line.number",
	"session.id",
	"thread.name",
	"parsed_snapshot",
}

// SummarizeSnapshotForTable replaces the parsed_snapshot map in each record with a
// human-readable summary string, and filters to only the most relevant columns
// for readable table/CSV output.
// Example summary: "send() at PpxSessionSender.java:62 | 4 locals, 30 frames"
func SummarizeSnapshotForTable(records []map[string]interface{}) []map[string]interface{} {
	result := make([]map[string]interface{}, 0, len(records))
	for _, rec := range records {
		// Filter to relevant columns only, preserving display order
		filtered := make(map[string]interface{}, len(snapshotTableColumns))
		for _, col := range snapshotTableColumns {
			if v, ok := rec[col]; ok {
				filtered[col] = v
			}
		}

		// Summarize the parsed_snapshot to a human-readable string
		if parsed, ok := filtered["parsed_snapshot"]; ok {
			if parsedMap, ok := parsed.(map[string]interface{}); ok {
				filtered["parsed_snapshot"] = summarizeSnapshot(parsedMap)
			}
		}

		result = append(result, filtered)
	}
	return result
}

func summarizeSnapshot(parsed map[string]interface{}) string {
	// Navigate to rookout.frame
	rookout, _ := parsed["rookout"].(map[string]interface{})
	if rookout == nil {
		return summarizeFallback(parsed)
	}

	frame, _ := rookout["frame"].(map[string]interface{})

	var parts []string

	// Build "function() at file:line" part
	if frame != nil {
		fn, _ := frame["function"].(string)
		file, _ := frame["filename"].(string)
		line := frame["line"]

		if fn != "" || file != "" {
			location := ""
			if fn != "" {
				location = fn + "()"
			}
			if file != "" {
				fileLine := file
				if line != nil {
					fileLine = fmt.Sprintf("%s:%v", file, line)
				}
				if location != "" {
					location += " at " + fileLine
				} else {
					location = fileLine
				}
			}
			parts = append(parts, location)
		}

		// Count locals
		if locals, ok := frame["locals"].(map[string]interface{}); ok && len(locals) > 0 {
			parts = append(parts, fmt.Sprintf("%d locals", len(locals)))
		}
	}

	// Count traceback frames
	if tb, ok := rookout["traceback"].([]interface{}); ok && len(tb) > 0 {
		parts = append(parts, fmt.Sprintf("%d frames", len(tb)))
	}

	if len(parts) == 0 {
		return summarizeFallback(parsed)
	}

	// Join: first part is the location, rest are stats separated by ", "
	if len(parts) == 1 {
		return parts[0]
	}
	return parts[0] + " | " + strings.Join(parts[1:], ", ")
}

func summarizeFallback(parsed map[string]interface{}) string {
	n := countLeaves(parsed)
	return fmt.Sprintf("<%d fields>", n)
}

func countLeaves(v interface{}) int {
	switch typed := v.(type) {
	case map[string]interface{}:
		n := 0
		for _, val := range typed {
			n += countLeaves(val)
		}
		return n
	case []interface{}:
		n := 0
		for _, val := range typed {
			n += countLeaves(val)
		}
		return n
	default:
		return 1
	}
}
