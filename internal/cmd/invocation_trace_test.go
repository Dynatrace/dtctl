package cmd

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/baggage"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/Dynatrace/dtctl/internal/client"
)

// contextTransport records the context of the one request it answers.
type contextTransport struct{ ctx context.Context }

func (rt *contextTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.ctx = req.Context()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{}`)),
		Request:    req,
	}, nil
}

func mustMember(t *testing.T, key, value string) baggage.Baggage {
	t.Helper()
	m, err := baggage.NewMember(key, value)
	if err != nil {
		t.Fatal(err)
	}
	b, err := baggage.New(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// sendThroughTraceBinding sends one request on reqCtx through a client bound
// to an invocation whose tracing context is tracingCtx, and returns the
// context the transport saw.
func sendThroughTraceBinding(t *testing.T, tracingCtx, reqCtx context.Context) context.Context {
	t.Helper()
	c, err := client.New("https://tenant.example.invalid", "dt0c01.ST.test-token-value.test-secret")
	if err != nil {
		t.Fatal(err)
	}
	rt := &contextTransport{}
	c.HTTP().SetTransport(rt)
	bindTraceContext(c, withInvocation(context.Background(), &invocation{concurrent: true, tracingCtx: tracingCtx}))
	if _, err := c.HTTP().R().SetContext(reqCtx).Get("/probe"); err != nil {
		t.Fatal(err)
	}
	return rt.ctx
}

func TestBindTraceContext(t *testing.T) {
	provider := sdktrace.NewTracerProvider()
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	tracer := provider.Tracer("test")

	hostBaggage := mustMember(t, "host.key", "host-value")
	invocationCtx, invocationSpan := tracer.Start(baggage.ContextWithBaggage(context.Background(), hostBaggage), "dtctl get buckets")
	defer invocationSpan.End()
	want := invocationSpan.SpanContext().SpanID()

	t.Run("background request gets the span and the baggage", func(t *testing.T) {
		got := sendThroughTraceBinding(t, invocationCtx, context.Background())
		if id := trace.SpanContextFromContext(got).SpanID(); id != want {
			t.Errorf("span = %s, want the invocation's %s", id, want)
		}
		if v := baggage.FromContext(got).Member("host.key").Value(); v != "host-value" {
			t.Errorf("baggage host.key = %q, want the host's", v)
		}
	})

	// The header names the invocation's span (client.InjectTraceContext), so
	// the context must too, whatever span the request was sent with.
	t.Run("another span is replaced, the request's own baggage kept", func(t *testing.T) {
		otherCtx, other := tracer.Start(baggage.ContextWithBaggage(context.Background(), mustMember(t, "own.key", "own-value")), "other")
		defer other.End()
		got := sendThroughTraceBinding(t, invocationCtx, otherCtx)
		if id := trace.SpanContextFromContext(got).SpanID(); id != want {
			t.Errorf("span = %s, want the invocation's %s", id, want)
		}
		b := baggage.FromContext(got)
		if v := b.Member("own.key").Value(); v != "own-value" {
			t.Errorf("baggage own.key = %q, want the request's own", v)
		}
		if v := b.Member("host.key").Value(); v != "" {
			t.Errorf("baggage host.key = %q, want the request's own baggage left as it was", v)
		}
	})

	t.Run("request context keeps its deadline", func(t *testing.T) {
		reqCtx, cancel := context.WithCancel(context.Background())
		cancel()
		got := sendThroughTraceBinding(t, invocationCtx, reqCtx)
		if got.Err() == nil {
			t.Error("the request's context no longer ends with the request: the binding dropped its cancellation")
		}
	})

	t.Run("no tracing context leaves the request alone", func(t *testing.T) {
		got := sendThroughTraceBinding(t, nil, context.Background())
		if trace.SpanContextFromContext(got).IsValid() {
			t.Error("a span was put on the request without a tracing context")
		}
	})

	t.Run("no valid span leaves the request alone", func(t *testing.T) {
		got := sendThroughTraceBinding(t, context.Background(), context.Background())
		if trace.SpanContextFromContext(got).IsValid() || baggage.FromContext(got).Len() != 0 {
			t.Error("the request was changed though the invocation has no span")
		}
	})
}
