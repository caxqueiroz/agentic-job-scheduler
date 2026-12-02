# UI PR 3: job page tabs, with their server side — implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to carry out this plan task by task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Turn the job page into an Airflow-style tabbed page with these tabs:
- **Overview:** success rate, runs and failures per day, duration trend, cost per run, recent failures with their class, slowest tasks and next runs.
- **Grid:** runs × tasks.
- **Graph:** the DAG, coloured by a selected run.
- **Runs:** a filtered table.
- **Schedule:** the rule, the next 20 times, pause and resume, and the calendar.
- **Code:** the formatted spec.
- **Versions:** a side-by-side diff between any two versions.
- **Events and webhooks.**

The server side for these tabs lands in this same PR.

**Architecture:**
- Three new read RPCs go on `InsightsService`: `GetTaskGrid`, `GetTaskStats` and `ListJobFailures`.
- Two job-level read RPCs go on `RunService`: `ListJobEvents` and `ListJobEventWaits`.
- One admin RPC goes on `WebhookService`: `ListWebhooks`.
- The UI is one `JobPage` shell with a tab bar. Each tab is its own lazily loaded route, under `/jobs/:name/<tab>`. The selected version and run live in the URL.
- Charts use `@chakra-ui/charts` on top of `recharts`. They load only inside the job tab chunks, so the first page load stays small.

**Tech stack:** the same as PR 2 (Go, Connect, sqlc, goose, Postgres, React 19, Chakra v3, TanStack Query and Table, Vitest, Playwright). New npm dependencies, pinned: `@chakra-ui/charts@3.38.0` and `recharts@3.11.3`.

**Spec:** `docs/superpowers/specs/2026-11-30-ui-redesign-design.md`. See Goal 4 (the job page with tabs), decisions 5 and 7, and the delivery order item "Job page tabs".

## Global Constraints

- Every query on job or run data is scoped by namespace.
- Never log secrets, tokens, task inputs or personal data.
  - Event bodies pass through the same redaction as task inputs (`explain.Redact`) before they leave the server.
  - Webhook secrets are never returned; only their hash is stored.
- Use synthetic data only in tests.
- Never edit generated code. Regenerate with:
  - `GODEBUG=goindex=0 make generate` for Go and sqlc;
  - `make generate-ui` for the UI's TypeScript, which is committed. CI runs `make check-generated-ui`.
- Go style: `slog`, wrapped errors, table-driven tests, and no `any` in interface method parameters.
- No changes to Temporal workflows.
- Scopes:
  - every new Insights and Run RPC needs `read`;
  - `ListWebhooks` needs `admin` (decision 5: "The Events tab shows webhooks only to admin tokens, and shows events and waits to everyone").
  - Add every new procedure to `internal/api/scopes.go` and to the `TestScopeEnforcement` table in `internal/api/auth_test.go`.
- Grid size: "the last 25 runs (up to 100) as columns and tasks as rows".
- Cost (decision 7): "`GetTaskStats` return[s] cost and tokens … per task … Job Overview shows cost per run … Runs with incomplete cost are marked."
- "Getting slower" (spec, left to the builder): compare the p50 change against the previous period of equal length, and only when both periods have at least 5 runs of the task.
- Fan-out instances (task IDs written `<task>[<i>]`, see `internal/orchestrator/workflow.go:732`) roll up under their base task ID. The rolled-up status follows the UI's existing `aggregateStatus` rule (`ui/src/status.ts`):
  - pending or running wins;
  - then failed;
  - then cancelled;
  - otherwise succeeded.

  A task whose every instance was skipped is skipped.
- Polling: tabs that show running work (Grid, Runs, Graph) poll every 5 s while any shown run is not finished, and every 30 s otherwise. Code, Versions and Schedule don't poll.
- Times display in the browser's zone, with UTC on hover. Schedule times display in the schedule's own zone.
- The first load stays under 500 KB gzip (`npm run size`). Charts must not be part of the first-load chunks.
- Every commit message ends with these two lines:
  - `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`
  - `Claude-Session: https://claude.ai/code/session_01BJ2uP8h3sxzq27i6kmTuLc`
- Several workers share one worktree, so stage only your own paths and never use `git stash`.

## Review Focus

1. **A job whose versions have different task sets.** Grid rows are the union of all tasks, with the latest version's DAG order first. A cell for a task that didn't exist in a run's version is empty, not "pending". The test is in Task 1.
2. **Fan-out tasks.** The grid shows one row per task, not one per instance, and a failed instance makes the cell failed. Tests are in Tasks 1 and 2.
3. **A version whose spec can't be parsed.**
   - The Code tab still shows the raw text.
   - The Graph tab says the graph is unavailable.
   - Versions diff still works on the raw text.

   Tests are in Tasks 8 and 9.
