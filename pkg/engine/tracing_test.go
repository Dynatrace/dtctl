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
	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/Dynatrace/dtctl/pkg/engine"
)

// spanTransport answers every request in memory and records, per request, the
// traceparent header and the span and baggage on the request's context: what
// an instrumented host transport would start its client span from.
type spanTransport struct {
	mu          sync.Mutex
	traceparent []string
	parents     []trace.SpanContext
	baggage     []baggage.Baggage
}

func (rt *spanTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.mu.Lock()
	rt.traceparent = append(rt.traceparent, req.Header.Get("Traceparent"))
	rt.parents = append(rt.parents, trace.SpanContextFromContext(req.Context()))
	rt.baggage = append(rt.baggage, baggage.FromContext(req.Context()))
	rt.mu.Unlock()
	status := http.StatusOK
	body := `{"buckets":[{"bucketName":"in_memory_bucket","table":"logs","status":"active","retentionDays":35,"version":1,"updatable":true}]}`
	switch {
	case strings.Contains(req.URL.Path, secretLiteral):
		// An API error that echoes what the user typed.
		status = http.StatusNotFound
		body = `{"error":{"code":404,"message":"workflow ` + secretLiteral + ` not found"}}`
	case strings.HasSuffix(req.URL.Path, "/query:execute"):
		body = `{"state":"SUCCEEDED","result":{"records":[{"n":1}],"types":[],"metadata":{}}}`
	case strings.Contains(req.URL.Path, "/extensions"):
		body = `{"items":[{"extensionName":"com.example.ext","version":"1.0.0"}],"totalCount":1}`
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}, nil
}

// secretLiteral stands for anything a user may put in a command's arguments.
const secretLiteral = "secret-literal-4711"

// installHostTelemetry installs a recording tracer provider and a W3C
// propagator as a host program would, and restores no-op defaults after the
// test.
func installHostTelemetry(t *testing.T) (*tracetest.SpanRecorder, *sdktrace.TracerProvider, propagation.TextMapPropagator) {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	propagator := propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{})
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagator)
	t.Cleanup(func() {
		otel.SetTracerProvider(noop.NewTracerProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
		_ = provider.Shutdown(context.Background())
	})
	return recorder, provider, propagator
}

// requireNoSecret fails if a recorded span carries secretLiteral anywhere: in
// its name, its status, an attribute or an event.
func requireNoSecret(t *testing.T, spans []sdktrace.ReadOnlySpan) {
	t.Helper()
	for _, s := range spans {
		require.NotContains(t, s.Name(), secretLiteral, "a span name carries a command argument")
		require.NotContains(t, s.Status().Description, secretLiteral, "span %q's status carries the error text", s.Name())
		for _, attr := range s.Attributes() {
			require.NotContains(t, attr.Value.String(), secretLiteral, "span attribute %s carries a command argument", attr.Key)
		}
		for _, ev := range s.Events() {
			for _, attr := range ev.Attributes {
				require.NotContains(t, attr.Value.String(), secretLiteral, "span event %s carries the error text", ev.Name)
			}
		}
	}
}

