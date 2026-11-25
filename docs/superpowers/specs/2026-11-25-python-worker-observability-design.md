# Python worker observability: design

Status: approved in conversation. Date: 2026-11-25.

## Intent

Close the last observability gap in `SPEC.md`: the Python worker (`ajs
worker`, and the explainer worker) has no traces and no metrics. With the
orchestrator already traced and measured, a run's trace stops where a task
is scheduled; the task's own work, and the worker's health, are invisible.

## Goals

1. Each task activity's span joins the run's trace (the `_tracer-data`
   header the Go side writes), and spans job code creates nest under it.
2. The worker serves Prometheus `/metrics` with Temporal's SDK metrics
   (activity latency and failures, slots, pollers).
3. Failed spans leave the process with only the error type: no message,
   no stack trace, including spans job code creates.

## Non-goals

- Per-task counts, tokens and cost: the orchestrator already counts them
  once; the worker must not count them again.
- OTLP metrics or logs export; dashboards.

## Anti-goals

- `pip install ajs` pulling in gRPC: OpenTelemetry stays optional.
- Error text, task inputs or outputs in exported spans.
- Anything leaving the host by default: spans are exported only when
  `OTEL_EXPORTER_OTLP_ENDPOINT` (or the traces variant) is set.

## Approaches

- **Chosen:** Temporal's `TracingInterceptor`
  (`temporalio.contrib.opentelemetry`) on the worker's client, an OTLP
  exporter wrapped by a scrubbing exporter, and the Temporal runtime's
  built-in Prometheus endpoint. OpenTelemetry packages are an optional
  extra, `ajs[otel]`, installed in the worker image.
- **Wrapping spans** (as the Go side does): rejected. The OTel Python SDK
  records the exception's message and stack inside the span itself, and
  the interceptor writes `"<Type>: <message>"` as the status; only the
  exporter sees every span, the job's own included.
- **`OpenTelemetryPlugin`** (Temporal's newer integration): its gains are
  for workflow spans; the Python workers run only activities.
- **OTel as a required dependency:** rejected by the user (job authors
  would pull in gRPC).

## Design

- `ajs.telemetry` (new module, imports OpenTelemetry lazily):
  - `setup_tracing(service: str) -> Tracing | None`: `None` when no OTLP
    endpoint is set; raises a clear error when one is set but the extra
    is missing (`pip install 'ajs[otel]'`). Otherwise installs a global
    `TracerProvider` (resource `service.name`) with a `BatchSpanProcessor`
    over `ScrubbingSpanExporter(OTLPSpanExporter())`, and returns the
    interceptors to pass to `Client.connect` plus a `shutdown()`.
  - `ScrubbingSpanExporter(inner)`: exports a copy of each span whose
    status description is the error type only (the text before `": "`,
    else `error`), and whose `exception` events keep only
    `exception.type`. Other events and attributes pass through.
  - `runtime_with_metrics(port: int | None) -> Runtime | None`: a
    `Runtime(telemetry=TelemetryConfig(metrics=PrometheusConfig(
    bind_address=f"0.0.0.0:{port}", counters_total_suffix=True)))`, or
    `None` (default runtime) when `port` is `None`.
- Worker: `AJS_METRICS_PORT` (default unset: no endpoint, as today;
  compose sets 9092), `Config.metrics_port`. `connect_temporal` passes
  `interceptors` and `runtime`. The "worker started" log line gains
  `traces_exported` and `metrics_port`. The explainer does the same
  (compose: 9093 is not needed; it gets tracing only).
- Packaging: `[project.optional-dependencies] otel = [opentelemetry-api,
  opentelemetry-sdk, opentelemetry-exporter-otlp-proto-grpc]`, also in the
  dev group; the worker image installs `.[otel]`.
- Tests: the scrubbing exporter on real SDK spans (an app error, a plain
  exception with a synthetic secret, a benign span); `setup_tracing`
  without an endpoint returns `None`, with one and the extra missing
  raises; and one integration test on a local Temporal dev server
  (skipped with `AJS_TEMPORAL=skip`): a client span starts a test
  workflow that runs an ajs task activity which fails with a synthetic
  secret and opens its own span; every exported span shares the trace,
  the task's span is under the activity span, and no span contains the
  secret.
- Docs: `docs/writing-jobs.md` or `docs/deploying.md` (worker section),
  `docs/orchestrator.md` observability note updated, `SPEC.md` "What's
  left" emptied of observability.
