package engine_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/pkg/engine"
)

// TestConcurrentDeadlineEndsAStalledRequest holds the design's single deadline:
// the request's context. Nothing preempts in-process code, so a command whose
// upstream never answers stays in its slot until its HTTP call ends, and the
// SDK's own ceiling on that call is six minutes. The context must therefore
// reach every request an invocation sends — including those from handlers that
// call the SDK with context.Background(), which is nearly all of them (`get
// workflows` and `get buckets`). The query execute is the exception, on purpose:
// the SDK detaches it from cancellation for a short grace so that a query it
// started can still be cancelled on the backend (dtctl #621).
func TestConcurrentDeadlineEndsAStalledRequest(t *testing.T) {
	stalled := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-stalled:
		case <-time.After(time.Minute):
		}
	}))
	t.Cleanup(func() {
		close(stalled)
		upstream.Close()
	})

	const budget = 400 * time.Millisecond
	eng := engine.New(engine.Limits{MaxQueued: 8, MaxDuration: time.Minute}, engine.WithConcurrentExecution(4))

	for _, command := range []string{
		"get workflows",       // the handler calls the SDK with context.Background()
		"get buckets",         // likewise
		"get documents",       // a second background-context handler
		"describe workflow x", // a request that is not a plain list
	} {
		t.Run(command, func(t *testing.T) {
			done := make(chan struct{})
			var (
				res *engine.Result
				err error
			)
			start := time.Now()
			go func() {
				defer close(done)
				res, err = eng.ExecuteWithLimits(context.Background(),
					tenantRequest(upstream.URL, "tok", command), engine.Limits{MaxDuration: budget})
			}()

			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatalf("%q was still running 10s after a %s budget: the deadline does not reach its request", command, budget)
			}

			elapsed := time.Since(start)
			require.Less(t, elapsed, 5*time.Second, "the command outlived its budget by far")
			require.NotNil(t, res, "the command ran, so its Result comes back with the error")
			require.ErrorIs(t, err, context.DeadlineExceeded, "the deadline is reported as the context's error")
		})
	}
}

// TestConcurrentDeadlineKeepsTheResult: a command the deadline cut off returns
// what it wrote alongside the context's error.
func TestConcurrentDeadlineKeepsTheResult(t *testing.T) {
	stalled := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/platform/storage/query/v1/query:execute":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"state":"RUNNING","requestToken":"tok"}`))
		case "/platform/storage/query/v1/query:poll":
			select {
			case <-r.Context().Done():
			case <-stalled:
			}
			_, _ = w.Write([]byte(`{"state":"RUNNING","requestToken":"tok"}`))
		default:
			w.WriteHeader(http.StatusAccepted)
		}
	}))
	t.Cleanup(func() {
		close(stalled)
		upstream.Close()
	})

	eng := engine.New(engine.Limits{MaxQueued: 2, MaxDuration: time.Minute}, engine.WithConcurrentExecution(2))
	res, err := eng.ExecuteWithLimits(context.Background(),
		tenantRequest(upstream.URL, "tok", `query "fetch logs" --plain`), engine.Limits{MaxDuration: 300 * time.Millisecond})

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.NotNil(t, res, "the command ran: its Result must come back with the error")
	require.Equal(t, 1, res.ExitCode, "a query its deadline cut off fails, it does not read as an empty result")
	require.Contains(t, string(res.Stdout)+string(res.Stderr), "query cancelled", "stdout %q, stderr %q", res.Stdout, res.Stderr)
	require.Contains(t, string(res.Stdout), `"code":"timeout"`, "the deadline is a timeout in the error envelope")
}

