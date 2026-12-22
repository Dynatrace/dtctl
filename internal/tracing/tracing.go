// Package tracing configures OpenTelemetry for dtctl using the OTLP HTTP exporter.
//
// OneAgent does not reliably instrument short-lived processes; dtctl therefore uses the
// OpenTelemetry SDK directly so spans are exported before the process exits.
//
// # Span lifecycle
//
// Init creates a single root span covering the entire CLI invocation and registers a
// SimpleSpanProcessor (synchronous exporter) backed by an OTLP HTTP exporter (when
// configured). A synchronous processor is used instead of a batching one because dtctl
// is a short-lived process that produces only a single span — the OTel documentation
// recommends SimpleSpanProcessor for this use case. Under extended observability every
// request is a span of its own, and a synchronous exporter would put a collector round
// trip on the request path of each one, so a batching processor is used there instead;
// the shutdown function flushes it. The caller MUST defer the returned shutdown
// function so the span is ended and the provider is cleanly shut down.
//
// # W3C Trace Context propagation
//
// TRACEPARENT and TRACESTATE environment variables are read on startup. When a valid
// TRACEPARENT is present, the CLI span becomes a child of the caller's span, allowing
// dtctl to participate in an existing distributed trace (e.g. from a CI pipeline or
// orchestrator). Invalid values are silently ignored per the W3C spec: a new root span
// is created instead.
//
// # Embedded use
//
// A program that runs dtctl invocations concurrently in its own process (see
// pkg/engine's WithConcurrentExecution) owns that process's telemetry. Its
// invocations use Start instead of Init: their span joins the host's trace, on
// the host's tracer provider, and no global or environment variable is touched.
//
// # OTLP export
//
// An OTLP HTTP exporter is initialised only when OTEL_EXPORTER_OTLP_ENDPOINT is set.
// All standard OTEL_* env vars (OTEL_EXPORTER_OTLP_HEADERS, OTEL_SERVICE_NAME, etc.)
// are forwarded to the SDK automatically. When no endpoint is configured the SDK still
// generates valid span contexts that are propagated to Dynatrace API requests via the
// traceparent header, but no spans are exported. The overhead in this case is negligible
// (no network I/O, only in-memory span context generation).
package tracing

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/Dynatrace/dtctl/internal/version"
)

const tracerName = "dtctl"

