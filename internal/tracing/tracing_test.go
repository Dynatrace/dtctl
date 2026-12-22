package tracing

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/Dynatrace/dtctl/internal/version"
)

// resetOTelGlobals restores the global OTel tracer provider and propagator to
// no-op defaults so that tests that call Init do not leak state into subsequent
// tests.  Call this in a defer or cleanup after every Init call.
func resetOTelGlobals(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		otel.SetTracerProvider(noop.NewTracerProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	})
}

// Tests set global OTel state via Init — do not run in parallel.

func TestInit_NoParent(t *testing.T) {
	t.Setenv("TRACEPARENT", "")
	t.Setenv("TRACESTATE", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	resetOTelGlobals(t)

	ctx, shutdown, err := Init(context.Background(), "dtctl test", []string{"test"}, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer shutdown(context.Background())

	span := trace.SpanFromContext(ctx)
	sc := span.SpanContext()
	if !sc.IsValid() {
		t.Error("expected a valid span context")
	}
	if !sc.TraceID().IsValid() {
		t.Error("trace ID must not be zero")
	}
	if !sc.SpanID().IsValid() {
		t.Error("span ID must not be zero")
	}
	if !sc.IsSampled() {
		t.Error("span must be sampled (AlwaysSample)")
	}
}

func TestInit_InheritsTraceID(t *testing.T) {
	t.Setenv("TRACEPARENT", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	t.Setenv("TRACESTATE", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	resetOTelGlobals(t)

	ctx, shutdown, err := Init(context.Background(), "dtctl test", []string{"test"}, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer shutdown(context.Background())

	sc := trace.SpanFromContext(ctx).SpanContext()
	if !sc.IsValid() {
		t.Fatal("expected valid span context")
	}

	want := "4bf92f3577b34da6a3ce929d0e0e4736"
	if got := sc.TraceID().String(); got != want {
		t.Errorf("TraceID = %q, want %q (inherited from TRACEPARENT)", got, want)
	}
	// This span is a child — its span ID must differ from the parent's.
	if sc.SpanID().String() == "00f067aa0ba902b7" {
		t.Error("SpanID must be a new child span, not the parent's")
	}
}

func TestInit_InvalidParent_Graceful(t *testing.T) {
	// The W3C propagator ignores invalid traceparent values per spec.
	t.Setenv("TRACEPARENT", "not-a-valid-value")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	resetOTelGlobals(t)

	ctx, shutdown, err := Init(context.Background(), "dtctl test", []string{"test"}, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer shutdown(context.Background())

	sc := trace.SpanFromContext(ctx).SpanContext()
	if !sc.IsValid() {
		t.Error("expected valid span context after graceful fallback for invalid TRACEPARENT")
	}
}

func TestInit_TraceStatePropagated(t *testing.T) {
	t.Setenv("TRACEPARENT", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	t.Setenv("TRACESTATE", "vendor=value")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	resetOTelGlobals(t)

	ctx, shutdown, err := Init(context.Background(), "dtctl test", []string{"test"}, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer shutdown(context.Background())

	sc := trace.SpanFromContext(ctx).SpanContext()
	if sc.TraceState().Len() == 0 {
		t.Error("expected TraceState to be propagated from TRACESTATE env var")
	}
}

func TestInit_NoOTLPEndpoint_NoError(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	// The signal-specific variable configures an exporter too, so a developer
	// shell that carries it must not decide what this test exercises.
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("OTEL_SERVICE_NAME", "")
	resetOTelGlobals(t)

	_, shutdown, err := Init(context.Background(), "dtctl test", nil, 0)
	defer shutdown(context.Background())
	if err != nil {
		t.Errorf("unexpected error when OTLP endpoint is not set: %v", err)
	}
}

// TestTracesEndpointConfigured pins that the signal-specific variable counts.
// A collector-based setup sets only that one — the generic variable carries the
// credential and is unset for child processes on purpose — and dtctl used to
// create no exporter at all in exactly those pipelines.
func TestTracesEndpointConfigured(t *testing.T) {
	for _, tc := range []struct {
		name            string
		generic, traces string
		want            bool
	}{
		{"neither", "", "", false},
		{"generic only", "http://localhost:4318", "", true},
		{"signal-specific only", "", "http://localhost:4318/v1/traces", true},
		{"both", "http://localhost:4318", "http://localhost:4318/v1/traces", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", tc.generic)
			t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", tc.traces)
			if got := tracesEndpointConfigured(); got != tc.want {
				t.Errorf("tracesEndpointConfigured() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestExportOTLP covers the standard exporter-selection variables: they decide
// when set, and dtctl's own rule — an endpoint turns export on — applies only
// when they are not.
func TestExportOTLP(t *testing.T) {
	for _, tc := range []struct {
		name               string
		disabled, sel      string
		endpointConfigured bool
		want               bool
	}{
		{name: "unset, no endpoint", want: false},
		{name: "unset, endpoint", endpointConfigured: true, want: true},
		{name: "none wins over an endpoint", sel: "none", endpointConfigured: true, want: false},
		{name: "none without an endpoint", sel: "none", want: false},
		{name: "otlp without an endpoint exports nothing", sel: "otlp", want: false},
		{name: "otlp with an endpoint", sel: "otlp", endpointConfigured: true, want: true},
		{name: "case and spacing", sel: " OTLP ", endpointConfigured: true, want: true},
		{name: "a list containing otlp", sel: "console,otlp", endpointConfigured: true, want: true},
		{name: "a list without otlp", sel: "console,zipkin", endpointConfigured: true, want: false},
		{name: "an exporter dtctl does not build", sel: "console", endpointConfigured: true, want: false},
		{name: "SDK disabled beats everything", disabled: "true", sel: "otlp", endpointConfigured: true, want: false},
		{name: "SDK disabled is only true", disabled: "1", sel: "otlp", endpointConfigured: true, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("OTEL_SDK_DISABLED", tc.disabled)
			t.Setenv("OTEL_TRACES_EXPORTER", tc.sel)
			if got := exportOTLP("OTEL_TRACES_EXPORTER", tc.endpointConfigured); got != tc.want {
				t.Errorf("exportOTLP(endpointConfigured=%v) = %v, want %v", tc.endpointConfigured, got, tc.want)
			}
		})
	}
}

// TestInit_ExporterNoneExportsNothing is the end of that rule on the real
// entry point: an endpoint is configured and the signal is switched off, so no
// exporter is built and Init still succeeds.
func TestInit_ExporterNoneExportsNothing(t *testing.T) {
	t.Setenv("OTEL_SDK_DISABLED", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1/v1/traces")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	t.Setenv("OTEL_TRACES_EXPORTER", "none")
	t.Setenv("OTEL_SERVICE_NAME", "")
	resetOTelGlobals(t)

	ctx, shutdown, err := Init(context.Background(), "dtctl test", nil, 0)
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	defer shutdown(context.Background())
	// The span context is still generated and still propagated; only the
	// export is off.
	if !trace.SpanFromContext(ctx).SpanContext().IsValid() {
		t.Error("no valid span context, want one even with export switched off")
	}
}

// installHostTelemetry installs a recording tracer provider, a propagator and
// an error handler as a host program would, and restores no-op defaults after
// the test.
func installHostTelemetry(t *testing.T) (*tracetest.SpanRecorder, *sdktrace.TracerProvider, *[]error) {
	t.Helper()
	resetOTelGlobals(t)
	t.Cleanup(func() { otel.SetErrorHandler(otel.ErrorHandlerFunc(func(error) {})) })

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	handled := &[]error{}
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { *handled = append(*handled, err) }))
	return recorder, provider, handled
}

func TestStart_IsChildOfContextSpan(t *testing.T) {
	recorder, provider, _ := installHostTelemetry(t)

	hostCtx, hostSpan := provider.Tracer("host").Start(context.Background(), "host request")
	ctx, end := Start(hostCtx, "dtctl get buckets")
	if got := trace.SpanFromContext(ctx).SpanContext(); got.TraceID() != hostSpan.SpanContext().TraceID() {
		t.Errorf("trace id = %s, want the host's %s", got.TraceID(), hostSpan.SpanContext().TraceID())
	}
	end(context.Background())
	hostSpan.End()

	var found bool
	for _, s := range recorder.Ended() {
		if s.Name() != "dtctl get buckets" {
			continue
		}
		found = true
		if s.Parent().SpanID() != hostSpan.SpanContext().SpanID() {
			t.Errorf("parent span = %s, want the host's %s", s.Parent().SpanID(), hostSpan.SpanContext().SpanID())
		}
		if s.SpanKind() != trace.SpanKindInternal {
			t.Errorf("span kind = %s, want internal", s.SpanKind())
		}
		if got := s.InstrumentationScope(); got.Name != "dtctl" || got.Version != version.Version {
			t.Errorf("instrumentation scope = %s %s, want dtctl %s", got.Name, got.Version, version.Version)
		}
	}
	if !found {
		t.Fatal("the invocation's span was not recorded by the host's provider")
	}
}

// TestStart_LeavesHostTelemetryAlone: unlike Init, Start installs nothing and
// reads no environment variable, so the host's provider, propagator and error
// handler stay in place and a TRACEPARENT in the process does not re-parent
// the span.
func TestStart_LeavesHostTelemetryAlone(t *testing.T) {
	t.Setenv("TRACEPARENT", "00-11111111111111111111111111111111-2222222222222222-01")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1")
	_, provider, handled := installHostTelemetry(t)

	hostCtx, hostSpan := provider.Tracer("host").Start(context.Background(), "host request")
	defer hostSpan.End()
	ctx, end := Start(hostCtx, "dtctl get buckets")
	end(context.Background())

	if otel.GetTracerProvider() != provider {
		t.Error("Start replaced the host's tracer provider")
	}
	if otel.GetTextMapPropagator() != (propagation.TraceContext{}) {
		t.Error("Start replaced the host's propagator")
	}
	otel.Handle(errors.New("probe"))
	if len(*handled) != 1 {
		t.Error("Start replaced the host's error handler")
	}
	if got := trace.SpanFromContext(ctx).SpanContext().TraceID(); got != hostSpan.SpanContext().TraceID() {
		t.Errorf("trace id = %s, want the host's, not TRACEPARENT's", got)
	}
}

// TestStart_WithoutHostProviderKeepsTrace: a host that installed no provider
// records nothing, but the trace on its context still reaches the requests.
func TestStart_WithoutHostProviderKeepsTrace(t *testing.T) {
	resetOTelGlobals(t)
	otel.SetTracerProvider(noop.NewTracerProvider())

	traceID, _ := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	spanID, _ := trace.SpanIDFromHex("00f067aa0ba902b7")
	hostCtx := trace.ContextWithRemoteSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID, SpanID: spanID, TraceFlags: trace.FlagsSampled, Remote: true,
	}))

	ctx, end := Start(hostCtx, "dtctl get buckets")
	defer end(context.Background())
	if got := trace.SpanFromContext(ctx).SpanContext().TraceID(); got != traceID {
		t.Errorf("trace id = %s, want the host's %s", got, traceID)
	}
}

// TestInit_RestoresHostTelemetry: a serialized run in a host program calls
// Init, which installs its own provider, propagator and error handler for the
// run. Its shutdown puts back the host's, so the host is not left with a
// shut-down provider that drops every later span.
func TestInit_RestoresHostTelemetry(t *testing.T) {
	t.Setenv("TRACEPARENT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	_, provider, handled := installHostTelemetry(t)

	_, shutdown, err := Init(context.Background(), "dtctl get buckets", []string{"get", "buckets"}, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if otel.GetTracerProvider() == provider {
		t.Fatal("Init did not install its own provider for the run")
	}
	shutdown(context.Background())

	if otel.GetTracerProvider() != provider {
		t.Error("the host's tracer provider was not restored")
	}
	if otel.GetTextMapPropagator() != (propagation.TraceContext{}) {
		t.Error("the host's propagator was not restored")
	}
	otel.Handle(errors.New("probe"))
	if len(*handled) != 1 {
		t.Error("the host's error handler was not restored")
	}
}

// pristineEnv marks the child process TestInit_PristineProcessHostInstallsLater
// re-runs itself in: OTel's defaults bind once per process, so a pristine
// state cannot be had in this one.
const pristineEnv = "DTCTL_TRACING_TEST_PRISTINE"

// TestInit_PristineProcessHostInstallsLater covers a host that had installed
// no telemetry before a serialized run. OTel binds its default provider and
// propagator to the first ones set, so after Init's shutdown those defaults
// still forward to the run's (see OBSERVABILITY.md). What a host relies on
// still holds: telemetry it installs afterwards takes effect, and an embedded
// invocation's span is recorded by it.
func TestInit_PristineProcessHostInstallsLater(t *testing.T) {
	if os.Getenv(pristineEnv) != "1" {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		child := exec.Command(self, "-test.run=^TestInit_PristineProcessHostInstallsLater$", "-test.count=1")
		child.Env = append(os.Environ(), pristineEnv+"=1", "OTEL_EXPORTER_OTLP_ENDPOINT=", "TRACEPARENT=")
		if out, err := child.CombinedOutput(); err != nil {
			t.Fatalf("pristine run failed: %v\n%s", err, out)
		}
		return
	}

	// A serialized run in a process where nothing was installed.
	_, shutdown, err := Init(context.Background(), "dtctl get buckets", []string{"get", "buckets"}, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	shutdown(context.Background())

	// The host installs its telemetry after the run.
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	defer func() { _ = provider.Shutdown(context.Background()) }()
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	if otel.GetTracerProvider() != provider || otel.GetTextMapPropagator() != (propagation.TraceContext{}) {
		t.Fatal("telemetry installed after a serialized run did not take effect")
	}

	hostCtx, hostSpan := provider.Tracer("host").Start(context.Background(), "host request")
	_, end := Start(hostCtx, "dtctl get buckets")
	end(context.Background())
	hostSpan.End()
	var recorded bool
	for _, s := range recorder.Ended() {
		if s.Name() == "dtctl get buckets" && s.Parent().SpanID() == hostSpan.SpanContext().SpanID() {
			recorded = true
		}
	}
	if !recorded {
		t.Error("an embedded span after a serialized run was not recorded by the host's provider")
	}
}
