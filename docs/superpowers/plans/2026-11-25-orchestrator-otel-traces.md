# Orchestrator traces (PR 1) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** One OpenTelemetry trace per run, from the API's RPC through `RunJob` to each task activity, with error text scrubbed from every span.

**Architecture:** A single constructor in `internal/telemetry` builds Temporal's contrib tracing interceptor around a span starter that strips error messages. The API's and the orchestrator's Temporal clients both install it; workers inherit it from their client. The orchestrator also calls `telemetry.Setup` so it has a tracer provider and OTLP export when configured.

**Tech Stack:** Go, `go.temporal.io/sdk v1.51.0`, `go.temporal.io/sdk/contrib/opentelemetry v0.9.0`, `go.opentelemetry.io/otel v1.47.0` (+ `sdk/trace/tracetest`).

**Spec:** `docs/superpowers/specs/2026-11-25-orchestrator-observability-design.md` (section "PR 1: traces").

## Global Constraints

- Branch `feat/orchestrator-otel-traces`, one PR against `main`, at most 400 changed lines and 10 files excluding `go.sum` and the docs under `docs/superpowers/`.
- Add `go.temporal.io/sdk/contrib/opentelemetry v0.9.0` (it requires exactly `go.temporal.io/sdk v1.51.0`; do not bump the SDK).
- Spans leave the process only when `OTEL_EXPORTER_OTLP_ENDPOINT` or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` is set (unchanged `telemetry.Setup` behaviour).
- No span may carry an error message, stack trace, task input or task output. Allowed extra attributes: `namespace_id`, `run_id`, job name.
- `RunJob`'s commands do not change. Recorded histories are not re-recorded.
- Tests use synthetic data only, and no exporter that sends anything over the network.
- Go style per AGENTS.md: `log/slog`, wrapped errors, table-driven tests.

## Review Focus

1. A failing `RunJob` whose failure message holds task error text: the `RunWorkflow` span's status description and events must hold only the error kind. Pinned in Task 3.
2. A Temporal `TimeoutError` or `CanceledError` (not an `ApplicationError`): the kind is `Timeout` / `Cancelled`, never the message. Pinned in Task 1.
3. A successful span or a benign error: no status change and no exception event added by the wrapper (pass-through). Pinned in Task 1.
4. In-flight runs started before this deploy carry no tracing header: they must still run and replay. Pinned in Task 2 (replay with the interceptor).
5. No OTLP endpoint configured (the default): the orchestrator starts, logs `traces_exported=false`, and exports nothing. Pinned in Task 2.

---

### Task 1: Scrubbing tracing interceptor in `internal/telemetry`

**Files:**
- Create: `internal/telemetry/temporal.go`
- Test: `internal/telemetry/temporal_test.go`
- Modify: `go.mod`, `go.sum`

**Interfaces:**
- Produces:
  - `func NewTemporalTracing(tp trace.TracerProvider) (interceptor.Interceptor, error)` — the contrib interceptor (`opentelemetry.NewTracingInterceptor`) with `TracerOptions{Tracer: tp.Tracer("github.com/caxqueiroz/agentic-job-scheduler/temporal"), SpanStarter: scrubbingStarter}`. Production callers pass `otel.GetTracerProvider()`.
  - unexported `func errorKind(err error) string`: `*temporal.ApplicationError` → its `Type()` (or `"ApplicationError"` when empty); `*temporal.TimeoutError` → `"Timeout"`; `*temporal.CanceledError` → `"Cancelled"`; anything else → `"error"`. Use `errors.As`, application error checked first.
  - unexported `scrubbedSpan struct { trace.Span; kind string }` (pointer receiver):
    - `RecordError(err, ...)`: nil → no-op; else remember `kind = errorKind(err)` and call `s.Span.AddEvent("exception", trace.WithAttributes(attribute.String("exception.type", kind)))`. Never call the wrapped `RecordError` (it would add the message), and drop the caller's options (they may ask for a stack trace).
    - `SetStatus(code, _)`: for `codes.Error`, call the wrapped `SetStatus(codes.Error, kind)` (`"error"` if no kind was recorded); other codes pass through with an empty description.
  - `scrubbingStarter(ctx, t, name, opts...) trace.Span` returns `&scrubbedSpan{Span: span}` from `t.Start`.

- [ ] **Step 1: Add the dependency**

Run: `go get go.temporal.io/sdk/contrib/opentelemetry@v0.9.0 && go mod tidy`
Expected: `go.mod` lists it; `git diff go.mod` shows no change to `go.temporal.io/sdk`.

- [ ] **Step 2: Write the failing tests** in `temporal_test.go` (package `telemetry`), with `tracetest.NewSpanRecorder()` on an `sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))`:

`TestErrorKind` (table):
| err | want |
|---|---|
| `temporal.NewApplicationError("token sk-synthetic-123 leaked", "ToolError")` | `ToolError` |
| `temporal.NewApplicationError("boom", "")` | `ApplicationError` |
| `fmt.Errorf("wrap: %w", temporal.NewApplicationError("x", "RateLimited"))` | `RateLimited` |
| `temporal.NewTimeoutError(enumspb.TIMEOUT_TYPE_START_TO_CLOSE, nil)` | `Timeout` |
| `temporal.NewCanceledError()` | `Cancelled` |
| `errors.New("password=synthetic")` | `error` |

`TestScrubbedSpan` (table): start a span with `scrubbingStarter`, then do what contrib's `Finish` does (`RecordError(err)`, `SetStatus(codes.Error, err.Error())` when err non-nil, `End()`), then read `rec.Ended()[0]`:
- `"app error"`: err = `temporal.NewApplicationError("secret sk-synthetic-123", "ToolError")` → `Status() == {codes.Error, "ToolError"}`; exactly one event, named `exception`, with attribute `exception.type=ToolError` and no `exception.message` or `exception.stacktrace`.
- `"plain error"`: `errors.New("password=synthetic")` → status description `error`.
- `"no error"`: `RecordError(nil)`, no `SetStatus` → `Status().Code == codes.Unset`, no events.
- every case: `fmt.Sprintf("%+v", span)` does not contain `synthetic`.

- [ ] **Step 3: Run them to see them fail**

Run: `go test ./internal/telemetry -run 'TestErrorKind|TestScrubbedSpan' -v`
Expected: FAIL, `undefined: errorKind` / `scrubbingStarter`.

- [ ] **Step 4: Implement `temporal.go`** per the Interfaces block. Package comment unchanged; doc comments on the exported function say why the messages are stripped (task errors may hold secrets; the failure view keeps the "why").

- [ ] **Step 5: Run the tests**

Run: `go test ./internal/telemetry -v && golangci-lint run ./internal/telemetry/...`
Expected: PASS, no lint findings.

- [ ] **Step 6: Commit**

```bash
git add go.mod go.sum internal/telemetry/temporal.go internal/telemetry/temporal_test.go
git commit -m "feat(telemetry): Temporal tracing interceptor that keeps error text out of spans"
```

---

### Task 2: Orchestrator: telemetry, interceptor, replay

**Files:**
- Modify: `internal/orchestrator/setup.go` (`Setup`, `startWorker`, `tryStartWorker`)
- Modify: `internal/orchestrator/replay_test.go` (`TestReplayRecordedHistories`)

**Interfaces:**
- Consumes: `telemetry.Setup(ctx, service string) (*telemetry.Telemetry, error)`, `(*Telemetry).Shutdown(ctx) error`, `.TracesExported bool`; `telemetry.NewTemporalTracing` (Task 1).
- Produces: `tryStartWorker(ctx, cfg, acts, logger, interceptors []interceptor.ClientInterceptor)` and `startWorker(..., interceptors)` gain the trailing parameter; `client.Options.Interceptors` is set from it.

- [ ] **Step 1: Make the replay test install the interceptor (it must keep passing)**

In `TestReplayRecordedHistories`, build `tr, err := telemetry.NewTemporalTracing(sdktrace.NewTracerProvider())` once, and replace `worker.NewWorkflowReplayer()` with `worker.NewWorkflowReplayerWithOptions(worker.WorkflowReplayerOptions{Interceptors: []interceptor.WorkerInterceptor{tr}})` (fail the test on its error).

Run: `go test ./internal/orchestrator -run TestReplayRecordedHistories -v`
Expected: PASS for every history, including the `v1/` subdirectory. If any fails, stop: the interceptor is not replay-safe and the design needs revisiting.

- [ ] **Step 2: Wire `Setup`**
  - First thing after `ServiceConfigFromEnv`: `tel, err := telemetry.Setup(ctx, "ajs-orchestrator")`.
  - `tr, err := telemetry.NewTemporalTracing(otel.GetTracerProvider())`; pass `[]interceptor.ClientInterceptor{tr}` down to `tryStartWorker`.
  - If `pgxpool.New` fails after telemetry started, shut telemetry down before returning.
  - In the returned cleanup, after `pool.Close()`: shut telemetry down with a 5 s timeout on `context.WithoutCancel(ctx)` and log `telemetry shutdown failed` at Warn on error (copy `internal/api/setup.go`'s pattern).
  - Add `"traces_exported", tel.TracesExported` to the `orchestrator ready` log line (pass the bool into `startWorker`, or log it once in `Setup`, builder's choice).

- [ ] **Step 3: Verify**

Run: `go build ./... && go test ./internal/orchestrator/... && golangci-lint run ./internal/orchestrator/...`
Expected: PASS. (The dev-server tests run when the Temporal CLI is available; otherwise they skip.)

- [ ] **Step 4: Commit**

```bash
git add internal/orchestrator/setup.go internal/orchestrator/replay_test.go
git commit -m "feat(orchestrator): set up telemetry and trace workflows and activities"
```

---

### Task 3: API client interceptor and the end-to-end trace test

**Files:**
- Modify: `internal/api/setup.go` (`Setup`, the `client.NewLazyClient` options)
- Create: `internal/orchestrator/tracing_devserver_test.go`

**Interfaces:**
- Consumes: `telemetry.NewTemporalTracing` (Task 1); dev-server helpers in `devserver_test.go`: `temporalClient(t)`, `startWorkers(t, c, spec, acts, ns, tasks) string`, `fakeStore`, `spec`, `pyTask`, `edge`, `succeed`, `testNS`, `testVersion`; `runs.WorkflowID`, `runs.WorkflowName`, `runs.WorkflowInput`.

- [ ] **Step 1: API**: in `internal/api/setup.go`, after `telemetry.Setup`, build `tr` with `telemetry.NewTemporalTracing(otel.GetTracerProvider())` and set `Interceptors: []interceptor.ClientInterceptor{tr}` on the lazy client's options. `StartRun`, retries and summaries already start workflows inside the RPC's context, so the RPC span becomes the parent.

- [ ] **Step 2: Write the test** `TestDevServerTraceJoinsRun` in `tracing_devserver_test.go`:
  - `rec := tracetest.NewSpanRecorder()`, `tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))`, `tr := telemetry.NewTemporalTracing(tp)`.
  - `c, err := client.NewClientFromExisting(temporalClient(t), client.Options{Interceptors: []interceptor.ClientInterceptor{tr}})`; close it in cleanup.
  - Spec: two tasks `fetch` → `store` (unique job name as `newDevRun` does). `fetch` succeeds; `store` fails non-retryably with `temporal.NewNonRetryableApplicationError("db password sk-synthetic-123 rejected", "ToolError", nil)`.
  - `ctx, parent := tp.Tracer("test").Start(context.Background(), "test.parent")`; `ExecuteWorkflow(ctx, ...)` with the orchestrator queue from `startWorkers(t, c, ...)`; `parent.End()`; wait for the run (it fails); `tp.ForceFlush`.
  - Assert:
    - every span in `rec.Ended()` has `parent.SpanContext().TraceID()`;
    - span names include `StartWorkflow:` + `runs.WorkflowName`, `RunWorkflow:` + `runs.WorkflowName`, and `RunActivity:` + the `fetch` task's function and the `store` task's function (match on prefix + suffix so contrib's exact separator is the only thing assumed);
    - the `RunActivity` span for `store` has `Status() == {codes.Error, "ToolError"}`;
    - no span's status description, attributes, or event attributes contain `synthetic` (walk them all).

- [ ] **Step 3: Run it**

Run: `AJS_REQUIRE_TEMPORAL=1 go test ./internal/orchestrator -run TestDevServerTraceJoinsRun -v`
Expected: PASS. If a span name assertion fails, print the names and fix the expected names, not the code.

- [ ] **Step 4: Full suite and lint**

Run: `go test ./... && golangci-lint run ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/api/setup.go internal/orchestrator/tracing_devserver_test.go
git commit -m "feat(api): carry the RPC's trace into the workflows it starts"
```

---

### Task 4: Docs and PR

**Files:**
- Modify: `docs/orchestrator.md` (new "Observability" section), `SPEC.md` ("What's left")

- [ ] **Step 1: `docs/orchestrator.md`**: an "Observability" section: one trace per run (API RPC → `StartWorkflow` → `RunWorkflow` → `StartActivity`/`RunActivity` per task; scheduled runs start their own trace); export only with `OTEL_EXPORTER_OTLP_ENDPOINT`; failed spans carry only the error kind (`ToolError`, `Timeout`, `Cancelled`, `error`), never the message: the run's failure view has the why; the Python worker joins the trace once it adds `temporalio.contrib.opentelemetry.TracingInterceptor` (same `_tracer-data` header). Note that metrics come in the next change.

- [ ] **Step 2: `SPEC.md`**: replace the "Observability" bullet under "What's left" with: traces now cover the API, the orchestrator's workflows and activities; still missing are the Python tasks' spans and the orchestrator's metrics.

- [ ] **Step 3: Commit, push, open the PR**

```bash
git add docs/orchestrator.md SPEC.md
git commit -m "docs: tracing across the API and the orchestrator"
git push -u origin feat/orchestrator-otel-traces
gh pr create --base main --title "feat(orchestrator): trace runs end to end, error text scrubbed"
```
PR body: Summary (3 bullets: interceptor with scrubbing; orchestrator and API wiring; replay + dev-server trace test), Test plan (`go test ./...`, `TestReplayRecordedHistories`, `TestDevServerTraceJoinsRun`), the design doc path, and the Claude Code attribution line.
