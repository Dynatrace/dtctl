package cmd

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/pkg/exec"
	"github.com/Dynatrace/dtctl/pkg/output"
)

func fixCitationClock(t *testing.T) {
	t.Helper()
	orig := citationNow
	citationNow = func() time.Time { return time.Date(2026, 1, 1, 10, 5, 0, 0, time.UTC) }
	t.Cleanup(func() { citationNow = orig })
}

func citationWindow() *output.TimeWindow {
	return &output.TimeWindow{From: "2026-01-01T08:00:00.123456789Z", To: "2026-01-01T10:00:00.000000000Z", Span: "2h"}
}

var citationSegments = []exec.FilterSegmentRef{{
	ID:        "seg-1",
	Variables: []exec.FilterSegmentVariable{{Name: "ns", Values: []string{"shop"}}},
}}

// recordingLinker captures the payload a citation link is built from.
type recordingLinker struct {
	calls   int
	app, id string
	payload map[string]interface{}
	url     string
	err     error
}

func (l *recordingLinker) link(appID, intentID string, payload map[string]interface{}) (string, error) {
	l.calls++
	l.app, l.id, l.payload = appID, intentID, payload
	if l.url == "" && l.err == nil {
		return "https://example.invalid/ui/intent/x#y", nil
	}
	return l.url, l.err
}

// Without --cite the envelope gets one line naming the flag and nothing else:
// most results are never cited, and the link is several times the size of a
// small result.
func TestDecorateCitation_DefaultIsOnlyTheHint(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{Window: citationWindow()}
	l := &recordingLinker{}

	decorateCitation(ctx, "fetch logs | limit 1", citationSegments, false, 0, l.link)

	require.Nil(t, ctx.Citation)
	require.Zero(t, l.calls, "no link is built without --cite")
	require.Equal(t, []string{citeHint}, ctx.Suggestions)
}

func TestDecorateCitation_CiteBuildsThePinnedLink(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{Window: citationWindow()}
	l := &recordingLinker{}

	decorateCitation(ctx, "fetch logs | limit 1", citationSegments, true, 0, l.link)

	require.Equal(t, "dynatrace.notebooks", l.app)
	require.Equal(t, "view-query-in-modal", l.id)
	require.Equal(t, map[string]interface{}{
		"dt.query":     "fetch logs | limit 1",
		"dt.timeframe": map[string]string{"from": "2026-01-01T08:00:00.123Z", "to": "2026-01-01T10:00:00.000Z"},
		"dt.segments":  citationSegments,
	}, l.payload)
	require.Equal(t, "https://example.invalid/ui/intent/x#y", ctx.Citation.URL)
	require.Equal(t, "2026-01-01T10:05:00Z", ctx.Citation.AsOf)
	require.Equal(t, citationSegments, ctx.Citation.Segments)
	require.True(t, ctx.Citation.Pinned)
	require.Empty(t, ctx.Suggestions, "a pinned, short link needs no note")
}

// A window named in the query text wins over the one the link carries. It is
// pinned only when reading it again reads the same window: both ends literal.
func TestQueryWindowIsFixed(t *testing.T) {
	for dql, want := range map[string]bool{
		"fetch logs | limit 1": true,
		`fetch logs, from:"2026-01-01T08:00:00Z", to:"2026-01-01T10:00:00Z"`:        true,
		`fetch logs, timeframe:"2026-01-01T08:00:00Z/2026-01-01T10:00:00Z"`:         true,
		`fetch logs, from : "2026-01-01T08:00:00Z", to:"2026-01-01T10:00:00Z" // x`: true,
		"fetch logs, from:now()-2h":                         false,
		"fetch logs, from:-2h":                              false,
		`fetch logs, from:"2026-01-01T08:00:00Z"`:           false, // open-ended: ends now
		`fetch logs, from:"2026-01-01T08:00:00Z", to:now()`: false,
		`fetch logs, from:toTimestamp("2026-01-01T08:00:00Z"), to:"2026-01-01T10:00:00Z"`: false, // not provably a literal
		`fetch logs | filter content == "from:now()-2h"`:                                  true,  // inside a string
	} {
		require.Equal(t, want, queryWindowIsFixed(dql), dql)
	}
}

func TestDecorateCitation_RelativeWindowInTheQueryIsNotPinned(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{Window: citationWindow()}

	decorateCitation(ctx, "fetch logs, from:now()-2h | limit 1", nil, true, 0, (&recordingLinker{}).link)

	require.False(t, ctx.Citation.Pinned)
	require.NotEmpty(t, ctx.Citation.URL, "the link is still emitted")
	require.Len(t, ctx.Suggestions, 1)
	require.Contains(t, ctx.Suggestions[0], "--default-timeframe-start")
}

func TestDecorateCitation_LiteralWindowInTheQueryIsPinned(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{Window: citationWindow()}

	decorateCitation(ctx, `fetch logs, from:"2026-01-01T08:00:00Z", to:"2026-01-01T10:00:00Z" | limit 1`, nil, true, 0, (&recordingLinker{}).link)

	require.True(t, ctx.Citation.Pinned)
	require.Empty(t, ctx.Suggestions)
}

// The link has no way to carry a sampling ratio: a reader would see about
// that many times the cited number.
func TestDecorateCitation_SampledQueryWarns(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{Window: citationWindow()}

	decorateCitation(ctx, "fetch logs | summarize count()", nil, true, 100, (&recordingLinker{}).link)

	require.NotEmpty(t, ctx.Citation.URL)
	require.Len(t, ctx.Warnings, 1)
	require.Contains(t, ctx.Warnings[0], "--default-sampling-ratio 100")
}

func TestDecorateCitation_NoWindowIsNotPinnedAndSendsNoTimeframe(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{}
	l := &recordingLinker{}

	decorateCitation(ctx, "data record(a=1)", nil, true, 0, l.link)

	require.False(t, ctx.Citation.Pinned)
	require.NotContains(t, l.payload, "dt.timeframe")
}

func TestDecorateCitation_LongLinkIsEmittedWholeWithANote(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{Window: citationWindow()}
	long := "https://example.invalid/ui/intent/x#" + strings.Repeat("a", citeLongURL)

	decorateCitation(ctx, "fetch logs | limit 1", nil, true, 0, (&recordingLinker{url: long}).link)

	require.Equal(t, long, ctx.Citation.URL)
	require.Len(t, ctx.Suggestions, 1)
	require.Contains(t, ctx.Suggestions[0], "notebook")
}

func TestDecorateCitation_LinkFailureIsAWarningNotAFailure(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{Window: citationWindow()}

	decorateCitation(ctx, "fetch logs | limit 1", nil, true, 0, (&recordingLinker{err: errors.New("boom")}).link)

	require.Empty(t, ctx.Citation.URL)
	require.Equal(t, "2026-01-01T10:05:00Z", ctx.Citation.AsOf, "the rest of the citation survives")
	require.Len(t, ctx.Warnings, 1)
	require.Contains(t, ctx.Warnings[0], "boom")
}

func TestCitationInstant(t *testing.T) {
	require.Equal(t, "2026-01-01T08:00:00.123Z", citationInstant("2026-01-01T08:00:00.123456789Z"))
	require.Equal(t, "2026-01-01T07:00:00.000Z", citationInstant("2026-01-01T08:00:00+01:00"))
	require.Equal(t, "not a time", citationInstant("not a time"))
}
