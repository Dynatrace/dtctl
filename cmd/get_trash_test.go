package cmd

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/stability"
)

// TestGetTrashDeletedTimeFlags runs `get trash` against a mock document
// service and checks the filter each spelling of the time bounds sends.
// --deleted-since/--deleted-until share the value grammar of
// --started-since/--started-until; the deprecated --deleted-after/--deleted-before
// keep their exact pre-rename meaning until they are removed.
func TestGetTrashDeletedTimeFlags(t *testing.T) {
	tests := []struct {
		name       string
		flags      []string
		env        map[string]string
		wantFilter string
		wantFail   string
	}{
		{
			name:       "since and until",
			flags:      []string{"--deleted-since", "2024-01-01", "--deleted-until", "2024-12-31"},
			wantFilter: "deletionInfo.deletedTime>='2024-01-01T00:00:00Z' and deletionInfo.deletedTime<='2024-12-31T23:59:59.999999999Z'",
		},
		{
			// A date-only upper bound covers its whole day, the last
			// fractional second included, and an explicit fractional
			// second reaches the filter as typed.
			name:       "fractional seconds survive",
			flags:      []string{"--deleted-since", "2024-06-01T10:00:00.25Z", "--deleted-until", "2024-06-01T10:00:00.75Z"},
			wantFilter: "deletionInfo.deletedTime>='2024-06-01T10:00:00.25Z' and deletionInfo.deletedTime<='2024-06-01T10:00:00.75Z'",
		},
		{
			// The zero instant is a bound like any other, not an omitted flag.
			name:       "explicit zero instant still filters",
			flags:      []string{"--deleted-until", "0001-01-01T00:00:00Z"},
			wantFilter: "deletionInfo.deletedTime<='0001-01-01T00:00:00.000000001Z'",
		},
		{
			name:       "explicit midnight reproduces deleted-before",
			flags:      []string{"--deleted-until", "2024-12-31T00:00:00Z"},
			wantFilter: "deletionInfo.deletedTime<='2024-12-31T00:00:00Z'",
		},
		{
			name:       "since takes ISO 8601",
			flags:      []string{"--deleted-since", "2024-01-01T10:30:00Z"},
			wantFilter: "deletionInfo.deletedTime>='2024-01-01T10:30:00Z'",
		},
		{
			name:       "deprecated after and before keep working",
			flags:      []string{"--deleted-after", "2024-01-01", "--deleted-before", "2024-12-31"},
			wantFilter: "deletionInfo.deletedTime>='2024-01-01T00:00:00Z' and deletionInfo.deletedTime<='2024-12-31T00:00:00Z'",
		},
		{
			name:     "old and new name for one bound",
			flags:    []string{"--deleted-since", "2024-01-01", "--deleted-after", "2024-01-01"},
			wantFail: "none of the others can be",
		},
		{
			name:     "deprecated name refused without deprecated surface",
			flags:    []string{"--deleted-after", "2024-01-01"},
			env:      map[string]string{"DTCTL_NO_DEPRECATED": "1"},
			wantFail: "--deleted-since",
		},
		{
			name:       "new name accepted without deprecated surface",
			flags:      []string{"--deleted-since", "2024-01-01"},
			env:        map[string]string{"DTCTL_NO_DEPRECATED": "1"},
			wantFilter: "deletionInfo.deletedTime>='2024-01-01T00:00:00Z'",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var (
				mu      sync.Mutex
				filters []string
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path != "/platform/document/v1/trash/documents" {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				mu.Lock()
				filters = append(filters, r.URL.Query().Get("filter"))
				mu.Unlock()
				_, _ = w.Write([]byte(`{"documents":[],"totalCount":0}`))
			}))
			t.Cleanup(srv.Close)
			isolatedConfig(t, safetyLevelConfig(srv.URL, "readonly"))

			var stdout, stderr bytes.Buffer
			argv := append([]string{"get", "trash", "--no-agent"}, tt.flags...)
			code := Run(argv, RunOptions{Stdout: &stdout, Stderr: &stderr, Env: tt.env})
			out := stdout.String() + stderr.String()

			mu.Lock()
			defer mu.Unlock()
			if tt.wantFail != "" {
				require.NotZero(t, code, out)
				require.Contains(t, out, tt.wantFail)
				require.Empty(t, filters, "a refused invocation must not list the trash")
				return
			}
			require.Zero(t, code, out)
			require.Equal(t, []string{tt.wantFilter}, filters)
		})
	}
}

// TestGetTrashDeprecatedFlagsCarryARecord pins the deprecation record of the
// pre-rename flags: without it the manifest lists them as plain stable, and the
// removal release reads to `make stability-compat` as a withdrawal.
func TestGetTrashDeprecatedFlagsCarryARecord(t *testing.T) {
	c := newGetTrashCmd()
	for old, replacement := range map[string]string{
		"deleted-after":  "--deleted-since",
		"deleted-before": "--deleted-until",
	} {
		f := c.Flags().Lookup(old)
		require.NotNil(t, f, old)
		d, ok := stability.FlagDeprecationOf(f)
		require.True(t, ok, "--%s has no deprecation record", old)
		require.Equal(t, replacement, d.Replacement)
		require.NotEmpty(t, f.Deprecated, "--%s is not deprecated in pflag, so help still shows it", old)
		require.Equal(t, "1.0.0", d.RemoveIn, "#849 keeps the old names until 1.0")
	}
	// --deleted-until DATE is not --deleted-before DATE: the warning names the
	// value that keeps the old midnight bound.
	require.Contains(t, c.Flags().Lookup("deleted-before").Deprecated,
		"--deleted-until DATET00:00:00Z keeps the old bound")
	for _, name := range []string{"deleted-since", "deleted-until"} {
		require.Equal(t, stability.Stable, stability.OfFlag(c, name),
			"--%s replaces a stable flag, so it declares stable itself", name)
	}
}
