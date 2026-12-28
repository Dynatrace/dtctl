package output

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// SanitizeTerminal escapes control characters (except tab and newline) in
// tenant-sourced text, so the terminal does not act on them.
func SanitizeTerminal(s string) string {
	return sanitize(s, modeText)
}

// SanitizeTerminalLine is SanitizeTerminal that also escapes tab and newline,
// for a value that has to stay on one line, such as a name in a prompt.
func SanitizeTerminalLine(s string) string {
	return sanitize(s, modeLine)
}

// SanitizeTerminalJSON is SanitizeTerminal for JSON text produced by
// encoding/json. The encoder already escapes C0 controls but writes DEL, C1
// and bidi controls raw; this writes them as \uXXXX escapes instead, so the
// text stays valid JSON with the same meaning, whether it goes to a terminal
// or is redirected and parsed. Invalid UTF-8 becomes \ufffd.
func SanitizeTerminalJSON(s string) string {
	return sanitize(s, modeJSON)
}

// sanitizeKeepSGR is SanitizeTerminal that keeps SGR color sequences while
// color is enabled. Use it only on text whose escape sequences come from dtctl
// itself: tenant values must be escaped first (see sanitizeArgs).
func sanitizeKeepSGR(s string) string {
	if ColorEnabled() {
		return sanitize(s, modeKeepSGR)
	}
	return sanitize(s, modeText)
}

// Styled is text dtctl built itself, carrying dtctl's own color sequences,
// such as a status word colored with Colorize. The message and describe
// helpers escape every other argument before formatting; a Styled argument is
// passed through as is. Never convert tenant text to Styled unless it has
// already been escaped with SanitizeTerminal.
type Styled string

// sanitizeArgs escapes control characters in the arguments of a message or
// describe helper, before dtctl adds its own colors, so a tenant value cannot
// carry a color or attribute sequence (ESC[8m conceals the text after it)
// into the output, whether color is enabled or not.
func sanitizeArgs(args []interface{}) []interface{} {
	out := make([]interface{}, len(args))
	for i, a := range args {
		if st, ok := a.(Styled); ok {
			out[i] = string(st)
			continue
		}
		out[i] = sanitizedArg{a}
	}
	return out
}

// sanitizedArg formats its value with the verb, flags, width and precision of
// the directive it is printed with, then escapes the result.
type sanitizedArg struct{ v interface{} }

func (a sanitizedArg) Format(f fmt.State, verb rune) {
	var directive strings.Builder
	directive.WriteByte('%')
	for _, flag := range "-+# 0" {
		if f.Flag(int(flag)) {
			directive.WriteRune(flag)
		}
	}
	if w, ok := f.Width(); ok {
		directive.WriteString(strconv.Itoa(w))
	}
	if p, ok := f.Precision(); ok {
		directive.WriteByte('.')
		directive.WriteString(strconv.Itoa(p))
	}
	directive.WriteRune(verb)
	_, _ = fmt.Fprint(f, SanitizeTerminal(fmt.Sprintf(directive.String(), a.v)))
}

type sanitizeMode int

const (
	modeText sanitizeMode = iota
	modeLine
	modeKeepSGR
	modeJSON
)

func sanitize(s string, mode sanitizeMode) string {
	singleLine := mode == modeLine
	if !hasControl(s) && !(singleLine && strings.ContainsAny(s, "\t\n")) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if mode == modeKeepSGR && r == 0x1b {
			if n := sgrLen(s[i:]); n > 0 {
				b.WriteString(s[i : i+n])
				i += n
				continue
			}
		}
		switch {
		case r == utf8.RuneError && size == 1:
			if mode == modeJSON {
				b.WriteString(`\ufffd`)
			} else {
				fmt.Fprintf(&b, `\x%02x`, s[i])
			}
		case isBidiControl(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		case isControl(r), singleLine && (r == '\t' || r == '\n'):
			if mode == modeJSON {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				fmt.Fprintf(&b, `\x%02x`, r)
			}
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
