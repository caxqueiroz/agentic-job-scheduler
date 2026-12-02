# Orchestrator

`cmd/orchestrator` runs the `RunJob` Temporal workflow on the
`ajs-orchestrator` task queue. The API's `StartRun` starts it with workflow
ID `run-<run id>`; `CancelRun` cancels it. The code is in
`internal/orchestrator`.

## What a run does

1. **Load.** The `ajs.LoadRun` activity reads the run (inputs, job name) and
   its job version's spec from Postgres, scoped by namespace. Its result is
   recorded in the workflow history, so replays never read the database. It
   is tried at most 5 times. If it fails, or the spec cannot be decoded or
   has a cycle or an unknown task, the run fails with `load run: ...`.
2. **Run the graph.** A task starts when all its incoming edges are
   satisfied: the source task succeeded and, for a conditional edge, the
   condition on its output holds. A false condition skips the target and
   everything downstream of it. A fan-out task runs once per item of its
   list, at most `max_parallel` at a time; a downstream binding to one of its
   outputs receives the list of per-item values in item order.
3. **Finish.** The run succeeds when every task has succeeded or been
   skipped. A failed task fails the run, unless the task is `optional`: then
   its downstream tasks are skipped and the run goes on.

A failed required task, the run timeout and cancellation share one shutdown
path: every running task is cancelled, the workflow waits until each one has
stopped (acknowledged the cancel, finished, or timed out), tasks that never
started are recorded as skipped, and only then is the run's final status
written.

### Runs started by a schedule

A Temporal Schedule starts `RunJob` with the namespace and job version but no
run ID (`trigger: "schedule"`). The workflow's first activity,
`ajs.CreateScheduledRun`, records the run: its ID is a UUID derived from the
workflow ID, it is `running` from the start with the workflow's own IDs and
empty inputs, and a retry finds the same row. The run is never `pending`, so
the API's reconciler never starts it. Then the run proceeds as any other.

`ajs.CreateScheduledRun` runs on a context a cancel does not reach, so an
insert in flight always completes and a cancel is then indexed on the normal
path. If the activity fails, its row may still exist (its result was lost, or
an attempt is still running), so the workflow ends the run with
`ajs.IndexScheduledRunFinished`: an upsert under the run ID derived from the
workflow ID that writes `failed` or `cancelled` whether or not the row is
there. An insert that lands later finds the row and changes nothing. When the
version is not in the namespace, nothing is written.

## Task activities (the contract with the Python worker)

Each task runs as an activity whose **type is the task's `function`**
(`module:qualname`), on the job's task queue:

```
ajs.<namespace id>.<job name>
```

Every version of a job shares that queue. `AJS_TASK_QUEUE_OVERRIDE` sends all
tasks to one queue instead (local development only).

The activity takes one JSON object and returns a JSON object of the task's
outputs:

| Field | Meaning |
|-------|---------|
| `namespace_id`, `run_id`, `job_version_id` | The run |
| `task_id` | Task id from the spec |
| `item_index` | The fan-out item, or `null` |
| `attempt` | 1 for the first attempt |
| `kind` | `python`, `llm` or `tool` |
| `function` | `module:qualname` |
| `config` | The task's kind-specific settings |
| `args` | The task's arguments, by parameter name. A job input missing from the run input is left out, so the function's default applies |
| `idempotency_mode` | `idempotent`, `not_idempotent` or `keyed` |
| `idempotency_key` | For `keyed` tasks, the resolved key (see below) |

Heartbeat while working if the task sets a heartbeat timeout; cancellation is
delivered through heartbeats. To fail without retry, raise a non-retryable
application error or an error type listed in the task's
`non_retryable_errors`.

**Idempotency keys.** The orchestrator expands the key template, the worker
never does. It replaces `{run_id}`, `{task_id}`, `{item_index}` and
`{input.<name>}` (strings as they are, other values as canonical JSON). The
key is the same on every attempt. If a fan-out task's template has no
`{item_index}`, `:<item index>` is appended so items never share a key, even
when two items have the same value. An unknown placeholder or a missing input fails the
task without running it.

**Approval and event tasks.** These run in the workflow itself, not on a
worker. An approval records its wait, then waits for the `ajs.approval`
signal or its timeout. An event task (`ajs.wait_for_event`) takes three steps,
always in this order: (1) it writes the `event_waits` index row, with the
window `since = step start - accept_since` (the step start is `workflow.Now`)
and the deadline; (2) it looks up the newest event stored for the job and
name with `received_at >= since`; (3) if there is none, it waits for the
`ajs.event` signal or its timeout, whichever is first. An event it gets by
signal is accepted without a second window check. If the index write or the
lookup still fails after retries, the task fails with `EventWaitUnavailable`,
so a lost row never turns into a silent timeout. On timeout it fails with
`EventNotReceived` and the message `event month_end_close was not received
within 10h (waited since 2026-12-01T10:00:00Z)`. Its outputs are `event_id`,
`received_at` and `body`. Fan-out, retries, `optional`, `start_to_close` and
`heartbeat` are refused for event tasks at deploy. At run time the workflow
checks only fan-out, the event name and `accept_since`, and the timeout.

