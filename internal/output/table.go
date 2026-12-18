package output

import (
	"fmt"
	"io"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/olekukonko/tablewriter"
	"github.com/olekukonko/tablewriter/tw"
)

// uuidRegex matches standard UUID format (8-4-4-4-12 hex digits)
var uuidRegex = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// TablePrinter prints output as a table
type TablePrinter struct {
	writer io.Writer
	wide   bool
}

// tableFieldInfo holds metadata about a field for table display
type tableFieldInfo struct {
	name     string
	indices  []int // Field path for nested/embedded fields
	wideOnly bool
	// literal skips status coloring: the column holds identifiers, such as
	// variant keys, that may happen to read like a status ("enabled").
	literal bool
}

// getTableFields extracts field information from struct tags
// Returns fields that should be displayed based on the "table" tag
// Tag format: `table:"HEADER"` or `table:"HEADER,wide"` or `table:"-"` (skip),
// with an optional "literal" option (`table:"HEADER,literal"`,
// `table:"HEADER,wide,literal"`) for a column that must not be status-colored.
func getTableFields(t reflect.Type, wide bool) []tableFieldInfo {
	var fields []tableFieldInfo
	hasTableTags := false

	// First pass: check if any field has a table tag (including embedded structs)
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		if tag := field.Tag.Get("table"); tag != "" {
			hasTableTags = true
			break
		}
		// Check embedded structs for table tags
		if field.Anonymous && field.Type.Kind() == reflect.Struct {
			for j := 0; j < field.Type.NumField(); j++ {
				if embeddedField := field.Type.Field(j); embeddedField.IsExported() {
					if tag := embeddedField.Tag.Get("table"); tag != "" {
						hasTableTags = true
						break
					}
				}
			}
			if hasTableTags {
				break
			}
		}
	}

	// Second pass: collect fields
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}

		tag := field.Tag.Get("table")

		// Handle embedded structs - recursively process their fields
		if field.Anonymous && field.Type.Kind() == reflect.Struct {
			embeddedFields := getTableFields(field.Type, wide)
			// Prepend parent field index to create field path
			for _, ef := range embeddedFields {
				indices := append([]int{i}, ef.indices...)
				fields = append(fields, tableFieldInfo{
					name:     ef.name,
					indices:  indices,
					wideOnly: ef.wideOnly,
					literal:  ef.literal,
				})
			}
			continue
		}

		// If no table tags exist, fall back to showing all fields
		if !hasTableTags {
			fields = append(fields, tableFieldInfo{
				name:    field.Name,
				indices: []int{i},
			})
			continue
		}

		// Skip fields marked with "-"
		if tag == "-" {
			continue
		}

		// Skip fields without table tag
		if tag == "" {
			continue
		}

		// Parse tag: "HEADER" plus options "wide" and "literal"
		parts := strings.Split(tag, ",")
		header := parts[0]
		wideOnly, literal := false, false
		for _, opt := range parts[1:] {
			switch opt {
			case "wide":
				wideOnly = true
			case "literal":
				literal = true
			}
		}

		// Skip wide-only fields if not in wide mode
		if wideOnly && !wide {
			continue
		}

		fields = append(fields, tableFieldInfo{
			name:     header,
			indices:  []int{i},
			wideOnly: wideOnly,
			literal:  literal,
		})
	}

	return fields
}

// getFieldByPath traverses a field path to get the final field value
func getFieldByPath(v reflect.Value, indices []int) reflect.Value {
	for _, idx := range indices {
		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				return reflect.Value{}
			}
			v = v.Elem()
		}
		v = v.Field(idx)
	}
	return v
}

// kubectlStyleOptions returns tablewriter options that match kubectl's output style:
// no borders, no separators, left-aligned, three-space column padding.
func kubectlStyleOptions() []tablewriter.Option {
	return []tablewriter.Option{
		tablewriter.WithConfig(tablewriter.Config{
			Header: tw.CellConfig{
				Formatting: tw.CellFormatting{
					AutoFormat: tw.Off, // We format headers ourselves in formatHeaders()
					AutoWrap:   tw.WrapNone,
				},
				Alignment: tw.CellAlignment{Global: tw.AlignLeft},
				Padding:   tw.CellPadding{Global: tw.Padding{Left: "", Right: "   "}},
			},
			Row: tw.CellConfig{
				Formatting: tw.CellFormatting{
					AutoWrap: tw.WrapNone,
				},
				Alignment: tw.CellAlignment{Global: tw.AlignLeft},
				Padding:   tw.CellPadding{Global: tw.Padding{Left: "", Right: "   "}},
			},
		}),
		tablewriter.WithRendition(tw.Rendition{
			Borders: tw.Border{Left: tw.Off, Right: tw.Off, Top: tw.Off, Bottom: tw.Off},
			Settings: tw.Settings{
				Separators: tw.Separators{
					ShowHeader:     tw.Off,
					ShowFooter:     tw.Off,
					BetweenRows:    tw.Off,
					BetweenColumns: tw.Off,
				},
				Lines: tw.Lines{
					ShowTop:        tw.Off,
					ShowBottom:     tw.Off,
					ShowHeaderLine: tw.Off,
					ShowFooterLine: tw.Off,
				},
			},
		}),
	}
}

