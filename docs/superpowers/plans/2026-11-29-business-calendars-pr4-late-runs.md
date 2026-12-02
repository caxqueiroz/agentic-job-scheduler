# Business calendars, PR 4: late runs — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A job can say how long a run should take (`late_after`). A run that goes past it keeps running. It is flagged late in the run index, and the API, CLI, UI and MCP say "late by 40 min". The metric `ajs_runs_late_total{trigger}` counts late runs.

**Architecture:** `RunJob` works out when the run is due:
- scheduled runs: Temporal's scheduled time plus `late_after`;
- every other run: the workflow's start plus `late_after`.

It starts a timer for the time left. When the timer fires and the run is still going, a local activity, `ajs.IndexRunLate`, sets `runs.late_at` to that due time and counts the metric. Before the run's final index write, the workflow checks again: a run that reached its due time without being flagged is flagged first. That way a run that ends past its due time is always late, and counted once. How late a run is gets derived from `late_at`: for a finished run, `finished_at − late_at`; for a running one, `now − late_at`.

**Tech Stack:** Go, Temporal Go SDK v1.51 (timers, local activities, `GetVersion`, typed search attributes, replay), Connect-RPC, buf (local plugins), Postgres, sqlc, goose, Python 3.12 SDK (uv, pytest), React + TypeScript + Vitest, and the e2e suite in `deploy/`.

**Spec:** `docs/superpowers/specs/2026-11-25-business-calendars-design.md`, section "4. Late runs". The delivery order also says the catalogue example joins the end-to-end suite in this PR.