## Retries and timeouts

The workflow drives retries itself, so every attempt gets its own
`task_runs` row. Each activity runs once (`MaximumAttempts: 1`). The task's
retry policy follows Temporal's semantics and defaults: `initial_interval`
1s, `backoff_coefficient` 2, `maximum_interval` 100 × initial interval,
`maximum_attempts` 0 = no limit. Start-to-close and heartbeat timeouts are
retried; cancellations, non-retryable errors and the listed error types are
not. `not_idempotent` tasks get exactly one attempt. Each task waits out its
own backoff, so a retry never holds up other tasks, the run timeout or a
cancel.

A task's `start_to_close` defaults to `AJS_TASK_START_TO_CLOSE`. The run
timeout is the job's `run_timeout`, or `AJS_RUN_TIMEOUT`. It is counted from
the start of the workflow and, when it passes, the run fails with `run timed
out after <d>`.

## The run index

Local activities write `runs` (running, then a terminal status with error
and timings) and `task_runs` (one row per attempt: status, timings, error, and the outputs of
a succeeded attempt;
fan-out items as `<task>[<index>]`; skipped tasks as attempt 1). The
orchestrator never reads the index back. A write that still fails after its
retries is logged and the run goes on. A `cancelling` run stays
`cancelling` until the workflow records `cancelled`, and a terminal status
is never overwritten. A started attempt also records its resolved inputs,
redacted (secret-looking keys and token shapes) before the write; inputs
over 64 KiB are not recorded.

### Late runs

