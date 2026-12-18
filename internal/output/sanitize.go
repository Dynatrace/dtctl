package output

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// SanitizeTerminal makes text that came from the environment safe to write to
// a terminal. Names, titles, log lines and server error messages are written
// by whoever can write to the tenant, and a terminal acts on the control
// sequences inside them: an ANSI or OSC sequence can erase or rewrite the line
// a user is asked to confirm, retitle the window, or, where a terminal allows
// OSC 52, put a command into the clipboard. Every C0 control character except
// tab and newline, DEL, and every C1 control character is replaced by its
// escaped spelling (ESC becomes \x1b), so the text stays readable and nothing
// in it is executed.
func SanitizeTerminal(s string) string {
	return sanitize(s, false)
}

// sanitizeKeepSGR is SanitizeTerminal for text dtctl may have colored itself:
// an SGR sequence (ESC [ digits ; m), which only sets colors and attributes,
// is kept; every other control sequence is escaped.
func sanitizeKeepSGR(s string) string {
	return sanitize(s, true)
}

func sanitize(s string, keepSGR bool) string {
	if !hasControl(s) {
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
		case isControl(r):
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

// isControl reports whether r is a C0 control other than tab and newline,
// DEL, or a C1 control.
func isControl(r rune) bool {
	return (r < 0x20 && r != '\t' && r != '\n') || r == 0x7f || (r >= 0x80 && r <= 0x9f)
}

func hasControl(s string) bool {
	for _, r := range s {
		if isControl(r) || r == utf8.RuneError {
			return true
		}
	}
	return false
}

// sgrLen returns the length of the SGR sequence s starts with, or 0.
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