4. **A token without `admin`.**
   - The Events tab shows events and waits, plus the text "Webhooks are shown to admin tokens only".
   - It never calls `ListWebhooks`; a 403 must not make the page show an error.

   The test is in Task 10.
5. **A job with no runs at all.**
   - Overview shows "No runs in the last 30 days" in place of the charts.
   - Grid shows "No runs yet".

   No chart is rendered with empty data. Tests are in Tasks 6 and 7.

---

## File map

### Server

- **Protos:**
  - `proto/ajs/v1/insights.proto` (3 RPCs)
  - `proto/ajs/v1/run.proto` (2 RPCs, `JobEvent`, and `EventWait.run_id`)
  - `proto/ajs/v1/webhook.proto` (`ListWebhooks`)
- **Queries:** `sql/queries/insights.sql`, `sql/queries/events.sql`, `sql/queries/webhooks.sql`
- **Handlers:**
  - `internal/api/insights_grid.go` (new)
  - `insights_taskstats.go` (new)
  - `insights_failures.go` (new)
  - `events.go`
  - `webhooks.go`
  - `scopes.go`
- **Tests:** the matching `_test.go` files.

### UI

- **Shell and routes:** `ui/src/pages/job/JobPage.tsx` (the shell with tabs), `ui/src/App.tsx` (routes).
- **Tabs (all new):** `OverviewTab.tsx`, `GridTab.tsx`, `GraphTab.tsx`, `RunsTab.tsx`, `ScheduleTab.tsx`, `CodeTab.tsx`, `VersionsTab.tsx`, `EventsTab.tsx`
- **Helpers:**
  - `ui/src/pages/job/diff.ts` (new, pure line diff)
  - `ui/src/ui/Chart.tsx` (new, the charts wrapper)
  - `ui/src/GraphView.tsx` (gains task status colouring)
  - `ui/src/pages/RunsPage.tsx` (refactored into a reusable `RunsBrowser`)
- **Test support:** `ui/src/test/backend.tsx`, extended with fakes.
- **Deleted:** the old single-page `ui/src/pages/JobPage.tsx`, replaced by `pages/job/`.

### Docs

`docs/api.md`, `docs/running-locally.md`

---

### Task 1: `InsightsService.GetTaskGrid`

**Files:**
- `proto/ajs/v1/insights.proto`
- `sql/queries/insights.sql`
- `internal/api/insights_grid.go`, `internal/api/insights_grid_test.go`
- `internal/api/scopes.go`, `internal/api/auth_test.go`

**Interfaces:** consumes `RunBrief` (PR 2) and `h.graphOf(ctx, nsID, versionID) *orchestrator.Graph` (`internal/api/failures.go:107`, which has `TopoOrder()`).

```proto
message TaskCell {
  // TASK_RUN_STATUS_UNSPECIFIED when the task did not run in this run (not in its version, or not reached).
  TaskRunStatus status = 1;
  // Attempts of the task (for fan-out: the most attempts of any instance).
  int32 attempts = 2;
  // Fan-out instances rolled into this cell; 0 for a plain task.
  int32 instances = 3;
  // First attempt's start and last attempt's finish (any instance).
  google.protobuf.Timestamp started_at = 4;
  google.protobuf.Timestamp finished_at = 5;
  // The outputs were reused from an earlier run (a retry from a later task).
  bool reused = 6;
}

message GridRow {
  string task_id = 1;
  // One cell per run, in the order of GetTaskGridResponse.runs.
  repeated TaskCell cells = 2;
}

message GetTaskGridRequest {
  string job_name = 1;
  // Default 25, at most 100.
  int32 runs = 2;
}

message GetTaskGridResponse {
  // Oldest first (left to right), at most `runs`.
  repeated RunBrief runs = 1;
  // Latest version's DAG order first, then tasks only older versions had, in first-seen order.
  repeated GridRow rows = 2;
}
```

The query `ListTaskRunsForRuns(namespace_id, run_ids uuid[])` returns `run_id, task_id, attempt, status, started_at, finished_at, reused_from_run_id`.

- Use `task_runs_namespace_run_idx`.
- Roll fan-out IDs up with the `aggregateStatus` rule in Global Constraints. Write it in Go as `rollUp(statuses []string) string`, table-tested.
- Load the latest version's graph for the row order. If that spec can't be parsed, fall back to the first-seen order.
- An unknown job is NotFound.

