package cmd

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/auth"
	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/exec"
)

// fmAuditRecords is a synthetic query result: one targeting update and one
// feature delete.
const fmAuditRecords = `[
 {"timestamp":"2026-12-01T10:00:05.5Z","user.id":"00000000-0000-4000-8000-000000000001","event.id":"e2",
  "event.type":"UPDATE_RELEASE_STAGE_TARGETING","event.outcome":"SUCCESS","event.provider":"FEATURE_MANAGEMENT",
  "details.project":"checkout","details.feature":"new-checkout","details.release_stage_targeting":"production",
  "details.entity":"{\"enabled\":true,\"version\":3}"},
 {"timestamp":"2026-12-01T09:00:00Z","user.id":"00000000-0000-4000-8000-000000000001","event.id":"e1",
  "event.type":"DELETE_FEATURE","event.outcome":"SUCCESS","event.provider":"FEATURE_MANAGEMENT",
  "details.project":"checkout","details.feature":"old-checkout"}
]`

// newFMAuditServer answers query:execute with records and keeps the DQL of
// every query it was sent.
func newFMAuditServer(t *testing.T, records string) (*httptest.Server, *[]string) {
	t.Helper()
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/platform/storage/query/v1/query:execute" {
			http.NotFound(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var req struct {
			Query string `json:"query"`
		}
		_ = json.Unmarshal(b, &req)
		queries = append(queries, req.Query)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"state":"SUCCEEDED","result":{"records":` + records + `}}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &queries
}

// runFMHistoryCmd runs `history fm <args> --project checkout` in format and
// returns its stdout.
func runFMHistoryCmd(t *testing.T, srv *httptest.Server, format string, args ...string) (string, error) {
	t.Helper()
	setupPlatformCmdTest(t, srv, format)
	// The shell running the tests may be an AI agent's, and an earlier test may
	// leave --plain set; either would turn the table into raw JSON.
	origNoAgent, origPlain := gFlags.noAgent, gFlags.plainMode
	t.Cleanup(func() { gFlags.noAgent, gFlags.plainMode = origNoAgent, origPlain })
	gFlags.noAgent, gFlags.plainMode = true, false
	cfg, err := LoadConfig()
	require.NoError(t, err)
	cur, err := cfg.CurrentContextObj()
	require.NoError(t, err)
	cfg.SetContextWithOptions(cfg.CurrentContext, cur.Environment, "", &config.ContextOptions{SafetyLevel: config.SafetyLevelReadOnly})
	require.NoError(t, cfg.SaveTo(cfgFile(context.Background())))

	group := newHistoryFMCmd()
	group.SetArgs(append(args, "--project", "checkout"))
	group.SilenceUsage, group.SilenceErrors = true, true
	var runErr error
	out := capturePlatformStdout(t, func() { _, runErr = group.ExecuteC() })
	return out, runErr
}

func TestFMHistoryFeature_BuildsScopedQueryAndPrintsTable(t *testing.T) {
	srv, queries := newFMAuditServer(t, fmAuditRecords)
	out, err := runFMHistoryCmd(t, srv, "wide", "feature", "new-checkout", "-s", "production", "--since", "30d", "--limit", "10")
	require.NoError(t, err)
	require.Len(t, *queries, 1)
	require.Equal(t, `fetch dt.system.events, from:now()-30d`+
		` | filter event.kind == "AUDIT_EVENT" and event.provider == "FEATURE_MANAGEMENT"`+
		` | filter details.project == "checkout"`+
		` | filter details.feature == "new-checkout"`+
		` | filter details.release_stage == "production" or details.release_stage_targeting == "production"`+
		` | sort timestamp desc | limit 10`, (*queries)[0])

	for _, want := range []string{"TIME", "USER", "ACTION", "RESOURCE", "RESULT", "VERSION",
		"2026-12-01T10:00:05Z", "UPDATE_RELEASE_STAGE_TARGETING", "feature-targeting new-checkout -s production",
		"DELETE_FEATURE", "feature old-checkout", "SUCCESS"} {
		require.Contains(t, out, want)
	}
	// The user ID does not resolve against the test server, so it prints as it came.
	require.Contains(t, out, "00000000-0000-4000-8000-000000000001")
}

