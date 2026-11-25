# Orchestrator metrics (PR 2) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The orchestrator serves Prometheus `/metrics` with Temporal's worker metrics and five run metrics, each run counted once.

**Architecture:** The API's metrics listener moves into `internal/telemetry` and both services use it. The orchestrator's Temporal client gets the contrib OTel metrics handler. Run metrics are recorded by the index activities, never by workflow code. The two finish-run queries return the row only on the first terminal write, so a run is counted exactly once and its duration and trigger come from that row.

**Tech Stack:** Go, sqlc, `go.temporal.io/sdk/contrib/opentelemetry v0.9.0` (already a dependency), `go.opentelemetry.io/otel/sdk/metric` (`NewManualReader` in tests).

**Spec:** `docs/superpowers/specs/2026-11-25-orchestrator-observability-design.md` (section "PR 2: metrics").

## Global Constraints

- Branch `feat/orchestrator-otel-metrics` from `main` after PR #25 merged; one PR against `main`.
- Never record metrics in workflow code; `RunJob`'s commands do not change and recorded histories still replay.
- Labels only from these sets: `status` (run: `succeeded|failed|cancelled`; attempt: `succeeded|failed|cancelled`), `trigger` (the five values of `runs.triggered_by`), `error_type` (allowlist below, `none`, `other`), `direction` (`input|output`). No IDs, job names or model names.
- Metric names exactly: `ajs_runs_finished_total`, `ajs_run_duration_seconds`, `ajs_task_attempts_total`, `ajs_llm_tokens_total`, `ajs_llm_cost_pusd_total` (OTel instrument names without the Prometheus suffixes: `ajs_runs_finished`, `ajs_run_duration` with unit `s`, `ajs_task_attempts`, `ajs_llm_tokens`, `ajs_llm_cost_pusd`; check the exposed names in a test).
- `METRICS_PORT` default `9091` for the orchestrator.
- The contrib metrics handler must not panic on a recording error: `OnError` logs at Warn.
- sqlc for queries (`sqlc generate`; never edit `gen/`); every query stays scoped by namespace.

`error_type` allowlist (everything else is `other`, empty is `none`):
`InputBindingError, IdempotencyKeyError, InvalidApprovalConfig, InvalidTaskResult, UnsupportedFanOut, UnsupportedTaskKind, RateLimited, ProviderError, ModelRefusal, AgentConfigError, InvalidModelOutput, InvalidToolArguments, ToolError, ToolTimeout, UnknownTool, InvalidInput, Timeout`.

## Review Focus

