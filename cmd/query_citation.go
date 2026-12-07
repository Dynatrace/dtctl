package cmd

import (
	"fmt"
	"regexp"
	"time"

	"github.com/Dynatrace/dtctl/pkg/exec"
	"github.com/Dynatrace/dtctl/pkg/output"
)

// citeSince is the release that introduced `query --cite`.
const citeSince = "0.50.0"

// The Notebooks intent that shows a query and its result read-only. The
// neighbouring view-query intent is "add to notebook": it asks the reader for
// a destination document instead of showing anything.
const (
	citeIntentApp = "dynatrace.notebooks"
	citeIntentID  = "view-query-in-modal"
)

// citeLongURL is the length from which a link is reported as long. Mail, chat
// and office tools cut links at different lengths; 2000 is the common floor.
const citeLongURL = 2000

// citationNow is the clock a citation's as_of reads; tests replace it.
var citationNow = time.Now

// citationLinker builds the UI link for an intent payload.
type citationLinker func(appID, intentID string, payload map[string]interface{}) (string, error)

// citeHint is the line every agent-mode query result carries without --cite.
// In a trial this wording alone made agents cite; the skill text added nothing to it.
const citeHint = "# to cite this result in a report, rerun with --cite: it adds context.citation.url, a link that opens this query read-only"

// windowValue finds each from:/to:/timeframe: of a query and the first
// character of its value. dqlCode keeps the quotes of a string, so a value
// that starts with one is a literal.
var windowValue = regexp.MustCompile(`\b(from|to|timeframe)\s*:\s*(\S?)`)

// queryWindowIsFixed reports whether reading the query again later reads the
// same window: it names none, so the window a link carries applies, or it
// names both ends as literals. A relative end (now()-2h), a computed one, or
// a from: without a to: is evaluated again whenever the query runs.
func queryWindowIsFixed(dql string) bool {
	named := map[string]bool{}
	for _, m := range windowValue.FindAllStringSubmatch(dqlCode(dql), -1) {
		if m[2] != `"` {
			return false
		}
		named[m[1]] = true
	}
	return len(named) == 0 || named["timeframe"] || (named["from"] && named["to"])
}

// decorateCitation adds what a report needs to cite this result
// (docs/dev/EVIDENCE_LINKS_DESIGN.md). Most results are never cited and the
// link is several times the size of a small result, so without cite the
// envelope gets one line naming the flag and nothing else. samplingRatio is
// the --default-sampling-ratio the query ran with.
func decorateCitation(ctx *output.ResponseContext, query string, segments []exec.FilterSegmentRef, cite bool, samplingRatio float64, link citationLinker) {
	if !cite {
		ctx.Suggestions = append(ctx.Suggestions, citeHint)
		return
	}

	c := &output.Citation{
		AsOf:   citationNow().UTC().Format(time.RFC3339),
		Pinned: ctx.Window != nil && queryWindowIsFixed(query),
	}
	if len(segments) > 0 {
		c.Segments = segments
	}
	ctx.Citation = c

	payload := map[string]interface{}{"dt.query": query}
	if ctx.Window != nil {
		payload["dt.timeframe"] = map[string]string{
			"from": citationInstant(ctx.Window.From),
			"to":   citationInstant(ctx.Window.To),
		}
	}
	if len(segments) > 0 {
		payload["dt.segments"] = segments
	}
	url, err := link(citeIntentApp, citeIntentID, payload)
	if err != nil {
		ctx.Warnings = append(ctx.Warnings, fmt.Sprintf("--cite: could not build the link: %v", err))
		return
	}
	c.URL = url

	// The intent has no documented way to carry a sampling ratio, and a
	// reader's unsampled result is larger by about that factor.
	if samplingRatio > 1 {
		ctx.Warnings = append(ctx.Warnings, fmt.Sprintf(
			"--cite: the link cannot carry --default-sampling-ratio %g, so a reader who opens it gets the unsampled result, not this one; cite an unsampled run instead", samplingRatio))
	}
	if !c.Pinned {
		ctx.Suggestions = append(ctx.Suggestions,
			`# citation.pinned is false: the query's own window is relative or open-ended, so it is evaluated again when a reader opens the link; to pin it, give both ends as timestamps (from:"...", to:"...") or drop them and pass --default-timeframe-start/--default-timeframe-end`)
	}
	if len(url) >= citeLongURL {
		ctx.Suggestions = append(ctx.Suggestions, fmt.Sprintf(
			"# citation.url is %d characters and some tools cut long links; for a report, put this query in a notebook (dtctl create notebook) and link that", len(url)))
	}
}

// citationInstant renders an instant of the response's analysis timeframe at
// millisecond precision in UTC, the form the UI's timeframe takes. A value
// that does not parse is passed through unchanged.
func citationInstant(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}