// Init initialises OpenTelemetry for the current dtctl invocation and returns:
//   - a context carrying the root CLI span (use as parent for all further work)
//   - a shutdown function that MUST be deferred to flush spans before process exit
//   - a non-nil error only when OTEL_EXPORTER_OTLP_ENDPOINT is set but the exporter
//     cannot be created; the returned context and span are always valid
//
// safeArgs are the sanitised command-line arguments (verb + resource only, no flags or
// IDs) used for the span name and the process.command_args resource attribute.
//
// verbosity controls OTel-internal error output: at level 0 SDK-internal errors
// (e.g. failed span exports) are silently discarded; at level 1+ they are printed
// to stderr. This avoids noisy output in normal CLI usage when an OTLP endpoint is
// misconfigured.
//
// WithExtended(true) adds per-request client spans, metrics and query cost; see
// extended.go. The returned context then carries the *Extended the command layer
// instruments its client with, reachable with FromContext.
func Init(ctx context.Context, spanName string, safeArgs []string, verbosity int, opts ...Option) (context.Context, func(context.Context), error) {
	var o initOptions
	for _, opt := range opts {
		opt(&o)
	}
	svcName := os.Getenv("OTEL_SERVICE_NAME")
	if svcName == "" {
		svcName = tracerName
	}

	// Build resource attributes: service identity + process metadata per OTel
	// semantic conventions (https://opentelemetry.io/docs/specs/semconv/resource/process/).
	resAttrs := []attribute.KeyValue{
		semconv.ServiceName(svcName),
		semconv.ServiceVersion(version.Version),
		semconv.ProcessCommand("dtctl"),
	}
	if len(safeArgs) > 0 {
		resAttrs = append(resAttrs, semconv.ProcessCommandArgs(safeArgs...))
	}

	res, err := resource.Merge(
		resource.Default(),
		resource.NewWithAttributes(
			semconv.SchemaURL,
			resAttrs...,
		),
	)
	if err != nil {
		// Merge failed (e.g. schema URL conflict between Default and the custom
		// resource). Fall back to the service attributes alone so that
		// service.name and service.version are still present in spans rather
		// than being silently dropped by falling back to resource.Default().
		res = resource.NewWithAttributes(
			semconv.SchemaURL,
			resAttrs...,
		)
	}

	// Init installs process-wide OTel state for the run, and shutdown puts
	// back what was there before. A program that embeds dtctl and runs it
	// serialized (pkg/engine without WithConcurrentExecution) otherwise keeps
	// a shut-down provider installed after the run, and every span it, or a
	// later concurrent invocation, starts on the global provider is dropped.
	// What was installed is restored; OTel's own defaults cannot be: they bind
	// once per process to the first provider and propagator set, so a host
	// that installed none before the run keeps forwarding to the run's.
	prevProvider := otel.GetTracerProvider()
	prevPropagator := otel.GetTextMapPropagator()
	prevErrorHandler := otel.GetErrorHandler()

	// Route SDK-internal errors (e.g. failed span exports) to stderr only when
	// verbose output is enabled. At verbosity 0 errors are silently discarded
	// to avoid noisy output when an OTLP endpoint is misconfigured.
	if verbosity > 0 {
		otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
			fmt.Fprintf(os.Stderr, "dtctl: otel: %v\n", err)
		}))
	} else {
		otel.SetErrorHandler(otel.ErrorHandlerFunc(func(_ error) {}))
	}

	// W3C TraceContext + Baggage propagators — registered globally so the OTel
	// HTTP instrumentation middleware and manual carrier injections both work.
	prop := propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	)
	otel.SetTextMapPropagator(prop)

	tpOpts := []sdktrace.TracerProviderOption{
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	}

	// Set up OTLP HTTP exporter only when the endpoint is explicitly configured.
	// All OTEL_EXPORTER_OTLP_* env vars are picked up by the SDK automatically.
	var exportErr error
	if exportOTLP("OTEL_TRACES_EXPORTER", tracesEndpointConfigured()) {
		exp, expErr := otlptracehttp.New(ctx)
		if expErr != nil {
			exportErr = fmt.Errorf("OTLP exporter: %w", expErr)
		} else {
			if o.extended {
				// Extended observability ends a span per request. A
				// synchronous exporter would make each of them wait for the
				// collector, so a slow or retrying collector would delay
				// every page or poll even when the API is healthy. Batch
				// them instead; shutdown flushes the batch within its
				// deadline.
				tpOpts = append(tpOpts, sdktrace.WithBatcher(exp))
			} else {
				// SimpleSpanProcessor (synchronous) is recommended by OTel for
				// short-lived processes like CLIs. It exports each span
				// immediately when End() is called, so spans are never lost
				// if the process is killed before a deferred flush runs.
				// Without extended observability dtctl produces only a single
				// root span, so the synchronous overhead is negligible.
				tpOpts = append(tpOpts, sdktrace.WithSyncer(exp))
			}
		}
	}

	tp := sdktrace.NewTracerProvider(tpOpts...)
	otel.SetTracerProvider(tp)

	// Inherit caller's trace context from TRACEPARENT / TRACESTATE env vars.
	// The W3C propagator silently ignores invalid values → new root span.
	parentCtx := prop.Extract(ctx, envCarrier{})

	// Root span covers the entire CLI invocation. SpanKindClient is used because
	// dtctl is a client making outgoing HTTP calls to Dynatrace APIs.
	//
	// Under extended observability it is SpanKindInternal instead: the calls
	// are their own client spans then, and a client span that parents every
	// server span of the run describes neither one request nor the invocation.
	kind := trace.SpanKindClient
	if o.extended {
		kind = trace.SpanKindInternal
	}
	spanCtx, span := tp.Tracer(tracerName, trace.WithInstrumentationVersion(version.Version)).Start(parentCtx, spanName,
		trace.WithSpanKind(kind),
	)

	var ext *Extended
	if o.extended {
		e, extErr := newExtended(ctx, tp, res)
		ext = e
		if exportErr == nil {
			exportErr = extErr
		}
		spanCtx = NewContext(spanCtx, ext)
	}

	shutdown := func(ctx context.Context) {
		// Totals go on the span while it is still recording.
		ext.finish(span)
		span.End()
		// Traces are flushed before metrics. Under extended observability
		// spans are batched, so nothing has been exported until this flush;
		// flushing metrics first let a slow metrics endpoint spend the shared
		// deadline and drop the whole trace without a word.
		if err := tp.ForceFlush(ctx); err != nil && !isContextErr(err) {
			fmt.Fprintf(os.Stderr, "dtctl: otel: flush: %v\n", err)
		}
		if err := tp.Shutdown(ctx); err != nil && !isContextErr(err) {
			fmt.Fprintf(os.Stderr, "dtctl: otel: shutdown: %v\n", err)
		}
		if ext != nil {
			ext.shutdownMeter(ctx)
		}
		otel.SetTracerProvider(prevProvider)
		otel.SetTextMapPropagator(prevPropagator)
		otel.SetErrorHandler(prevErrorHandler)
	}

	return spanCtx, shutdown, exportErr
}

