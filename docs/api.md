# API

The API is a Go service with Connect-RPC services, defined in
`proto/ajs/v1/`. Clients can speak the Connect protocol, gRPC or gRPC-Web, and
use binary or JSON messages. The UI, the CLI, the MCP server and the Python
SDK all use it.

## Authentication and scopes

Every RPC needs a bearer token:

```
Authorization: Bearer ajs_...
```

A request without a token, or with an unknown or revoked token, gets
`unauthenticated`. A token that lacks the scope a method needs gets
`permission_denied`. A method missing from the scope table
(`internal/api/scopes.go`) is always denied.

| Scope | Methods |
|-------|---------|
| `read` | `HealthService.Check`, `AuthService.WhoAmI`, `JobService.ListJobs/GetJob/ListJobVersions/GetJobVersion`, `RunService.ListRuns/GetRun/ListTaskLogs` |
| `run` | `RunService.StartRun`, `RunService.CancelRun`, `WorkerService.*` |
| `approve` | none yet (approval steps come with the agent task kinds) |
| `admin` | `JobService.DeployJobVersion`, `TokenService.*`, and every other scope |

Tokens belong to a namespace. Every call works only on the namespace of its
token: no request carries a namespace, and data of another namespace answers
`not_found`. Only the SHA-256 of a token is stored. The secret is shown once,
when the token is created.

The plain HTTP `/healthz` probe on the API port needs no token. Prometheus
metrics are on a separate port (`METRICS_PORT`, default 9090, path
`/metrics`).

### Minting tokens

The first admin token of a namespace is written directly to Postgres:

```bash
ajs token create --bootstrap --database-url "$DATABASE_URL" \
  --namespace team-a --name me --scopes admin
```

After that, an admin token mints the others through `TokenService`. The new
token belongs to the namespace of the admin token, so `--namespace` is
rejected in this mode:

```bash
AJS_TOKEN=ajs_... ajs token create --api http://127.0.0.1:8080 \
  --name ci --scopes read,run
```

## Services

**AuthService.** `WhoAmI` returns the namespace, scopes and ID of the
caller's token. The UI calls it to sign in and to show the namespace.

**JobService.** `DeployJobVersion` stores a job spec (JSON, from the Python
SDK) and a code reference (a container image or package version) as a new,
immutable version. The job is created on its first deploy. Concurrent
deploys of one job get distinct, consecutive version numbers. If the spec has
a top-level `input_schema` (JSON Schema, drafts 2020-12, 2019-09 or 07), it
must compile, and it may only use local references (`"#..."`). The API never
fetches a schema from a URL or a file. `ListJobs`, `GetJob`,
`ListJobVersions` and `GetJobVersion` (version 0 means the latest) read jobs
and versions.

**RunService.** `StartRun` validates the inputs against the version's
input schema. Errors name the input location and the failed keyword, never
the value. It records the run, then starts the `RunJob` Temporal workflow on
the `ajs-orchestrator` task queue with workflow ID `run-<run id>` (see
[orchestrator.md](orchestrator.md) for what the workflow does).
`ListRuns` filters by job, statuses and creation time, newest first.
`GetRun` returns the run with its task attempts, and the outputs of each
succeeded attempt. `CancelRun` asks Temporal to cancel the workflow.
`ListTaskLogs` returns the log lines of a run's tasks in (task, fan-out item,
attempt, seq) order, optionally for one task, item or attempt. Each line has
a `task_row_id` that matches the task attempt in `GetRun` (`fetch[2]` for item
2 of a fan-out task).

Run statuses: `pending`, `running`, `cancelling`, `succeeded`, `failed`,
`cancelled`.

- A run is `pending` until Temporal confirms the workflow start. A start
  that times out may still have been accepted. The run stays `pending`, and
  a reconciler in the API checks Temporal and starts the workflow again with
  the same ID if needed (`AJS_RECONCILE_INTERVAL`, default 30s). It gives up
  after 10 attempts and marks the run `failed`.
- A start that Temporal rejects outright marks the run `failed`, and
  `StartRun` returns `failed_precondition`.
- `CancelRun` moves a run to `cancelling`. A finished run answers
  `failed_precondition` and keeps its status. The orchestrator records
  `cancelled` once the workflow stops. A run whose workflow never started is
  marked `cancelled` by the reconciler after a grace period.
- The API never overwrites `succeeded`, `failed` or `cancelled`.

**WorkerService** (scope `run`), called by Python task workers.
`GetTaskQueue` returns the Temporal task queue of a job in the caller's
namespace (`ajs.<namespace id>.<job name>`, or `AJS_TASK_QUEUE_OVERRIDE`); the
job need not be deployed yet. `AppendTaskLogs` stores log lines of one task
attempt (task, optional fan-out item, attempt): at most 500 lines and 1 MiB
of messages per call; messages over 8 KiB are cut and marked `[truncated]`.
A line already stored (same attempt and seq) is ignored, so a worker can
retry a call safely. Logs are stored in Postgres (`task_logs`) behind the
`api.LogStore` interface.

**TokenService** (admin). `CreateToken`, `ListTokens`, `RevokeToken`, all
in the caller's namespace.

Lists take `page_size` (default 50, at most 500) and return a
`next_page_token`.

## Configuration

| Variable | Default | Meaning |
|----------|---------|---------|
| `DATABASE_URL` | (required) | Postgres URL |
| `AJS_MIGRATE` | unset | `up` applies the embedded migrations at start |
| `TEMPORAL_ADDRESS` | `localhost:7233` | Temporal frontend |
| `TEMPORAL_NAMESPACE` | `default` | Temporal namespace |
| `TEMPORAL_TASK_QUEUE` | `ajs-orchestrator` | Task queue of the `RunJob` workflow |
| `PORT` | `8080` | API port |
| `METRICS_PORT` | `9090` | Prometheus `/metrics` port |
| `AJS_RECONCILE_INTERVAL` | `30s` | How often pending and cancelling runs are checked |
| `AJS_TASK_QUEUE_OVERRIDE` | unset | Task queue `GetTaskQueue` returns for every job (local development only; must match the orchestrator's) |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | unset | Export traces over OTLP. Without it, no spans leave the process |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |

## Observability

- Logs: one JSON line per RPC with `procedure`, `code`, `duration_ms`,
  `namespace_id`, `token_id` and `trace_id`. Tokens, inputs and specs are
  never logged.
- Traces: OpenTelemetry spans for every RPC (`otelconnect`), with W3C trace
  context propagation.
- Metrics: RPC metrics from `otelconnect`, plus `ajs_run_starts_total` (by
  outcome: accepted, rejected, ambiguous) and
  `ajs_run_reconcile_actions_total`, and Go runtime metrics.

## Tests

Database tests start `postgres:17-alpine` in Docker on a Docker-picked port
(`internal/testdb`). They skip when Docker is not available, unless
`AJS_REQUIRE_DOCKER=1`, which CI sets. `AJS_TEST_DATABASE_URL` points them at
an existing server instead.
