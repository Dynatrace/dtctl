package document

import "testing"

func TestMarkdownTitle(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"first heading", "# Strategy\n\ntext", "Strategy"},
		{"skips preamble", "intro\n\n# Title #\n", "Title"},
		{"ignores level 2", "## Sub\n", ""},
		{"ignores fenced code", "```\n# not a title\n```\n# Real\n", "Real"},
		{"no heading", "just text", ""},
		{"hashtag without space", "#tag\n", ""},
		{"hash in title", "# Learning C#\n", "Learning C#"},
		{"closing sequence", "# Plan ##\n", "Plan"},
		{"byte order mark", "\xef\xbb\xbf# Bom\n", "Bom"},
		{"indented code", "    # not a title\n# Real\n", "Real"},
		{"tilde fence", "~~~\n# not a title\n```\n~~~\n# Real\n", "Real"},
		{"crlf", "# Title\r\nbody\r\n", "Title"},
		{"empty heading skipped", "#\n# Real\n", "Real"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := MarkdownTitle([]byte(tt.in)); got != tt.want {
				t.Errorf("MarkdownTitle() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestHasMarkdownExtension(t *testing.T) {
	for path, want := range map[string]bool{
		"a.md": true, "A.MD": true, "x/y.markdown": true,
		"a.json": false, "md": false, "": false,
	} {
		if got := HasMarkdownExtension(path); got != want {
			t.Errorf("HasMarkdownExtension(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestIsRawType(t *testing.T) {
	if !IsRawType("markdown") || IsRawType("dashboard") || IsRawType("") {
		t.Error("only markdown should be a raw type")
	}
	if RawContentType("markdown") != "text/markdown" || RawContentType("notebook") != "" {
		t.Error("unexpected RawContentType")
	}
}
