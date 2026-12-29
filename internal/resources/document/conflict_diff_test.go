package document

import (
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/util/format"
)

func TestConflictDiff(t *testing.T) {
	tests := []struct {
		name        string
		as          format.Format
		live, local string
		want        string
	}{
		{
			name:  "JSON compared with sorted keys",
			as:    format.FormatJSON,
			live:  `{"b":1,"a":{"x":"<old>"}}`,
			local: `{"a":{"x":"<new>"},"b":1}`,
			want:  "--- live\n+++ local\n@@ -1,6 +1,6 @@\n {\n   \"a\": {\n-    \"x\": \"<old>\"\n+    \"x\": \"<new>\"\n   },\n   \"b\": 1\n }\n",
		},
		{
			name:  "large numbers kept exact",
			as:    format.FormatJSON,
			live:  `{"n":12345678901234567890}`,
			local: `{"n":12345678901234567891}`,
			want:  "--- live\n+++ local\n@@ -1,3 +1,3 @@\n {\n-  \"n\": 12345678901234567890\n+  \"n\": 12345678901234567891\n }\n",
		},
		{
			name:  "same data in another layout",
			as:    format.FormatJSON,
			live:  `{"a":1,"b":[1,2]}`,
			local: "{\n  \"b\": [1, 2],\n  \"a\": 1\n}",
			want:  "",
		},
		{
			name:  "YAML compared with sorted keys",
			as:    format.FormatYAML,
			live:  `{"b":1,"a":{"x":"<old>"}}`,
			local: `{"a":{"x":"<new>"},"b":1}`,
			want:  "--- live\n+++ local\n@@ -1,3 +1,3 @@\n a:\n-  x: <old>\n+  x: <new>\n b: 1\n",
		},
		{
			name:  "YAML numbered keys in number order",
			as:    format.FormatYAML,
			live:  `{"tiles":{"10":{"title":"ten"},"2":{"title":"two"}}}`,
			local: `{"tiles":{"10":{"title":"ten"},"2":{"title":"2"}}}`,
			want:  "--- live\n+++ local\n@@ -1,5 +1,5 @@\n tiles:\n   \"2\":\n-    title: two\n+    title: \"2\"\n   \"10\":\n     title: ten\n",
		},
		{
			name:  "YAML multi-line string as its lines",
			as:    format.FormatYAML,
			live:  `{"content":"# Checkout\nOwned by team A\nOn-call: #checkout"}`,
			local: `{"content":"# Checkout\nOwned by team B\nOn-call: #checkout"}`,
			want:  "--- live\n+++ local\n@@ -1,4 +1,4 @@\n content: |-\n   # Checkout\n-  Owned by team A\n+  Owned by team B\n   On-call: #checkout\n",
		},
		{
			name:  "YAML large numbers kept exact",
			as:    format.FormatYAML,
			live:  `{"big":12345678901234567890,"f":1.50}`,
			local: `{"big":12345678901234567891,"f":1.50}`,
			want:  "--- live\n+++ local\n@@ -1,2 +1,2 @@\n-big: 12345678901234567890\n+big: 12345678901234567891\n f: 1.50\n",
		},
		{
			name:  "YAML same data in another layout",
			as:    format.FormatYAML,
			live:  `{"a":1,"b":[1,2]}`,
			local: "{\n  \"b\": [1, 2],\n  \"a\": 1\n}",
			want:  "",
		},
		{
			name:  "text",
			as:    format.FormatYAML,
			live:  "# Title\nold\n",
			local: "# Title\nnew\n",
			want:  "--- live\n+++ local\n@@ -1,2 +1,2 @@\n # Title\n-old\n+new\n",
		},
		{
			name:  "binary",
			as:    format.FormatYAML,
			live:  "\x00\x01",
			local: "text",
			want:  "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ConflictDiff([]byte(tt.live), []byte(tt.local), tt.as, "live", "local"); got != tt.want {
				t.Errorf("ConflictDiff() =\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

// TestConflictDiff_Trimmed: a long diff is cut, and says how much was.
func TestConflictDiff_Trimmed(t *testing.T) {
	var live, local strings.Builder
	for i := 0; i < 200; i++ {
		live.WriteString("old line\n")
		local.WriteString("new line\n")
	}
	got := ConflictDiff([]byte(live.String()), []byte(local.String()), format.FormatYAML, "live", "local")
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(lines) != conflictDiffLines+1 {
		t.Fatalf("diff has %d lines, want %d and a note", len(lines), conflictDiffLines)
	}
	// 2 header lines, 1 hunk header, 400 changed lines; 40 shown.
	if last := lines[len(lines)-1]; last != "… 363 more lines not shown" {
		t.Errorf("last line = %q", last)
	}
}
