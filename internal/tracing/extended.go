// Extended observability: per-request client spans, OTel metrics, and the
// query cost of an invocation on its span.
//
// # Why it is separate, and opt-in
//
// Without it dtctl records exactly one span per invocation and stamps the same
// traceparent on every request it sends (see InjectTraceContext). That is
// enough to place a dtctl run inside a pipeline's trace, and no more: a command
// that paginates, polls or resolves a name by lookup makes several requests,
// and the single span cannot say which of them was slow, which was retried, or
// what any of them cost. The invocation span's SpanKindClient says the same
// thing wrongly — a client span is one outgoing request, and that one is the
// parent of every server span the environment records for the run.
//
// Extended observability fixes both: the HTTP transport is instrumented, so
// each call becomes a real client span under the invocation, and the
// invocation span becomes SpanKindInternal, which is what it always was. It is
// opt-in because it changes the shape of what an existing pipeline already
// collects — one span becomes a small tree — and because the metrics half
// needs a meter provider and an exporter the trace-only path does not.
//
// # What it records
//
// Spans: one client span per request to the environment, from otelhttp, under
// the invocation span. Span names stay free of identifiers, as everywhere else
// in dtctl — but note that otelhttp records the request URL in the standard
// semconv attributes, so a resource id in a path reaches the backend as span
// data. That is a reason this is opt-in rather than the default.
//
// Metrics: otelhttp's own HTTP client metrics, plus dtctl.invocation.duration
// (by command and exit code) and the query cost counters. Delta temporality is
// the default, because cumulative counters from a process that lives for a
// second describe nothing; OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE
// overrides it.
//
// Query cost: dtctl already tallies the scan volume the environment reports
// for every DQL execution (pkg/usage, fed through exec.UsageRecorder). The
// same samples are recorded as metrics and summed onto the invocation span, so
// a trace shows what a run cost without a second query against the ledger.
package tracing

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/Dynatrace/dtctl/internal/version"
)

// EnvExtended turns extended observability on.
//
// It is an environment variable and deliberately not a flag. The case the
// feature exists for is a pipeline, which sets its observability up once for
// the job and cannot retrofit a flag onto every dtctl call inside it — and
// every other knob here (the endpoint, the headers, the service name) is an
// environment variable already, so a flag would be the odd one out. It also
// keeps the feature off dtctl's command surface, which a global flag would
// widen for every command at once.
//
// Anything other than unset, "0", "false", "no" or "off" turns it on.
const EnvExtended = "DTCTL_EXTENDED_OBSERVABILITY"

// ExtendedEnabled reports whether extended observability is on for this
// invocation. getenv reads the invocation's environment — never os.Getenv
// directly, since an embedded invocation has an environment of its own.
func ExtendedEnabled(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	return truthy(getenv(EnvExtended))
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "0", "false", "no", "off":
		return false
	}
	return true
}

// Option configures Init.
type Option func(*initOptions)

type initOptions struct{ extended bool }

// WithExtended turns extended observability on for this invocation: per-request
// client spans, OTel metrics, and query cost on the invocation span.
func WithExtended(on bool) Option {
	return func(o *initOptions) { o.extended = on }
}

// Extended is the per-invocation state of extended observability: the meter
// provider it installed, the instruments it records to, and the running totals
// it puts on the invocation span when the run ends.
//
// A nil *Extended is the off switch and every method tolerates it, so a call
// site needs no branch of its own.
type Extended struct {
	tracerProvider trace.TracerProvider
	meterProvider  metric.MeterProvider
	shutdownMeter  func(context.Context)

	invocationDur metric.Float64Histogram
	queries       metric.Int64Counter
	scannedBytes  metric.Int64Counter
	scannedRecs   metric.Int64Counter
	scannedPoints metric.Int64Counter

	// Running totals for the invocation span. Several goroutines may record
	// (one command fans out over extensions), so these are atomic.
	totQueries int64
	totFailed  int64
	totBytes   int64
	totRecords int64
	totPoints  int64
}

type extendedKey struct{}

// NewContext returns ctx carrying e, so the command layer can reach it where it
// builds a client or files a query sample. A nil e is carried too: reading it
// back yields nil, which every method tolerates.
func NewContext(ctx context.Context, e *Extended) context.Context {
	return context.WithValue(ctx, extendedKey{}, e)
}

// FromContext returns the extended observability of the invocation ctx belongs
// to, or nil when it is off.
func FromContext(ctx context.Context) *Extended {
	e, _ := ctx.Value(extendedKey{}).(*Extended)
	return e
}