1. A finish write repeated (local-activity retry, or `IndexRunFinished` after the run was already terminal): no second count. Pinned in Task 2.
2. A scheduled run ended by `IndexScheduledRunFinished` when the row was missing (insert) or still running (update): counted once with trigger `schedule`; a second call counts nothing. Pinned in Task 2.
3. A user exception type (`ValueError`, `KeyError`, a class name of the job's own) as `error_type`: label `other`. Pinned in Task 3.
4. A retry-from-task run's reused attempts (`ReusedFromRunID` set) and skipped tasks: not counted, and their usage not added to tokens or cost. Pinned in Task 3.
5. An attempt with usage but no priced call (`CostPusd == nil`): tokens counted, cost not. Pinned in Task 3.

---

### Task 1: Shared metrics listener, orchestrator `/metrics`, SDK metrics

**Files:**
- Modify: `internal/telemetry/telemetry.go` (add `ServeMetrics`)
- Modify: `internal/api/setup.go` (use it; behaviour unchanged)
- Modify: `internal/orchestrator/setup.go` (`ServiceConfig.MetricsPort`, listener, `MetricsHandler`)
- Modify: `internal/orchestrator/setup_test.go`, `deploy/compose.yaml`, `deploy/compose.test.yaml`
- Test: `internal/api/setup_test.go` (existing `TestSetup` must stay green), `internal/orchestrator/setup_test.go`

**Interfaces:**
- Produces: `func (t *Telemetry) ServeMetrics(ctx context.Context, logger *slog.Logger, port, defaultPort string) (addr string, done <-chan struct{}, err error)`: listens on `server.Addr(port, defaultPort)`, serves `t.Metrics` at `/metrics` only, runs until ctx is done (moved from `internal/api/setup.go`, which then calls it with `"9090"`).
- Produces: `ServiceConfig.MetricsPort string` read from `METRICS_PORT`, default `"9091"`.

- [ ] **Step 1: Write the failing test.** In `TestSetupRunsJobs`, set `METRICS_PORT=0`, and assert the ready log carries `metrics_addr=<host:port>`; `GET http://<addr>/metrics` returns 200 and its body contains `temporal_` (an SDK worker metric, e.g. `temporal_worker_start` or `temporal_request`; assert the prefix, print the `# TYPE` lines on failure). Extend `TestServiceConfigFromEnv`'s table: unset `METRICS_PORT` → `9091`.
- [ ] **Step 2: Run and see it fail.** `AJS_REQUIRE_TEMPORAL=1 go test ./internal/orchestrator -run 'TestSetupRunsJobs|TestServiceConfigFromEnv'` → FAIL (no `metrics_addr`; MetricsPort missing).
- [ ] **Step 3: Implement.** Move the listener into `ServeMetrics`; API uses it. Orchestrator `Setup` starts it after `telemetry.Setup`, logs `metrics_addr` on the ready line, waits on `done` in cleanup before telemetry shutdown. `tryStartWorker` sets `client.Options.MetricsHandler = temporalotel.NewMetricsHandler(temporalotel.MetricsHandlerOptions{OnError: func(err error) { logger.Warn("temporal metric failed", "error", err) }})`. Compose: orchestrator gets `METRICS_PORT: "9091"` and `127.0.0.1:9091:9091` (test file: `127.0.0.1::9091`); `deploy/smoke.sh` waits for the orchestrator's `/metrics` the way it does for the API's.
- [ ] **Step 4: Run.** `AJS_REQUIRE_TEMPORAL=1 go test ./internal/orchestrator ./internal/api ./internal/telemetry && golangci-lint run ./...` → PASS.
- [ ] **Step 5: Commit.** `feat(orchestrator): serve /metrics with Temporal's worker metrics`

---

### Task 2: Count each finished run once

**Files:**
- Modify: `sql/queries/runs.sql` (`OrchestratorFinishRun`, `FinishScheduledRun` → `:one ... RETURNING started_at, finished_at, triggered_by`), then `sqlc generate`
- Create: `internal/orchestrator/metrics.go`
- Modify: `internal/orchestrator/activities.go` (`IndexStore`, `Activities`, `IndexRunFinished`), `internal/orchestrator/scheduled.go` (`ScheduledRunStore`, `IndexScheduledRunFinished`), `internal/orchestrator/setup.go` (build `Metrics`), `internal/orchestrator/harness_test.go` (`fakeStore` signatures)
- Test: `internal/orchestrator/metrics_test.go`, `internal/orchestrator/db_test.go`

**Interfaces:**
- Produces in `metrics.go`:
  - `type Metrics struct` (unexported instruments) and `func NewMetrics(m metric.Meter) (*Metrics, error)`; `Setup` passes `otel.Meter("github.com/caxqueiroz/agentic-job-scheduler/internal/orchestrator")`.
  - `func (m *Metrics) runFinished(ctx context.Context, status, trigger string, d time.Duration)`; nil receiver is a no-op (tests and existing callers that leave `Activities.Metrics` nil).
  - `func (m *Metrics) taskAttempt(ctx context.Context, u TaskAttemptUpdate)` (Task 3).
  - Duration histogram explicit buckets (seconds): `1, 5, 15, 30, 60, 300, 900, 1800, 3600, 10800, 21600, 86400, 259200, 604800`.
- `Activities` gains `Metrics *Metrics`.
- `IndexStore.OrchestratorFinishRun` returns `(db.OrchestratorFinishRunRow, error)`; `ScheduledRunStore.FinishScheduledRun` returns `(db.FinishScheduledRunRow, error)`. `pgx.ErrNoRows` means "already terminal, not counted" and is not an error.

- [ ] **Step 1: Write the failing tests.**
  - `metrics_test.go`, `TestIndexRunFinishedCountsOnce` (table) with `sdkmetric.NewManualReader()` and a `fakeStore` whose finish returns a row the first time and `pgx.ErrNoRows` after: cases `succeeded/api` (started 10 s before finish → histogram sum 10, count 1), `failed/webhook`, `cancelled/manual`; each calls `IndexRunFinished` twice → `ajs_runs_finished` = 1 for `{status, trigger}`, histogram count 1.
  - `TestIndexScheduledRunFinishedCounts`: one call → counted with `trigger=schedule`, duration 0; a second call (no row) → still 1.
  - `db_test.go`: in the Postgres index test, finishing a run twice returns a row the first time (with `started_at`, `finished_at`, `triggered_by`) and `pgx.ErrNoRows` the second; same for `FinishScheduledRun` (insert path and update path).
- [ ] **Step 2: Run and see them fail.** `go test ./internal/orchestrator -run 'Counts|TestIndexQueries'` → FAIL (build: `NewMetrics` undefined).
- [ ] **Step 3: Implement.** Query changes + `sqlc generate`; activities record after a returned row: status from the update, trigger from the row, duration `finished_at - started_at` (0 when `started_at` is null). No change to `RunUpdate` or workflow code.
- [ ] **Step 4: Run.** `go test ./internal/orchestrator/... && go test ./internal/orchestrator -run TestReplayRecordedHistories && golangci-lint run ./...` → PASS.
- [ ] **Step 5: Commit.** `feat(orchestrator): count finished runs and their duration, once per run`

---

### Task 3: Task attempts, tokens and cost

**Files:**
- Modify: `internal/orchestrator/metrics.go` (`taskAttempt`, `errorTypeLabel`), `internal/orchestrator/activities.go` (`IndexTaskAttempt` calls `a.Metrics.taskAttempt(ctx, u)` after `UpsertTaskRun` succeeds)
- Test: `internal/orchestrator/metrics_test.go`

**Interfaces:**
- Consumes: `Metrics`, `NewMetrics` (Task 2).
- Produces: `func errorTypeLabel(t string) string` (allowlist from Global Constraints; `""` → `none`; else `other`).

- [ ] **Step 1: Write the failing tests.**
  - `TestErrorTypeLabel` (table): `ToolError`→`ToolError`, `Timeout`→`Timeout`, `""`→`none`, `ValueError`→`other`, `MyJobsSecretThing`→`other`.
  - `TestIndexTaskAttemptMetrics` (table, manual reader), each row one `IndexTaskAttempt` call:
    | update | attempts `{status,error_type}` | tokens in/out | cost |
    |---|---|---|---|
    | `succeeded`, usage 100/20, `CostPusd` 5000 | `{succeeded,none}`=1 | 100/20 | 5000 |
    | `failed`, `ErrorType: "ToolError"` | `{failed,ToolError}`=1 | 0/0 | 0 |
    | `failed`, `ErrorType: "ValueError"` | `{failed,other}`=1 | – | – |
    | `cancelled` | `{cancelled,none}`=1 | – | – |
    | `running` | none | – | – |
    | `waiting` | none | – | – |
    | `skipped` | none | – | – |
    | `succeeded`, `ReusedFromRunID` set, usage 100/20, cost 5000 | none | 0/0 | 0 |
    | `succeeded`, usage 7/3, `CostPusd` nil | `{succeeded,none}`=1 | 7/3 | 0 |
- [ ] **Step 2: Run and see them fail.** `go test ./internal/orchestrator -run 'TestErrorTypeLabel|TestIndexTaskAttemptMetrics'` → FAIL.
- [ ] **Step 3: Implement** per the table. `IndexTaskAttempt` records only after a successful write.
- [ ] **Step 4: Run.** `go test ./internal/orchestrator/... && golangci-lint run ./...` → PASS.
- [ ] **Step 5: Commit.** `feat(orchestrator): count task attempts, tokens and cost`

---

### Task 4: Exposed names, docs and PR

**Files:**
- Modify: `internal/orchestrator/setup_test.go` (exposed names), `docs/orchestrator.md`, `docs/deploying.md`, `SPEC.md`

- [ ] **Step 1: Test the exposition.** In `TestSetupRunsJobs` (a run succeeds through `Setup`), the `/metrics` body contains `ajs_runs_finished_total{` with `status="succeeded"`, and `ajs_run_duration_seconds_bucket`. Run: `AJS_REQUIRE_TEMPORAL=1 go test ./internal/orchestrator -run TestSetupRunsJobs` → PASS (it fails first if the names differ: fix the instrument names, not the test).
- [ ] **Step 2: Docs.** `docs/orchestrator.md` Observability: replace "does not export metrics yet" with a metrics table (name, kind, labels, what counts), what is not counted (API-ended runs, dropped index writes, skipped and reused attempts, the rare double count of an attempt after a lost retry), `METRICS_PORT` row in Configuration. `docs/deploying.md`: orchestrator's `METRICS_PORT` (9091) in its config line and the Metrics bullet. `SPEC.md` "What's left": only the Python worker's spans and metrics remain.
- [ ] **Step 3: Full suite.** `AJS_REQUIRE_TEMPORAL=1 go test ./... && golangci-lint run ./...` → PASS.
- [ ] **Step 4: Commit, push, PR.** `docs: orchestrator metrics`; `git push -u origin feat/orchestrator-otel-metrics`; `gh pr create --base main --title "feat(orchestrator): Prometheus metrics for runs, tasks and the worker"` with Summary, Test plan and the Claude Code attribution line.
