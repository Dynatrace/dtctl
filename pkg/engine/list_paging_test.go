package engine_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/pkg/engine"
)

// pagingTenant serves five dashboards the way the Document API pages them
// (a page key that holds the position, page-size and filter on every request),
// five AWS connections the way the Settings API pages them (the page key holds
// the position and the page size, and must come alone), five trashed documents
// (Document API), and five buckets as a list that does not page at all.
type pagingTenant struct {
	*httptest.Server
	mu       sync.Mutex
	requests []string
}

func newPagingTenant(t *testing.T) *pagingTenant {
	t.Helper()
	pt := &pagingTenant{}
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/document/v1/documents", func(w http.ResponseWriter, r *http.Request) {
		pt.record(r)
		q := r.URL.Query()
		start, _ := strconv.Atoi(q.Get("page-key"))
		size := 20
		if s := q.Get("page-size"); s != "" {
			size, _ = strconv.Atoi(s)
		}
		const n = 5
		end := min(start+size, n)
		docs := []map[string]any{}
		for i := start; i < end; i++ {
			docs = append(docs, map[string]any{"id": fmt.Sprintf("dash-%d", i), "name": fmt.Sprintf("Dashboard %d", i), "type": "dashboard", "version": 1})
		}
		resp := map[string]any{"documents": docs, "totalCount": n}
		if end < n {
			resp["nextPageKey"] = strconv.Itoa(end)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("/platform/classic/environment-api/v2/settings/objects", func(w http.ResponseWriter, r *http.Request) {
		pt.record(r)
		q := r.URL.Query()
		start, size := 0, 100
		if key := q.Get("nextPageKey"); key != "" {
			for _, p := range []string{"pageSize", "schemaIds", "scopes", "fields"} {
				if q.Get(p) != "" {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Constraints violated."}}`))
					return
				}
			}
			_, _ = fmt.Sscanf(key, "%d:%d", &start, &size)
		} else if s := q.Get("pageSize"); s != "" {
			size, _ = strconv.Atoi(s)
		}
		const n = 5
		end := min(start+size, n)
		items := []map[string]any{}
		for i := start; i < end; i++ {
			items = append(items, map[string]any{
				"objectId": fmt.Sprintf("conn-%d", i),
				"value":    map[string]any{"name": fmt.Sprintf("Connection %d", i), "type": "awsRoleBasedAuthentication"},
			})
		}
		resp := map[string]any{"items": items, "totalCount": n}
		if end < n {
			resp["nextPageKey"] = fmt.Sprintf("%d:%d", end, size)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("/platform/document/v1/trash/documents", func(w http.ResponseWriter, r *http.Request) {
		pt.record(r)
		q := r.URL.Query()
		start, _ := strconv.Atoi(q.Get("page-key"))
		size := 20
		if s := q.Get("page-size"); s != "" {
			size, _ = strconv.Atoi(s)
		}
		const n = 5
		end := min(start+size, n)
		docs := []map[string]any{}
		for i := start; i < end; i++ {
			docs = append(docs, map[string]any{"id": fmt.Sprintf("trash-%d", i), "name": fmt.Sprintf("Trashed %d", i), "type": "dashboard"})
		}
		resp := map[string]any{"documents": docs, "totalCount": n}
		if end < n {
			resp["nextPageKey"] = strconv.Itoa(end)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("/platform/storage/management/v1/bucket-definitions", func(w http.ResponseWriter, r *http.Request) {
		pt.record(r)
		var buckets []map[string]any
		for i := range 5 {
			buckets = append(buckets, map[string]any{"bucketName": fmt.Sprintf("bucket_%d", i), "table": "logs", "status": "active"})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"buckets": buckets})
	})
	pt.Server = httptest.NewServer(mux)
	t.Cleanup(pt.Close)
	return pt
}

func (pt *pagingTenant) record(r *http.Request) {
	pt.mu.Lock()
	defer pt.mu.Unlock()
	pt.requests = append(pt.requests, r.URL.Path+"?"+r.URL.RawQuery)
}

func (pt *pagingTenant) take() []string {
	pt.mu.Lock()
	defer pt.mu.Unlock()
	r := pt.requests
	pt.requests = nil
	return r
}

var moreHint = regexp.MustCompile(`More: dtctl (get .+?) --page-key (\S+)`)

// pagingEngines are the two execution paths a --page-key must work on: the
// serialized one, which binds the singleton tree, and the concurrent one,
// which builds a tree per request.
func pagingEngines() map[string]*engine.Engine {
	return map[string]*engine.Engine{
		"serialized": engine.New(engine.Limits{MaxQueued: 4, MaxDuration: time.Minute}),
		"concurrent": engine.New(engine.Limits{MaxQueued: 4, MaxDuration: time.Minute}, engine.WithConcurrentExecution(2)),
	}
}

func runPaging(t *testing.T, eng *engine.Engine, url, command string) *engine.Result {
	t.Helper()
	res, err := eng.Execute(context.Background(), floorRequest(url, "tok", command, "experimental"))
	require.NoError(t, err)
	return res
}

func ids(t *testing.T, stdout []byte, key string) []string {
	t.Helper()
	var items []map[string]any
	require.NoError(t, json.Unmarshal(stdout, &items), "stdout: %s", stdout)
	var out []string
	for _, it := range items {
		out = append(out, fmt.Sprint(it[key]))
	}
	return out
}

// TestListPaging_DocumentsFetchOnlyThePage: a --limit page of a list that can
// page costs one request, and the --page-key it hands out continues the list
// with no item repeated or skipped, resending the page size and the filter.
func TestListPaging_DocumentsFetchOnlyThePage(t *testing.T) {
	for name, eng := range pagingEngines() {
		t.Run(name, func(t *testing.T) {
			pt := newPagingTenant(t)

			res := runPaging(t, eng, pt.URL, "get dashboards --limit 2 -o json")
			require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
			require.Equal(t, []string{"dash-0", "dash-1"}, ids(t, res.Stdout, "id"))
			reqs := pt.take()
			require.Len(t, reqs, 1, "a page of 2 is one request")
			require.Contains(t, reqs[0], "page-size=2")

			var all []string
			all = append(all, ids(t, res.Stdout, "id")...)
			for range 5 {
				m := moreHint.FindStringSubmatch(string(res.Stderr))
				if m == nil {
					break
				}
				require.Equal(t, "get dashboards", m[1])
				res = runPaging(t, eng, pt.URL, "get dashboards --page-key "+m[2]+" -o json")
				require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
				if len(all) == 2 {
					require.Contains(t, string(res.Stderr), "Showing items 3-4 of 5", "the second page says where it is")
				}
				all = append(all, ids(t, res.Stdout, "id")...)
				for _, r := range pt.take() {
					require.Contains(t, r, "page-key=")
					require.Contains(t, r, "page-size=2", "the Document API needs the page size on every page")
					require.Contains(t, r, "filter=type", "the Document API needs the filter on every page")
				}
			}
			require.Equal(t, []string{"dash-0", "dash-1", "dash-2", "dash-3", "dash-4"}, all)
			require.NotContains(t, string(res.Stderr), "More:", "the last page names no next page")
		})
	}
}

// TestListPaging_SettingsListFetchesOnlyThePage: a list on the Settings API
// asks for the page size on its first request only and sends the page key
// alone after that, as the API requires (the mock refuses anything else).
func TestListPaging_SettingsListFetchesOnlyThePage(t *testing.T) {
	for name, eng := range pagingEngines() {
		t.Run(name, func(t *testing.T) {
			pt := newPagingTenant(t)

			res := runPaging(t, eng, pt.URL, "get aws connections --limit 2 -o json")
			require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
			reqs := pt.take()
			require.Len(t, reqs, 1, "a page of 2 is one request")
			require.Contains(t, reqs[0], "pageSize=2")
			require.Contains(t, reqs[0], "schemaIds=")

			all := ids(t, res.Stdout, "objectId")
			for range 5 {
				m := moreHint.FindStringSubmatch(string(res.Stderr))
				if m == nil {
					break
				}
				require.Equal(t, "get aws connections", m[1])
				res = runPaging(t, eng, pt.URL, "get aws connections --page-key "+m[2]+" -o json")
				require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
				all = append(all, ids(t, res.Stdout, "objectId")...)
				for _, r := range pt.take() {
					require.Contains(t, r, "nextPageKey=")
					require.NotContains(t, r, "schemaIds=", "the Settings API takes the page key alone")
				}
			}
			require.Equal(t, []string{"conn-0", "conn-1", "conn-2", "conn-3", "conn-4"}, all)
		})
	}
}

// TestListPaging_AgentContext: in agent mode the page key and the command for
// the next page are in the envelope's context, and the last page has neither.
func TestListPaging_AgentContext(t *testing.T) {
	for name, eng := range pagingEngines() {
		t.Run(name, func(t *testing.T) {
			pt := newPagingTenant(t)

			command := "get dashboards -A --limit 3"
			var all []string
			for page := 0; ; page++ {
				require.Less(t, page, 5, "paging did not end")
				res := runPaging(t, eng, pt.URL, command)
				require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
				var env struct {
					OK      bool             `json:"ok"`
					Result  []map[string]any `json:"result"`
					Context map[string]any   `json:"context"`
				}
				require.NoError(t, json.Unmarshal(res.Stdout, &env), "stdout: %s", res.Stdout)
				for _, it := range env.Result {
					all = append(all, fmt.Sprint(it["id"]))
				}
				key, _ := env.Context["next_page_key"].(string)
				if key == "" {
					require.Nil(t, env.Context["has_more"], "the last page has no has_more")
					require.Nil(t, env.Context["next"], "the last page has no next command")
					break
				}
				require.Equal(t, true, env.Context["has_more"])
				require.EqualValues(t, 5, env.Context["total"])
				next, _ := env.Context["next"].(string)
				require.Equal(t, "dtctl get dashboards --page-key "+key, next)
				command = strings.TrimPrefix(next, "dtctl ") + " -A"
			}
			require.Equal(t, []string{"dash-0", "dash-1", "dash-2", "dash-3", "dash-4"}, all)
		})
	}
}

// TestListPaging_InMemoryFallback: a list whose API cannot page takes the same
// flags and pages the same way, from the whole list it fetched.
func TestListPaging_InMemoryFallback(t *testing.T) {
	for name, eng := range pagingEngines() {
		t.Run(name, func(t *testing.T) {
			pt := newPagingTenant(t)

			res := runPaging(t, eng, pt.URL, "get buckets --limit 2 -o json")
			require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
			all := ids(t, res.Stdout, "bucketName")
			for range 5 {
				m := moreHint.FindStringSubmatch(string(res.Stderr))
				if m == nil {
					break
				}
				require.Equal(t, "get buckets", m[1])
				res = runPaging(t, eng, pt.URL, "get buckets --page-key "+m[2]+" -o json")
				require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
				all = append(all, ids(t, res.Stdout, "bucketName")...)
			}
			require.Equal(t, []string{"bucket_0", "bucket_1", "bucket_2", "bucket_3", "bucket_4"}, all)
		})
	}
}

// TestListPaging_KeyCarriesTheFilters: the next page needs no flag but the
// key; the filter it was made with is sent again.
func TestListPaging_KeyCarriesTheFilters(t *testing.T) {
	pt := newPagingTenant(t)
	eng := engine.New(engine.Limits{MaxQueued: 4, MaxDuration: time.Minute})

	res := runPaging(t, eng, pt.URL, "get dashboards --name Dash --limit 2 -o json")
	require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
	m := moreHint.FindStringSubmatch(string(res.Stderr))
	require.NotNil(t, m, "stderr: %s", res.Stderr)
	pt.take()

	res = runPaging(t, eng, pt.URL, "get dashboards --page-key "+m[2]+" -o json")
	require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
	reqs := pt.take()
	require.Len(t, reqs, 1)
	require.Contains(t, reqs[0], "name+contains+%27Dash%27", "the key's --name is sent again")

	// The same filter given again is fine; another one is refused.
	res = runPaging(t, eng, pt.URL, "get dashboards --name Dash --page-key "+m[2]+" -o json")
	require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
	res = runPaging(t, eng, pt.URL, "get dashboards --name Other --page-key "+m[2]+" -o json")
	require.NotEqual(t, 0, res.ExitCode)
	require.Contains(t, string(res.Stderr), "--name differs from the page key")
}

// TestListPaging_RefusesAKeyThatDoesNotFit: a key used with another command,
// in another environment, with a contradicting --limit, or that is not a page
// key at all fails before any request is sent.
func TestListPaging_RefusesAKeyThatDoesNotFit(t *testing.T) {
	pt := newPagingTenant(t)
	other := newPagingTenant(t)
	eng := engine.New(engine.Limits{MaxQueued: 4, MaxDuration: time.Minute})

	res := runPaging(t, eng, pt.URL, "get dashboards --limit 2 -o json")
	m := moreHint.FindStringSubmatch(string(res.Stderr))
	require.NotNil(t, m, "stderr: %s", res.Stderr)
	key := m[2]
	pt.take()

	for _, tc := range []struct {
		url, command, want string
	}{
		{pt.URL, "get buckets --page-key " + key, "belongs to 'get dashboards', not 'get buckets'"},
		{other.URL, "get dashboards --page-key " + key, "belongs to another environment"},
		{pt.URL, "get dashboards --limit 3 --page-key " + key, "--limit 3 differs from the page key's 2"},
		{pt.URL, "get dashboards --page-key not-a-key", "not a page key dtctl made"},
		{pt.URL, "get dashboards --watch --page-key " + key, "cannot be combined with --watch"},
		{pt.URL, "get workflows --page-key " + key, "does not support --page-key yet"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			res := runPaging(t, eng, tc.url, tc.command)
			require.NotEqual(t, 0, res.ExitCode)
			require.Contains(t, string(res.Stderr), tc.want)
		})
	}
	require.Empty(t, pt.take(), "a refused key sends no request")
	require.Empty(t, other.take(), "a refused key sends no request")

	// A key edited by hand is held to the command's own rules, because its
	// arguments are on the command line: here, more than `get dashboards`
	// takes.
	raw, err := base64.RawURLEncoding.DecodeString(key)
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(raw, &fields))
	fields["a"] = []string{"one", "two"}
	edited, err := json.Marshal(fields)
	require.NoError(t, err)
	res = runPaging(t, eng, pt.URL, "get dashboards --page-key "+base64.RawURLEncoding.EncodeToString(edited))
	require.NotEqual(t, 0, res.ExitCode)
	require.Contains(t, string(res.Stderr), "accepts at most 1 arg")
	require.Empty(t, pt.take(), "a refused key sends no request")

	// A key for a list paged in memory (a position, no API page key), as a
	// dtctl that paged dashboards in memory would have made, does not
	// silently start the list again.
	delete(fields, "a")
	delete(fields, "k")
	delete(fields, "s")
	delete(fields, "p")
	fields["o"] = 2
	edited, err = json.Marshal(fields)
	require.NoError(t, err)
	res = runPaging(t, eng, pt.URL, "get dashboards --page-key "+base64.RawURLEncoding.EncodeToString(edited))
	require.NotEqual(t, 0, res.ExitCode)
	require.Contains(t, string(res.Stderr), "paged this list differently")
}

// TestListPaging_NoLimitKeepsTheFullList: without --limit (and outside agent
// mode) a list is fetched and printed whole, with no hint, as before.
func TestListPaging_NoLimitKeepsTheFullList(t *testing.T) {
	pt := newPagingTenant(t)
	eng := engine.New(engine.Limits{MaxQueued: 4, MaxDuration: time.Minute})

	res := runPaging(t, eng, pt.URL, "get dashboards -o json")
	require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
	require.Len(t, ids(t, res.Stdout, "id"), 5)
	require.NotContains(t, string(res.Stderr), "page-key")
	for _, r := range pt.take() {
		require.Contains(t, r, "page-size=500", "the full list still pages by --chunk-size")
	}
}

// TestListPaging_KeyFlagsAreCheckedLikeTypedFlags: the flags a key records are
// on the command line cobra parses, so a key cannot bring back a flag the
// stability floor or the deprecated surface refuses, and Parse reports them
// with their scopes.
func TestListPaging_KeyFlagsAreCheckedLikeTypedFlags(t *testing.T) {
	for name, eng := range pagingEngines() {
		t.Run(name, func(t *testing.T) {
			pt := newPagingTenant(t)

			// A deprecated flag, with deprecated surface refused.
			res := runPaging(t, eng, pt.URL, "get trash --deleted-after 2024-01-01 --limit 2 -o json")
			require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
			m := moreHint.FindStringSubmatch(string(res.Stderr))
			require.NotNil(t, m, "stderr: %s", res.Stderr)
			pt.take()
			req := floorRequest(pt.URL, "tok", "get trash --page-key "+m[2], "experimental")
			req.NoDeprecated = true
			got, err := eng.Execute(context.Background(), req)
			require.NoError(t, err)
			require.NotEqual(t, 0, got.ExitCode, "stderr: %s", got.Stderr)
			require.Contains(t, string(got.Stderr), "deleted-after")
			require.Empty(t, pt.take(), "a refused key sends no request")

			// An experimental flag, below a stable floor that admits only
			// paging itself.
			res = runPaging(t, eng, pt.URL, "get settings --schema builtin:x --admin-access --limit 2 -o json")
			require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
			m = moreHint.FindStringSubmatch(string(res.Stderr))
			require.NotNil(t, m, "stderr: %s", res.Stderr)
			pt.take()
			req = floorRequest(pt.URL, "tok", "get settings --page-key "+m[2], "stable")
			req.StabilityExceptions = []string{"get settings --page-key", "get settings --limit"}
			got, err = eng.Execute(context.Background(), req)
			require.NoError(t, err)
			require.NotEqual(t, 0, got.ExitCode, "stderr: %s", got.Stderr)
			require.Contains(t, string(got.Stderr), "admin-access")
			require.Empty(t, pt.take(), "a refused key sends no request")
		})
	}

	// Parse sees what Execute runs.
	pt := newPagingTenant(t)
	eng := engine.New(engine.Limits{MaxQueued: 4, MaxDuration: time.Minute})
	res := runPaging(t, eng, pt.URL, "get notebooks --admin-access --limit 2 -o json")
	require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
	m := moreHint.FindStringSubmatch(string(res.Stderr))
	require.NotNil(t, m, "stderr: %s", res.Stderr)
	typed, err := engine.Parse(context.Background(), engine.ParseRequest{Command: "get notebooks --admin-access --limit 2", MinStability: "experimental"})
	require.NoError(t, err)
	viaKey, err := engine.Parse(context.Background(), engine.ParseRequest{Command: "get notebooks --page-key " + m[2], MinStability: "experimental"})
	require.NoError(t, err)
	require.Equal(t, typed.MinimumScopes, viaKey.MinimumScopes)
	require.Equal(t, typed.MaximumScopes, viaKey.MaximumScopes)
	require.Contains(t, viaKey.Flags, engine.ParsedFlag{Name: "admin-access", Value: "true"})
}

// TestListPaging_EmptyKeyIsRefused: --page-key "" is a caller that fed back
// the next_page_key of the last page, which has none; starting the list again
// would loop forever.
func TestListPaging_EmptyKeyIsRefused(t *testing.T) {
	pt := newPagingTenant(t)
	eng := engine.New(engine.Limits{MaxQueued: 4, MaxDuration: time.Minute})
	req := floorRequest(pt.URL, "tok", "", "experimental")
	req.Argv = []string{"get", "dashboards", "--page-key", "", "--limit", "2", "-o", "json"}
	res, err := eng.Execute(context.Background(), req)
	require.NoError(t, err)
	require.NotEqual(t, 0, res.ExitCode)
	require.Contains(t, string(res.Stderr), "--page-key is empty")
	require.Empty(t, pt.take(), "a refused key sends no request")
}

// TestListPaging_AgentDefaultPageIsOneRequest: in agent mode a list that can
// page fetches only its default page, without --limit.
func TestListPaging_AgentDefaultPageIsOneRequest(t *testing.T) {
	pt := newPagingTenant(t)
	eng := engine.New(engine.Limits{MaxQueued: 4, MaxDuration: time.Minute})
	res := runPaging(t, eng, pt.URL, "get dashboards -A")
	require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
	reqs := pt.take()
	require.Len(t, reqs, 1)
	require.Contains(t, reqs[0], "page-size=50")
}

// TestListPaging_NextKeepsFields: the command for the next page keeps the
// --fields of this one, so every page has the same shape.
func TestListPaging_NextKeepsFields(t *testing.T) {
	pt := newPagingTenant(t)
	eng := engine.New(engine.Limits{MaxQueued: 4, MaxDuration: time.Minute})
	res := runPaging(t, eng, pt.URL, "get dashboards -A --limit 2 --fields id")
	require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
	var env struct {
		Context map[string]any `json:"context"`
	}
	require.NoError(t, json.Unmarshal(res.Stdout, &env), "stdout: %s", res.Stdout)
	key, _ := env.Context["next_page_key"].(string)
	require.NotEmpty(t, key)
	require.Equal(t, "dtctl get dashboards --fields id --page-key "+key, env.Context["next"])
}

// TestListPaging_RelativeTimeIsPinned: a time relative to now holds still
// across pages, so the API's page key indexes the same set on every page.
func TestListPaging_RelativeTimeIsPinned(t *testing.T) {
	pt := newPagingTenant(t)
	eng := engine.New(engine.Limits{MaxQueued: 4, MaxDuration: time.Minute})
	filterOf := func(r string) string {
		_, raw, _ := strings.Cut(r, "?")
		q, err := url.ParseQuery(raw)
		require.NoError(t, err)
		return q.Get("filter")
	}

	res := runPaging(t, eng, pt.URL, "get trash --deleted-since 1h --limit 2 -o json")
	require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
	m := moreHint.FindStringSubmatch(string(res.Stderr))
	require.NotNil(t, m, "stderr: %s", res.Stderr)
	first := pt.take()
	require.Len(t, first, 1)
	require.Contains(t, filterOf(first[0]), "deletedTime")

	time.Sleep(20 * time.Millisecond) // "1h ago" has moved on
	res = runPaging(t, eng, pt.URL, "get trash --page-key "+m[2]+" -o json")
	require.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
	second := pt.take()
	require.Len(t, second, 1)
	require.Equal(t, filterOf(first[0]), filterOf(second[0]), "page 2 filters on the window page 1 did")
}
