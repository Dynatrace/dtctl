package output

import (
	"bytes"
	"strings"
	"testing"
)

// Tenant-sourced text must not drive the terminal (threat model T5).
func TestSanitizeTerminal(t *testing.T) {
	cases := map[string]string{
		"plain":                          "plain",
		"tab\tand\nnewline":              "tab\tand\nnewline",
		"erase\x1b[2K\rline":             `erase\x1b[2K\x0dline`,
		"clip\x1b]52;c;cm0gLXJmIH4=\x07": `clip\x1b]52;c;cm0gLXJmIH4=\x07`,
		"c1\u009b31m":                    `c1\x9b31m`,
		"del\x7f":                        `del\x7f`,
		"ünïcödé ✓":                      "ünïcödé ✓",
	}
	for in, want := range cases {
		if got := SanitizeTerminal(in); got != want {
			t.Errorf("SanitizeTerminal(%q) = %q, want %q", in, got, want)
		}
	}
}

// Text dtctl colored itself keeps its SGR colors; anything else is escaped.
func TestSanitizeKeepSGR(t *testing.T) {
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