// TestConcurrentExecution_JoinsHostTrace: a host that runs invocations
// concurrently owns the process's telemetry. An invocation's span is a child
// of the span on the host's context, recorded by the host's provider and named
// by its command only; every request it sends carries that trace in its
// traceparent, and the invocation's span and the host's baggage on its
// context; and the host's provider and propagator are still installed
// afterwards.
//
// get buckets sends its requests on context.Background(); query and get
// extensions send theirs on the command's own context: both paths are covered.
func TestConcurrentExecution_JoinsHostTrace(t *testing.T) {
	recorder, provider, propagator := installHostTelemetry(t)
	member, err := baggage.NewMember("host.key", "host-value")
	require.NoError(t, err)
	hostBaggage, err := baggage.New(member)
	require.NoError(t, err)

	for _, tc := range []struct {
		command, span string
		fails         bool
	}{
		{command: "get buckets --plain", span: "dtctl get buckets"},
		// The error names what the user typed; the span records only the
		// failure.
		{command: "get workflows " + secretLiteral + " --plain", span: "dtctl get workflows", fails: true},
		{command: "get extensions --plain", span: "dtctl get extensions"},
		{command: `query "fetch logs | filter content == \"` + secretLiteral + `\"" --plain`, span: "dtctl query"},
	} {
		t.Run(tc.span, func(t *testing.T) {
			recorder.Reset()
			rt := &spanTransport{}
			eng := engine.New(engine.DefaultLimits(), engine.WithConcurrentExecution(2), engine.WithTransport(rt))

			hostCtx, hostSpan := provider.Tracer("host").Start(
				baggage.ContextWithBaggage(context.Background(), hostBaggage), "host request")
			res, err := eng.Execute(hostCtx, engine.Request{
				Command:        tc.command,
				EnvironmentURL: "https://tenant.example.invalid",
				Token:          "tenant-token",
			})
			hostSpan.End()
			require.NoError(t, err)
			if tc.fails {
				require.NotZero(t, res.ExitCode, "the command was meant to fail; stdout: %s", res.Stdout)
				require.Contains(t, string(res.Stdout)+string(res.Stderr), secretLiteral,
					"the caller still gets the full error")
			} else {
				require.Zero(t, res.ExitCode, "stderr: %s", res.Stderr)
			}

			require.Same(t, provider, otel.GetTracerProvider(), "the invocation replaced the host's tracer provider")
			require.Equal(t, propagator, otel.GetTextMapPropagator(), "the invocation replaced the host's propagator")

			traceID := hostSpan.SpanContext().TraceID()
			var invocation sdktrace.ReadOnlySpan
			requireNoSecret(t, recorder.Ended())
			for _, s := range recorder.Ended() {
				if s.Name() == tc.span {
					invocation = s
				}
			}
			require.NotNil(t, invocation, "the host's provider recorded no span named %q", tc.span)
			require.Equal(t, traceID, invocation.SpanContext().TraceID())
			require.Equal(t, hostSpan.SpanContext().SpanID(), invocation.Parent().SpanID())
			if tc.fails {
				require.Equal(t, codes.Error, invocation.Status().Code, "the failure is still recorded")
			}

			rt.mu.Lock()
			defer rt.mu.Unlock()
			require.NotEmpty(t, rt.parents)
			for i := range rt.parents {
				require.Contains(t, rt.traceparent[i], traceID.String(), "request %d left the host's trace", i)
				require.Equal(t, invocation.SpanContext().SpanID(), rt.parents[i].SpanID(),
					"request %d's context does not carry the invocation's span", i)
				require.Equal(t, "host-value", rt.baggage[i].Member("host.key").Value(),
					"request %d's context lost the host's baggage", i)
			}
		})
	}
}

// TestSerializedRunLeavesHostTelemetry: a serialized run configures the
// process's tracing for itself (tracing.Init, as the CLI does) and puts the
// host's back when it ends. A concurrent invocation after it still records
// through the host's provider rather than the run's shut-down one.
func TestSerializedRunLeavesHostTelemetry(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("TRACEPARENT", "")
	recorder, provider, propagator := installHostTelemetry(t)
	req := engine.Request{
		Command:        "get buckets --plain",
		EnvironmentURL: "https://tenant.example.invalid",
		Token:          "tenant-token",
	}

	serialized := engine.New(engine.DefaultLimits(), engine.WithTransport(&spanTransport{}))
	res, err := serialized.Execute(context.Background(), req)
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, "stderr: %s", res.Stderr)
	require.Same(t, provider, otel.GetTracerProvider(), "the serialized run left its own provider installed")
	require.Equal(t, propagator, otel.GetTextMapPropagator(), "the serialized run left its own propagator installed")

	concurrent := engine.New(engine.DefaultLimits(), engine.WithConcurrentExecution(2), engine.WithTransport(&spanTransport{}))
	hostCtx, hostSpan := provider.Tracer("host").Start(context.Background(), "host request")
	res, err = concurrent.Execute(hostCtx, req)
	hostSpan.End()
	require.NoError(t, err)
	require.Zero(t, res.ExitCode, "stderr: %s", res.Stderr)

	var recorded bool
	for _, s := range recorder.Ended() {
		if s.Name() == "dtctl get buckets" && s.Parent().SpanID() == hostSpan.SpanContext().SpanID() {
			recorded = true
		}
	}
	require.True(t, recorded, "the concurrent invocation after a serialized run recorded no span through the host's provider")
}
