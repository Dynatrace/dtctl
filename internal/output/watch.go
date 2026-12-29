package output

import (
	"fmt"
	"io"
	"os"
	"reflect"
)

// ChangeType represents the type of change detected in watch mode
type ChangeType string

const (
	ChangeTypeAdded    ChangeType = "ADDED"
	ChangeTypeModified ChangeType = "MODIFIED"
	ChangeTypeDeleted  ChangeType = "DELETED"
)

// Change represents a detected change in watch mode
type Change struct {
	Type     ChangeType
	Resource interface{}
	Field    string
	OldValue interface{}
	NewValue interface{}
}

// WatchPrinterInterface is implemented by printers that support watch mode
type WatchPrinterInterface interface {
	Printer
	PrintChanges(changes []Change) error
}

type WatchPrinter struct {
	basePrinter Printer
	writer      io.Writer
	colorize    bool
}

func NewWatchPrinter(basePrinter Printer) *WatchPrinter {
	return &WatchPrinter{
		basePrinter: basePrinter,
		writer:      os.Stdout,
		colorize:    ColorEnabled(),
	}
}

func NewWatchPrinterWithWriter(basePrinter Printer, writer io.Writer, colorize bool) *WatchPrinter {
	return &WatchPrinter{
		basePrinter: basePrinter,
		writer:      writer,
		colorize:    colorize,
	}
}

func (p *WatchPrinter) Print(data interface{}) error {
	return p.basePrinter.Print(data)
}

func (p *WatchPrinter) PrintList(data interface{}) error {
	return p.basePrinter.PrintList(data)
}

func (p *WatchPrinter) PrintChanges(changes []Change) error {
	if len(changes) == 0 {
		return nil
	}

	// For table output, we need to print headers once and then all rows with prefixes
	if tablePrinter, ok := p.basePrinter.(*TablePrinter); ok {
		return p.printTableWithPrefixes(changes, tablePrinter)
	}

	// For non-table formats, print each change with prefix
	for _, change := range changes {
		var prefix string
		var color string

		switch change.Type {
		case ChangeTypeAdded:
			prefix = "+"
			color = BrightGreen
		case ChangeTypeModified:
			prefix = "~"
			color = BrightYellow
		case ChangeTypeDeleted:
			prefix = "-"
			color = BrightRed
		default:
			prefix = " "
			color = ""
		}

		if err := p.printWithPrefix(change.Resource, prefix, color); err != nil {
			return err
		}
	}
	return nil
}

func (p *WatchPrinter) printTableWithPrefixes(changes []Change, tablePrinter *TablePrinter) error {
	// Only print actual changes (no headers, streaming style like kubectl --watch)
	for _, change := range changes {
		prefix, color := p.getPrefixAndColor(change.Type)
		if err := p.printTableRow(change.Resource, prefix, color, tablePrinter); err != nil {
			return err
		}
	}
	return nil
}

func (p *WatchPrinter) getPrefixAndColor(changeType ChangeType) (string, string) {
	switch changeType {
	case ChangeTypeAdded:
		return "+", BrightGreen
	case ChangeTypeModified:
		return "~", BrightYellow
	case ChangeTypeDeleted:
		return "-", BrightRed
	default:
		return " ", ""
	}
}

func (p *WatchPrinter) printWithPrefix(resource interface{}, prefix string, color string) error {
	// For table output, we need to format as a single row without headers
	if tablePrinter, ok := p.basePrinter.(*TablePrinter); ok {
		return p.printTableRow(resource, prefix, color, tablePrinter)
	}

	// For other formats, print the prefix and the resource
	if p.colorize && color != "" {
		fmt.Fprintf(p.writer, "%s%s%s ", color, prefix, ColorCode(Reset))
	} else {
		fmt.Fprintf(p.writer, "%s ", prefix)
	}

	return p.basePrinter.Print(resource)
}

func (p *WatchPrinter) printTableRow(resource interface{}, prefix string, color string, tablePrinter *TablePrinter) error {
	// Format the resource as a table row string
	v := reflect.ValueOf(resource)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}

	if v.Kind() != reflect.Struct {
		// Fallback for non-struct types
		if p.colorize && color != "" {
			fmt.Fprintf(p.writer, "%s%s%s %s\n", color, prefix, ColorCode(Reset), SanitizeTerminal(fmt.Sprint(resource)))
		} else {
			fmt.Fprintf(p.writer, "%s %s\n", prefix, SanitizeTerminal(fmt.Sprint(resource)))
		}
		return nil
	}

	// Get field values using reflection (same logic as TablePrinter)
	t := v.Type()
	fields := getTableFields(t, tablePrinter.wide)

	var values []string
	for _, f := range fields {
		value := getFieldByPath(v, f.indices)
		values = append(values, SanitizeTerminal(formatValue(value)))
	}

	// Print prefix and row values with proper spacing
	if p.colorize && color != "" {
		fmt.Fprintf(p.writer, "%s%s%s ", color, prefix, ColorCode(Reset))
	} else {
		fmt.Fprintf(p.writer, "%s ", prefix)
	}

	// Print values with kubectl-style spacing (3 spaces between columns)
	for i, val := range values {
		if i > 0 {
			fmt.Fprintf(p.writer, "   ")
		}
		fmt.Fprintf(p.writer, "%s", val)
	}
	fmt.Fprintln(p.writer)

	return nil
}
