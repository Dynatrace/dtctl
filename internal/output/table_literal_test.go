package output

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// A literal column holds identifiers that may read like a status, such as a
// Feature Management variant named "enabled": it must not be colored as one,
// while a status column next to it still is.
func TestTablePrinter_LiteralColumnSkipsStatusColor(t *testing.T) {
	ResetColorCache()
	os.Unsetenv("NO_COLOR")
	t.Setenv("FORCE_COLOR", "1")
	defer ResetColorCache()

	type row struct {
		Targeting string `table:"TARGETING"`
		Variant   string `table:"VARIANT,literal"`
		Name      string `table:"NAME,wide,literal"`
	}
	for _, wide := range []bool{false, true} {
		var buf bytes.Buffer
		p := &TablePrinter{writer: &buf, wide: wide}
		if err := p.PrintList([]row{{Targeting: "on", Variant: "disabled", Name: "enabled"}}); err != nil {
			t.Fatal(err)
		}
		got := buf.String()
		if !strings.Contains(got, BrightGreen+"on") {
			t.Errorf("wide=%v: status column not colored:\n%q", wide, got)
		}
		if strings.Contains(got, BrightRed) || strings.Contains(got, BrightGreen+"enabled") {
			t.Errorf("wide=%v: literal column colored:\n%q", wide, got)
		}
		if wide != strings.Contains(got, "NAME") {
			t.Errorf("wide=%v: wide-only literal column visibility wrong:\n%s", wide, got)
		}
	}
}