// newExtended builds the extended state for one invocation on tp, the tracer
// provider Init created. res is the invocation's resource, shared with traces
// so metrics describe the same process.
//
// An error means the metric exporter could not be built; spans are unaffected
// and the returned *Extended still instruments HTTP with a no-op meter.
func newExtended(ctx context.Context, tp *sdktrace.TracerProvider, res *resource.Resource) (*Extended, error) {
	e := &Extended{tracerProvider: tp, meterProvider: noop.NewMeterProvider(), shutdownMeter: func(context.Context) {}}

	var exportErr error
	if exportOTLP("OTEL_METRICS_EXPORTER", metricsEndpointConfigured()) {
		exp, err := otlpmetrichttp.New(ctx, metricTemporality()...)
		if err != nil {
			exportErr = fmt.Errorf("OTLP metric exporter: %w", err)
		} else {
			// A PeriodicReader's interval never elapses in a run this short,
			// so the flush in shutdown is what actually exports. The interval
			// is left long rather than short on purpose: a mid-run export
			// would split one invocation's counters across two batches.
			reader := sdkmetric.NewPeriodicReader(exp, sdkmetric.WithInterval(time.Hour))
			mp := sdkmetric.NewMeterProvider(
				sdkmetric.WithResource(res),
				sdkmetric.WithReader(reader),
			)
			e.meterProvider = mp
			// Errors go through the OTel error handler Init installed, which
			// prints them only with -v. Metrics are exported whenever the
			// generic endpoint is set, so a pipeline built for traces alone
			// (a token without metrics.ingest, a collector without a metrics
			// pipeline) would otherwise get a message on every run.
			e.shutdownMeter = func(ctx context.Context) {
				if err := mp.ForceFlush(ctx); err != nil && !isContextErr(err) {
					otel.Handle(fmt.Errorf("metric flush: %w", err))
				}
				if err := mp.Shutdown(ctx); err != nil && !isContextErr(err) {
					otel.Handle(fmt.Errorf("metric shutdown: %w", err))
				}
			}
		}
	}

	e.initInstruments()
	return e, exportErr
}

// metricsEndpointConfigured reports whether an OTLP metrics endpoint is
// configured, by either the signal-specific variable or the generic one. Both
// are checked because the signal-specific one takes precedence per the OTLP
// specification, and a collector-based setup commonly sets only that.
func metricsEndpointConfigured() bool {
	return os.Getenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT") != "" ||
		os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != ""
}

// metricTemporality defaults the exporter to delta temporality.
//
// dtctl lives for about a second. A cumulative counter reports the total since
// the process started, so every invocation would export a sum over its own
// lifetime and a backend summing them would still be right only by accident —
// delta is what a short-lived process has to send. An explicit
// OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE is left to the SDK, so a
// pipeline that has already decided keeps its decision.
func metricTemporality() []otlpmetrichttp.Option {
	if os.Getenv("OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE") != "" {
		return nil
	}
	return []otlpmetrichttp.Option{
		otlpmetrichttp.WithTemporalitySelector(func(sdkmetric.InstrumentKind) metricdata.Temporality {
			return metricdata.DeltaTemporality
		}),
	}
}

func (e *Extended) initInstruments() {
	m := e.meterProvider.Meter(tracerName, metric.WithInstrumentationVersion(version.Version))
	// Instrument creation fails only on an invalid name, which these are not;
	// the SDK returns a working no-op instrument with the error either way, so
	// recording stays safe and a failure cannot break a command.
	e.invocationDur, _ = m.Float64Histogram("dtctl.invocation.duration",
		metric.WithUnit("s"), metric.WithDescription("Duration of a dtctl invocation."))
	e.queries, _ = m.Int64Counter("dtctl.query.count",
		metric.WithDescription("DQL executions started by dtctl."))
	e.scannedBytes, _ = m.Int64Counter("dtctl.query.scanned_bytes",
		metric.WithUnit("By"), metric.WithDescription("Bytes the environment reported scanned for dtctl's DQL executions."))
	e.scannedRecs, _ = m.Int64Counter("dtctl.query.scanned_records",
		metric.WithDescription("Records the environment reported scanned for dtctl's DQL executions."))
	e.scannedPoints, _ = m.Int64Counter("dtctl.query.scanned_data_points",
		metric.WithDescription("Metric data points the environment reported scanned for dtctl's DQL executions."))
}

// WrapTransport returns base instrumented with OpenTelemetry, so every request
// dtctl sends to the environment is a client span under the invocation span and
// is counted in the HTTP client metrics. base may be nil, meaning
// http.DefaultTransport.
//
// On a nil *Extended it returns base untouched, which is how a client built
// with extended observability off keeps exactly the behaviour it had.
func (e *Extended) WrapTransport(base http.RoundTripper) http.RoundTripper {
	if e == nil {
		return base
	}
	if base == nil {
		base = http.DefaultTransport
	}
	return otelhttp.NewTransport(base,
		otelhttp.WithTracerProvider(queryRedactingProvider{e.tracerProvider}),
		otelhttp.WithMeterProvider(e.meterProvider),
	)
}

