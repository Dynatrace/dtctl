package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/resources/workflow"
)

// A workflow draft is decoded with UseNumber so a task input above 2^53 keeps
// its exact value; every printer path that output can be saved from and
// applied back must keep it too, --jq and TOON included.
func TestPrinters_KeepLargeIntegersExact(t *testing.T) {
	draft := workflow.Workflow{
		ID:    "wf",
		Title: "T",
		Tasks: map[string]interface{}{"t": map[string]interface{}{"input": map[string]interface{}{
			"ts": json.Number("9007199254740993"),
		}}},
	}
	for _, tc := range []struct{ format, jq, want string }{
		{"json", "", "9007199254740993"},
		{"json", ".", "9007199254740993"},
		{"json", ".tasks.t.input.ts", "9007199254740993"},
		{"yaml", ".", "ts: 9007199254740993"},
		// TOON quotes an integer beyond 2^53 (the encoder's safe-integer rule):
		// exact, where it used to print the rounded 9007199254740992.
		{"toon", "", `ts: "9007199254740993"`},
		{"toon", ".", `ts: "9007199254740993"`},
	} {
		var b bytes.Buffer
		p := NewPrinterWithOpts(PrinterOptions{Format: tc.format, Writer: &b, JQFilter: tc.jq})
		if err := p.Print(draft); err != nil {
			t.Fatalf("-o %s --jq %q: %v", tc.format, tc.jq, err)
		}
		if !strings.Contains(b.String(), tc.want) {
			t.Errorf("-o %s --jq %q printed:\n%s\nwant %s", tc.format, tc.jq, b.String(), tc.want)
		}
	}
}

// Arithmetic on an exact number still works under --jq.
func TestApplyJQ_ComputesOnExactNumbers(t *testing.T) {
	out, err := ApplyJQ(".n + 1", map[string]interface{}{"n": json.Number("9007199254740993")})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(out); string(b) != "9007199254740994" {
		t.Errorf(".n + 1 = %s", b)
	}
}
