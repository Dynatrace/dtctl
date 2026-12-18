package output

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// SanitizeTerminal escapes control characters (except tab and newline) in
// tenant-sourced text, so the terminal does not act on them.
func SanitizeTerminal(s string) string {
	return sanitize(s, false, false)
}

// SanitizeTerminalLine is SanitizeTerminal that also escapes tab and newline,
// for a value that has to stay on one line, such as a name in a prompt.
func SanitizeTerminalLine(s string) string {
	return sanitize(s, false, true)
}

// sanitizeKeepSGR is SanitizeTerminal that keeps SGR color sequences while
// color is enabled.
func sanitizeKeepSGR(s string) string {
	return sanitize(s, ColorEnabled(), false)
}

func sanitize(s string, keepSGR, singleLine bool) string {
	if !hasControl(s) && !(singleLine && strings.ContainsAny(s, "\t\n")) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if keepSGR && r == 0x1b {
			if n := sgrLen(s[i:]); n > 0 {
				b.WriteString(s[i : i+n])
				i += n
				continue
			}
		}
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case isBidiControl(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		case isControl(r), singleLine && (r == '\t' || r == '\n'):
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

func isControl(r rune) bool {
	return (r < 0x20 && r != '\t' && r != '\n') || r == 0x7f || (r >= 0x80 && r <= 0x9f)
}

// isBidiControl reports the embedding, override and isolate characters, which
// reorder the text around them and can make a name read as another.
func isBidiControl(r rune) bool {
	return (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}

func hasControl(s string) bool {
	for _, r := range s {
		if isControl(r) || isBidiControl(r) || r == utf8.RuneError {
			return true
		}
	}
	return false
}

func sgrLen(s string) int {
	if len(s) < 3 || s[0] != 0x1b || s[1] != '[' {
		return 0
	}
	for i := 2; i < len(s); i++ {
		switch c := s[i]; {
		case c >= '0' && c <= '9', c == ';':
			continue
		case c == 'm':
			return i + 1
		default:
			return 0
		}
	}
	return 0
}