// toAny converts a []string to []any for use with tablewriter's variadic API.
func toAny(ss []string) []any {
	result := make([]any, len(ss))
	for i, s := range ss {
		result[i] = s
	}
	return result
}

// formatHeaders formats header strings for display using tw.Title()
// (replaces underscores/dots with spaces and uppercases), then optionally wraps
// each header in ANSI bold when color is enabled.
//
// We handle formatting ourselves instead of using AutoFormat because we want
// to pre-apply ANSI bold codes to the header strings directly for consistent
// alignment with data rows.
func formatHeaders(headers []string) []string {
	formatted := make([]string, len(headers))
	bold := ColorEnabled()
	for i, h := range headers {
		h = tw.Title(h)
		if bold {
			h = Colorize(Bold, h)
		}
		formatted[i] = h
	}
	return formatted
}

// statusColors maps known status/state values to ANSI color codes for semantic coloring.
// Uses bright (high-intensity) variants for a softer, more readable appearance
// inspired by OpenCode's color scheme (#7fd88f green, #e06c75 red).
var statusColors = map[string]string{
	// Green: positive/success states
	"true": BrightGreen, "active": BrightGreen, "SUCCEEDED": BrightGreen, "SUCCESS": BrightGreen,
	"healthy": BrightGreen, "enabled": BrightGreen, "COMPLETED": BrightGreen, "deployed": BrightGreen,
	"on": BrightGreen,

	// Red: negative/failure states
	"false": BrightRed, "FAILED": BrightRed, "ERROR": BrightRed, "disabled": BrightRed,
	"inactive": BrightRed, "CRITICAL": BrightRed,
	"off": BrightRed,

	// Yellow: in-progress/warning states
	"WARNING": BrightYellow, "WARN": BrightYellow, "PENDING": BrightYellow,
	"RUNNING": BrightYellow, "IN_PROGRESS": BrightYellow, "WAITING": BrightYellow,
}

// cell formats one value for its column, status-colored unless the column is
// literal.
func (f tableFieldInfo) cell(value reflect.Value) string {
	// Sanitize before coloring.
	if f.literal {
		return SanitizeTerminal(formatValue(value))
	}
	return colorizeTableValue(SanitizeTerminal(formatValue(value)))
}

// colorizeTableValue applies semantic coloring to a table cell value.
// It dims UUIDs and colors known status values.
func colorizeTableValue(value string) string {
	if !ColorEnabled() {
		return value
	}

	// Dim UUIDs — they're noise in most table contexts
	if uuidRegex.MatchString(value) {
		return Colorize(Dim, value)
	}

	// Color known status values
	if color, ok := statusColors[value]; ok {
		return Colorize(color, value)
	}

	return value
}

// Print prints a single object as a table
func (p *TablePrinter) Print(obj interface{}) error {
	if fr, ok := obj.(*FlatRows); ok {
		return p.printFlatRows(fr)
	}
	table := tablewriter.NewTable(p.writer, kubectlStyleOptions()...)

	// Use reflection to get field names and values
	v := reflect.ValueOf(obj)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}

	if v.Kind() != reflect.Struct {
		// For non-struct types, just print the value
		_, _ = fmt.Fprintln(p.writer, SanitizeTerminal(fmt.Sprint(obj)))
		return nil
	}

	t := v.Type()
	fields := getTableFields(t, p.wide)

	// Create header and data rows
	var headers []string
	var values []string

	for _, f := range fields {
		headers = append(headers, f.name)
		value := getFieldByPath(v, f.indices)
		values = append(values, f.cell(value))
	}

	table.Header(toAny(formatHeaders(headers))...)
	_ = table.Append(toAny(values)...)
	_ = table.Render()

	return nil
}

