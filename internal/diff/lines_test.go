package diff

import (
	"math/rand"
	"strings"
	"testing"
)

func TestLines(t *testing.T) {
	tests := []struct {
		name     string
		old, new string
		context  int
		want     string
	}{
		{
			name: "equal texts",
			old:  "a\nb\n",
			new:  "a\nb\n",
			want: "",
		},
		{
			name: "only a trailing newline differs",
			old:  "a\nb\n",
			new:  "a\nb",
			want: "",
		},
		{
			name:    "one line changed, with context",
			old:     "1\n2\n3\n4\n5\n6\n7\n",
			new:     "1\n2\n3\nfour\n5\n6\n7\n",
			context: 2,
			want: "--- old\n+++ new\n" +
				"@@ -2,5 +2,5 @@\n 2\n 3\n-4\n+four\n 5\n 6\n",
		},
		{
			name:    "changes far apart are separate hunks",
			old:     "1\n2\n3\n4\n5\n6\n7\n8\n9\n",
			new:     "one\n2\n3\n4\n5\n6\n7\n8\nnine\n",
			context: 1,
			want: "--- old\n+++ new\n" +
				"@@ -1,2 +1,2 @@\n-1\n+one\n 2\n" +
				"@@ -8,2 +8,2 @@\n 8\n-9\n+nine\n",
		},
		{
			name:    "changes close together share a hunk",
			old:     "1\n2\n3\n4\n5\n",
			new:     "one\n2\n3\n4\nfive\n",
			context: 2,
			want: "--- old\n+++ new\n" +
				"@@ -1,5 +1,5 @@\n-1\n+one\n 2\n 3\n 4\n-5\n+five\n",
		},
		{
			name:    "lines added at the end",
			old:     "1\n2\n",
			new:     "1\n2\n3\n4\n",
			context: 3,
			want:    "--- old\n+++ new\n@@ -1,2 +1,4 @@\n 1\n 2\n+3\n+4\n",
		},
		{
			name:    "pure insertion without context numbers the line before",
			old:     "1\n2\n",
			new:     "1\nx\n2\n",
			context: 0,
			want:    "--- old\n+++ new\n@@ -1,0 +2 @@\n+x\n",
		},
		{
			name:    "from an empty text",
			old:     "",
			new:     "a\nb\n",
			context: 3,
			want:    "--- old\n+++ new\n@@ -0,0 +1,2 @@\n+a\n+b\n",
		},
		{
			name:    "deletions come before insertions",
			old:     "x\na\nb\ny\n",
			new:     "x\nc\nd\ny\n",
			context: 1,
			want:    "--- old\n+++ new\n@@ -1,4 +1,4 @@\n x\n-a\n-b\n+c\n+d\n y\n",
		},
		{
			name:    "CRLF line endings compare equal to LF",
			old:     "a\r\nb\r\n",
			new:     "a\nb\n",
			context: 3,
			want:    "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Lines(tt.old, tt.new, "old", "new", tt.context)
			if got != tt.want {
				t.Errorf("Lines() =\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

// TestEditScript_Random checks, on random texts, that the edit script turns
// the old text into the new one and is as short as a longest common
// subsequence says it can be.
func TestEditScript_Random(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	alphabet := []string{"a", "b", "c", "d", "{", "}"}
	gen := func() []string {
		n := rng.Intn(25)
		out := make([]string, n)
		for i := range out {
			out[i] = alphabet[rng.Intn(len(alphabet))]
		}
		return out
	}
	for i := 0; i < 2000; i++ {
		a, b := gen(), gen()
		ops := editScript(a, b)

		var got []string
		changes := 0
		ai := 0
		for _, o := range ops {
			switch o.kind {
			case opEqual:
				if a[o.a] != b[o.b] || o.a != ai {
					t.Fatalf("case %d: bad equal step %+v for %q -> %q", i, o, a, b)
				}
				got = append(got, a[o.a])
				ai++
			case opDelete:
				if o.a != ai {
					t.Fatalf("case %d: delete out of order %+v for %q -> %q", i, o, a, b)
				}
				ai++
				changes++
			case opInsert:
				got = append(got, b[o.b])
				changes++
			}
		}
		if ai != len(a) || strings.Join(got, "\n") != strings.Join(b, "\n") {
			t.Fatalf("case %d: script does not turn %q into %q: got %q", i, a, b, got)
		}
		if want := len(a) + len(b) - 2*lcs(a, b); changes != want {
			t.Fatalf("case %d: %d changes for %q -> %q, the smallest diff has %d", i, changes, a, b, want)
		}
	}
}

func lcs(a, b []string) int {
	dp := make([][]int, len(a)+1)
	for i := range dp {
		dp[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}
	return dp[0][0]
}

// TestLines_ManyChanges checks that texts differing in more lines than the
// search allows still get a correct, if coarse, diff.
func TestLines_ManyChanges(t *testing.T) {
	var a, b []string
	for i := 0; i < 3*maxEdits; i++ {
		a = append(a, "old", "same")
		b = append(b, "new", "same")
	}
	ops := editScript(a, b)
	dels, ins := 0, 0
	for _, o := range ops {
		switch o.kind {
		case opDelete:
			dels++
		case opInsert:
			ins++
		}
	}
	if dels != len(a)-1 || ins != len(b)-1 {
		// The trailing "same" is a common suffix; everything else is replaced.
		t.Fatalf("got %d deletions and %d insertions, want %d and %d", dels, ins, len(a)-1, len(b)-1)
	}
	if got := Lines(strings.Join(a, "\n"), strings.Join(b, "\n"), "old", "new", 3); !strings.HasPrefix(got, "--- old\n+++ new\n@@ -1,") {
		t.Fatalf("Lines() = %.60q…", got)
	}
}

func TestTrim(t *testing.T) {
	diff := "--- old\n+++ new\n@@ -1,3 +1,3 @@\n-a\n+b\n c\n"
	tests := []struct {
		name               string
		maxLines, maxWidth int
		want               string
	}{
		{"fits", 10, 80, diff},
		{"uncut when limits are zero", 0, 0, diff},
		{"cut to lines", 4, 0, "--- old\n+++ new\n@@ -1,3 +1,3 @@\n-a\n… 2 more lines not shown\n"},
		{"one line cut", 5, 0, "--- old\n+++ new\n@@ -1,3 +1,3 @@\n-a\n+b\n… 1 more line not shown\n"},
		{"long lines cut, not the file header", 0, 6, "--- old\n+++ new\n@@ -1…\n-a\n+b\n c\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Trim(diff, tt.maxLines, tt.maxWidth); got != tt.want {
				t.Errorf("Trim() =\n%s\nwant\n%s", got, tt.want)
			}
		})
	}
}

// TestTrim_FileHeader: the file header keeps a long name whole, and a hunk's
// line that only looks like a header is cut like any other.
func TestTrim_FileHeader(t *testing.T) {
	long := strings.Repeat("dir/", 50) + "file.yaml"
	diff := "--- live\n+++ your edit (" + long + ")\n@@ -1,2 +1,1 @@\n--- a line that was \"-- …\"\n+++ a line that is \"++ …\"\n"
	want := "--- live\n+++ your edit (" + long + ")\n@@ -1,2 +…\n--- a lin…\n+++ a lin…\n"
	if got := Trim(diff, 0, 10); got != want {
		t.Errorf("Trim() =\n%s\nwant\n%s", got, want)
	}
}

func TestTrim_CutsByCharacter(t *testing.T) {
	if got := Trim("+żółć gęś\n", 0, 5); got != "+żół…\n" {
		t.Errorf("Trim() = %q", got)
	}
}
