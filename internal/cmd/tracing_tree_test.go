package cmd

import (
	"bytes"
	"context"
	"testing"

	"github.com/spf13/cobra"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/stability"
)

// TestConcurrentCommandRunsUnderItsSpan: a concurrent invocation's command
// runs on the context that carries the invocation's span, not the host's. The
// requests dtctl's own client sends get the span either way (bindTraceContext);
// this is for everything else that reads cmd.Context(), such as a client built
// outside newClientFromConfig or a span a command starts itself. Every command
// of the tree is rebound, not only root: a per-invocation tree binds each
// command's context when it is built.
func TestConcurrentCommandRunsUnderItsSpan(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(noop.NewTracerProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
		_ = provider.Shutdown(context.Background())
	})

	hostCtx, hostSpan := provider.Tracer("host").Start(context.Background(), "host request")
	defer hostSpan.End()
	var stdout, stderr bytes.Buffer
	inv := &invocation{
		concurrent: true,
		caps:       AllCapabilities(),
		session: &Session{
			EnvironmentURL: "https://tenant.example.invalid",
			Token:          "dt0c01.T.T",
			MinStability:   config.StabilityExperimental,
		},
		stdout: output.NewStdoutRecorder(&stdout),
		stderr: &stderr,
	}
	ctx := withInvocation(hostCtx, inv)
	tree := newCommandTree(ctx)

	// A nested command, so that rebinding root alone would not do.
	var ran context.Context
	group := &cobra.Command{Use: "probe"}
	leaf := &cobra.Command{
		Use: "context",
		RunE: func(c *cobra.Command, _ []string) error {
			ran = c.Context()
			return nil
		},
	}
	stability.MarkStable(group)
	stability.MarkStable(leaf)
	group.AddCommand(leaf)
	tree.root.AddCommand(group)
	walkCommands(group, func(c *cobra.Command) { c.SetContext(ctx) })

	if code := executeTree(tree.root, tree.get, []string{"probe", "context"}); code != 0 {
		t.Fatalf("exit code = %d; stderr: %s", code, stderr.String())
	}
	if ran == nil {
		t.Fatal("the probe command did not run")
	}

	var invocationSpan sdktrace.ReadOnlySpan
	for _, s := range recorder.Ended() {
		if s.Name() == "dtctl probe context" {
			invocationSpan = s
		}
	}
	if invocationSpan == nil {
		t.Fatal("no span was recorded for the invocation")
	}
	if got := trace.SpanContextFromContext(ran).SpanID(); got != invocationSpan.SpanContext().SpanID() {
		t.Errorf("the command ran under span %s, want the invocation's %s (the host's is %s)",
			got, invocationSpan.SpanContext().SpanID(), hostSpan.SpanContext().SpanID())
	}
	if current(ran) != inv {
		t.Error("the command's context lost the invocation")
	}
}
