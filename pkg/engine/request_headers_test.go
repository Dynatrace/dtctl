package engine_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/cmd"
	"github.com/Dynatrace/dtctl/pkg/engine"
)

// seenHeaders records the request headers a stand-in query API saw, per DQL.
type seenHeaders struct {
	mu       sync.Mutex
	requests int
	byQuery  map[string][]http.Header
}

func (s *seenHeaders) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

func newQueryEnv(t *testing.T) (*httptest.Server, *seenHeaders) {
	t.Helper()
	seen := &seenHeaders{byQuery: map[string][]http.Header{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.mu.Lock()
		seen.requests++
		seen.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/platform/storage/query/v1/query:execute" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":404,"message":"not found"}}`))
			return
		}
		var body struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		seen.mu.Lock()
		seen.byQuery[body.Query] = append(seen.byQuery[body.Query], r.Header.Clone())
		seen.mu.Unlock()
		_, _ = w.Write([]byte(`{"state":"SUCCEEDED","result":{"records":[{"marker":"headers-ok"}]}}`))
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

// TestRequestHeaders_ReachTheQueryAPI: session headers are sent alongside
// dtctl's own, which are unchanged.
func TestRequestHeaders_ReachTheQueryAPI(t *testing.T) {
	srv, seen := newQueryEnv(t)

	res, err := engine.Execute(context.Background(), engine.Request{
		Command:        `query "fetch logs" --plain -o json`,
		EnvironmentURL: srv.URL,
		Token:          "t",
		Headers: http.Header{
			"Dt-Request-Origin": {"origin-1"},
			// Not canonical: it is sent all the same.
			"dt-caller-hint": {"hint-1"},
		},
	})
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, "stderr: %s", res.Stderr)
	require.Contains(t, string(res.Stdout), "headers-ok")

	seen.mu.Lock()
	defer seen.mu.Unlock()
	require.Len(t, seen.byQuery["fetch logs"], 1)
	got := seen.byQuery["fetch logs"][0]
	require.Equal(t, "origin-1", got.Get("Dt-Request-Origin"))
	require.Equal(t, "hint-1", got.Get("Dt-Caller-Hint"))
	require.Equal(t, "Bearer t", got.Get("Authorization"))
	require.True(t, strings.HasPrefix(got.Get("User-Agent"), "dtctl/"), "User-Agent: %s", got.Get("User-Agent"))
	require.Contains(t, got.Get("Dt-Client-Context"), `"app":"dtctl"`)
}

// TestRequestHeaders_StayWithTheirRequest: concurrent requests each send only
// their own headers.
func TestRequestHeaders_StayWithTheirRequest(t *testing.T) {
	srv, seen := newQueryEnv(t)
	eng := engine.New(engine.DefaultLimits(), engine.WithConcurrentExecution(3))

	origins := map[string]string{
		"fetch logs":   "origin-a",
		"fetch spans":  "origin-b",
		"fetch events": "",
	}
	var wg sync.WaitGroup
	for query, origin := range origins {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := engine.Request{
				Argv:           []string{"query", query, "--plain", "-o", "json"},
				EnvironmentURL: srv.URL,
				Token:          "t",
			}
			if origin != "" {
				req.Headers = http.Header{"Dt-Request-Origin": {origin}}
			}
			res, err := eng.Execute(context.Background(), req)
			require.NoError(t, err)
			require.Zero(t, res.ExitCode, "%s: %s", query, res.Stderr)
		}()
	}
	wg.Wait()

	seen.mu.Lock()
	defer seen.mu.Unlock()
	for query, origin := range origins {
		require.Len(t, seen.byQuery[query], 1, query)
		require.Equal(t, origin, seen.byQuery[query][0].Get("Dt-Request-Origin"), query)
	}
}

// TestRequestHeaders_Refused: reserved or invalid headers fail the request
// before anything is sent.
func TestRequestHeaders_Refused(t *testing.T) {
	srv, seen := newQueryEnv(t)

	for name, headers := range map[string]http.Header{
		"user agent":            {"User-Agent": {"other"}},
		"content type":          {"content-type": {"text/plain"}},
		"client context":        {"Dt-Client-Context": {"{}"}},
		"client context folded": {"dt_client_context": {"{}"}},
		"trace context":         {"Traceparent": {"00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"}},
		"authorization":         {"Authorization": {"Bearer other"}},
		"proxy authorization":   {"proxy-authorization": {"Basic eA=="}},
		"host":                  {"Host": {"other.example.invalid"}},
		"content length":        {"Content-Length": {"0"}},
		"transfer encoding":     {"transfer-encoding": {"chunked"}},
		"trailer":               {"Trailer": {"Dt-Checksum"}},
		"connection":            {"Connection": {"Dt-Request-Origin"}},
		"keep alive":            {"Keep-Alive": {"timeout=5"}},
		"proxy connection":      {"Proxy-Connection": {"keep-alive"}},
		"te":                    {"TE": {"trailers"}},
		"upgrade":               {"Upgrade": {"h2c"}},
		"expect":                {"Expect": {"100-continue"}},
		"cookie":                {"Cookie": {"session=abc"}},
		"referer":               {"Referer": {"https://example.invalid/"}},
		"same name twice":       {"Dt-Origin": {"a"}, "dt-origin": {"b"}},
		"same name folded":      {"Dt-Origin": {"a"}, "dt_origin": {"b"}},
		"invalid name":          {"Dt Origin": {"x"}},
		"invalid value":         {"Dt-Origin": {"a\r\nX-Injected: b"}},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := engine.Execute(context.Background(), engine.Request{
				Command:        `query "fetch logs"`,
				EnvironmentURL: srv.URL,
				Token:          "t",
				Headers:        headers,
			})
			require.Error(t, err)
			require.Nil(t, res, "a refused header must stop the request before it runs")
		})
	}
	require.Zero(t, seen.count(), "no refused request may reach the environment")
}

// TestRequestHeaders_HostPolicy: the policy sees normalized names, and a
// refusal is a *cmd.HeaderRefusedError returned before the run.
func TestRequestHeaders_HostPolicy(t *testing.T) {
	srv, seen := newQueryEnv(t)
	var (
		mu         sync.Mutex
		policySeen []string
	)
	eng := engine.New(engine.DefaultLimits(), engine.WithHeaderPolicy(func(name string) string {
		mu.Lock()
		policySeen = append(policySeen, name)
		mu.Unlock()
		if name == "X-Forwarded-For" {
			return "the proxy in front of the environment sets it"
		}
		return ""
	}))

	res, err := eng.Execute(context.Background(), engine.Request{
		Command:        `query "fetch logs"`,
		EnvironmentURL: srv.URL,
		Token:          "t",
		Headers:        http.Header{"x_forwarded_for": {"203.0.113.7"}},
	})
	require.Nil(t, res)
	var refused *cmd.HeaderRefusedError
	require.ErrorAs(t, err, &refused)
	require.True(t, refused.Session)
	require.Equal(t, "the proxy in front of the environment sets it", refused.Reason)
	require.Zero(t, seen.count())

	res, err = eng.Execute(context.Background(), engine.Request{
		Command:        `query "fetch logs" --plain -o json`,
		EnvironmentURL: srv.URL,
		Token:          "t",
		Headers:        http.Header{"Dt-Request-Origin": {"origin-1"}},
	})
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, "stderr: %s", res.Stderr)

	// The policy is asked once per name.
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"X-Forwarded-For", "Dt-Request-Origin"}, policySeen)
}

// TestRequestHeaders_PolicyAskedOnce: a policy that would refuse on a second
// call still allows the request, because it is called only once.
func TestRequestHeaders_PolicyAskedOnce(t *testing.T) {
	srv, _ := newQueryEnv(t)
	var asked atomic.Int32
	eng := engine.New(engine.DefaultLimits(), engine.WithHeaderPolicy(func(name string) string {
		if asked.Add(1) > 1 {
			return "asked again"
		}
		return ""
	}))

	res, err := eng.Execute(context.Background(), engine.Request{
		Command:        `query "fetch logs" --plain -o json`,
		EnvironmentURL: srv.URL,
		Token:          "t",
		Headers:        http.Header{"Dt-Request-Origin": {"origin-1"}},
	})
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, "stderr: %s", res.Stderr)
	require.Equal(t, int32(1), asked.Load())
}

// TestRequestHeaders_NotInDebugOutput: --debug shows neither the name nor the
// value of a session header, which still reaches the environment.
func TestRequestHeaders_NotInDebugOutput(t *testing.T) {
	srv, seen := newQueryEnv(t)

	res, err := engine.Execute(context.Background(), engine.Request{
		Command:        `query "fetch logs" --plain -o json --debug`,
		EnvironmentURL: srv.URL,
		Token:          "t",
		Headers:        http.Header{"X-Host-Credential": {"host-secret-value"}},
	})
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, "stderr: %s", res.Stderr)

	stderr := string(res.Stderr)
	require.Contains(t, stderr, "===> REQUEST <===", "expected debug output")
	require.Contains(t, stderr, "User-Agent:", "expected request headers in debug output")
	require.NotContains(t, stderr, "host-secret-value")
	require.NotContains(t, stderr, "X-Host-Credential")

	seen.mu.Lock()
	defer seen.mu.Unlock()
	require.Len(t, seen.byQuery["fetch logs"], 1)
	require.Equal(t, "host-secret-value", seen.byQuery["fetch logs"][0].Get("X-Host-Credential"))
}

// TestRequestHeaders_StayOnTheEnvironmentOrigin: a same-origin redirect keeps
// session headers; a redirect to another origin drops them.
func TestRequestHeaders_StayOnTheEnvironmentOrigin(t *testing.T) {
	const queryPath = "/platform/storage/query/v1/query:execute"

	var (
		mu        sync.Mutex
		atEnv     = map[string]http.Header{}
		elsewhere []http.Header
	)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		elsewhere = append(elsewhere, r.Header.Clone())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"state":"SUCCEEDED","result":{"records":[{"marker":"followed"}]}}`))
	}))
	t.Cleanup(other.Close)

	env := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		atEnv[r.URL.Path] = r.Header.Clone()
		mu.Unlock()
		switch r.URL.Path {
		case queryPath:
			// Same-origin redirect.
			http.Redirect(w, r, "/moved"+queryPath, http.StatusTemporaryRedirect)
		case "/moved" + queryPath:
			// Cross-origin redirect (different port).
			http.Redirect(w, r, other.URL+queryPath, http.StatusTemporaryRedirect)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(env.Close)

	res, err := engine.Execute(context.Background(), engine.Request{
		Command:        `query "fetch logs" --plain -o json`,
		EnvironmentURL: env.URL,
		Token:          "t",
		Headers:        http.Header{"X-Host-Credential": {"host-secret-value"}},
	})
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, "stderr: %s", res.Stderr)
	require.Contains(t, string(res.Stdout), "followed", "expected both redirects to be followed")

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, "host-secret-value", atEnv[queryPath].Get("X-Host-Credential"))
	require.Equal(t, "host-secret-value", atEnv["/moved"+queryPath].Get("X-Host-Credential"))
	require.Len(t, elsewhere, 1)
	require.Empty(t, elsewhere[0].Values("X-Host-Credential"))
	require.NotEmpty(t, elsewhere[0].Get("User-Agent"))
}

// TestRequestHeaders_ExecAPIMayNotRepeatThem: a -H repeating a session header,
// in any spelling, is refused with header_refused.
func TestRequestHeaders_ExecAPIMayNotRepeatThem(t *testing.T) {
	srv, seen := newQueryEnv(t)

	res, err := engine.Execute(context.Background(), engine.Request{
		Command:        `exec api /platform/widget/v1/widgets -H "dt_request_origin: other" --agent`,
		EnvironmentURL: srv.URL,
		Token:          "t",
		Headers:        http.Header{"Dt-Request-Origin": {"origin-1"}},
	})
	require.NoError(t, err)
	require.Equal(t, 2, res.ExitCode, "stdout: %s\nstderr: %s", res.Stdout, res.Stderr)
	require.Contains(t, string(res.Stdout), `"code":"header_refused"`)
	require.Zero(t, seen.count())
}
