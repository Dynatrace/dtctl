package document

import (
	"strings"
	"testing"
)

func TestConflictDiff(t *testing.T) {
	tests := []struct {
		name        string
		live, local string
		want        string
	}{
		{
			name:  "JSON compared with sorted keys",
			live:  `{"b":1,"a":{"x":"<old>"}}`,
			local: `{"a":{"x":"<new>"},"b":1}`,
			want:  "--- live\n+++ local\n@@ -1,6 +1,6 @@\n {\n   \"a\": {\n-    \"x\": \"<old>\"\n+    \"x\": \"<new>\"\n   },\n   \"b\": 1\n }\n",
		},
		{
			name:  "large numbers kept exact",
			live:  `{"n":12345678901234567890}`,
			local: `{"n":12345678901234567891}`,
			want:  "--- live\n+++ local\n@@ -1,3 +1,3 @@\n {\n-  \"n\": 12345678901234567890\n+  \"n\": 12345678901234567891\n }\n",
		},
		{
			name:  "same data in another layout",
			live:  `{"a":1,"b":[1,2]}`,
			local: "{\n  \"b\": [1, 2],\n  \"a\": 1\n}",
			want:  "",
		},
		{
			name:  "text",
			live:  "# Title\nold\n",
			local: "# Title\nnew\n",
			want:  "--- live\n+++ local\n@@ -1,2 +1,2 @@\n # Title\n-old\n+new\n",
		},
		{
			name:  "binary",
			live:  "\x00\x01",
			local: "text",
			want:  "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ConflictDiff([]byte(tt.live), []byte(tt.local), "live", "local"); got != tt.want {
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
	got := ConflictDiff([]byte(live.String()), []byte(local.String()), "live", "local")
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	if len(lines) != conflictDiffLines+1 {
		t.Fatalf("diff has %d lines, want %d and a note", len(lines), conflictDiffLines)
	}
	// 2 header lines, 1 hunk header, 400 changed lines; 40 shown.
	if last := lines[len(lines)-1]; last != "… 363 more lines not shown" {
		t.Errorf("last line = %q", last)
	}
}