**Branch:** `feat/late-runs`, stacked on `feat/business-calendars` (PR #29, which holds PRs 1–3). Open the PR against `feat/business-calendars` until #29 merges.

## Global Constraints

- `JobSpec.late_after` (Duration, optional). Deploy rules:
  - it must be > 0: `late_after must be positive`;
  - when `run_timeout` is set, it must be shorter: `late_after (3h) must be shorter than run_timeout (2h)`, with both durations written in the PR 3 short form (`10h`, `1h30m`, `45m`, `30s`).
  - The SDK and the API refuse with the same text. The SDK formats durations with a new `ajs.compiler.short_duration(nanos: int) -> str`, which gives the same output as `jobspec.ShortDuration`.
- Reference time:
  - scheduled runs (`WorkflowInput.Trigger == "schedule"`): the typed search attribute `TemporalScheduledStartTime`, falling back to `WorkflowStartTime` if it is missing;
  - every other run, retries included: `WorkflowStartTime`.
  - `due = reference + late_after`.
- A run counts as late when the workflow's clock reaches `due` (`!workflow.Now().Before(due)`) before the run's final index write. `runs.late_at` is set to `due`, never to the moment the activity happened to run.
- Versioning:
  - call `workflow.GetVersion(ctx, "ajs.late-after", workflow.DefaultVersion, 1)` only when the spec has `late_after`;
  - when it returns `DefaultVersion`, the run started on an orchestrator without this code: `lateDue` stays zero, so the run gets no timer, no `markLate` and no check in `finish`;
  - a run without `late_after` adds no marker, no timer and no activity, so every history in `internal/orchestrator/testdata/histories` replays unchanged.
- Rolling deploys update the orchestrator before the API, as for PR 3. An old orchestrator would run a `late_after` job without flagging it; the `DefaultVersion` branch keeps that run replayable after the upgrade.
- Metric: OTel counter `ajs_runs_late` (exported as `ajs_runs_late_total`). Its description is `Runs that went past their job's late_after.` and its only label is `trigger`. No run, namespace or job label (`docs/orchestrator.md#observability`). It is counted only by the write that set `late_at`.
- "Late by" text. `runs.LateBy(d time.Duration) string` floors to the minute, and the UI copies it exactly:
  - under 1 min: `less than a minute`
  - under 1 h: `40 min`
  - under 24 h: `2 h 5 min`, or `2 h` when the minutes are 0
  - from 24 h: `3 d 4 h`, or `3 d` when the hours are 0
  - Every surface shows it as `late by <LateBy>`.
- No Slack, alert or outbox work in this PR. PR 5 adds the `run_late` alert to `IndexRunLate`.
- Workflow code stays deterministic: no clock reads except `workflow.Now`, and no DB access outside activities. Every query is scoped by `namespace_id`. Migration numbers come from the 00080–00089 range.
- `log/slog`; wrapped errors; table-driven tests; no `any` in interface method parameters. Never edit `gen/` or `ui/src/gen/` by hand: use `make generate` and `make generate-ui`, and run sqlc with `GODEBUG=goindex=0` if the module index is stale.
- Synthetic data only in tests, fixtures and examples.
- Commit messages are `type(scope): subject` and end with:

  ```
  Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
  Claude-Session: https://claude.ai/code/session_01BJ2uP8h3sxzq27i6kmTuLc
  ```

## Calls made in this plan (not fixed by the spec)

- **No `finished_late_by` column.** The spec says it is "recorded". `late_at` holds the due time, so `finished_at − late_at` is exactly the late-by value, and two columns could only disagree. The API computes `late_by` from the two.
- **`late_at` is the due time**, not the moment the flag was written. The value doesn't depend on worker lag, and a run that is already late when it starts gets the right number.
- **The final check before the finish write.** The timer and the run's end can land in the same workflow task. A run whose last task finishes after `due`, with the timer not yet handled, would otherwise end without being flagged.
- **A run that fails or is cancelled after its due time is late.** It is still running at `due`: its tasks are being cancelled or drained, so it has not ended. The timer sits on `graphCtx`, which `shutdown` cancels, so the check in `finish` flags such a run. Every terminal path goes through `finish`, `shutdown` included.
- **`late_after` must be shorter than `run_timeout`.** Otherwise the run would fail by timeout before it could ever be late. The orchestrator's default run timeout is not checked at deploy, because the API doesn't know it.
- **A failed `IndexRunLate` write is logged and the run goes on**, like the other index writes (`runner.local`: 3 attempts). The metric then misses that run. That is accepted rather than failing a run the spec says must keep going.
- **Surfaces beyond the spec's list:**
  - CLI: `ajs runs --late` and a `Late by:` line in `ajs status`;
  - MCP: `list_runs` gets a `late` filter.
  - These are small, and they keep the CLI and MCP on a par with the UI.
- **The catalogue example** takes a synthetic input, `delay_seconds` (0–60, default 0), that the resolve task sleeps for. The e2e suite uses it to make one run late on purpose.

## Review Focus

1. **The run ends in the same workflow task the late timer fires,** or its last task finishes just after `due`: the run is flagged late exactly once, before the finish write, and counted once. Pinned in Task 3 (`TestLateFlagBeforeFinishWhenTimerNotHandled`).
2. **A scheduled run that starts after its due time already passed,** for example because the overlap policy buffered it or the worker was down: it is flagged at once, with `late_at = scheduled + late_after`. Pinned in Task 3.
3. **A retry (`RetryRun`) of a late run** is measured from its own start, so it is not late at once. Pinned in Task 3.
4. **`ListRuns` with `late` together with the other filters, across pages:** only late runs of the caller's namespace, with the cursor still correct. Pinned in Task 4.
5. **A late run that then fails or is cancelled** keeps `late_at`. Its late-by stops growing at `finished_at − late_at`, and the UI must not keep counting. Pinned in Task 4 (API) and Task 6 (UI).

---

### Task 1: spec, SDK and deploy check

**Files:**
- Modify: `proto/ajs/v1/jobspec.proto`: `JobSpec.late_after = 10` (`google.protobuf.Duration`), with a comment that copies the spec's wording
- Create: `internal/jobspec/late.go`, `internal/jobspec/late_test.go`
- Modify: `internal/api/jobs.go` (`DeployJobVersion` calls the check next to `checkEventTasks`)
- Modify: `sdk/python/src/ajs/definition.py` (`job(..., late_after: DurationLike | None = None)` and its docstring), `compiler.py` (next to `run_timeout`), `normalize.py` (`"late_after": (DURATION, "")`)
- Create: `sdk/python/tests/jobs/late_run.py` and `testdata/jobspec/late_run.json` (through `tests/gen_fixtures.py`)
- Test: `sdk/python/tests/test_validation.py`, `test_fixtures.py`; `internal/jobspec/jobspec_test.go` (`TestDecodePythonFixtures` picks up the new fixture); `internal/api` deploy tests

**Interfaces:**
- Produces:
  - `func jobspec.CheckLateAfter(spec *ajsv1.JobSpec) error` (nil when unset)
  - `func jobspec.ShortDuration(d time.Duration) string`. Move PR 3's `humanDuration` from `internal/orchestrator/event.go` into `jobspec` under this name, and have the orchestrator call it. The output is unchanged.
  - Compiled spec JSON: `"lateAfter": "<seconds>s"`, the same form as `runTimeout`.

- [ ] **Step 1: Write the failing tests.** `TestCheckLateAfter` is table-driven:

  | `late_after` | `run_timeout` | Result |
  |---|---|---|
  | unset | — | nil |
  | `2h` | — | nil |
  | `0s` | — | `late_after must be positive` |
  | `-1s` | — | `late_after must be positive` |
  | `3h` | `2h` | `late_after (3h) must be shorter than run_timeout (2h)` |
  | `2h` | `2h` | the same error |
  | `90m` | `2h` | nil |

  A deploy test sends a spec with `lateAfter: "0s"` and expects `invalid_argument` with `spec: late_after must be positive`. The Python tests are `test_late_after_must_be_positive` and `test_late_after_shorter_than_run_timeout`, with the same messages, raised the way `run_timeout` problems are. The fixture `late_run.py` is a job with `late_after=timedelta(minutes=30)` and one task.
- [ ] **Step 2: Run them and watch them fail.**
  - Run: `go test ./internal/jobspec ./internal/api -run 'LateAfter|Deploy'` and `cd sdk/python && uv run pytest tests/test_validation.py -k late_after`
  - Expected: FAIL, because `CheckLateAfter`, the `late_after` parameter and the fixture don't exist yet.
- [ ] **Step 3: Implement.**
  - Proto: add the field, then `make generate generate-ui`.
  - Go: `CheckLateAfter`, then call it in `DeployJobVersion`. The spec is already canonical JSON, so decode it with `jobspec.Decode` or the same partial decode `checkEventTasks` uses.
  - SDK: the parameter, compile it, and normalize it.
  - Fixtures: regenerate with `uv run python tests/gen_fixtures.py`.
  - Check that no existing fixture's digest changes: an unset field is omitted.
- [ ] **Step 4: Run the tests and watch them pass.**
  - Run: `go test ./internal/jobspec ./internal/api ./internal/orchestrator` and `cd sdk/python && uv run pytest`
  - Expected: PASS
- [ ] **Step 5: Commit** `feat(jobspec): late_after on jobs, checked by the SDK and at deploy`.

### Task 2: index column and queries

**Files:**
- Create: `sql/migrations/00080_run_late.sql`
- Modify: `sql/queries/runs.sql`
- Test: `internal/migrate/` (the existing up/down test covers the new file), `internal/orchestrator/db_test.go` (Task 3 uses the query)

**Interfaces:**
- Produces:
  - **Column:** `runs.late_at timestamptz` (null means not late). Index: `CREATE INDEX runs_namespace_late_created_idx ON runs (namespace_id, created_at DESC, id DESC) WHERE late_at IS NOT NULL;`. The Down migration drops both.
  - **`-- name: OrchestratorMarkRunLate :one`:**
    - sets `late_at = @late_at::timestamptz`;
    - `WHERE namespace_id = @namespace_id AND id = @id AND late_at IS NULL AND status NOT IN ('succeeded','failed','cancelled')`;
    - `RETURNING triggered_by`.
    - No row means it was already late or already over, so it is not counted.
  - **`ListRuns`** gains `AND (NOT @late_only::boolean OR r.late_at IS NOT NULL)`. `GetRun` and `ListRuns` already select `r.*`, so `LateAt pgtype.Timestamptz` shows up in their rows.

- [ ] **Step 1: Write the migration and the queries, then run** `GODEBUG=goindex=0 sqlc generate` (through `make generate`).
- [ ] **Step 2: Run the migration tests.**
  - Run: `go test ./internal/migrate`
  - Expected: PASS (up, down, up)
- [ ] **Step 3: Commit** `feat(db): runs.late_at and the late filter`.

### Task 3: the workflow timer, the index write and the metric

**Files:**
- Create: `internal/orchestrator/late.go`, `internal/orchestrator/late_test.go`
- Modify: `workflow.go` (runner fields, setup after `ActivityRunStarted`, a selector case, and the `finish` check), `activities.go` (`IndexStore` gains `OrchestratorMarkRunLate`), `worker.go` (register it), `metrics.go` (`runsLate` counter)
- Modify: `internal/orchestrator/devserver_test.go` (a recorded `late_run` shape), `replay_test.go` (`replayShapes` gains `"late_run"`)
- Create: `internal/orchestrator/testdata/histories/late_run.json` (recorded with `-record-histories`)
- Test: `late_test.go` (testsuite workflow environment), `db_test.go` (activity against Postgres), `metrics_test.go`

**Interfaces:**
- Consumes: `jobspec.ShortDuration`, the generated `JobSpec.GetLateAfter()`, `db.OrchestratorMarkRunLate`
- Produces:
  - **Names:** `const ActivityRunLate = "ajs.IndexRunLate"`; `type RunLate struct { NamespaceID string \`json:"namespace_id"\`; RunID string \`json:"run_id"\`; LateAt time.Time \`json:"late_at"\` }`; `func (a *Activities) IndexRunLate(ctx context.Context, u RunLate) error`; `func (m *Metrics) runLate(ctx context.Context, trigger string)`.
  - **Runner fields:** `lateDue time.Time` (zero when the job has no `late_after`), `lateTimer workflow.Future`, `markedLate bool`, and `func (r *runner) markLate()`.

- [ ] **Step 1: Write the failing workflow tests** in `late_test.go`, using the harness the other `*_test.go` files use (mocked activities, `env.RegisterDelayedCallback` and activity delays). Each test asserts on the `RunLate` values the mocked `IndexRunLate` receives, and on call order with `IndexRunFinished`:
  - `TestLateRunFlaggedWhileRunning`: `late_after` 1m, and one task that takes 5m. `IndexRunLate` is called once with `LateAt = start + 1m`, before the task finishes. The run succeeds.
  - `TestRunOnTimeIsNotLate`: the task takes 30s, so `IndexRunLate` is never called.
  - `TestLateFlagBeforeFinishWhenTimerNotHandled`: `late_after` 1m and a task that takes exactly 1m. `IndexRunLate` runs once, before `IndexRunFinished`.
  - `TestScheduledRunMeasuredFromScheduledTime`:
    - `Trigger: "schedule"`, and `env.SetTypedSearchAttributesOnStart` sets `TemporalScheduledStartTime = start − 50s`;
    - `late_after` 1m, and a task of 30s;
    - expect `LateAt = scheduled + 1m`, called while the task is still running.
  - `TestScheduledRunAlreadyLate`: the scheduled time is `start − 2m`, so `IndexRunLate` is called right after `IndexRunStarted` with `LateAt = scheduled + 1m`.
  - `TestScheduledRunWithoutAttributeUsesStart`: no search attribute, so the reference is the workflow start.
  - `TestRetryRunMeasuredFromOwnStart`: a retry from a task (`LoadRunResult.Reuse` set, `WorkflowInput.Trigger` empty) is measured from its own workflow start.
  - `TestFailedRunDrainingPastDueIsLate`:
    - `late_after` 1m;
    - a required task fails at 30s, and a parallel task takes until 90s to acknowledge its cancel;
    - expect `IndexRunLate` once, with `LateAt = start + 1m`, before `IndexRunFinished` (status failed).
    - The timer was cancelled by `shutdown`, so this pins the check in `finish` deterministically.
  - `TestCancelledBeforeDueAfterDrainIsNotLate`: the same, but the drain ends at 50s, so `IndexRunLate` is never called.
  - `TestOldOrchestratorRunIgnoresLateAfter`: `env.OnGetVersion("ajs.late-after", workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)`, and a task that takes 5m with `late_after` 1m, so `IndexRunLate` is never called.
  - `TestCancelBeforeDueIsNotLate`: cancel at 30s, so `IndexRunLate` is never called.
  - `TestNoLateAfterAddsNothing`: a spec without `late_after` and a 5m task never calls `IndexRunLate`. The replay test proves that no marker or timer is added.
- [ ] **Step 2: Write the failing activity and metric tests.**
  - `TestIndexRunLate` in `db_test.go`:
    - the first call sets `late_at` and counts `ajs_runs_late` once, with `trigger` equal to the run's `triggered_by`;
    - a second call changes nothing and counts nothing;
    - a call for a terminal run changes nothing;
    - a run in another namespace is untouched.
  - `metrics_test.go`: the instrument's name, its description and its only attribute `trigger`.
- [ ] **Step 3: Run them and watch them fail.**
  - Run: `go test ./internal/orchestrator -run 'Late|IndexRunLate|Metrics'`
  - Expected: FAIL, undefined names
- [ ] **Step 4: Implement.** In `run`, after the `ActivityRunStarted` write, when `spec.GetLateAfter()` is set:
  1. call `GetVersion`;
  2. work out `reference` and `lateDue` per the Global Constraints;
  3. if `lateDue` is not after `workflow.Now`, call `markLate()` now; otherwise set `r.lateTimer = workflow.NewTimer(r.graphCtx, lateDue − now)`.

  Then:
  - **Selector case:** when the timer is ready, set `r.lateTimer = nil` and, if `f.Get` returned no error, call `markLate()`.
  - **`markLate`:** `r.local(r.bg, ActivityRunLate, RunLate{..., LateAt: r.lateDue})`, then `r.markedLate = true`.
  - **`finish`:** before its write, if `!r.lateDue.IsZero() && !r.markedLate && !workflow.Now(r.bg).Before(r.lateDue)`, call `markLate()`.
  - **Reading the scheduled time:** `workflow.GetTypedSearchAttributes(ctx).GetTime(temporal.NewSearchAttributeKeyTime("TemporalScheduledStartTime"))`.
  - **`IndexRunLate`:** parse the IDs like `IndexRunFinished` does, call the query, then count the metric on a row; `pgx.ErrNoRows` means do nothing.
- [ ] **Step 5: Record the history, and check the scheduled time against real Temporal.**
  - **Scheduled time:** in the existing dev server scheduled test (`scheduled_test.go`), deploy the job with `late_after` 1s and a task that sleeps 3s, trigger its schedule, and assert that the run's `late_at` equals the scheduled time (read from the workflow's `TemporalScheduledStartTime` search attribute through the client) plus 1s.
  - **History:** add a `late_run` case to the dev server test: a job with `late_after` 1s and a task that sleeps 3s, which ends succeeded and late. Run `go test ./internal/orchestrator -run TestDevServer -args -record-histories`, add `"late_run"` to `replayShapes`, and commit the new JSON only. Every other history file must be byte-for-byte unchanged.
