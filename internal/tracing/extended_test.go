package tracing

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// clearOTelEnv unsets every exporter variable a developer's own shell may
// carry, so a test decides for itself whether an endpoint is configured.
func clearOTelEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"TRACEPARENT", "TRACESTATE", "OTEL_SERVICE_NAME",
		"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
		"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE",
		"OTEL_SDK_DISABLED", "OTEL_TRACES_EXPORTER", "OTEL_METRICS_EXPORTER",
		EnvExtended,
	} {
		t.Setenv(k, "")
	}
}

func TestExtendedEnabled(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"", false},
		{"0", false},
		{"false", false},
		{"FALSE", false},
		{"no", false},
		{"off", false},
		{"  off  ", false},
		{"1", true},
		{"true", true},
		{"TRUE", true},
		{"yes", true},
		{"on", true},
	} {
		env := func(k string) string {
			if k == EnvExtended {
				return tc.value
			}
			return ""
		}
		if got := ExtendedEnabled(env); got != tc.want {
			t.Errorf("ExtendedEnabled(%q) = %v, want %v", tc.value, got, tc.want)
		}
	}
	if ExtendedEnabled(nil) {
		t.Error("ExtendedEnabled(nil) = true, want false")
	}
}

func TestInit_WithoutExtended_CarriesNoExtended(t *testing.T) {
	clearOTelEnv(t)
	resetOTelGlobals(t)

	ctx, shutdown, err := Init(context.Background(), "dtctl test", []string{"test"}, 0)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer shutdown(context.Background())

	if e := FromContext(ctx); e != nil {
		t.Errorf("FromContext = %v, want nil when extended is off", e)
	}
}

// TestInit_ExtendedGivesEachRequestItsOwnSpan is the behavioural assertion of
// the whole feature: a request sent through the instrumented transport carries
// a traceparent of its *own* span — same trace as the invocation, a different
// span-id, parented by the invocation — rather than the invocation's span
// context repeated on every call.
func TestInit_ExtendedGivesEachRequestItsOwnSpan(t *testing.T) {
	clearOTelEnv(t)
	resetOTelGlobals(t)

	ctx, shutdown, err := Init(context.Background(), "dtctl query", []string{"query"}, 0, WithExtended(true))
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer shutdown(context.Background())

	ext := FromContext(ctx)
	if ext == nil {
		t.Fatal("FromContext = nil, want an *Extended when extended is on")
	}
	root := trace.SpanFromContext(ctx).SpanContext()

	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("traceparent"))
	}))
	defer srv.Close()

	c := &http.Client{Transport: ext.WrapTransport(nil)}
	for range 2 {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		resp.Body.Close()
	}

	if len(got) != 2 {
		t.Fatalf("server saw %d requests, want 2", len(got))
	}
	seen := map[string]bool{}
	for i, tp := range got {
		sc, err := parseTraceparent(tp)
		if err != nil {
			t.Fatalf("request %d: %v (header %q)", i, err, tp)
		}
		if sc.TraceID() != root.TraceID() {
			t.Errorf("request %d: trace-id %s, want the invocation's %s", i, sc.TraceID(), root.TraceID())
		}
		if sc.SpanID() == root.SpanID() {
			t.Errorf("request %d: span-id equals the invocation's %s — the request got no span of its own", i, root.SpanID())
		}
		seen[sc.SpanID().String()] = true
	}
	if len(seen) != 2 {
		t.Errorf("the two requests shared a span-id %v, want one span each", seen)
	}
}

// TestInit_ExtendedLeavesNoRequestUninstrumented guards the opposite: with
// extended off, WrapTransport on a nil *Extended returns the transport it was
// given, so a client built that way behaves exactly as before.
func TestWrapTransport_NilExtendedIsIdentity(t *testing.T) {
	var e *Extended
	base := http.DefaultTransport
	if got := e.WrapTransport(base); got != base {
		t.Errorf("WrapTransport on nil *Extended = %v, want the base transport unchanged", got)
	}
	if got := e.WrapTransport(nil); got != nil {
		t.Errorf("WrapTransport(nil) on nil *Extended = %v, want nil", got)
	}
}

func TestExtended_NilIsSafe(t *testing.T) {
	var e *Extended
	// None of these may panic: a call site must not need a branch of its own.
	e.RecordQuery(context.Background(), QueryCost{ScannedBytes: 1})
	e.RecordInvocation(context.Background(), "dtctl get workflows", 0, 0)
	e.finish(nil)
}