// PrintList prints a list of objects as a table
func (p *TablePrinter) PrintList(obj interface{}) error {
	if fr, ok := obj.(*FlatRows); ok {
		return p.printFlatRows(fr)
	}
	table := tablewriter.NewTable(p.writer, kubectlStyleOptions()...)

	v := reflect.ValueOf(obj)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}

	if v.Kind() != reflect.Slice {
		return fmt.Errorf("expected slice, got %s", v.Kind())
	}

	if v.Len() == 0 {
		fmt.Fprintln(p.writer, Colorize(Dim, "No resources found."))
		return nil
	}

	// Get headers from first element
	first := v.Index(0)
	if first.Kind() == reflect.Pointer {
		first = first.Elem()
	}
	// Unwrap interface{} to get the actual value
	if first.Kind() == reflect.Interface {
		first = first.Elem()
		if first.Kind() == reflect.Pointer {
			first = first.Elem()
		}
	}

	// Handle slice of maps (e.g., from DQL results or lookup tables)
	if first.Kind() == reflect.Map {
		return p.printMaps(v, table)
	}

	if first.Kind() != reflect.Struct {
		// For non-struct elements, print a simple list
		for i := 0; i < v.Len(); i++ {
			fmt.Fprintln(p.writer, SanitizeTerminal(fmt.Sprint(v.Index(i).Interface())))
		}
		return nil
	}

	t := first.Type()
	fields := getTableFields(t, p.wide)

	var headers []string
	for _, f := range fields {
		headers = append(headers, f.name)
	}

	table.Header(toAny(formatHeaders(headers))...)

	// Add rows
	for i := 0; i < v.Len(); i++ {
		elem := v.Index(i)
		if elem.Kind() == reflect.Pointer {
			elem = elem.Elem()
		}
		// Unwrap interface{} to get the actual value
		if elem.Kind() == reflect.Interface {
			elem = elem.Elem()
			if elem.Kind() == reflect.Pointer {
				elem = elem.Elem()
			}
		}

		var row []string
		for _, f := range fields {
			value := getFieldByPath(elem, f.indices)
			row = append(row, f.cell(value))
		}
		_ = table.Append(toAny(row)...)
	}

	_ = table.Render()
	return nil
}

// formatValue formats a reflect.Value for table display
func formatValue(v reflect.Value) string {
	if !v.IsValid() {
		return ""
	}

	// Handle pointer types
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return ""
		}
		v = v.Elem()
	}

	// Handle time.Time specially
	if v.Type() == reflect.TypeOf(time.Time{}) {
		t := v.Interface().(time.Time)
		if t.IsZero() {
			return ""
		}
		return t.Format("2006-01-02 15:04:05")
	}

	// Format based on type
	switch v.Kind() {
	case reflect.Map, reflect.Slice:
		if v.IsNil() || v.Len() == 0 {
			return ""
		}
		return fmt.Sprintf("<%d items>", v.Len())
	case reflect.Bool:
		if v.Bool() {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprintf("%v", v.Interface())
	}
}

// printMaps prints a slice of maps as a table
func (p *TablePrinter) printMaps(v reflect.Value, table *tablewriter.Table) error {
	// Collect all unique keys from all maps to create headers
	keySet := make(map[string]bool)
	var rows []map[string]interface{}

	for i := 0; i < v.Len(); i++ {
		elem := v.Index(i)

		// Handle interface{} wrapping a map
		if elem.Kind() == reflect.Interface {
			elem = elem.Elem()
		}

		if elem.Kind() != reflect.Map {
			continue
		}

		row := make(map[string]interface{})
		iter := elem.MapRange()
		for iter.Next() {
			key := fmt.Sprintf("%v", iter.Key().Interface())
			keySet[key] = true
			row[key] = iter.Value().Interface()
		}
		rows = append(rows, row)
	}

	// Sort keys for consistent column order
	var keys []string
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	// Convert keys to headers (kubectl style: uppercase, bold)
	headers := make([]string, len(keys))
	for i, k := range keys {
		headers[i] = SanitizeTerminal(k)
	}
	table.Header(toAny(formatHeaders(headers))...)

	// Add rows
	for _, row := range rows {
		var values []string
		for _, key := range keys {
			val := row[key]
			values = append(values, colorizeTableValue(SanitizeTerminal(formatTableMapValue(val))))
		}
		_ = table.Append(toAny(values)...)
	}

	_ = table.Render()
	return nil
}

// formatTableMapValue formats a value from a map for table display
func formatTableMapValue(val interface{}) string {
	if val == nil {
		return ""
	}

	v := reflect.ValueOf(val)

	// Handle pointers
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return ""
		}
		return formatTableMapValue(v.Elem().Interface())
	}

	// Handle maps and slices
	switch v.Kind() {
	case reflect.Map:
		if v.IsNil() || v.Len() == 0 {
			return ""
		}
		return fmt.Sprintf("<%d items>", v.Len())
	case reflect.Slice:
		if v.IsNil() || v.Len() == 0 {
			return ""
		}
		// For slices, try to display items if they're simple types
		if v.Len() <= 3 {
			var items []string
			for i := 0; i < v.Len(); i++ {
				item := v.Index(i).Interface()
				items = append(items, fmt.Sprintf("%v", item))
			}
			return strings.Join(items, ", ")
		}
		return fmt.Sprintf("<%d items>", v.Len())
	default:
		return fmt.Sprintf("%v", val)
	}
}
