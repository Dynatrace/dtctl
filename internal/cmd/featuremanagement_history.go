package cmd

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/exec"
	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/resources/featuremanagement"
)

// fmHistoryDefaultSince is the window `history fm` covers without --since.
const fmHistoryDefaultSince = "7d"

var historyFMCmd = newHistoryFMCmd()

func newHistoryFMCmd() *cobra.Command {
	c := newFMGroupCmd("Show the audit log of Feature Management resources")
	c.AddCommand(newHistoryFMProjectCmd())
	c.AddCommand(newHistoryFMFeatureCmd())
	return c
}

func init() {
	addDevelopmentCommand(historyCmd, historyFMCmd, featureManagementDevelopmentFeature)
}

// fmHistoryLongTail is the part of the help both history leaves share.
const fmHistoryLongTail = `Every Feature Management write is recorded as an audit event in Grail
(dt.system.events, event.kind AUDIT_EVENT, event.provider FEATURE_MANAGEMENT),
a few seconds after the write. dtctl builds a DQL query from the scope and the
window and shows the events newest first: who made the change, what kind of
change it was (the event type, such as UPDATE_RELEASE_STAGE_TARGETING), which
resource it touched, and the outcome. -o wide adds the version the write left
the object at; -o json|yaml prints the raw events, the written object included
(details.entity).

--since and --until take a duration ago (7d, 12h, 30m), a date (YYYY-MM-DD; a
date for --until means the end of that day) or an ISO 8601 time. To filter or
aggregate further, run the query with 'dtctl query': the table view prints it
on stderr, and the agent envelope lists it among its suggestions.

The project comes from --project, or from the context's default project.
Reading the events needs the storage:system:read and storage:buckets:read
scopes.`

func newHistoryFMProjectCmd() *cobra.Command {
	opts := &fmHistoryOptions{}
	c := &cobra.Command{
		Use:     "project",
		Aliases: []string{"projects"},
		Short:   "Show the audit log of a Feature Management project",
		Long: `Show the audit log of a Feature Management project: every write to the
project, its release stages, SDK keys, context attributes, features and their
targeting. --stage narrows it to one release stage: the stage, its SDK keys,
and every feature's targeting in it.

` + fmHistoryLongTail + `

Examples:
  # The project's changes in the last 7 days
  dtctl history fm project --project checkout

  # The last day's changes to the production stage
  dtctl history fm project -s production --since 24h

  # A fixed window, as raw events
  dtctl history fm project --since 2026-11-01 --until 2026-11-30 -o json
`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runFMHistory(cmd, "", opts)
		},
	}
	addFMHistoryFlags(c, opts)
	// It reads the audit events from Grail and calls no other API.
	markScopesDQL(c)
	return c
}

func newHistoryFMFeatureCmd() *cobra.Command {
	opts := &fmHistoryOptions{}
	c := &cobra.Command{
		Use:     "feature <feature-key>",
		Aliases: []string{"features"},
		Short:   "Show the audit log of a Feature Management feature",
		Long: `Show the audit log of a Feature Management feature: its own writes, its
targeting in every release stage, and overrides set on it. --stage narrows it
to the feature's targeting in one release stage.

` + fmHistoryLongTail + `

Examples:
  # Who changed this feature in the last 7 days
  dtctl history fm feature new-checkout

  # Its targeting changes in production over the last 30 days
  dtctl history fm feature new-checkout -s production --since 30d

  # Wide output (adds the version each write left)
  dtctl history fm feature new-checkout -o wide
`,
		Args: fmArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(args[0]) == "" {
				return fmt.Errorf("feature key must not be empty")
			}
			return runFMHistory(cmd, args[0], opts)
		},
	}
	addFMHistoryFlags(c, opts)
	// It reads the audit events from Grail and calls no other API.
	markScopesDQL(c)
	return c
}

type fmHistoryOptions struct {
	stage string
	since string
	until string
	limit int
}

func addFMHistoryFlags(c *cobra.Command, opts *fmHistoryOptions) {
	c.Flags().StringVarP(&opts.stage, fmStageFlag, "s", "", "only events of this release stage")
	c.Flags().StringVar(&opts.since, "since", fmHistoryDefaultSince, "show events at or after this time (a duration ago such as 7d, YYYY-MM-DD or ISO 8601)")
	c.Flags().StringVar(&opts.until, "until", "", "show events at or before this time (YYYY-MM-DD = end of day, or ISO 8601; default now)")
	c.Flags().IntVar(&opts.limit, "limit", featuremanagement.AuditDefaultLimit, "maximum number of events to show, newest first (0 = no limit)")
}

// fmHistoryTime turns a --since or --until value into a DQL timestamp
// expression: a duration ago stays relative (now()-7d), so the printed query
// can be rerun later; anything else becomes an absolute time.
func fmHistoryTime(flag, value string, endOfDay bool) (string, error) {
	if value == "" {
		return "", nil
	}
	if d, err := parseAgo(value); err == nil {
		return featuremanagement.AuditTimeAgo(d), nil
	}
	s, err := parseExecTime(value, endOfDay)
	if err != nil {
		return "", fmt.Errorf("invalid --%s: %w", flag, err)
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return "", fmt.Errorf("invalid --%s: %w", flag, err)
	}
	return featuremanagement.AuditTimeAt(t), nil
}