func TestFMHistoryProject_JSONIsTheRawEvents(t *testing.T) {
	srv, queries := newFMAuditServer(t, fmAuditRecords)
	out, err := runFMHistoryCmd(t, srv, "json", "project", "--since", "2026-11-01", "--until", "2026-11-30")
	require.NoError(t, err)
	require.Len(t, *queries, 1)
	q := (*queries)[0]
	require.True(t, strings.HasPrefix(q, `fetch dt.system.events, from:"2026-11-01T00:00:00Z", to:"2026-11-30T23:59:59Z" | `), q)
	require.Contains(t, q, `filter details.project == "checkout" | sort timestamp desc | limit 100`)
	require.NotContains(t, q, "details.feature")

	var events []map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &events), out)
	require.Len(t, events, 2)
	require.Equal(t, `{"enabled":true,"version":3}`, events[0]["details.entity"])
	require.Equal(t, "FEATURE_MANAGEMENT", events[0]["event.provider"])
}

func TestFMHistory_RejectsBadFlagsBeforeQuerying(t *testing.T) {
	for _, args := range [][]string{
		{"project", "--since", "yesterday"},
		{"project", "--until", "nope"},
		{"project", "--limit", "-1"},
		{"project", "-s", ""},
		{"feature", " "},
	} {
		srv, queries := newFMAuditServer(t, "[]")
		_, err := runFMHistoryCmd(t, srv, "json", args...)
		require.Error(t, err, "%v", args)
		require.Empty(t, *queries, "%v", args)
	}
}

func TestFMHistory_EmptyWindowSaysSo(t *testing.T) {
	srv, _ := newFMAuditServer(t, "[]")
	out, err := runFMHistoryCmd(t, srv, "table", "feature", "new-checkout")
	require.NoError(t, err)
	require.Contains(t, out, "No Feature Management audit events for feature new-checkout in project checkout")
}

func TestFMHistory_Scopes(t *testing.T) {
	for _, leaf := range []string{"project", "feature"} {
		got := auth.ScopesForCommand("history", fmGroupName+"/"+leaf, auth.AccessRead)
		require.Equal(t, []string{"storage:buckets:read", "storage:system:read"}, slices.Sorted(slices.Values(got)), leaf)
	}
}

// --limit is passed on as the result cap, so a limit above Grail's default
// cap is not cut back to it; --limit 0 leaves the server default.
func TestFMHistory_LimitIsTheResultCap(t *testing.T) {
	for _, tc := range []struct {
		limit string
		want  any
	}{{"5000", float64(5000)}, {"0", nil}} {
		var maxRecords any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			maxRecords = req["maxResultRecords"]
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"state":"SUCCEEDED","result":{"records":[]}}`))
		}))
		t.Cleanup(srv.Close)
		_, err := runFMHistoryCmd(t, srv, "json", "project", "--limit", tc.limit)
		require.NoError(t, err)
		require.Equal(t, tc.want, maxRecords, "--limit %s", tc.limit)
	}
}

func TestFMHistoryPartialWarning(t *testing.T) {
	withNotice := func(n exec.QueryNotification) *exec.DQLQueryResponse {
		return &exec.DQLQueryResponse{Metadata: &exec.DQLMetadata{Grail: &exec.GrailMetadata{Notifications: []exec.QueryNotification{n}}}}
	}
	require.Empty(t, fmHistoryPartialWarning(nil))
	require.Empty(t, fmHistoryPartialWarning(&exec.DQLQueryResponse{}))
	require.Contains(t, fmHistoryPartialWarning(withNotice(exec.QueryNotification{Severity: "WARNING", NotificationType: "RESULT_LIMIT_RECORDS"})), "--limit <n>")
	require.Contains(t, fmHistoryPartialWarning(withNotice(exec.QueryNotification{Severity: "WARNING", NotificationType: "SCAN_LIMIT_GBYTES"})), "stopped early")
	require.Empty(t, fmHistoryPartialWarning(withNotice(exec.QueryNotification{Severity: "INFO", NotificationType: "SAMPLING_APPLIED"})))
}