// queryRedactingProvider hands otelhttp spans whose url.full has every query
// parameter value replaced by "REDACTED". otelhttp redacts only a fixed list of
// signature parameters, and dtctl's query strings carry poll request tokens,
// filter values and names used in lookups, none of which belong in a trace
// backend. Keys are kept so a span still says which parameters were sent.
//
// otelhttp sets the URL attributes after the span has started, so a span
// processor's OnStart never sees them; wrapping SetAttributes reaches them
// before they are recorded.
type queryRedactingProvider struct{ trace.TracerProvider }

func (p queryRedactingProvider) Tracer(name string, opts ...trace.TracerOption) trace.Tracer {
	return queryRedactingTracer{p.TracerProvider.Tracer(name, opts...)}
}

type queryRedactingTracer struct{ trace.Tracer }

func (t queryRedactingTracer) Start(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	ctx, span := t.Tracer.Start(ctx, name, opts...)
	return ctx, queryRedactingSpan{span}
}

type queryRedactingSpan struct{ trace.Span }

func (s queryRedactingSpan) SetAttributes(kv ...attribute.KeyValue) {
	for i, a := range kv {
		if a.Key == "url.full" && a.Value.Type() == attribute.STRING {
			kv[i] = attribute.String("url.full", redactQueryValues(a.Value.AsString()))
		}
	}
	s.Span.SetAttributes(kv...)
}

// redactQueryValues returns raw with the value of every query parameter
// replaced by "REDACTED". A URL that does not parse loses its query entirely.
func redactQueryValues(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		if i := strings.IndexByte(raw, '?'); i >= 0 {
			return raw[:i]
		}
		return raw
	}
	if u.RawQuery == "" {
		return raw
	}
	parts := strings.Split(u.RawQuery, "&")
	for i, p := range parts {
		if p == "" {
			continue
		}
		key, _, _ := strings.Cut(p, "=")
		parts[i] = key + "=REDACTED"
	}
	u.RawQuery = strings.Join(parts, "&")
	return u.String()
}

// QueryCost is what one DQL execution cost, as the environment reported it.
// It mirrors usage.Sample; the type is repeated here so this package does not
// depend on the ledger it happens to share a source with.
type QueryCost struct {
	Failed            bool
	ScannedBytes      int64
	ScannedRecords    int64
	ScannedDataPoints int64
}

// RecordQuery files one DQL execution: as metrics, and in the totals that go
// on the invocation span when the run ends.
//
// It never blocks and never fails — a query's result must not depend on
// whether its telemetry could be recorded.
func (e *Extended) RecordQuery(ctx context.Context, c QueryCost) {
	if e == nil {
		return
	}
	atomic.AddInt64(&e.totQueries, 1)
	if c.Failed {
		atomic.AddInt64(&e.totFailed, 1)
	}
	atomic.AddInt64(&e.totBytes, nonNegative(c.ScannedBytes))
	atomic.AddInt64(&e.totRecords, nonNegative(c.ScannedRecords))
	atomic.AddInt64(&e.totPoints, nonNegative(c.ScannedDataPoints))

	attrs := metric.WithAttributes(attribute.Bool("dtctl.query.failed", c.Failed))
	e.queries.Add(ctx, 1, attrs)
	e.scannedBytes.Add(ctx, nonNegative(c.ScannedBytes), attrs)
	e.scannedRecs.Add(ctx, nonNegative(c.ScannedRecords), attrs)
	e.scannedPoints.Add(ctx, nonNegative(c.ScannedDataPoints), attrs)
}

// RecordInvocation files the invocation itself: its command, its exit code and
// how long it took. command is the sanitised span name (verb and resource, no
// arguments), so the metric's cardinality is the command tree's size.
func (e *Extended) RecordInvocation(ctx context.Context, command string, exitCode int, d time.Duration) {
	if e == nil {
		return
	}
	e.invocationDur.Record(ctx, d.Seconds(), metric.WithAttributes(
		attribute.String("dtctl.command", command),
		attribute.String("dtctl.exit_code", strconv.Itoa(exitCode)),
	))
}

// finish puts the run's totals on the invocation span. It is called before the
// span ends, so the attributes are part of the exported span rather than a
// mutation the exporter never sees.
//
// Only queries are summed: the per-request spans carry their own timing and
// status, so repeating them here would add nothing a trace does not show.
func (e *Extended) finish(span trace.Span) {
	if e == nil || span == nil || !span.IsRecording() {
		return
	}
	n := atomic.LoadInt64(&e.totQueries)
	if n == 0 {
		return
	}
	span.SetAttributes(
		attribute.Int64("dtctl.query.count", n),
		attribute.Int64("dtctl.query.failed.count", atomic.LoadInt64(&e.totFailed)),
		attribute.Int64("dtctl.query.scanned_bytes", atomic.LoadInt64(&e.totBytes)),
		attribute.Int64("dtctl.query.scanned_records", atomic.LoadInt64(&e.totRecords)),
		attribute.Int64("dtctl.query.scanned_data_points", atomic.LoadInt64(&e.totPoints)),
	)
}

func nonNegative(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}
