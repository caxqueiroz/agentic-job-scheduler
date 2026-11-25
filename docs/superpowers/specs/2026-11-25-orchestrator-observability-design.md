# Orchestrator observability: design

Status: ready for approval. Date: 2026-11-25.

## Intent

Today OpenTelemetry covers only the API: its RPCs are traced and it serves
Prometheus metrics. The orchestrator (the `RunJob` Temporal worker) emits
nothing, so a trace ends at `StartRun` and there is no view of runs across
the fleet. We want both:

- **Traces:** follow one run end to end, from the API RPC through the
  workflow to each task, to see where a slow or failed run spent its time.
- **Metrics:** dashboards and alerts across many runs (outcomes, durations,
  task failures, token use and cost) and the health of the worker itself.

This closes the orchestrator half of the "Observability" item under
"What's left" in `SPEC.md`. The Python task worker is a later step; this
work must make that step a drop-in (the same trace headers), not a redesign.

## Goals

1. One trace per run, joined across the API, `RunJob`, the orchestrator's
   own activities and the task activities it schedules.
2. Temporal SDK worker metrics (workflow task latency, activity
   failures, poller and slot health) from the orchestrator.
3. Run-level metrics: runs finished by status and trigger, run duration,
   task attempts by status and error type, tokens and cost.
4. The orchestrator serves `/metrics` the same way the API does.

## Non-goals

- Instrumenting the Python worker (next step; it will add
  `temporalio.contrib.opentelemetry.TracingInterceptor`).
- Dashboards, alert rules or a collector in the compose stack.
- Changing what the API already traces or measures.
- Exporting logs over OTLP.

## Anti-goals (a failure even if it works)

- **Non-determinism.** Nothing may change `RunJob`'s commands. Every
  recorded history in `internal/orchestrator/testdata/histories` must still
  replay, with the interceptor installed in the replayer.
- **Counting twice on replay or retry.** Metrics are never recorded in
  workflow code.
- **Leaking data.** No task inputs, outputs, errors' free text, secrets or
  personal data in span attributes or metric labels.
- **Sending data out by default.** Spans leave the process only when
  `OTEL_EXPORTER_OTLP_ENDPOINT` (or the traces variant) is set, as today.
- **Unbounded label cardinality.** No run, namespace or job IDs, job
  names or model names as metric labels.

## Constraints

- Go SDK `go.temporal.io/sdk v1.51.0`; the new module
  `go.temporal.io/sdk/contrib/opentelemetry v0.9.0` requires exactly that.
- Reuse `internal/telemetry.Setup` (global tracer and meter providers,
  Prometheus registry, OTLP only when configured).
- AGENTS.md: replay test whenever the workflow's worker setup changes;
  table-driven tests; no data sent to outside services in tests.
- PR size limit for features: 400 lines, 10 files. Hence two PRs.

## Approaches considered

- **A. Temporal's OTel interceptors plus our own run metrics (chosen).**
  Context travels in Temporal headers, so the trace joins across
  processes and the Python worker can join later. SDK metrics come from
  the contrib metrics handler. Run metrics are recorded in the index
  activities. Cost: one dependency, a replay check.
- **B. Hand-made spans and metrics in the orchestrator's activities only.**
  No dependency, but no propagation: the API, workflow and task spans never
  join, so "follow one run" is impossible. Rejected.
- **C. Metrics derived from the Postgres run index.** No workflow changes,
  but no traces at all and metrics lag by a poll interval. Rejected.

## Design

### PR 1: traces (`feat/orchestrator-otel-traces`)

- `internal/orchestrator/setup.go`: call `telemetry.Setup(ctx,
  "ajs-orchestrator")`, shut it down in the cleanup, log
  `traces_exported`.
- Build one tracing interceptor
  (`opentelemetry.NewTracingInterceptor(opentelemetry.TracerOptions{})`,
  using the global tracer provider and the W3C propagator `telemetry`
  installs) and pass it in `client.Options.Interceptors` for the
  orchestrator's client. Interceptors on the client apply to its workers.
- `internal/api/setup.go`: the same interceptor on the API's lazy client,
  so `StartWorkflow` (from `StartRun`, retry, summaries) carries the
  RPC's span context into the workflow. The scheduler's schedule-started
  runs have no parent and start their own trace; that is expected.
- Span attributes: the interceptor's defaults (workflow and activity type,
  IDs). If we add any, only `namespace_id`, `run_id` and job name; never
  inputs or outputs.
