package cmd

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Dynatrace/dtctl/internal/exec"
	"github.com/Dynatrace/dtctl/internal/output"
)

// windowArg finds a query that names its own window.
var windowArg = regexp.MustCompile(`\b(?:from|to|timeframe)\s*:`)

// queryNamesWindow reports whether a query sets from:, to: or timeframe:, ignoring comments and strings.
func queryNamesWindow(dql string) bool { return windowArg.MatchString(dqlCode(dql)) }

// queryWindowContext describes the window a query searched; a query naming none reads the default 2h, which the note makes visible.
func queryWindowContext(result *exec.DQLQueryResponse, named bool) *output.TimeWindow {
	g := result.GetMetadata()
	if g == nil || g.AnalysisTimeframe == nil || g.AnalysisTimeframe.Start == "" {
		return nil
	}
	w := &output.TimeWindow{From: g.AnalysisTimeframe.Start, To: g.AnalysisTimeframe.End}
	start, err1 := time.Parse(time.RFC3339, w.From)
	end, err2 := time.Parse(time.RFC3339, w.To)
	if err1 != nil || err2 != nil || !end.After(start) {
		return w
	}
	w.Span = spanString(end.Sub(start))
	if !named {
		w.Note = "the query names no window, so it read the default last " + w.Span + "; widen it with fetch ..., from: now()-24h"
	}
	return w
}

// spanString is d in the largest whole unit, days from 2d on: 7d, 24h, 15m.
func spanString(d time.Duration) string {
	d = d.Round(time.Minute)
	switch {
	case d >= 48*time.Hour && d%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0 && d > 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return d.String()
}

// dqlCode is dql without comments and quoted contents, so matches see only
// code. A string keeps its two quotes, so a caller can tell a literal value.
func dqlCode(dql string) string {
	var b strings.Builder
	for i := 0; i < len(dql); {
		rest := dql[i:]
		switch {
		case strings.HasPrefix(rest, "//"):
			i += lenUntil(rest, "\n", 0)
		case strings.HasPrefix(rest, "/*"):
			i += lenUntil(rest[2:], "*/", 2) + 2
			b.WriteByte(' ')
		case strings.HasPrefix(rest, `"""`):
			// A multi-line string, the usual home of a parse pattern.
			i += lenUntil(rest[3:], `"""`, 3) + 3
			b.WriteString(`""`)
		case rest[0] == '"' || rest[0] == '`':
			b.WriteByte(rest[0])
			n := 1
			for ; n < len(rest) && rest[n] != rest[0] && rest[n] != '\n'; n++ {
				if rest[n] == '\\' && rest[0] == '"' && n+1 < len(rest) {
					n++
				}
			}
			if n < len(rest) && rest[n] == rest[0] {
				b.WriteByte(rest[0])
				n++
			}
			i += n
		default:
			b.WriteByte(rest[0])
			i++
		}
	}
	return b.String()
}

// lenUntil is the length of s up to end plus keep bytes of it, or all of s
// when end is missing.
func lenUntil(s, end string, keep int) int {
	if n := strings.Index(s, end); n >= 0 {
		return n + keep
	}
	return len(s)
}

// dqlCommands splits DQL code (see dqlCode) into its commands, those of
// subqueries included, and keeps of each only what is its own: whatever sits
// in (...) or {...} belongs to an expression. So a command's from: is in its
// text, and the one in timeframe(from:a, to:b) is not.
func dqlCommands(code string) []string {
	var (
		cmds  []string
		b     strings.Builder
		depth int
		outer []int // the depth each open subquery was entered at
	)
	flush := func() {
		cmds = append(cmds, b.String())
		b.Reset()
	}
	for i := 0; i < len(code); i++ {
		switch c := code[i]; {
		case c == '(' || c == '{':
			depth++
		case c == ')' || c == '}':
			if depth > 0 {
				depth--
			}
		case c == '[':
			flush()
			outer, depth = append(outer, depth), 0
		case c == ']':
			flush()
			if n := len(outer); n > 0 {
				outer, depth = outer[:n-1], outer[n-1]
			}
		case c == '|' && depth == 0:
			flush()
		case depth == 0:
			b.WriteByte(c)
		}
	}
	flush()
	return cmds
}
