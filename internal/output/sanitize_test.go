package output

import (
	"bytes"
	"strings"
	"testing"
)

func TestSanitizeTerminal(t *testing.T) {
	cases := map[string]string{
		"plain":                          "plain",
		"tab\tand\nnewline":              "tab\tand\nnewline",
		"erase\x1b[2K\rline":             `erase\x1b[2K\x0dline`,
		"clip\x1b]52;c;cm0gLXJmIH4=\x07": `clip\x1b]52;c;cm0gLXJmIH4=\x07`,
		"c1\u009b31m":                    `c1\x9b31m`,
		"del\x7f":                        `del\x7f`,
		"ünïcödé ✓":                      "ünïcödé ✓",
		"bidi\u202egpj.exe":              `bidi\u202egpj.exe`,
	}
	for in, want := range cases {
		if got := SanitizeTerminal(in); got != want {
			t.Errorf("SanitizeTerminal(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSanitizeTerminalLine(t *testing.T) {
	cases := map[string]string{
		"plain":             "plain",
		"tab\tand\nnewline": `tab\x09and\x0anewline`,
		"erase\x1b[2K":      `erase\x1b[2K`,
		"crlf\r\nnext":      `crlf\x0d\x0anext`,
		"bidi\u202egpj.exe": `bidi\u202egpj.exe`,
	}
	for in, want := range cases {
		if got := SanitizeTerminalLine(in); got != want {
			t.Errorf("SanitizeTerminalLine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSanitizeKeepSGR(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	ResetColorCache()
	t.Cleanup(ResetColorCache)
	in := "\x1b[1;31mError\x1b[0m \x1b[2Kgone \x1b]0;title\x07"
	got := sanitizeKeepSGR(in)
	if !strings.HasPrefix(got, "\x1b[1;31mError\x1b[0m ") {
		t.Errorf("SGR colors lost: %q", got)
	}
	if strings.Contains(got, "\x1b[2K") || strings.Contains(got, "\x1b]0") {
		t.Errorf("non-SGR sequence survived: %q", got)
	}
}

func TestFprintDescribeKV_SanitizesValue(t *testing.T) {
	var b bytes.Buffer
	FprintDescribeKV(&b, "Name:", 8, "%s", "ok\x1b[1Aspoof")
	if strings.Contains(b.String(), "\x1b[1A") {
		t.Errorf("cursor movement reached the output: %q", b.String())
	}
}

func TestFprintDescribeKVAndSection_SanitizeLabels(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	ResetColorCache()
	t.Cleanup(ResetColorCache)
	var b bytes.Buffer
	FprintDescribeKV(&b, "k\x1b[2J:", 8, "%s", "v")
	FprintDescribeSection(&b, "s\x1b[2J:")
	if strings.Contains(b.String(), "\x1b[2J") {
		t.Errorf("control sequence reached the output: %q", b.String())
	}
}

func TestSanitizeKeepSGR_ColorDisabled(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	ResetColorCache()
	t.Cleanup(ResetColorCache)
	if got := sanitizeKeepSGR("\x1b[8mhidden"); strings.Contains(got, "\x1b[8m") {
		t.Errorf("SGR survived with color disabled: %q", got)
	}
}

func TestFprintWarning_SanitizesMessage(t *testing.T) {
	var b bytes.Buffer
	FprintWarning(&b, "%s", "ok\x1b[2Jspoof")
	if strings.Contains(b.String(), "\x1b[2J") {
		t.Errorf("control sequence reached the output: %q", b.String())
	}
}

func TestTablePrinter_SanitizesMapKeysAndFlatRows(t *testing.T) {
	var b bytes.Buffer
	p := &TablePrinter{writer: &b}
	rows := []map[string]interface{}{{"k\x1b[2J": "v"}}
	if err := p.PrintList(rows); err != nil {
		t.Fatal(err)
	}
	fr := &FlatRows{Columns: []string{"name"}, Rows: [][]interface{}{{"x\x1b[1Ay"}}}
	if err := p.Print(fr); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "\x1b[2J") || strings.Contains(b.String(), "\x1b[1A") {
		t.Errorf("control sequence reached the output: %q", b.String())
	}
}

func TestWatchPrinter_SanitizesTableRow(t *testing.T) {
	var b bytes.Buffer
	type row struct {
		Name string `table:"NAME"`
	}
	p := &WatchPrinter{writer: &b, basePrinter: &TablePrinter{writer: &b}}
	if err := p.printTableRow(row{Name: "x\x1b[2Jy"}, "+", "", &TablePrinter{writer: &b}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(b.String(), "\x1b[2J") {
		t.Errorf("control sequence reached the output: %q", b.String())
	}
}

func TestChartPrinters_SanitizeLabels(t *testing.T) {
	record := func(dims map[string]interface{}) map[string]interface{} {
		r := map[string]interface{}{
			"timeframe": map[string]interface{}{
				"start": "2025-03-15T09:00:00Z",
				"end":   "2025-03-15T10:00:00Z",
			},
			"interval": "300000000000",
		}
		for k, v := range dims {
			r[k] = v
		}
		return r
	}
	values := []interface{}{1.0, 2.0, 3.0, 2.0}
	inputs := map[string][]map[string]interface{}{
		"column name": {record(map[string]interface{}{"avg\x1b[2J": values})},
		"dimension": {
			record(map[string]interface{}{"dt.entity.host": "a\x1b]52;c;eA==\x07", "avg": values}),
			record(map[string]interface{}{"dt.entity.host": "b\x1b[2J", "avg": values}),
		},
	}
	for _, format := range []string{"chart", "sparkline", "barchart", "braille"} {
		for name, records := range inputs {
			var b bytes.Buffer
			p := NewPrinterWithOpts(PrinterOptions{Format: format, Writer: &b, Width: 80, Height: 10})
			if err := p.PrintList(records); err != nil {
				t.Fatalf("%s/%s: %v", format, name, err)
			}
			out := b.String()
			if strings.Contains(out, "\x1b[2J") || strings.Contains(out, "\x1b]52") {
				t.Errorf("%s/%s: control sequence reached the output: %q", format, name, out)
			}
			if !strings.Contains(out, `\x1b`) {
				t.Errorf("%s/%s: escaped label missing: %q", format, name, out)
			}
		}
	}
}