- [ ] **Step 6: Run the tests and watch them pass.**
  - Run: `go test ./internal/orchestrator`
  - Expected: PASS, including `TestReplayRecordedHistories` over every existing history
- [ ] **Step 7: Commit** `feat(orchestrator): flag runs past late_after and count them`.

### Task 4: the API

**Files:**
- Modify: `proto/ajs/v1/run.proto`:
  - `Run.late_at = 15` (Timestamp) and `Run.late_by = 16` (Duration), each with a comment;
  - `ListRunsRequest.late = 8` (bool, "only runs that went past their job's late_after").
- Create: `internal/runs/late.go`, `internal/runs/late_test.go`
- Modify: the API's run converter (where `Run` is built from `db.GetRunRow` / `db.ListRunsRow`) and the `ListRuns` handler, including its page-token filter fingerprint if it has one
- Test: `internal/api` run tests

**Interfaces:**
- Produces:
  - `func runs.LateBy(d time.Duration) string`, per the Global Constraints;
  - `func runs.LateDuration(lateAt, finishedAt pgtype.Timestamptz, now time.Time) (time.Duration, bool)`: `false` when `lateAt` is null; otherwise `finishedAt − lateAt` if finished, else `now − lateAt`, floored at 0;
  - `Run.late_at` and `Run.late_by` are set only for late runs.

