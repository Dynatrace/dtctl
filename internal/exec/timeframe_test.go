package exec

import (
	"strings"
	"testing"
	"time"
)

func TestResolveTimeframe(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name, start, end   string
		wantStart, wantEnd string
		wantErr            string
	}{
		{name: "neither: the API default"},
		{name: "two timestamps pass through as typed", start: "2026-03-01T10:00:00+01:00", end: "2026-03-01", wantStart: "2026-03-01T10:00:00+01:00", wantEnd: "2026-03-01"},
		{name: "start alone ends now", start: "2026-03-01T11:30:00Z", wantStart: "2026-03-01T11:30:00Z", wantEnd: "2026-03-01T12:00:00.000Z"},
		{name: "relative start alone", start: "now()-30m", wantStart: "2026-03-01T11:30:00.000Z", wantEnd: "2026-03-01T12:00:00.000Z"},
		{name: "relative start and end", start: "now()-1d", end: "now()-23h", wantStart: "2026-02-28T12:00:00.000Z", wantEnd: "2026-02-28T13:00:00.000Z"},
		{name: "relative start, timestamp end", start: "now()-2h", end: "2026-03-01T11:00:00Z", wantStart: "2026-03-01T10:00:00.000Z", wantEnd: "2026-03-01T11:00:00Z"},
		{name: "epoch millis", start: "1772362800000", end: "1772366400000", wantStart: "2026-03-01T11:00:00.000Z", wantEnd: "2026-03-01T12:00:00.000Z"},
		{name: "end alone", end: "2026-03-01T11:00:00Z", wantErr: "--default-timeframe-end needs --default-timeframe-start"},
		{name: "start alone, in the future", start: "now()+1h", wantErr: "not in the past"},
		{name: "end before start", start: "now()-1h", end: "now()-2h", wantErr: "end must be after the start"},
		{name: "start without parentheses", start: "now-30m", wantErr: "invalid --default-timeframe-start"},
		{name: "bare duration", start: "-30m", wantErr: "invalid --default-timeframe-start"},
		{name: "unparseable end next to a relative start", start: "now()-1h", end: "soon", wantErr: "invalid --default-timeframe-end"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start, end, err := ResolveTimeframe(tc.start, tc.end, now)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || start != tc.wantStart || end != tc.wantEnd {
				t.Fatalf("got (%q, %q, %v), want (%q, %q)", start, end, err, tc.wantStart, tc.wantEnd)
			}
		})
	}
}

// One bound alone must reach the API as a complete window: the API ignores a
// lone bound without a message and the query then reads the default last 2h.
func TestBuildExecuteRequestCompletesALoneStart(t *testing.T) {
	req := buildExecuteRequest("fetch logs", DQLExecuteOptions{DefaultTimeframeStart: "now()-30m"})
	start, err1 := time.Parse(time.RFC3339, req.DefaultTimeframeStart)
	end, err2 := time.Parse(time.RFC3339, req.DefaultTimeframeEnd)
	if err1 != nil || err2 != nil {
		t.Fatalf("want two timestamps, got start=%q end=%q", req.DefaultTimeframeStart, req.DefaultTimeframeEnd)
	}
	if got := end.Sub(start); got != 30*time.Minute {
		t.Fatalf("window = %s, want 30m", got)
	}
}

func TestParseBoundTimestamp(t *testing.T) {
	cases := []struct {
		input   string
		wantMs  int64
		wantErr bool
	}{
		{"1700000000000", 1700000000000, false},
		{"2023-11-14T22:13:20Z", 1700000000000, false},
		{"not-a-time", 0, true},
		{"", 0, true},
	}

	for _, tc := range cases {
		got, err := parseBoundTimestamp(tc.input)
		if (err != nil) != tc.wantErr {
			t.Errorf("parseBoundTimestamp(%q) error = %v, wantErr %v", tc.input, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && got != tc.wantMs {
			t.Errorf("parseBoundTimestamp(%q) = %d, want %d", tc.input, got, tc.wantMs)
		}
	}
}

func TestParseTimeBound_NowRelative(t *testing.T) {
	const now = int64(1_700_000_000_000)
	const h = int64(3600_000)
	cases := []struct {
		input   string
		want    int64
		wantErr bool
	}{
		{"now()", now, false},
		{"now()-1h", now - h, false},
		{"now()-30min", now - h/2, false},
		{"now()+15m", now + h/4, false},
		// what dtctl query takes: days, weeks, compound and fractional durations
		{"now()-1d", now - 24*h, false},
		{"now()-1w", now - 7*24*h, false},
		{"now()-1h30m", now - 3*h/2, false},
		{"now()-1.5h", now - 3*h/2, false},
		{"now() - 2h", now - 2*h, false},
		{"1700000000000", now, false},
		{"2023-11-14T22:13:20Z", now, false},
		{"2023-11-14T22:13:20.000+00:00", now, false},
		{"2023-11-14T22:13:20", now, false}, // no zone: UTC
		{"now()-", 0, true},
		{"now()*5m", 0, true},
		{"now()-1y", 0, true},
		{"now()-1h-", 0, true},
	}
	for _, tc := range cases {
		got, err := ParseTimeBound(tc.input, now)
		if (err != nil) != tc.wantErr {
			t.Errorf("ParseTimeBound(%q) error = %v, wantErr %v", tc.input, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && got != tc.want {
			t.Errorf("ParseTimeBound(%q) = %d, want %d", tc.input, got, tc.want)
		}
	}
}
