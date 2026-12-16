package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/exec"
	"github.com/Dynatrace/dtctl/internal/output"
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

	decorateCitation(ctx, "fetch logs | limit 1", citationSegments, false, citedRun{}, l.link)

	require.Nil(t, ctx.Citation)
	require.Zero(t, l.calls, "no link is built without --cite")
	require.Equal(t, []string{citeHint}, ctx.Suggestions)
}

func TestDecorateCitation_CiteBuildsThePinnedLink(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{Window: citationWindow()}
	l := &recordingLinker{}

	decorateCitation(ctx, "fetch logs | limit 1", citationSegments, true, citedRun{}, l.link)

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
	for _, tc := range []struct {
		dql  string
		want bool
	}{
		{"fetch logs | limit 1", true},
		{`fetch logs, from:"2026-01-01T08:00:00Z", to:"2026-01-01T10:00:00Z"`, true},
		{`fetch logs, timeframe:"2026-01-01T08:00:00Z/2026-01-01T10:00:00Z"`, true},
		{`fetch logs, from : "2026-01-01T08:00:00Z", to:"2026-01-01T10:00:00Z" // x`, true},
		// a window argument inside a string is not one
		{`fetch logs | filter content == "from:now()-2h"`, true},
		{"fetch logs, from:now()-2h", false},
		{"fetch logs, from:-2h", false},
		// open-ended: it ends now
		{`fetch logs, from:"2026-01-01T08:00:00Z"`, false},
		{`fetch logs, from:"2026-01-01T08:00:00Z", to:now()`, false},
		// not provably a literal
		{`fetch logs, from:toTimestamp("2026-01-01T08:00:00Z"), to:"2026-01-01T10:00:00Z"`, false},
		// each command on its own: a from: here and a to: there leave both open
		{`fetch logs, from:"2026-01-01T08:00:00Z" | append [fetch events, to:"2026-01-01T10:00:00Z"]`, false},
		{`timeseries a=avg(x), timeframe:"2026-01-01T08:00:00Z/2026-01-01T10:00:00Z" | append [timeseries b=avg(y), from:"2026-01-01T08:00:00Z"]`, false},
		{`fetch logs, from:"2026-01-01T08:00:00Z", to:"2026-01-01T10:00:00Z" | append [fetch events]`, true},
		{`fetch logs | filter id in [fetch events, from:-2h | fields id]`, false},
		// the arguments of timeframe() are not a command's window
		{"fetch spans | makeTimeseries count(), spread:timeframe(from:start_time, to:end_time)", true},
		// a clock read outside a window still moves the result
		{"fetch logs | filter timestamp > now()-15m | summarize count()", false},
		// commented out, or text in a multi-line string
		{"fetch logs /* , from:now()-7d */ | summarize count()", true},
		{"fetch logs /* a\n, from:-7d */ | limit 1", true},
		{"fetch logs | parse content, \"\"\"LD 'from:'\nLD 'to:' now()\"\"\" | limit 1", true},
	} {
		require.Equal(t, tc.want, queryWindowIsFixed(tc.dql), tc.dql)
	}
}

func TestDecorateCitation_RelativeWindowInTheQueryIsNotPinned(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{Window: citationWindow()}

	decorateCitation(ctx, "fetch logs, from:now()-2h | limit 1", nil, true, citedRun{}, (&recordingLinker{}).link)

	require.False(t, ctx.Citation.Pinned)
	require.NotEmpty(t, ctx.Citation.URL, "the link is still emitted")
	require.Len(t, ctx.Suggestions, 1)
	require.Contains(t, ctx.Suggestions[0], "--default-timeframe-start")
}

func TestDecorateCitation_LiteralWindowInTheQueryIsPinned(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{Window: citationWindow()}

	decorateCitation(ctx, `fetch logs, from:"2026-01-01T08:00:00Z", to:"2026-01-01T10:00:00Z" | limit 1`, nil, true, citedRun{}, (&recordingLinker{}).link)

	require.True(t, ctx.Citation.Pinned)
	require.Empty(t, ctx.Suggestions)
}

// The link has no way to carry a sampling ratio: a reader would see about
// that many times the cited number.
func TestDecorateCitation_SampledQueryWarns(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{Window: citationWindow()}

	decorateCitation(ctx, "fetch logs | summarize count()", nil, true, citedRun{samplingRatio: 100}, (&recordingLinker{}).link)

	require.NotEmpty(t, ctx.Citation.URL)
	require.Len(t, ctx.Warnings, 1)
	require.Contains(t, ctx.Warnings[0], "sampling ratio 100")
}