- [ ] **Step 1: Write the failing tests.**
  - `TestLateBy` is table-driven:

    | Input | Output |
    |---|---|
    | `30s` | `less than a minute` |
    | `40m59s` | `40 min` |
    | `2h` | `2 h` |
    | `2h5m` | `2 h 5 min` |
    | `27h` | `1 d 3 h` |
    | `48h` | `2 d` |

  - `TestLateDuration`: covers null, finished and running.
  - API tests:
    - `GetRun` of a late running run has `late_at` and a `late_by` that grows with the clock the handler uses.
    - A late run that failed keeps a `late_by` of `finished_at − late_at`.
    - `ListRuns{late: true}` returns only late runs; with `statuses`, it returns their intersection.
    - Page through 3 late runs with `page_size` 2: no run is missed or repeated.
    - A page token from a `late: true` list used without `late` is refused, if the handler checks tokens against filters.
    - A late run in another namespace never appears.
- [ ] **Step 2: Run them and watch them fail.**
  - Run: `go test ./internal/runs ./internal/api -run 'Late'`
  - Expected: FAIL
- [ ] **Step 3: Implement.** Make the proto change, run `make generate generate-ui`, then write the converter and the filter.
- [ ] **Step 4: Run the tests and watch them pass.**
  - Run: `go test ./internal/runs ./internal/api`
  - Expected: PASS
