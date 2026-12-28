# Observability

## Distributed Tracing (W3C Trace Context)

dtctl uses the [OpenTelemetry](https://opentelemetry.io/) SDK to create and export traces. dtctl exports spans directly via OTLP before the process exits. W3C Trace Context headers (`traceparent` / `tracestate`) are propagated on every HTTP request to Dynatrace APIs, so CLI invocations can participate in existing distributed traces.

### How it works

| Scenario                                  | Behaviour                                                                                                |
| ----------------------------------------- | -------------------------------------------------------------------------------------------------------- |
| `TRACEPARENT` is **not set**              | dtctl creates a new root span with a random trace-id                                                     |
| `TRACEPARENT` **is set**                  | dtctl inherits the trace-id and starts a child span — this invocation becomes part of the caller's trace |
| `TRACESTATE` **is set**                   | forwarded as-is alongside `traceparent`                                                                  |
| `TRACEPARENT` is **malformed**            | silently ignored per W3C spec; a new root span is created                                                |
| An OTLP traces endpoint **is set**        | spans are exported to it via HTTP/protobuf                                                               |
| No OTLP traces endpoint                   | trace context is still generated and forwarded (no network export)                                       |

Either `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` or `OTEL_EXPORTER_OTLP_ENDPOINT` configures the export. The signal-specific one takes precedence, per the OTLP specification — a setup that puts a collector in front of the backend commonly sets only that, because the generic variable carries the credential and is deliberately kept out of child processes.

The standard exporter-selection variables decide when they are set, and the endpoint rule above applies only when they are not:

| Variable                                 | Effect                                                                                   |
| ---------------------------------------- | ---------------------------------------------------------------------------------------- |
| `OTEL_SDK_DISABLED=true`                 | nothing is exported, whatever else is set                                                |
| `OTEL_TRACES_EXPORTER=none`              | no spans are exported even with an endpoint configured                                   |
| `OTEL_TRACES_EXPORTER=otlp`              | spans are exported; with no endpoint set, the SDK's default (`http://localhost:4318`) applies |
| `OTEL_METRICS_EXPORTER`                  | the same, for the metrics of extended observability                                      |

Trace context is generated and forwarded on API requests either way: switching export off stops dtctl reporting, not participating in a caller's trace.

A span is named by the command that ran, such as `dtctl get workflows` or `dtctl query`. Arguments (a query, an id, a path) never appear in span names, since spans go wherever the traces are exported.

### Export spans to Dynatrace via OTLP

Set the standard OpenTelemetry environment variables. The Dynatrace OTLP ingest endpoint accepts spans directly:

```sh
export OTEL_EXPORTER_OTLP_ENDPOINT="https://{your-env-id}.live.dynatrace.com/api/v2/otlp"
export OTEL_EXPORTER_OTLP_HEADERS="Authorization=Api-Token dt0c01.YOUR_TOKEN"
export OTEL_SERVICE_NAME="my-pipeline"   # optional, defaults to "dtctl"
dtctl get workflows
```

> **Token scopes required:** `openTelemetryTrace.ingest`

### Propagate from a CI/CD pipeline

Set `TRACEPARENT` from the pipeline's own trace context so dtctl calls appear as child spans in your build trace:

```sh
export TRACEPARENT="00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
dtctl get workflows   # carries the same trace-id, new child span-id
```

GitHub Actions example:

```yaml
- name: Query workflows
  env:
    TRACEPARENT: ${{ env.PIPELINE_TRACEPARENT }}
    OTEL_EXPORTER_OTLP_ENDPOINT: https://${{ vars.DT_ENV_ID }}.live.dynatrace.com/api/v2/otlp
    OTEL_EXPORTER_OTLP_HEADERS: Authorization=Api-Token ${{ secrets.DT_OTLP_TOKEN }}
  run: dtctl get workflows
```

### Environment variables

| Variable                      | Description                                                                                          |
| ----------------------------- | ---------------------------------------------------------------------------------------------------- |
| `TRACEPARENT`                 | W3C traceparent to inherit (`version-traceId-parentId-flags`)                                        |
| `TRACESTATE`                  | W3C tracestate to forward alongside traceparent                                                      |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | OTLP HTTP endpoint to export spans to (e.g. Dynatrace ingest URL)                                    |
| `OTEL_EXPORTER_OTLP_HEADERS`  | HTTP headers for the OTLP exporter, comma-separated `key=value` (e.g. `Authorization=Api-Token ...`) |
| `OTEL_SERVICE_NAME`           | Service name in the trace (default: `dtctl`)                                                         |
| `DTCTL_EXTENDED_OBSERVABILITY` | Per-request spans, metrics and query cost (see below). Off unless set to something other than `0`, `false`, `no` or `off` |

All other standard `OTEL_*` environment variables (e.g. `OTEL_RESOURCE_ATTRIBUTES`) are also passed through to the OTel SDK automatically.

## Extended observability

```sh
export DTCTL_EXTENDED_OBSERVABILITY=1
```

By default an invocation is one span, and every request it sends carries that
one span's context. That places a dtctl run inside a pipeline's trace and no
more: a command that paginates, polls or resolves a name by lookup makes
several requests, and one span cannot say which of them was slow, which was
retried, or what any of them cost.

With extended observability on:

- **Each request to the environment is its own client span**, under the
  invocation's span, from the instrumented HTTP transport.
- **The invocation span becomes `internal`** instead of `client`. A client span
  is one outgoing request; the invocation span is the parent of every request
  the run makes, which is what `internal` describes.
- **The DQL scan volume the environment reports is summed onto the invocation
  span** — `dtctl.query.count`, `dtctl.query.failed.count`,
  `dtctl.query.scanned_bytes`, `dtctl.query.scanned_records`,
  `dtctl.query.scanned_data_points` — so a trace shows what a run cost. The
  attributes are absent on a run that executed no query. This is the same
  measurement `dtctl usage` tallies locally and is independent of it: either can
  be on without the other.
- **Metrics are exported** when an OTLP metrics endpoint is configured: the
  standard HTTP client metrics, plus `dtctl.invocation.duration` (by command and
  exit code) and the query cost counters. Delta temporality is the default,
  because cumulative counters from a process that lives for a second describe
  nothing; `OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE` overrides it.

> **Subject to change.** The span attributes, metric names and dimensions of
> extended observability are not yet a contract and may change between releases.

Two things to know before turning it on. One invocation becomes a small tree of
spans rather than a single span, so a pipeline that already collects dtctl
traces will see more of them. And the per-request spans carry the standard HTTP
semantic-convention attributes, which include the request URL — so a resource id
in a path reaches wherever traces are exported. Query parameter values are
replaced with `REDACTED` in `url.full`, since they can carry tokens and filter
values. Span *names* stay free of
identifiers, as everywhere else in dtctl.

It is an environment variable rather than a flag because the case it exists for
is a pipeline, which configures observability once for the job and cannot
retrofit a flag onto every dtctl call inside it.

### Embedding dtctl (`pkg/engine`)

A program that runs dtctl in its own process with `engine.WithConcurrentExecution` owns that process's telemetry:

- Each invocation's span is a child of the span on the context passed to `Execute`, and is recorded by the tracer provider the program installed (`otel.SetTracerProvider`). dtctl installs nothing and reads none of the variables above.
- Every request to the Dynatrace API carries the program's trace through the program's propagator (`otel.SetTextMapPropagator`), and has the invocation's span and the program's baggage on its context, so a transport instrumented with OpenTelemetry (passed with `engine.WithTransport`) records each call as a child of the invocation's span.
- A failed invocation's span records only that it failed, not the error message, which can carry what the user typed or the API returned.
- A program that installs no tracer provider gets no spans from dtctl, and one that installs no propagator sends no `traceparent` header.

A serialized engine (without `WithConcurrentExecution`) traces like the CLI, from the variables above. When each run ends it puts back the tracer provider, propagator and error handler the program had installed. A program that had installed none stays on OpenTelemetry's defaults, which bind once per process to the first ones set, so from then on they forward to the run's: its spans are still dropped, but its propagator sends `traceparent` and its error handler is dtctl's. Telemetry the program installs later still takes effect; to avoid the forwarding, install it before the first run.
