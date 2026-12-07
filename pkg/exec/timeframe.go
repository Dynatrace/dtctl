package exec

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ResolveTimeframe turns the --default-timeframe-start/-end values into the two
// timestamps the query API takes. The API applies a default timeframe only when
// it gets both bounds as timestamps: one bound alone is ignored without a
// message, so the query reads the default last 2h, and a now()-relative or
// epoch bound fails as INVALID_TIMEFRAME. So a start alone ends now, relative
// and epoch bounds become timestamps, and an end alone is an error. Two
// timestamps pass through as typed.
func ResolveTimeframe(start, end string, now time.Time) (string, string, error) {
	start, end = strings.TrimSpace(start), strings.TrimSpace(end)
	if start == "" && end == "" {
		return "", "", nil
	}
	if start == "" {
		return "", "", fmt.Errorf("--default-timeframe-end needs --default-timeframe-start: the query API ignores an end without a start (e.g. --default-timeframe-start 'now()-4h' --default-timeframe-end 'now()-2h')")
	}
	if end != "" && !computedBound(start) && !computedBound(end) {
		return start, end, nil
	}

	nowMs := now.UnixMilli()
	from, err := ParseTimeBound(start, nowMs)
	if err != nil {
		return "", "", fmt.Errorf("invalid --default-timeframe-start: %w", err)
	}
	to := nowMs
	if end != "" {
		if to, err = ParseTimeBound(end, nowMs); err != nil {
			return "", "", fmt.Errorf("invalid --default-timeframe-end: %w", err)
		}
	}
	if to <= from {
		if end == "" {
			return "", "", fmt.Errorf("invalid timeframe: --default-timeframe-start is not in the past, and without --default-timeframe-end the window ends now")
		}
		return "", "", fmt.Errorf("invalid timeframe: the end must be after the start")
	}
	if computedBound(start) {
		start = boundTimestamp(from)
	}
	if end == "" || computedBound(end) {
		end = boundTimestamp(to)
	}
	return start, end, nil
}

// computedBound reports whether a bound is one the query API refuses as typed:
// a now()-relative expression or epoch millis.
func computedBound(s string) bool {
	if strings.HasPrefix(s, "now()") {
		return true
	}
	_, err := strconv.ParseInt(s, 10, 64)
	return err == nil
}

func boundTimestamp(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z")
}

// timeBoundUnits are the duration units a now()-relative bound takes:
// DQL's, plus Go's spellings.
var timeBoundUnits = map[string]time.Duration{
	"ns": time.Nanosecond, "us": time.Microsecond, "µs": time.Microsecond, "ms": time.Millisecond,
	"s": time.Second, "m": time.Minute, "min": time.Minute, "h": time.Hour,
	"d": 24 * time.Hour, "w": 7 * 24 * time.Hour,
}

var timeBoundDurationPart = regexp.MustCompile(`^(\d+(?:\.\d+)?)(ns|us|µs|ms|min|s|m|h|d|w)`)

// parseBoundDuration parses a duration such as 1d, 90m, 1h30m or 1.5h.
func parseBoundDuration(s string) (time.Duration, error) {
	s = strings.ReplaceAll(s, " ", "")
	if s == "" {
		return 0, fmt.Errorf("missing duration")
	}
	var d time.Duration
	for s != "" {
		m := timeBoundDurationPart.FindStringSubmatch(s)
		if m == nil {
			return 0, fmt.Errorf("unknown duration %q: use a number and a unit (ms, s, m, h, d, w), e.g. 1d or 1h30m", s)
		}
		n, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return 0, err
		}
		d += time.Duration(n * float64(timeBoundUnits[m[2]]))
		s = s[len(m[0]):]
	}
	return d, nil
}

// ParseTimeBound parses one bound of a --default-timeframe-start/-end window: a now()-relative expression
// (now(), now()-1d, now()-90m, now()-1h30m), epoch millis, or ISO-8601/RFC3339.
func ParseTimeBound(s string, nowMs int64) (int64, error) {
	s = strings.TrimSpace(s)
	if rest, ok := strings.CutPrefix(s, "now()"); ok {
		rest = strings.TrimSpace(rest)
		if rest == "" {
			return nowMs, nil
		}
		var sign int64
		switch rest[0] {
		case '-':
			sign = -1
		case '+':
			sign = 1
		default:
			return 0, fmt.Errorf("expected now()-<duration> or now()+<duration>, got %q", s)
		}
		d, err := parseBoundDuration(rest[1:])
		if err != nil {
			return 0, fmt.Errorf("invalid duration in %q: %w", s, err)
		}
		return nowMs + sign*d.Milliseconds(), nil
	}
	return parseBoundTimestamp(s)
}

// timeBoundLayouts are the absolute timestamp forms a bound takes, beyond
// epoch millis. Forms without a zone are UTC.
var timeBoundLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.999999999",
	"2006-01-02T15:04",
	"2006-01-02",
}

func parseBoundTimestamp(s string) (int64, error) {
	if ms, err := strconv.ParseInt(s, 10, 64); err == nil {
		return ms, nil
	}
	for _, layout := range timeBoundLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UnixMilli(), nil
		}
	}
	return 0, fmt.Errorf("cannot parse time %q: use ISO-8601/RFC3339, epoch millis, or now()-<dur>", s)
}