- [ ] **Step 5: Commit** `feat(api): late_at, late_by and the late filter on runs`.

### Task 5: CLI and MCP

**Files:**
- Modify: `internal/cli/runs.go`:
  - `ajs runs --late` (boolean flag "only runs that went past their job's late_after"), which sets `ListRunsRequest.late`;
  - update the usage text.
- Modify: `internal/cli/output.go`:
  - `runView`: `LateBy string \`json:"late_by,omitempty"\`` (the `runs.LateBy` text);
  - `writeRuns`: the status column reads `running (late by 40 min)`;
  - `writeStatus`: a line `Late by:  40 min` in the label column, after the status line.
- Modify: `internal/mcpserver/convert.go`:
  - `Run` gets `Late bool \`json:"late,omitempty"\`` (jsonschema: "true when the run went past its job's late_after") and `LateBy string \`json:"late_by,omitempty"\`` (jsonschema: `how late, e.g. "40 min"; absent when not late`);
- Modify: `internal/mcpserver/tools.go`:
  - `ListRunsInput` gets `Late bool \`json:"late,omitempty"\`` (jsonschema: "only runs that went past their job's late_after").
- Create goldens: `internal/cli/testdata/runs_late.golden` and `status_late.golden`, plus their `--json` forms if the golden test covers JSON
- Test: `internal/cli/golden_test.go`, `internal/mcpserver/tools_test.go` / `convert_test.go`