func TestExtended_QueryTotalsLandOnTheInvocationSpan(t *testing.T) {
	rec := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(rec))
	ctx, span := tp.Tracer("test").Start(context.Background(), "dtctl query")

	e := &Extended{meterProvider: noop.NewMeterProvider()}
	e.initInstruments()
	e.RecordQuery(ctx, QueryCost{ScannedBytes: 100, ScannedRecords: 7, ScannedDataPoints: 3})
	e.RecordQuery(ctx, QueryCost{Failed: true, ScannedBytes: 20, ScannedRecords: 1})
	// A backend that reports a negative total must not subtract from the sum.
	e.RecordQuery(ctx, QueryCost{ScannedBytes: -5})

	e.finish(span)
	span.End()

	spans := rec.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	want := map[attribute.Key]int64{
		"dtctl.query.count":               3,
		"dtctl.query.failed.count":        1,
		"dtctl.query.scanned_bytes":       120,
		"dtctl.query.scanned_records":     8,
		"dtctl.query.scanned_data_points": 3,
	}
	for _, a := range spans[0].Attributes {
		if w, ok := want[a.Key]; ok {
			if a.Value.AsInt64() != w {
				t.Errorf("%s = %d, want %d", a.Key, a.Value.AsInt64(), w)
			}
			delete(want, a.Key)
		}
	}
	for k := range want {
		t.Errorf("attribute %s missing from the invocation span", k)
	}
}

// A run that executed no query adds no query attributes at all, rather than a
// row of zeroes that reads like a measurement.
func TestExtended_NoQueriesAddsNoAttributes(t *testing.T) {
	rec := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(rec))
	_, span := tp.Tracer("test").Start(context.Background(), "dtctl version")

	e := &Extended{meterProvider: noop.NewMeterProvider()}
	e.initInstruments()
	e.finish(span)
	span.End()

	for _, a := range rec.GetSpans()[0].Attributes {
		if len(a.Key) > 12 && a.Key[:12] == "dtctl.query." {
			t.Errorf("unexpected attribute %s on a span that ran no query", a.Key)
		}
	}
}

// parseTraceparent turns a W3C traceparent header back into a SpanContext,
// which is how a test reads what actually went out on the wire.
func parseTraceparent(h string) (trace.SpanContext, error) {
	carrier := make(map[string]string, 1)
	carrier["traceparent"] = h
	ctx := propagation.TraceContext{}.Extract(context.Background(), mapCarrier(carrier))
	sc := trace.SpanContextFromContext(ctx)
	if !sc.IsValid() {
		return sc, errInvalidTraceparent
	}
	return sc, nil
}

var errInvalidTraceparent = errorString("not a valid traceparent")

type errorString string

func (e errorString) Error() string { return string(e) }

type mapCarrier map[string]string

func (m mapCarrier) Get(k string) string { return m[k] }
func (m mapCarrier) Set(k, v string)     { m[k] = v }
func (m mapCarrier) Keys() []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	return ks
}

// A request's query string reaches the trace backend only with its values
// redacted: poll request tokens and filter values are not span data.
func TestWrapTransport_RedactsQueryValuesInURLFull(t *testing.T) {
	rec := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(rec))
	e := &Extended{tracerProvider: tp, meterProvider: noop.NewMeterProvider()}
	e.initInstruments()

	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
	}))
	defer srv.Close()

	c := &http.Client{Transport: e.WrapTransport(nil)}
	resp, err := c.Get(srv.URL + "/platform/storage/query/v1/query:poll?request-token=secret&filter=name%3D%27x%27")
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	resp.Body.Close()

	if gotQuery != "request-token=secret&filter=name%3D%27x%27" {
		t.Errorf("server saw query %q, want it sent unchanged", gotQuery)
	}
	spans := rec.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	var full string
	for _, a := range spans[0].Attributes {
		if a.Key == "url.full" {
			full = a.Value.AsString()
		}
	}
	want := srv.URL + "/platform/storage/query/v1/query:poll?request-token=REDACTED&filter=REDACTED"
	if full != want {
		t.Errorf("url.full = %q, want %q", full, want)
	}
}

func TestRedactQueryValues(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"https://env.example/api/x", "https://env.example/api/x"},
		{"https://env.example/api/x?a=1&b=2", "https://env.example/api/x?a=REDACTED&b=REDACTED"},
		{"https://env.example/api/x?flag", "https://env.example/api/x?flag=REDACTED"},
		{"https://env.example/api/x?a=1&&b=", "https://env.example/api/x?a=REDACTED&&b=REDACTED"},
		{"https://env.example/%zz?a=1", "https://env.example/%zz"},
	} {
		if got := redactQueryValues(tc.in); got != tc.want {
			t.Errorf("redactQueryValues(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
