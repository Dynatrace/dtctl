package engine_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/Dynatrace/dtctl/pkg/engine"
)

// spanTransport answers every request in memory and records, per request, the
// traceparent header and the span on the request's context: what an
// instrumented host transport would start its client span from.
type spanTransport struct {
	mu          sync.Mutex
	traceparent []string
	parents     []trace.SpanContext
}

func (rt *spanTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	rt.traceparent = append(rt.traceparent, req.Header.Get("Traceparent"))
	rt.parents = append(rt.parents, trace.SpanContextFromContext(req.Context()))
	rt.mu.Unlock()
	body := `{"buckets":[{"bucketName":"in_memory_bucket","table":"logs","status":"active","retentionDays":35,"version":1,"updatable":true}]}`
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}, nil
}

// TestConcurrentExecution_JoinsHostTrace: a host that runs invocations
// concurrently owns the process's telemetry. An invocation's span is a child
// of the span on the host's context, recorded by the host's provider; every
// request it sends carries that trace, in its traceparent and on its context;
// and the host's provider and propagator are still installed afterwards.
func TestConcurrentExecution_JoinsHostTrace(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(noop.NewTracerProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
		_ = provider.Shutdown(context.Background())
	})

	rt := &spanTransport{}
	eng := engine.New(engine.DefaultLimits(), engine.WithConcurrentExecution(2), engine.WithTransport(rt))

	hostCtx, hostSpan := provider.Tracer("host").Start(context.Background(), "host request")
	res, err := eng.Execute(hostCtx, engine.Request{
		Command:        "get buckets --plain",
		EnvironmentURL: "https://tenant.example.invalid",
		Token:          "tenant-token",
	})
	hostSpan.End()
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, "stderr: %s", res.Stderr)

	require.Same(t, provider, otel.GetTracerProvider(), "the invocation replaced the host's tracer provider")
	require.Equal(t, propagation.TraceContext{}, otel.GetTextMapPropagator(), "the invocation replaced the host's propagator")

	traceID := hostSpan.SpanContext().TraceID()
	var invocation sdktrace.ReadOnlySpan
	for _, s := range recorder.Ended() {
		if s.Name() == "dtctl get buckets" {
			invocation = s
		}
	}
	require.NotNil(t, invocation, "the host's provider recorded no span for the invocation")
	require.Equal(t, traceID, invocation.SpanContext().TraceID())
	require.Equal(t, hostSpan.SpanContext().SpanID(), invocation.Parent().SpanID())

	rt.mu.Lock()
	defer rt.mu.Unlock()
	require.NotEmpty(t, rt.parents)
	for i := range rt.parents {
		require.Contains(t, rt.traceparent[i], traceID.String(), "request %d left the host's trace", i)
		require.Equal(t, invocation.SpanContext().SpanID(), rt.parents[i].SpanID(),
			"request %d's context does not carry the invocation's span", i)
	}
}