**Interfaces:**
- Consumes: `runs.LateBy`, `runs.LateDuration` (or `Run.late_by` from the API), `ListRunsRequest.late`

- [ ] **Step 1: Write the failing tests.**
  - Goldens: a late running run (`late by 40 min`) and a late finished run.
  - `ajs runs --late` sends `late: true` to the fake server.
  - MCP: `get_run` of a late run has `"late": true, "late_by": "40 min"`, and a run that is not late has neither field.
  - `list_runs {"late": true}` passes the filter through.
- [ ] **Step 2: Run them and watch them fail.**
  - Run: `go test ./internal/cli ./internal/mcpserver -run 'Late|Golden'`
  - Expected: FAIL
- [ ] **Step 3: Implement**, then regenerate the goldens with the repo's `-update` flag. Only the new golden files may appear in `git status`.
- [ ] **Step 4: Run the tests and watch them pass.**
  - Run: `go test ./internal/cli ./internal/mcpserver`
  - Expected: PASS
- [ ] **Step 5: Commit** `feat(cli,mcp): show late runs and filter on them`.

### Task 6: UI

**Files:**
- Modify: `ui/src/format.ts`:
  - `export function lateBy(ms: number): string` gives the `runs.LateBy` text;
  - `export function lateText(run: Run, nowMs: number): string | null` gives `late by …`, or null when `late_at` is unset. It uses `finishedAt − lateAt` once finished and `nowMs − lateAt` while running.
- Modify: `ui/src/pages/RunsTable.tsx` (a warning-tone badge next to the status), `ui/src/pages/RunPage.tsx` (the same badge in the run header), `ui/src/pages/RunsPage.tsx` (a `Late only` checkbox in the filters, kept in the URL as `late=1` and sent as `late: true`)
- Test: `ui/src/lib.test.ts` (`lateBy`, `lateText`), `ui/src/App.test.tsx` or the page tests next to the existing `RunsPage` and `RunPage` tests

