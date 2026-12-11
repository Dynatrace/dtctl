package engine_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	coltrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/Dynatrace/dtctl/pkg/engine"
)

// traceSink is a minimal OTLP/HTTP traces receiver that keeps every span it is
// sent.
type traceSink struct {
	*httptest.Server
	mu    sync.Mutex
	posts int
	spans []*tracepb.Span
}

func newTraceSink(t *testing.T) *traceSink {
	t.Helper()
	s := &traceSink{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/v1/traces" {
			var req coltrace.ExportTraceServiceRequest
			if err := proto.Unmarshal(body, &req); err == nil {
				s.mu.Lock()
				s.posts++
				for _, rs := range req.ResourceSpans {
					for _, ss := range rs.ScopeSpans {
						s.spans = append(s.spans, ss.Spans...)
					}
				}
				s.mu.Unlock()
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *traceSink) byKind(k tracepb.Span_SpanKind) []*tracepb.Span {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*tracepb.Span
	for _, sp := range s.spans {
		if sp.Kind == k {
			out = append(out, sp)
		}
	}
	return out
}

func runExtended(t *testing.T, eng *engine.Engine, sink *traceSink) {
	t.Helper()
	env := newMockEnv(t)
	res, err := eng.Execute(context.Background(), engine.Request{
		Command:        "get buckets --plain",
		EnvironmentURL: env.URL,
		Token:          "tenant-token",
		Env: map[string]string{
			"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": sink.URL + "/v1/traces",
			"DTCTL_EXTENDED_OBSERVABILITY":       "1",
		},
	})
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, "stdout: %s\nstderr: %s", res.Stdout, res.Stderr)
}

// TestExtendedObservability_SerializedEngineInstrumentsItsRequests pins that a
// serialized engine run, which always carries a session, still gets one client
// span per request under the invocation's internal span. The check that skips
// instrumentation must key on a host-supplied transport, not on the mere
// presence of a session.
func TestExtendedObservability_SerializedEngineInstrumentsItsRequests(t *testing.T) {
	sink := newTraceSink(t)
	runExtended(t, engine.New(engine.DefaultLimits()), sink)

	internal := sink.byKind(tracepb.Span_SPAN_KIND_INTERNAL)
	client := sink.byKind(tracepb.Span_SPAN_KIND_CLIENT)
	require.Len(t, internal, 1, "the invocation span")
	require.NotEmpty(t, client, "each request is a client span")
	for _, c := range client {
		require.Equal(t, internal[0].SpanId, c.ParentSpanId, "request spans are children of the invocation's")
		require.Equal(t, internal[0].TraceId, c.TraceId)
	}
}

// TestExtendedObservability_HostTransportIsNotWrappedAgain pins the other half:
// a host that brings its own transport records those calls itself, so dtctl
// must not record every request twice.
func TestExtendedObservability_HostTransportIsNotWrappedAgain(t *testing.T) {
	sink := newTraceSink(t)
	eng := engine.New(engine.DefaultLimits(), engine.WithTransport(http.DefaultTransport))
	runExtended(t, eng, sink)

	require.Len(t, sink.byKind(tracepb.Span_SPAN_KIND_INTERNAL), 1, "the invocation span")
	require.Empty(t, sink.byKind(tracepb.Span_SPAN_KIND_CLIENT), "the host's transport is left alone")
}

// TestExtendedObservability_ExportsSpansInOneBatch pins that request spans do
// not each wait for the collector: the spans of a run leave in a single export
// when the run ends, not one export per span on the request path.
func TestExtendedObservability_ExportsSpansInOneBatch(t *testing.T) {
	sink := newTraceSink(t)
	runExtended(t, engine.New(engine.DefaultLimits()), sink)

	sink.mu.Lock()
	defer sink.mu.Unlock()
	require.GreaterOrEqual(t, len(sink.spans), 2, "the invocation span and at least one request span")
	require.Equal(t, 1, sink.posts, "all spans in one export")
}