- [ ] **Step 1: Write the failing tests** in `insights_grid_test.go`, using the harness:
  - `TestTaskGridOrderAndUnion`:
    - Version 1 has tasks `a → b`; version 2 has `a → c → b`.
    - Make 2 runs on v1 and 1 run on v2.
    - Expected rows: `[a, c, b]`.
    - The v1 runs' `c` cells are UNSPECIFIED. The runs come oldest first.
  - `TestTaskGridFanOut`:
    - Instances `m[0]`, `m[1]`, `m[2]`, where `m[1]` failed on attempt 2 and the others succeeded.
    - Expect one row `m` with a FAILED cell, `instances = 3` and `attempts = 2`.
  - `TestTaskGridLimits`:
    - `runs: 101` → InvalidArgument.
    - The default is 25.
    - An unknown job → NotFound.
    - Another namespace's runs never appear.
  - `TestRollUp`, table-driven over the rule.
- [ ] **Step 2: Run** `go test ./internal/api -run 'TaskGrid|RollUp'`. Expected: FAIL (it doesn't compile yet).
- [ ] **Step 3: Implement.** Regenerate both outputs (Go and UI).
- [ ] **Step 4: Run** `go test ./internal/api`, then `make check-generated-ui` after committing. Expected: PASS.
- [ ] **Step 5: Commit.** `feat(api): InsightsService.GetTaskGrid`

### Task 2: `InsightsService.GetTaskStats`

**Files:** `insights.proto`, `insights.sql`, `internal/api/insights_taskstats.go` (+ test), `scopes.go`, `auth_test.go`.

**Interfaces:** consumes the bucket-free range validation pattern of `GetRunStats` (`internal/api/insights_stats.go`) and `rollUp` (Task 1).

```proto
message TaskStats {
  string task_id = 1;
  // Runs in the range in which the task ran (its final status, instances rolled up).
  int32 runs = 2;
  int32 failed = 3;
  // Of the final succeeded attempt (finished_at - started_at; fan-out: first start to last finish); unset with no successes.
  google.protobuf.Duration duration_p50 = 4;
  google.protobuf.Duration duration_p95 = 5;
  // p50 in the previous period of equal length; unset unless both periods have >= 5 runs of the task.
  google.protobuf.Duration previous_p50 = 6;
  int64 input_tokens = 7;
  int64 output_tokens = 8;
  int64 cost_pusd = 9;
  bool cost_incomplete = 10;
}

message GetTaskStatsRequest {
  string job_name = 1;
  // Required; [from, to), at most 400 days.
  google.protobuf.Timestamp from = 2;
  google.protobuf.Timestamp to = 3;
}

message GetTaskStatsResponse {
  // By duration_p50 descending, tasks without a p50 last, then by task_id.
  repeated TaskStats tasks = 1;
}
```

Aggregate in SQL, the way `GetRunStats` does, and don't pull raw task runs into Go: a job that runs every minute has about 85k task runs in 30 days.

Use one query, `GetTaskStats`:
- **Input rows:** the job's runs created in `[from - (to - from), to)`, joined to their task runs through `task_runs_namespace_run_idx`.
- **Base task ID:** `regexp_replace(task_id, '\[[0-9]+\]$', '')`.
- **Step 1, a per-(run, base task) roll-up:**
  - final status, by the rule in Global Constraints;
  - first start;
  - last finish;
  - token and cost sums over every attempt;
  - `bool_and(cost_complete)`.
- **Step 2, group by base task with a FILTER on the period.** The current period is `created_at >= from`, the previous one `created_at < from`. Use `percentile_cont(0.5)` and `percentile_cont(0.95)` over the durations of succeeded roll-ups in the current period, and `percentile_cont(0.5)` over the previous period's.
- **Go's part:** only the 5-run threshold for `previous_p50`, the ordering, and proto conversion.

`cost_incomplete` follows the `GetRunUsage` rule.

Tests:
- [ ] **Step 1: Write the failing tests.**
  - `TestTaskStatsDurationsAndFailures`:
    - Task `a` succeeds in 4 runs at 10, 20, 30 and 40 s and fails in 1. Expected: p50 25 s, p95 38.5 s, runs 5, failed 1.
    - Task `b` only ever fails. Expected: no p50, sorted last.
  - `TestTaskStatsPreviousPeriod`:
    - 5 runs in each period: `a` takes 10 s before and 20 s now. Expected: `previous_p50 = 10s`.
    - With only 4 runs in the previous period, `previous_p50` is unset.
  - `TestTaskStatsCost`: two attempts at 5 and 7 pusd make 12, and an incomplete attempt sets the flag.
  - `TestTaskStatsFanOut`: instances roll up into one row.
  - `TestTaskStatsValidation`:
    - A missing from or to → InvalidArgument.
    - A range longer than 400 days → InvalidArgument.
    - An unknown job → NotFound.
    - The call is namespace-scoped.
- [ ] **Step 2: Run** `go test ./internal/api -run 'TaskStats'`. Expected: FAIL.
- [ ] **Step 3: Implement**, then regenerate.
- [ ] **Step 4: Run** `go test ./internal/api` and `make check-generated-ui`. Expected: PASS.
- [ ] **Step 5: Commit.** `feat(api): InsightsService.GetTaskStats`

### Task 3: `InsightsService.ListJobFailures`

**Files:** `insights.proto`, `insights.sql` (or reuse `ListRuns` with `statuses = [failed]`), `internal/api/insights_failures.go` (+ test), `scopes.go`, `auth_test.go`.

**Interfaces:** consumes `explain.FromProto(run, taskRuns)` and `explain.Build` (`internal/explain/explain.go`), the same path `ExplainFailure` uses (`internal/api/failures.go:50-110`), and `runToProto` and `taskRunToProto` (`internal/api/convert.go`). Factor the part of `ExplainFailure` that builds the `explain.FailureInput` into a helper: `func (h *handlers) failureInput(ctx, nsID uuid.UUID, r db.<run row>) (explain.FailureInput, error)`. Both callers then use it; do not duplicate it.

```proto
message JobFailure {
  string run_id = 1;
  google.protobuf.Timestamp finished_at = 2;
  FailureClass failure_class = 3;
  // The task the explanation blames; empty for a run-level failure.
  string task_id = 4;
  // One line, redacted (the explanation's summary line).
  string summary = 5;
}

message ListJobFailuresRequest {
  string job_name = 1;
  // Default 5, at most 20.
  int32 limit = 2;
}

message ListJobFailuresResponse {
  // Newest first.
  repeated JobFailure failures = 1;
}
```

`ListJobFailures` must never start a failure-summary workflow or call the summarizer. Read the whole of `ExplainFailure` (internal/api/failures.go) and find where it asks for an LLM summary through `SummaryConfig` and its `Summarizer`. The shared `failureInput` helper must stop before that point, and `ListJobFailures` only builds the explanation.

Ruling: the failure class is computed on read for at most 20 runs. Storing it per failed run, as spec decision "explanation class … stored when the run fails" describes, moves to the Insights PR, which aggregates it across many runs.

Tests:
- [ ] **Step 1: Write the failing tests.**
  - `TestJobFailures`:
    - Three failed runs (a timeout, a tool error, and a run-level error with no task), plus one succeeded run.
    - Expected: three failures, newest first, each with the right class and task_id.
    - Every summary is non-empty and has no newlines.
  - `TestJobFailuresLimits`:
    - limit 21 → InvalidArgument.
    - The default is 5.
    - An unknown job → NotFound.
    - The call is namespace-scoped.
  - `ExplainFailure`'s existing tests still pass, which proves the shared helper didn't change its behaviour.
  - `TestJobFailuresNeverSummarize`: with summaries enabled and a fake summarizer that counts its calls, `ListJobFailures` over three failed runs launches zero summaries.
- [ ] **Step 2: Run** `go test ./internal/api -run 'JobFailures|ExplainFailure'`. Expected: the new tests FAIL.
- [ ] **Step 3: Implement**, then regenerate.
- [ ] **Step 4: Run** `go test ./internal/api` and `make check-generated-ui`. Expected: PASS.
- [ ] **Step 5: Commit.** `feat(api): InsightsService.ListJobFailures`

### Task 4: `RunService.ListJobEvents`, `ListJobEventWaits`, and `WebhookService.ListWebhooks`

**Files:**
- `proto/ajs/v1/run.proto`, `proto/ajs/v1/webhook.proto`
- `sql/queries/events.sql`, `sql/queries/webhooks.sql`
- `internal/api/events.go`, `internal/api/webhooks.go`, with tests
- `scopes.go`, `auth_test.go`

```proto
// run.proto
message JobEvent {
  string id = 1;
  string name = 2;
  google.protobuf.Timestamp received_at = 3;
  // "webhook" or "api".
  string source = 4;
  // The body with secret-looking values redacted (as task inputs are).
  google.protobuf.Value body = 5;
}
message ListJobEventsRequest { string job_name = 1; string name = 2; /* optional filter */ int32 page_size = 3; /* default 50, max 200 */ string page_token = 4; }
message ListJobEventsResponse { repeated JobEvent events = 1; /* newest first */ string next_page_token = 2; }
message ListJobEventWaitsRequest { string job_name = 1; bool open_only = 2; int32 page_size = 3; /* default 50, max 200 */ string page_token = 4; }
message ListJobEventWaitsResponse { repeated EventWait waits = 1; /* newest started first */ string next_page_token = 2; }
// EventWait gains: string run_id = 9;  (set by the new RPC; the per-run path may set it too)

// webhook.proto
message ListWebhooksRequest { string job_name = 1; }
message ListWebhooksResponse { repeated Webhook webhooks = 1; /* active only, run webhook first, then event webhooks by event_name */ }
```

`open_only` keeps only waits in status `waiting` on runs that are not finished, the same condition as `ListOpenEventWaits`. Queries:
- `ListJobEvents` uses `job_events_lookup_idx`.
- `ListJobEventWaits` filters on `namespace_id` and `job_id`, ordered by `started_at DESC, run_id, task_id`. Add the index `event_waits (namespace_id, job_id, started_at DESC)` in a new migration, `00102_job_event_waits_idx.sql`, with a Down. Update the expected version range in `internal/migrate/migrate_test.go` if it needs it.
- `ListWebhooks` lists the job's active webhooks (`revoked_at IS NULL`), building `path` the same way `GetWebhook` does.
- Bodies go through `explain.Redact`.

Tests:
- [ ] **Step 1: Write the failing tests.**
  - Events:
    - Bodies come back redacted. For example, `{"api_key": "<synthetic>", "n": 1}` comes back with `api_key` redacted and `n` kept.
    - The name filter works.
    - Results are newest first.
    - Paging works.
    - Other namespaces and other jobs are excluded.
  - Waits:
    - `open_only` excludes received, timed-out and cancelled waits, and excludes waits on finished runs.
    - `run_id` is set.
    - Results are newest first.
  - Webhooks:
    - Only active webhooks are returned, in the specified order, with paths.
    - A read-only token gets PermissionDenied (scope admin).
    - The response holds no secret field.
  - The migration test passes.
  - **Query plans:** extend `internal/api/insights_explain_test.go`, using its 50k seed, with cases for this PR's new queries: `ListTaskRunsForRuns` (25 runs), `GetTaskStats` (one job, 30 days), `ListJobEvents` and `ListJobEventWaits` (one job). Each case runs `EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON)` and asserts both:
    - there is no Seq Scan on `runs`, `task_runs`, `job_events` or `event_waits`;
    - the rows examined on `runs` and `task_runs` stay bounded. For one job out of 200, the job's runs are about 250, so assert under 2,000 runs rows; task_runs only for those runs.

    Seed task runs and event waits for the selected job so the plans are realistic.
- [ ] **Step 2: Run** `go test ./internal/api -run 'JobEvents|JobEventWaits|ListWebhooks|InsightsQueryPlans'`. Expected: FAIL.
- [ ] **Step 3: Implement**, then regenerate.
- [ ] **Step 4: Run** `make test` and `make check-generated-ui`. Expected: PASS.
- [ ] **Step 5: Commit.** `feat(api): job events, job event waits and ListWebhooks`

### Task 5: Job page shell, tab routes, charts wrapper, GraphView colouring, and RunsBrowser

**Files:**
- Create:
  - `ui/src/pages/job/JobPage.tsx`
  - `ui/src/ui/Chart.tsx`
  - placeholder tabs for every tab in the list below
- Modify:
  - `ui/src/App.tsx`
  - `ui/src/GraphView.tsx`
  - `ui/src/pages/RunsPage.tsx`, refactored into an exported `RunsBrowser({ fixedJob?: string })` used by both `RunsPage` and the Runs tab
  - `ui/package.json`, adding the two pinned dependencies
- Delete: `ui/src/pages/JobPage.tsx`, moving its still-relevant tests.
- Tests: `ui/src/pages/job/JobPage.test.tsx`, and updates to `App.test.tsx` and the `GraphView` and `RunsPage` tests.

**Interfaces produced (later tasks use these):**

- **Routes:**
  - `/jobs/:name` redirects (replace) to `/jobs/:name/overview`, keeping the query string.
  - `/jobs/:name/:tab`, where tab is one of `overview | grid | graph | runs | schedule | code | versions | events`. An unknown tab shows "Page not found."
  - The old `/jobs/:name?version=N` keeps working: it lands on the overview with `?version=N` kept.
- **Shell:**
  - It shows crumbs, the job name and description (from the selected version's spec), and a tab bar of links.
  - The active tab has `aria-current="page"`.
  - On phones, the tab bar scrolls sideways.
- **`useJobVersion(name)`:** returns `{ version: JobVersion | undefined, spec: Spec | null, selected: number, setSelected(n) }`. The selection is read from and written to `?version=N`; `0` means the latest.
- **`<Chart>` wrapper (`ui/src/ui/Chart.tsx`):**
  - `BarChart({ data, series: {key, label, color}[], stacked?: boolean, xKey, height?, ariaLabel })`
  - `LineChart({ data, series, xKey, height?, ariaLabel, valueFormat? })`

  Both are built on `@chakra-ui/charts` (`useChart`, `Chart.Root`) with recharts. Colours are semantic tokens: status colours come from `statusStyle`. Each chart renders a visually hidden `<table>` of its data for screen readers.
- **`GraphView`:** gains an optional prop `statuses?: Record<string, TaskRunStatus>`. A node with a status gets that status's palette fill, plus its icon, so colour is never the only signal. Without the prop it looks exactly as today.
- **`RunsBrowser({ fixedJob })`:** with `fixedJob` set, the job filter field is hidden and every request sets `jobName`. The rest of its URL filter handling is unchanged.
- **Dependencies:** `@chakra-ui/charts@3.38.0` and `recharts@3.11.3`, exact versions with no caret, installed with `npm install --save-exact`.
- **Test fakes:** `ui/src/test/backend.tsx` gains settable fakes for all six new RPCs, following the existing InsightsService fake pattern. Tasks 6–10 use them and never edit `backend.tsx`:
  - `getTaskGrid`
  - `getTaskStats`
  - `listJobFailures`
  - `listJobEvents`, which honours the `name` filter and paging
  - `listJobEventWaits`, which honours `openOnly`
  - `listWebhooks`, which records its calls so a test can assert it was never called

  Document the setter names in a comment at the top of `backend.tsx`.

Tests:
- [ ] **Step 1: Write the failing tests.**
  - The `/jobs/demo` redirect lands on `/jobs/demo/overview`.
  - The tab bar lists the 8 tabs in order, and the active one is marked.
  - `/jobs/demo?version=2` keeps `version=2` after the redirect.
  - An unknown tab shows "Page not found."
  - GraphView with `statuses` marks the failed node with its status text or icon; without the prop, no status icon is shown.
  - `RunsBrowser` with `fixedJob` sends `jobName` and hides the job field.
  - `RunsPage` tests stay green.
  - `Chart` renders the screen-reader table with the data rows.
- [ ] **Step 2: Run** the focused vitest files. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `cd ui && npm test && npm run lint && npx tsc -b && npm run build && npm run size`. Expected: PASS. The first load must not include recharts; check the chunk list that `size` prints.
- [ ] **Step 5: Commit.** `feat(ui): job page tabs shell, charts wrapper, coloured graph, RunsBrowser`

### Task 6: Overview tab

**Files:** `ui/src/pages/job/OverviewTab.tsx` (+ test).

The tab is laid out as follows, each block loading on its own query and failing on its own, the same way Home's `Panel` does. Reuse Home's `Panel`: move it to `ui/src/ui/Panel.tsx` if it isn't already shared.

1. **Stat tiles (30 days),** from `getRunStats({ jobName, from: <local midnight 29 days ago>, to: now, bucket: DAY, timeZone: browser })`. That gives exactly 30 day buckets, today included. Use the same window for the charts. Use `total`.
   - Success rate: succeeded ÷ (succeeded + failed), or "—".
   - Runs.
   - Failures.
   - p50 duration.
   - Cost per run: `total.costPusd / finished runs`, formatted as dollars with the existing usage formatting helper in `ui/src/format.ts`. Add "(incomplete)" when `costIncomplete` is set.
2. **"Runs per day" chart:** a stacked bar chart of succeeded, failed and other per day.
3. **"Duration" chart:** p50 and p95 lines per day. Days with no p50 are gaps, not zero.
4. **"Recent failures":** from `listJobFailures({ jobName, limit: 5 })`. Columns:
   - When (relative time, with a UTC title);
   - Class, shown as a badge with the class name (the same names `ExplainFailure` uses in the UI's `FailureView`);
   - Task;
   - Summary;
   - Run (a link).
   When the list is empty: "No failures."
5. **"Slowest tasks":** from `getTaskStats({ jobName, from: now-30d, to: now })`, the top 5. Columns:
   - Task;
   - p50;
   - p95;
   - Failure rate, failed ÷ runs;
   - Trend: "slower by 40%" when `previousP50` is set and p50 > previousP50 × 1.1; "faster by …" when p50 < previousP50 × 0.9; otherwise "steady". It's text, not just a colour.
   - Cost.
6. **"Next runs":** the first 5 of `getSchedule.nextRunTimes`, in the schedule's zone, with a link to the Schedule tab. Without a schedule: "No schedule."

No block polls; the page is about the past.

Tests:
- [ ] **Step 1: Write the failing tests.**
  - The stat tiles show "80%" for 8 succeeded and 2 failed.
  - Cost per run shows "(incomplete)" when flagged.
  - The charts receive one data row per day: assert on the screen-reader table rows.
  - With no runs at all: "No runs in the last 30 days" shows, and there is no chart table (Review Focus 5).
  - Failures render their class badge and run link, and an empty list shows "No failures."
  - The slowest-task trend text reads "slower by 100%" for 20 s against 10 s, and "steady" when `previousP50` is unset.
  - "No schedule" shows when `getSchedule` answers NotFound.
  - One failing block shows its own error and leaves the rest working.
- [ ] **Step 2–4:** run the focused tests (FAIL), implement, then run `npm test`, lint, `tsc`, build and `size`.
- [ ] **Step 5: Commit.** `feat(ui): job Overview tab`

### Task 7: Grid tab

**Files:** `ui/src/pages/job/GridTab.tsx` (+ test).

- **Data:** `getTaskGrid({ jobName, runs })`. `runs` comes from `?runs=25|50|100`; the default 25 is dropped from the URL.
- **Header row:** a small `RunBars`-style bar for each run, oldest on the left, linking to `/runs/:id`. Each bar's title shows the time.
- **Body:**
  - One row per task: the task ID, then one square per run.
  - A square's colour comes from `statusStyle`, and it carries the status icon at small size, so colour is never the only signal.
  - An UNSPECIFIED cell is an empty outlined square.
- **Cell links:** each cell links to `/runs/:runId/tasks/:taskId` (the existing TaskPage).
- **Cell labels:** the `aria-label` and title read `"<task> · <status> · <attempts> attempts · <started local> – <finished local>"`. For fan-out cells, add `" · N instances"`.
- **Scrolling:** the grid scrolls sideways within its box, and the task column stays sticky.
- **Polling:** every 5 s while any run is pending or running, otherwise every 30 s.
- **Empty state:** "No runs yet."

Tests:
- [ ] **Step 1: Write the failing tests.**
  - Rows follow the response order.
  - Cells link to the task page.
  - A failed fan-out cell's label contains "failed" and "3 instances".
  - An UNSPECIFIED cell has no link and is labelled "did not run".
  - Choosing 50 runs sets `?runs=50` and requests 50.
  - The poll interval is 5 s while a run is running: assert the `pollMs` function's result, or use fake timers.
  - The empty state.
- [ ] **Step 2–4:** as before.
- [ ] **Step 5: Commit.** `feat(ui): job Grid tab`

### Task 8: Graph, Runs and Schedule tabs

**Files:** `GraphTab.tsx`, `RunsTab.tsx`, `ScheduleTab.tsx` (+ tests).

- **Graph:**
  - A run picker lists the job's last 25 runs (`listRuns({ jobName, pageSize: 25 })`), labelled "<short id> · <status> · <relative time>". The default is the newest run, and the choice is kept in `?run=<id>`.
  - The graph comes from the selected version's spec (`useJobVersion`).
  - Node statuses come from `getRun(runId).taskRuns`, rolled up per base task with `latestAttempts` and `aggregateStatus` from `ui/src/status.ts`.
  - Without any run, show the plain graph.
  - An unparseable spec shows "The graph is unavailable: this version's spec could not be read." (Review Focus 3).
  - Polling: 5 s while the selected run isn't finished.
- **Runs:** `<RunsBrowser fixedJob={name} />`.
- **Schedule:** carries over the old page's ScheduleSection, plus:
  - all 20 `nextRunTimes` in the schedule's zone, with UTC on hover;
  - Pause and Resume buttons that need scope `run` (disabled with "Needs a token with the run scope" otherwise). Pause opens a small form with an optional note of at most 1000 characters;
  - a link to `/calendars/:calendar` when a calendar is set;
  - the coverage warning.

  Without a schedule: "This job has no schedule. Add one in the job's spec."

Tests:
- [ ] **Step 1: Write the failing tests.**
  - The Graph tab colours a failed task, and `?run=` selects a run.
  - An unparseable spec shows the unavailable text.
  - The Runs tab sends `jobName`.
  - The Schedule tab:
    - lists 20 times;
    - pausing with the note "maintenance" calls `pauseSchedule({ jobName, note: "maintenance" })` and reloads;
    - shows the disabled state without the scope;
    - shows the calendar link;
    - shows the no-schedule text.
- [ ] **Step 2–4:** as before.
- [ ] **Step 5: Commit.** `feat(ui): job Graph, Runs and Schedule tabs`

### Task 9: Code and Versions tabs, with a line diff

**Files:** `CodeTab.tsx`, `VersionsTab.tsx`, `ui/src/pages/job/diff.ts` (+ tests).

**Interfaces produced:**
- `formatSpec(raw: string): string`
  - It pretty-prints JSON with 2-space indentation and object keys sorted recursively.
  - It returns `raw` unchanged when the text doesn't parse.
- `diffLines(a: string[], b: string[]): DiffRow[]`, where `type DiffRow = { kind: "same" | "removed" | "added" | "changed"; left?: { n: number; text: string }; right?: { n: number; text: string } }`.
  - It's an LCS line diff.
  - Adjacent removed and added runs pair up into "changed" rows.
  - It refuses inputs over 5000 lines per side by returning `null`. The UI then shows "Too large to compare here."

**Code tab:**
- version facts: version, code ref, spec digest, deployed time, schedule;
- the formatted spec in a monospace, scrollable, line-numbered block;
- a "Copy" button.

**Versions tab:**
- The version list, newest first and paged, carried over from the old page's VersionList.
- Two pickers, "Compare" and "with", default the previous version against the selected one. They are kept in `?from=N&to=M`.
- A side-by-side diff table:
  - removed lines in the red palette, marked with "−";
  - added lines in the green palette, marked with "+";
  - changed lines shown on both sides.
- A toggle "Show only changes" collapses unchanged runs longer than 6 lines to "… N unchanged lines".
- With only one version: "Only one version so far."

Tests:
- [ ] **Step 1: Write the failing tests.**
  - `formatSpec` sorts keys and returns invalid text unchanged.
  - `diffLines` table cases:
    - identical input gives all "same";
    - one inserted line gives one "added";
    - an edited line gives one "changed";
    - more than 5000 lines gives `null`.
  - The Versions tab:
    - `?from=1&to=2` shows the changed line on both sides with its markers;
    - "Show only changes" collapses the unchanged lines;
    - with one version, it shows the text.
  - The Code tab shows the raw text for an unparseable spec (Review Focus 3).
- [ ] **Step 2–4:** as before.
- [ ] **Step 5: Commit.** `feat(ui): job Code and Versions tabs with a side-by-side diff`

### Task 10: Events and webhooks tab

**Files:** `EventsTab.tsx` (+ test).

- **"Open waits":** `listJobEventWaits({ jobName, openOnly: true })`. Columns:
  - Run (link) and task;
  - event name;
  - since;
  - deadline, as a relative time with a UTC title.
- **"Recent events":** `listJobEvents({ jobName, pageSize: 50 })`. Columns:
  - received (relative time);
  - name;
  - source;
  - body, as a collapsed `JsonView` that expands on click.
  A name filter input writes `?event=`. A "Load more" button follows the page token.
- **"Webhooks":** only when the session has scope admin, from `listWebhooks({ jobName })`. Columns:
  - kind ("Runs", or "Event: <name>");
  - path, shown as code, with a copy button;
  - created;
  - last used.
  Without admin, don't call the RPC; show "Webhooks are shown to admin tokens only." (Review Focus 4).
- **Polling:** waits every 30 s. Events don't poll, since bodies can be up to 64 KiB each; a "Refresh" button reloads them.

Tests:
- [ ] **Step 1: Write the failing tests.**
  - Open waits link to their run.
  - Event bodies render the server's redacted value.
  - The `?event=` filter is sent.
  - Load more works.
  - An admin session sees the webhooks with their paths.
  - A read-only session never calls `listWebhooks` (spy on the fake) and sees the admin-only text.
- [ ] **Step 2–4:** as before.
- [ ] **Step 5: Commit.** `feat(ui): job Events and webhooks tab`

### Task 11: End-to-end checks and docs

**Files:** `ui/e2e/flow.spec.ts`, `docs/api.md`, `docs/running-locally.md`.

- [ ] **Step 1: Update the existing e2e flow,** which visits the old job page. Then add checks in all projects unless noted:
  - **Overview:** shows "Runs per day" with a chart table of 30 rows, and the stat tiles.
  - **Grid:** a cell link opens a task page.
  - **Graph:** the graph renders nodes for the run's tasks.
  - **Code:** shows the spec text, including the job's name.
  - **Versions:** deploy a second version of the e2e test job with one changed field (in the flow's own setup). The diff shows a changed row.
  - **Events:** send an event through the API in the test, and it appears under "Recent events". The admin token sees the "Webhooks" section.
  - **Phones:** the tab bar scrolls and there is no horizontal page overflow on any tab.
- [ ] **Step 2: Run** the compose suite on a fresh stack with a unique `SMOKE_PROJECT`:
  - `bash deploy/smoke.sh up && bash deploy/smoke.sh check && bash deploy/smoke.sh e2e-jobs && bash deploy/smoke.sh e2e`
  - Always finish with `bash deploy/smoke.sh down`, and check `docker ps` for leftover containers. Leave the `ajs-demo` project alone: it belongs to the user.
  - Expected: all example checks pass, and every Playwright test passes except the project-specific skips.
- [ ] **Step 3: Update the docs.**
  - `docs/api.md`: the six new RPCs with their limits, scopes and the redaction of event bodies.
  - `docs/running-locally.md`: the job page tabs.
- [ ] **Step 4: Run** `make test` and `cd ui && npm test`. Expected: PASS.
- [ ] **Step 5: Commit.** `test(e2e): job page tabs; docs for job tabs`