- [ ] **Step 1: Write the failing tests.**
  - `lateBy`: the same table as `TestLateBy`.
  - `lateText`: unset gives null; a running run gives `late by 40 min` when `nowMs = lateAt + 40m`; a finished run gives `late by 5 min` whatever `nowMs` is.
  - Pages: the runs table shows `late by 40 min` for a late run and nothing for an on-time run. The run page shows the badge. Ticking `Late only` puts `late=1` in the URL and `late: true` in the `listRuns` request.
- [ ] **Step 2: Run them and watch them fail.**
  - Run: `cd ui && npx vitest run`
  - Expected: FAIL
- [ ] **Step 3: Implement.** Use the existing badge component and tone, the same way `waitKind` shows the waiting state.
- [ ] **Step 4: Run the checks and watch them pass.**
  - Run: `cd ui && npx vitest run && npm run lint && npm run build`
  - Expected: PASS
- [ ] **Step 5: Commit** `feat(ui): late badge on runs and a late filter`.

### Task 7: catalogue example, end-to-end and docs

**Files:**
- Create: `examples/catalogue.py`:
  - tasks `resolve_entities` and `refresh_catalogue`, with `resolve >> refresh`;
  - `@ajs.job(name="catalogue", late_after=timedelta(hours=2), schedule=ajs.Schedule("0 5 * * *", timezone="America/Sao_Paulo", calendar="br"))`;
  - input schema `{"type": "object", "properties": {"delay_seconds": {"type": "integer", "minimum": 0, "maximum": 60}}}`, an empty input works;
  - `resolve_entities` sleeps `delay_seconds` to stand in for a slow entity resolution;
  - synthetic data, and a module docstring in the style of `client_reports.py`.
- Modify: `examples/README.md`, `sdk/python` tests that compile every example (if any)
- Modify: `deploy/smoke.sh` (add `catalogue:catalogue` to the example list), `deploy/e2e_examples.py` (`JOBS` and a new `late_cells`)
- Modify docs:
  - `docs/writing-jobs.md`: `late_after`, how it is measured, and the deploy rules;
  - `docs/api.md`: `Run.late_at` and `late_by`, and `ListRunsRequest.late`;
  - `docs/cli.md`: `ajs runs --late` and the `Late by:` line;
  - `docs/mcp.md`: `late` and `late_by`, and the `list_runs` filter;
  - `docs/orchestrator.md`: an `ajs_runs_late_total | counter | trigger | Runs that went past their job's late_after` row in the observability table, plus a short section on the timer and `ajs.IndexRunLate`.

**`late_cells(c, api, cli, mcp, ...)`**, run after `event_cells`, because the calendar `br` it needs already exists by then:
1. **Late run.** Deploy a copy of `spec_dir/catalogue.json` with `lateAfter` set to `"2s"`, as a new version of `catalogue`. The spec's `version` is a content hash that `jobspec.Verify` can check, so recompute it with the SDK's `ajs.compute_version`, run through the suite's `--python` command. Start a run with `{"delay_seconds": 6}`. While it runs, expect:
   - `GetRun` to have `lateAt`;
   - `ajs runs --late --job catalogue` to list it;
   - MCP `get_run` to say `"late": true`.
2. **Late run ends.** Once it succeeds, expect `lateBy` of at least 4s, and that it stays the same on a second `GetRun` 2s later.
3. **On-time run.** A run with `{"delay_seconds": 0}` succeeds and has no `lateAt`.
4. **Back to normal.** Redeploy the unchanged `catalogue.json`, so the last version has `late_after` 2h.

- [ ] **Step 1: Write the example** and check it compiles: `cd sdk/python && uv run python -m ajs spec examples.catalogue --job catalogue` (the same command `smoke.sh` uses).
- [ ] **Step 2: Write `late_cells` and the docs.**
- [ ] **Step 3: Run the full suite.**
  - Run: `make lint test check-generated check-generated-ui`, then `make e2e-jobs`
  - Expected: lint 0 issues, every Go, Python and UI test passing, generated code clean, and e2e all pass, including the new `late/*` cells.
- [ ] **Step 4: Commit** `feat(examples): catalogue job, late runs in the end-to-end suite, docs`.