- **Error text is scrubbed (decided).** The contrib interceptor's span
  `Finish` calls `RecordError(err)` and `SetStatus(codes.Error,
  err.Error())`, and run failure messages carry task and Python exception
  text, which may hold secrets. Wrap the interceptor's tracer
  (`TracerOptions.Tracer` / its span) so a failed span records only the
  error's type (the `ApplicationError` type, else a fixed `error`) as
  status description and on the error event, never the message or a
  stack. The "why" stays in the run's failure view, which already
  redacts. A test fails a task with a message holding a synthetic secret
  and asserts it appears in no exported span.
- Replay: `TestReplayRecordedHistories` builds its replayer with the
  same interceptor (`worker.WorkflowReplayerOptions{Interceptors: ...}`)
  and all recorded histories still replay. Histories are not re-recorded.
- Tests: an in-memory span exporter (`tracetest.NewInMemoryExporter`) with
  the Temporal test environment: starting `RunJob` under a parent span
  yields workflow and activity spans that share the parent's trace ID, and
  a task activity's span carries the header a remote worker would read.
- Docs: `docs/orchestrator.md` gets an "Observability" section;
  `SPEC.md`'s "What's left" item is narrowed.

### PR 2: metrics (`feat/orchestrator-otel-metrics`)

- **Metrics endpoint.** The orchestrator gets the API's metrics listener:
  `METRICS_PORT` (default `9091`, since the API uses `9090` and both
  may share a host in local runs), serving `tel.Metrics` at `/metrics`.
  Compose exposes it like the API's.
- **SDK metrics.** `client.Options.MetricsHandler =
  opentelemetry.NewMetricsHandler(opentelemetry.MetricsHandlerOptions{})`
  on the orchestrator's client (global meter provider).
- **Run metrics**, meter `.../internal/orchestrator`, recorded in
  activities only:

  | Instrument | Kind | Labels | Recorded in |
  |---|---|---|---|
  | `ajs_runs_finished_total` | counter | `status`, `trigger` | `IndexRunFinished` |
  | `ajs_run_duration_seconds` | histogram | `status`, `trigger` | `IndexRunFinished` |
  | `ajs_task_attempts_total` | counter | `status`, `error_type` | `IndexTaskAttempt` (terminal statuses) |
  | `ajs_llm_tokens_total` | counter | `direction` (`input`/`output`) | `IndexTaskAttempt` |
  | `ajs_llm_cost_pusd_total` | counter | none | `IndexTaskAttempt` (priced calls only) |

- **Counting each run once.** `OrchestratorFinishRun` changes from
  `:execrows` to `:one ... RETURNING started_at, finished_at,
  triggered_by`. It already writes nothing once a run is terminal, so a
  row comes back only for the first terminal write: the activity records
  the run metrics only then (no row: nothing recorded). Duration is
  `finished_at - started_at` from that row; the trigger comes from the
  row too, so `RunUpdate` and the workflow do not change.
  `IndexScheduledRunFinished` records through the same path when its
  upsert ends a run.
- **Task attempts.** Recorded after `UpsertTaskRun` succeeds, for
  attempts that ran and ended: `succeeded`, `failed`, `cancelled`, timed
  out. Not counted: `skipped` (never ran) and attempts with a
  `ReusedFromRunID` (reused from an earlier run in a retry from a task,
  so counting them would count the same work again). A local-activity
  retry after a successful write can count an attempt twice; this is rare
  and accepted, unless the upsert can cheaply tell a first terminal write
  from a repeat (builder's call). *(Our call.)*
- **Error type label.** `error_type` is not bounded: the Python worker
  sends `type(exc).__name__` for unhandled exceptions and passes a task's
  own `ApplicationError` type through. The label is therefore an
  allowlist of the types ajs itself classifies (the SDK's and the
  orchestrator's own: e.g. rate limited, provider error, tool error,
  timeout, input binding error; the builder lists them from the code),
  `none` when empty, and `other` for everything else. *(Our call.)*
- **Runs that end outside the orchestrator** (a start Temporal rejected,
  a cancel before the start was confirmed, both ended by the API) and an
  index write dropped after its retries are not counted. The docs say
  so. Runs inserted already finished by `FinishScheduledRun` record a
  duration of 0 under their status. *(Our calls.)*
- Tests: table-driven tests over the activities with a manual metric
  reader (`sdkmetric.NewManualReader`): first finish records, repeat
  finish does not; tokens and cost add up; non-terminal attempts are
  ignored. A sqlc query test for the new `RETURNING`.
- Docs: metrics table in `docs/orchestrator.md`; `SPEC.md` updated to say
  the orchestrator is covered and the Python worker is what remains.

## Left to the builder

- Exact span names and any extra attributes, within the rules above.
- Histogram buckets for run duration (runs range from seconds to days
  waiting on an approval; pick wide explicit buckets).
- Whether `SummarizeFailure` needs anything beyond what the interceptor
  gives it (it should not).
- How the in-memory exporter is wired into the existing test harness.