// buildFMHistoryQuery validates the flags and builds the query, all but its
// project. It needs no client, so a usage mistake is reported before any
// credentials are looked at.
func buildFMHistoryQuery(cmd *cobra.Command, feature string, opts *fmHistoryOptions) (featuremanagement.AuditQuery, error) {
	q := featuremanagement.AuditQuery{Feature: feature, Stage: opts.stage, Limit: opts.limit}
	if cmd.Flags().Changed(fmStageFlag) && strings.TrimSpace(opts.stage) == "" {
		return q, fmt.Errorf("--%s must not be empty", fmStageFlag)
	}
	if opts.limit < 0 {
		return q, fmt.Errorf("--limit must not be negative")
	}
	var err error
	if q.From, err = fmHistoryTime("since", opts.since, false); err != nil {
		return q, err
	}
	if q.To, err = fmHistoryTime("until", opts.until, true); err != nil {
		return q, err
	}
	return q, nil
}

func runFMHistory(cmd *cobra.Command, feature string, opts *fmHistoryOptions) error {
	ctx := cmdContext(cmd)
	q, err := buildFMHistoryQuery(cmd, feature, opts)
	if err != nil {
		return err
	}
	cfg, c, printer, err := setup(ctx)
	if err != nil {
		return err
	}
	project, err := resolveFMProject(cmd, cfg)
	if err != nil {
		return err
	}
	q.Project = project
	dql := q.DQL()
	refine := "dtctl query " + quoteCommandArg(dql)

	// Grail caps a result at its default record count unless asked for
	// more, so a --limit above that cap is passed on as the result cap too.
	var execOpts exec.DQLExecuteOptions
	if q.Limit > 0 {
		execOpts.MaxResultRecords = int64(q.Limit)
	}
	result, err := newDQLExecutorFromConfig(ctx, cfg, c).ExecuteQueryWithContext(ctx, dql, execOpts)
	if err != nil {
		return err
	}
	records := exec.ExtractQueryRecords(result)
	// -o json|yaml prints the raw events: mask SDK key secrets first.
	featuremanagement.RedactAuditRecords(records)
	truncated := q.Limit > 0 && len(records) >= q.Limit
	// A cut the query itself reports (the result cap with --limit 0, a scan
	// limit, a timeout): without it the trail would look complete.
	partial := ""
	if !truncated {
		partial = fmHistoryPartialWarning(result)
	}

	if ap := enrichAgent(printer, "history", featuremanagement.KindAuditEvent); ap != nil {
		suggestions := []string{"Run " + refine + " to filter or aggregate the events further"}
		if truncated {
			suggestions = append(suggestions, fmt.Sprintf("Showing the newest %d events; raise --limit or narrow --since/--until for older ones", q.Limit))
		}
		if partial != "" {
			suggestions = append(suggestions, partial)
		}
		if len(records) == 0 {
			suggestions = append(suggestions, "No events: widen --since; audit events appear a few seconds after a write")
		}
		ap.SetSuggestions(suggestions)
	}

	if !useFMTableView(ctx) {
		if records == nil {
			records = []map[string]interface{}{}
		}
		return printer.PrintList(records)
	}

	stderr := currentStderr(ctx)
	if len(records) == 0 {
		subject := "project " + project
		if feature != "" {
			subject = "feature " + feature + " in project " + project
		}
		fmt.Fprintf(currentStdout(ctx), "No Feature Management audit events for %s in this window\n", subject)
		if !plainMode(ctx) {
			fmt.Fprintln(stderr, "Audit events appear a few seconds after a write; widen --since to look further back.")
			fmt.Fprintln(stderr, "Query: "+refine)
		}
		return nil
	}

	users := newFMUserNames(c)
	rows := make([]featuremanagement.AuditEvent, len(records))
	for i, rec := range records {
		rows[i] = featuremanagement.AuditEventFromRecord(rec)
		rows[i].User = users.name(rows[i].User)
	}
	if err := printer.PrintList(rows); err != nil {
		return err
	}
	if !plainMode(ctx) {
		if truncated {
			output.FprintWarning(stderr, "Showing the newest %d events; raise --limit or narrow --since/--until for older ones.", q.Limit)
		}
		if partial != "" {
			output.FprintWarning(stderr, "%s.", partial)
		}
		fmt.Fprintln(stderr, "Query: "+refine)
	}
	return nil
}

// fmHistoryPartialWarning says why the audit query's result is incomplete,
// or returns "" when it is complete.
func fmHistoryPartialWarning(result *exec.DQLQueryResponse) string {
	if result == nil {
		return ""
	}
	for _, n := range result.GetNotifications() {
		switch exec.PartialCause(n) {
		case exec.PartialResultLimit:
			return "The result was cut at the query's record cap, so older events are missing; pass --limit <n> for more, or narrow --since/--until"
		case "":
			continue
		default:
			return "The audit query stopped early, so events may be missing; narrow --since/--until"
		}
	}
	return ""
}