When the spec has `late_after`, the workflow starts a timer for the run's
due time: the scheduled time of a scheduled run (the search attribute
`TemporalScheduledStartTime`), the workflow start time otherwise, plus
`late_after`. When it fires with the run still going, or when the run is
about to end after that time, the local activity `ajs.IndexRunLate` sets
`runs.late_at` to the due time and counts the run once in `ajs_runs_late_total`.
A failed write is logged and the run goes on. The same write queues a
Slack alert when the namespace has a webhook, as does the write that ends a
failed run (see [Slack alerts](deploying.md#slack-alerts)). A run without `late_after`
has no timer and no activity, so its history is unchanged.

## Retry from a task

`RunJob` answers the `ajs.reuse_snapshot` query with its own state: each
task's state and, for a succeeded task, the outputs it passed downstream (a
fan-out's merged outputs, in item order, only when every item succeeded).
Temporal replays a closed run's history to answer, so this works for any
run still in retention. `RetryRun` plans the reuse from it
(`orchestrator.PlanReuse`) and stores the plan on the new run; `LoadRun`
returns it, so it is part of the new run's history.

Before scheduling, the new run restores its reused tasks in a fixed
dependency order (Kahn's algorithm, ties broken by task id): each is marked
succeeded with its outputs, without an activity, and indexed with
`reused_from_run_id`. A condition on a reused output skips a task only when
it did in the retried run. The run fails with a `retry:` error, before any
task starts, when the plan does not fit the spec (a reused task whose
upstream is not reused, a reused task that should run again, or the retried
task skipped by the reused outputs). Runs without a plan take the usual
path, so recorded histories replay unchanged
(`testdata/histories/retry_from_task.json` covers the new one).

## Failure summaries

The `ajs.SummarizeFailure` workflow (registered next to `RunJob`) runs one
`ajs.SummarizeFailure` activity on the explainer's queue: a minute per
attempt, two attempts, no retry for `AgentConfigError`. The API starts it
only when `AJS_EXPLAIN_LLM_SUMMARY=true`.

## Observability

Each run is one OpenTelemetry trace. The API's and the orchestrator's
Temporal clients carry Temporal's tracing interceptor, which passes the
trace along in the `_tracer-data` header every Temporal SDK reads:

```
RPC (StartRun, RetryRun, ...)
└── StartWorkflow:RunJob
    └── RunWorkflow:RunJob
        ├── StartActivity:ajs.LoadRun → RunActivity:ajs.LoadRun
        └── StartActivity:<task function> → RunActivity:<task function>
```

Runs started by a schedule have no RPC, so each starts its own trace. The
`RunActivity` span of a task is created by the Python worker that runs it,
when that worker exports traces (`OTEL_EXPORTER_OTLP_ENDPOINT` and the
SDK's `otel` extra); spans the task opens nest under it. The worker strips
error text from every span it exports, keeping only the exception's type;
its task spans show `ApplicationError` (the worker reports every task
failure as one) rather than the classified type the orchestrator's spans
carry.

Failed spans record only the error's kind: an application error's type
(`ToolError`, `RateLimited`, ...), `Timeout`, `Cancelled` or `error`. The
message and stack never go into a span, since task errors may hold secrets
or personal data; the run's failure view has the explanation, redacted.

A run's `RunWorkflow` span covers one stretch of the workflow in a worker's
cache. When the worker restarts (a deploy) or evicts the workflow (a long
wait, say on an approval), that span ends as if the run had finished, and a
new `RunWorkflow` span starts when the workflow is replayed. A long run
therefore has several, in the same trace.

Spans leave the process only when `OTEL_EXPORTER_OTLP_ENDPOINT` (or
`OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`) is set; the ready log line says
`traces_exported`.

### Metrics

The orchestrator serves Prometheus metrics at `/metrics` on `METRICS_PORT`
(default 9091; the ready log line says `metrics_addr`): Temporal's worker
metrics (`temporal_*`: workflow task latency, activity failures, pollers and
slots; latencies in seconds, with buckets from 1 ms to 15 min) and these run
metrics:

| Metric | Kind | Labels | Counts |
|--------|------|--------|--------|
| `ajs_runs_finished_total` | counter | `status`, `trigger` | Runs that ended |
| `ajs_runs_late_total` | counter | `trigger` | Runs that went past their job's late_after |
| `ajs_run_duration_seconds` | histogram | `status`, `trigger` | Start to end of each run that ended (1 s to 7 days buckets) |
| `ajs_task_attempts_total` | counter | `status`, `error_type` | Task attempts that ran and ended |
| `ajs_llm_tokens_total` | counter | `direction` (`input`, `output`) | Tokens of those attempts |
| `ajs_llm_cost_pusd_total` | counter | none | Cost of their priced calls, in pico-USD |

`status` is `succeeded`, `failed` or `cancelled`; `trigger` is how the run
was started. `error_type` is one of the error types ajs assigns
(`ToolError`, `RateLimited`, `Timeout`, `InputBindingError`, ...), `none`
when there is none, or `other` for any other type, such as a task's own
exception class. No `ajs_*` metric has a run, namespace or job label (the
`temporal_*` ones carry the Temporal namespace, task queue and the
orchestrator's own workflow and activity types).

Run metrics are recorded by the index activities, never by workflow code,
so a replay never counts again. A run is counted by the write that ended
it, and an attempt by the write that made it terminal, so a repeated write
(a retry, or a local activity run again after a worker restart) counts
nothing. Not counted:

- Runs the API ends itself: a start Temporal refused, or a cancel before
  the start was confirmed.
- An index write that still fails after its retries (it is logged).
- Skipped tasks, and attempts reused from an earlier run by a retry from a
  task.

A scheduled run whose creation failed before its row was written ends with
a duration of 0.

The orchestrator only queues Slack alerts, in the same statements that write
the index; the API sends them and exports `ajs_notifications_total` (see
[api.md](api.md#observability)). The orchestrator needs no key for this, but
upgrade it before the API ([deploying.md](deploying.md#rollout-order)).

## Configuration

| Variable | Default | Meaning |
|----------|---------|---------|
| `DATABASE_URL` | (required) | Postgres URL |
| `TEMPORAL_ADDRESS` | `localhost:7233` | Temporal frontend |
| `TEMPORAL_NAMESPACE` | `default` | Temporal namespace |
| `TEMPORAL_TASK_QUEUE` | `ajs-orchestrator` | Task queue of `RunJob` (must match the API's) |
| `AJS_RUN_TIMEOUT` | none | Run timeout for jobs without `run_timeout` |
| `AJS_TASK_START_TO_CLOSE` | `10m` | Start-to-close timeout for tasks without one |
| `AJS_TASK_QUEUE_OVERRIDE` | unset | Send every task to this queue (local development only) |
| `PORT` | `8081` | `/healthz` port |
| `METRICS_PORT` | `9091` | Prometheus `/metrics` port |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | unset | Export traces over OTLP. Without it, no spans leave the process |
| `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | unset | The same, for traces only |

## Tests

- `go test ./internal/orchestrator` runs the graph engine unit tests,
  Temporal test-environment tests for every graph shape, Postgres index
  tests (Docker), tests against a Temporal dev server and the replay of the
  recorded histories in `internal/orchestrator/testdata/histories`.
- The dev server is the pinned Temporal CLI, downloaded once by the Temporal
  test suite and started on a free local port. `AJS_TEMPORAL=skip` skips
  those tests, `AJS_REQUIRE_TEMPORAL=1` fails instead of skipping, and
  `AJS_TEMPORAL_CLI` points at a local `temporal` binary.
- After changing `RunJob`, record the histories again and commit them:
  `go test ./internal/orchestrator -run TestDevServer -args -record-histories`.
  Keep the old histories while runs recorded with them may still be in
  flight, in a subdirectory (`testdata/histories/v1` is from before task
  outputs were indexed); every subdirectory is replayed too. A replay
  failure means the change is not deterministic.