// TestConcurrentWaitForSerializedEndsAtTheDeadline: a concurrent request queued
// behind a serialized invocation gives up at its own deadline without running.
func TestConcurrentWaitForSerializedEndsAtTheDeadline(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	blocking := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-time.After(1500 * time.Millisecond):
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(blocking.Close)

	var hits atomic.Int64
	idle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(idle.Close)

	serialized := make(chan struct{})
	go func() {
		defer close(serialized)
		_, _ = engine.Execute(context.Background(), tenantRequest(blocking.URL, "tok", "get workflows"))
	}()
	t.Cleanup(func() {
		close(release)
		<-serialized
	})
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the serialized invocation never reached its upstream")
	}

	const budget = 200 * time.Millisecond
	eng := engine.New(engine.Limits{MaxQueued: 2, MaxDuration: time.Minute}, engine.WithConcurrentExecution(2))
	start := time.Now()
	res, err := eng.ExecuteWithLimits(context.Background(),
		tenantRequest(idle.URL, "tok", "get workflows"), engine.Limits{MaxDuration: budget})
	elapsed := time.Since(start)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Nil(t, res, "the request never ran")
	require.Less(t, elapsed, budget+500*time.Millisecond, "the wait outlived the request's deadline")
	require.Zero(t, hits.Load(), "a request that never ran reached its upstream")
}

// TestConcurrentEndCancelsTheRunningQuery: when the request's budget elapses,
// or its caller goes away, while a DQL query is still running on Grail, the
// concurrent engine cancels the query on the backend, as the serialized one
// does (TestExecute_DurationBudgetCancelsInFlightQuery). The invocation has
// ended by then, and every request whose context cannot end is joined to the
// invocation's (see TestConcurrentDeadlineEndsAStalledRequest): a cancel sent
// on such a context is cut off before it leaves, and the query runs on.
func TestConcurrentEndCancelsTheRunningQuery(t *testing.T) {
	// The budget leaves the command ample time to build its tree and start the
	// query, however loaded the runner; the caller leaves once a poll is in
	// flight.
	const budget = 2 * time.Second
	for name, start := range map[string]func(polling <-chan struct{}) (context.Context, engine.Limits){
		"the budget elapses": func(<-chan struct{}) (context.Context, engine.Limits) {
			return context.Background(), engine.Limits{MaxDuration: budget}
		},
		"the caller goes away": func(polling <-chan struct{}) (context.Context, engine.Limits) {
			ctx, cancel := context.WithCancel(context.Background())
			go func() {
				<-polling
				cancel()
			}()
			return ctx, engine.Limits{MaxDuration: time.Minute}
		},
	} {
		t.Run(name, func(t *testing.T) {
			const token = "tok-concurrent-inflight"
			cancelled := make(chan string, 1)
			polling := make(chan struct{})
			var pollingOnce sync.Once
			release := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/platform/storage/query/v1/query:execute":
					w.WriteHeader(http.StatusAccepted)
					_, _ = w.Write([]byte(`{"state":"RUNNING","requestToken":"` + token + `"}`))
				case "/platform/storage/query/v1/query:poll":
					// A query that never finishes: each poll is held until the
					// client gives up, then reports it still running.
					pollingOnce.Do(func() { close(polling) })
					select {
					case <-r.Context().Done():
					case <-release:
					case <-time.After(5 * time.Second):
					}
					_, _ = w.Write([]byte(`{"state":"RUNNING","requestToken":"` + token + `"}`))
				case "/platform/storage/query/v1/query:cancel":
					select {
					case cancelled <- r.URL.Query().Get("request-token"):
					default:
					}
					w.WriteHeader(http.StatusAccepted)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(upstream.Close)
			t.Cleanup(func() { close(release) })

			eng := engine.New(engine.Limits{MaxQueued: 8, MaxDuration: time.Minute}, engine.WithConcurrentExecution(2))
			ctx, limits := start(polling)
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = eng.ExecuteWithLimits(ctx, tenantRequest(upstream.URL, "tok", `query "fetch logs" --plain`), limits)
			}()
			select {
			case <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("the query kept running after its request ended")
			}

			select {
			case <-polling:
			default:
				t.Fatalf("no query was in flight when the request ended: the %s budget did not cover the command's start", budget)
			}
			select {
			case got := <-cancelled:
				require.Equal(t, token, got, "the running query must be cancelled on the backend")
			case <-time.After(2 * time.Second):
				t.Fatal("the running query was never cancelled on the backend")
			}
		})
	}
}