// Nor can it carry the timezone or the locale the query ran with.
func TestDecorateCitation_TimezoneAndLocaleWarn(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{Window: citationWindow()}

	decorateCitation(ctx, "fetch logs | summarize count(), by:{h = getHour(timestamp)}", nil, true,
		citedRun{timezone: "Europe/Vienna", locale: "de_AT"}, (&recordingLinker{}).link)

	require.True(t, ctx.Citation.Pinned, "the window is still the cited one")
	require.Len(t, ctx.Warnings, 1)
	require.Contains(t, ctx.Warnings[0], "--timezone Europe/Vienna or --locale de_AT")
}

func TestDecorateCitation_NoWindowIsNotPinnedAndSendsNoTimeframe(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{}
	l := &recordingLinker{}

	decorateCitation(ctx, "data record(a=1)", nil, true, citedRun{}, l.link)

	require.False(t, ctx.Citation.Pinned)
	require.NotContains(t, l.payload, "dt.timeframe")
	require.Len(t, ctx.Suggestions, 1)
	require.Contains(t, ctx.Suggestions[0], "no analysis timeframe")
	require.NotContains(t, ctx.Suggestions[0], "--default-timeframe-start", "the query's own text is not the reason")
}

func TestDecorateCitation_LongLinkIsEmittedWholeWithANote(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{Window: citationWindow()}
	long := "https://example.invalid/ui/intent/x#" + strings.Repeat("a", citeLongURL)

	decorateCitation(ctx, "fetch logs | limit 1", nil, true, citedRun{}, (&recordingLinker{url: long}).link)

	require.Equal(t, long, ctx.Citation.URL)
	require.Len(t, ctx.Suggestions, 1)
	require.Contains(t, ctx.Suggestions[0], "notebook")
}

func TestDecorateCitation_LinkFailureIsAWarningNotAFailure(t *testing.T) {
	fixCitationClock(t)
	ctx := &output.ResponseContext{Window: citationWindow()}

	decorateCitation(ctx, "fetch logs | limit 1", nil, true, citedRun{}, (&recordingLinker{err: errors.New("boom")}).link)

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

// runCitedQuery runs `query` in agent mode at the given stability floor against
// a server whose response says whether the result was sampled.
func runCitedQuery(t *testing.T, floor config.StabilityLevel, sampled bool, argv ...string) *output.ResponseContext {
	t.Helper()
	clearAgentEnvVars(t)
	body := fmt.Sprintf(`{"state":"SUCCEEDED","result":{"records":[{"n":"1"}],"metadata":{"grail":{"sampled":%t,
		"analysisTimeframe":{"start":"2026-01-01T08:00:00Z","end":"2026-01-01T10:00:00Z"}}}}}`, sampled)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	var stdout, stderr bytes.Buffer
	code := Run(append([]string{"query", "fetch logs | summarize n = count()", "--agent"}, argv...), RunOptions{
		Concurrent: true,
		Session:    &Session{EnvironmentURL: srv.URL, Token: "t", MinStability: floor},
		Stdin:      strings.NewReader(""),
		Stdout:     &stdout,
		Stderr:     &stderr,
	})
	require.Zero(t, code, "stdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	var resp output.Response
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &resp))
	require.NotNil(t, resp.Context)
	return resp.Context
}

// A stable floor refuses --cite, so a result there must not tell the caller
// to rerun with it.
func TestQuery_CiteHintOnlyWhereTheFlagIsAccepted(t *testing.T) {
	require.Contains(t, runCitedQuery(t, "experimental", false).Suggestions, citeHint)
	require.NotContains(t, runCitedQuery(t, "stable", false).Suggestions, citeHint)
}

// The ratio asked for samples only some queries, so the warning follows what
// the response says.
func TestQuery_CiteSamplingWarningFollowsTheResponse(t *testing.T) {
	sampled := runCitedQuery(t, "experimental", true, "--cite", "--default-sampling-ratio", "100")
	require.NotEmpty(t, sampled.Citation.URL)
	require.Len(t, sampled.Warnings, 1)
	require.Contains(t, sampled.Warnings[0], "sampling ratio 100")

	exact := runCitedQuery(t, "experimental", false, "--cite", "--default-sampling-ratio", "100")
	require.NotEmpty(t, exact.Citation.URL)
	require.Empty(t, exact.Warnings)
}
