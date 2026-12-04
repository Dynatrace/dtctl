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

func TestParseRawEnvelope(t *testing.T) {
	// Bare markdown is the body itself, even when YAML would parse it.
	for _, body := range []string{"# Title\n\nSome **text**.\n", "no heading here\n", "key: value\n", "- a\n- b\n"} {
		if env, err := ParseRawEnvelope([]byte(body)); env != nil || err != nil {
			t.Errorf("%q: got %+v, %v; want the body itself", body, env, err)
		}
	}

	// The hand-written JSON wrapper.
	env, err := ParseRawEnvelope([]byte(`{"type":"markdown","name":"Strategy","content":"# hi\nthere"}`))
	if err != nil || env == nil || string(env.Content) != "# hi\nthere" || env.Name != "Strategy" || env.Type != "markdown" {
		t.Errorf("JSON wrapper: got %+v, %v", env, err)
	}

	// The 'get document -o yaml' export.
	export := "id: my-doc\nname: Strategy\ntype: markdown\ndescription: d\nlabels:\n  - team-a\nversion: 3\ncontent: |\n  # Strategy\n\n  Body.\n"
	env, err = ParseRawEnvelope([]byte(export))
	if err != nil || env == nil {
		t.Fatalf("YAML export: got %+v, %v", env, err)
	}
	if string(env.Content) != "# Strategy\n\nBody.\n" || env.ID != "my-doc" || env.Description != "d" || len(env.Labels) != 1 || env.Labels[0] != "team-a" {
		t.Errorf("YAML export: got %+v", env)
	}

	// content that is not text is refused rather than uploaded as JSON.
	if _, err := ParseRawEnvelope([]byte(`{"type":"markdown","content":{"a":1}}`)); err == nil {
		t.Error("object content: expected an error")
	}
}

func TestRawTypeOf(t *testing.T) {
	cases := map[string]string{
		`{"type":"markdown","content":"x"}`: "markdown",
		"type: markdown\ncontent: x\n":      "markdown",
		`{"type":"dashboard","content":{}}`: "",
		"# Title\n":                         "",
	}
	for in, want := range cases {
		if got := RawTypeOf([]byte(in)); got != want {
			t.Errorf("RawTypeOf(%q) = %q, want %q", in, got, want)
		}
	}
}