// Start starts the span of one embedded invocation, as a child of the span ctx
// carries, and returns the context that carries it and the function that ends
// it.
//
// It is Init for a program that runs dtctl in its own process, side by side,
// and owns that process's telemetry. Init configures the process: it installs
// a tracer provider, a propagator and an error handler, and reads OTEL_* and
// TRACEPARENT from the environment. Start configures nothing. The span comes
// from the tracer provider the host installed, so it is exported, sampled and
// propagated however the host decided, and it joins the host's trace. A host
// that installed no provider gets a non-recording span, which still carries
// the trace in ctx, if any, to every request through the host's propagator.
//
// The span is SpanKindInternal: the host's request is the server span and the
// calls to the Dynatrace API are client spans, where the host records them.
func Start(ctx context.Context, spanName string) (context.Context, func(context.Context)) {
	spanCtx, span := otel.Tracer(tracerName, trace.WithInstrumentationVersion(version.Version)).Start(ctx, spanName,
		trace.WithSpanKind(trace.SpanKindInternal),
	)
	return spanCtx, func(context.Context) { span.End() }
}

// envCarrier implements propagation.TextMapCarrier backed by environment variables,
// mapping the canonical W3C header names to TRACEPARENT / TRACESTATE.
type envCarrier struct{}

func (envCarrier) Get(key string) string {
	switch strings.ToLower(key) {
	case "traceparent":
		return os.Getenv("TRACEPARENT")
	case "tracestate":
		return os.Getenv("TRACESTATE")
	}
	return ""
}

func (envCarrier) Set(string, string) {}
func (envCarrier) Keys() []string     { return []string{"traceparent", "tracestate"} }

// tracesEndpointConfigured reports whether an OTLP traces endpoint is
// configured, by either the signal-specific variable or the generic one.
//
// Both are checked because OTEL_EXPORTER_OTLP_TRACES_ENDPOINT takes precedence
// over the generic variable per the OTLP specification, and a setup that puts a
// collector in front of the backend commonly sets only the signal-specific one
// — the generic variable carries the credential, so it is unset for child
// processes on purpose. Checking only the generic one made dtctl create no
// exporter at all in exactly those pipelines, and silently: with no exporter
// there is no export to fail, so not even -v reported anything.
func tracesEndpointConfigured() bool {
	return os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT") != "" ||
		os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != ""
}

// exportOTLP reports whether dtctl should build an OTLP exporter for one
// signal. exporterVar is that signal's OTEL_<SIGNAL>_EXPORTER variable and
// endpointConfigured whether an endpoint is set for it.
//
// dtctl's own rule — an endpoint is what turns export on — always applies; the
// standard variables can only turn a configured signal off:
//
//   - OTEL_SDK_DISABLED=true turns everything off, whatever else is set. It is
//     how a job stops its tools reporting without unpicking its configuration.
//   - OTEL_<SIGNAL>_EXPORTER=none turns that signal off even though an endpoint
//     is configured, which is how a job exports traces but not metrics. Ignoring
//     it meant dtctl reported a signal its environment had switched off.
//   - OTEL_<SIGNAL>_EXPORTER=otlp keeps the signal on, but an endpoint is still
//     required. The variable is often set globally for other tools; falling back
//     to the SDK's default localhost endpoint would make every run without a
//     local collector retry on exit for seconds. The specification allows a
//     comma-separated list, so membership is what counts, not equality.
//   - Any other value names an exporter dtctl does not build (console, zipkin),
//     so nothing is exported rather than OTLP being sent somewhere unasked.
func exportOTLP(exporterVar string, endpointConfigured bool) bool {
	if sdkDisabled() {
		return false
	}
	if v := strings.TrimSpace(os.Getenv(exporterVar)); v != "" {
		for _, name := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(name), "otlp") {
				return endpointConfigured
			}
		}
		return false
	}
	return endpointConfigured
}

// sdkDisabled reports OTEL_SDK_DISABLED=true, the specification's master
// switch. Only "true" disables; anything else, including an empty value, leaves
// the SDK on.
func sdkDisabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("OTEL_SDK_DISABLED")), "true")
}

// isContextErr returns true if err is a context.Canceled or context.DeadlineExceeded
// error (or wraps one). These are expected during shutdown when the flush timeout
// expires and should not be surfaced to the user as noisy stderr output.
func isContextErr(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}
