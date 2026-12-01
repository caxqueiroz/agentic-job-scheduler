# Insights Page Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build an Insights page (`/insights`) that shows run patterns
(trends, failure heatmaps, failure causes and leaderboards) with drill-down
to the Runs page. It is backed by stored failure causes and two new
aggregate RPCs.

**Architecture:**
- A background classifier in the API process stores each failed run's cause
  in `run_failure_classes`.
- `InsightsService` gains `GetFailureStats` and `GetJobStats`, and
  `ListRunsRequest` gains a `failure_classes` filter.
- The React page reads `GetRunStats`, `GetFailureStats`, `GetJobStats` and
  `GetTaskStats`. Its range and job live in the URL.

**Tech Stack:**
- Server: Go, Connect-RPC, buf (local plugins), sqlc, goose, Postgres.
- UI: React 19, Chakra UI v3, TanStack Query, recharts through `ui/Chart`,
  Vitest and Playwright.

**Spec:** `docs/superpowers/specs/2026-12-01-insights-page-design.md`
(parent: `docs/superpowers/specs/2026-11-30-ui-redesign-design.md`, item 8
and decisions 6–7).

## Global Constraints

- Every query on job or run data is scoped by namespace.
- Never edit generated code. Regenerate with buf, which uses local plugins
  only, and with sqlc.
- Never log secrets, tokens, task inputs or personal data. The classifier
  logs run ids and counts only.
- Never call a language model provider. The classifier uses
  `explain.Failure` only.
- Use synthetic data only in tests, fixtures and examples.
- Every aggregate RPC takes an IANA `time_zone`. Buckets use
  `date_trunc(..., created_at AT TIME ZONE tz)`, and range filters stay on
  `created_at`. Ranges are capped at 400 days.
- A new index needs an EXPLAIN test on 50k seeded runs, in
  `internal/api/insights_explain_test.go`.
- UI:
  - the Airflow 3.4 look;
  - no cron patterns on the page (the e2e regex is `/\s\*\s\*\s/`);
  - times from `stamp()` in `ui/src/time.ts` (`YYYY-MM-DD HH:mm:ss`);
  - state colours from the existing state solids and `chartColor.ts`;
  - links use `linkStyle`;
  - tables use `DataTable`, with `meta: { align: "end" }` for number columns.
- Cost is in picodollars (`cost_pusd`). Show dollars, and mark incomplete cost
  the way the job Overview does.
- Commits end with the trailers:

  ```
  Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>
  Claude-Session: https://claude.ai/code/session_01BJ2uP8h3sxzq27i6kmTuLc
  ```

## Review Focus

1. **An empty namespace, or a range with no runs.** Every chart and table
   shows an empty state, with no NaN or "Infinity%". Tests are in Tasks 3 and
   4.
2. **A failure not yet classified.** It counts in the heatmaps but not in a
   class. The by-cause card says "N still being classified". Tests are in
   Tasks 3 and 5.
3. **A time zone whose DST shift falls inside the range** (America/New_York,
   March). The hour-of-week cell and the day buckets follow local time. The
   test is in Task 3.
4. **A job filter naming a deleted or unknown job.** The server returns
   NotFound and the page shows "No job named X". The test is in Task 4.
5. **A custom range that is reversed, or longer than 400 days.** The picker
   blocks it with a message, and no request is sent. The test is in Task 4.

---

## Order and parallelism

1. Task 1 runs alone.
2. Then Tasks 2 and 4 run in parallel.
3. Then Tasks 3, 5 and 6 run in parallel.
4. Task 7 runs last.

UI tasks use the test backend fakes from Task 1, so they never wait for
server tasks.

---

### Task 1: Contracts (proto, generated code, stubs, test fakes, shared runs URL helpers)

**Files:**
- Modify: `proto/ajs/v1/insights.proto`, `proto/ajs/v1/run.proto`
- Regenerate: `gen/` (Go) and `ui/src/gen/` (TS) via the repo's generate target
- Create: `internal/api/insights_failurestats.go` (stubs only)
- Modify: `ui/src/test/backend.tsx`, `ui/src/pages/runsFilters.ts`,
  `ui/src/pages/RunsPage.tsx`

**Interfaces (Produces):**

1. **Proto additions to `InsightsService`:**

   ```proto
   // GetFailureStats returns where and when failed runs created in a range fall.
   rpc GetFailureStats(GetFailureStatsRequest) returns (GetFailureStatsResponse) {}
   // GetJobStats returns per-job run counts, failures, duration percentiles, tokens and cost in a range.
   rpc GetJobStats(GetJobStatsRequest) returns (GetJobStatsResponse) {}

   message GetFailureStatsRequest {
     string job_name = 1;                    // empty: every job
     google.protobuf.Timestamp from = 2;     // required, [from, to)
     google.protobuf.Timestamp to = 3;       // required, at most 400 days after from
     string time_zone = 4;                   // IANA; empty means UTC
   }
   message JobDayFailures { string job_name = 1; google.protobuf.Timestamp day = 2; int32 failed = 3; }
   message HourOfWeekFailures { int32 weekday = 1; /* 0 = Monday … 6 = Sunday */ int32 hour = 2; /* 0–23 local */ int32 failed = 3; }
   message ClassFailures { FailureClass failure_class = 1; int32 failed = 2; }
   message GetFailureStatsResponse {
     repeated JobDayFailures by_job_day = 1;      // non-zero cells only, ordered by job_name, day
     repeated HourOfWeekFailures by_hour_of_week = 2; // non-zero cells only
     repeated ClassFailures by_class = 3;         // non-zero, ordered by failed desc
     int32 unclassified = 4;                      // failed runs with no stored class yet
     int32 total = 5;
   }
   message GetJobStatsRequest {
     google.protobuf.Timestamp from = 1;
     google.protobuf.Timestamp to = 2;
     string time_zone = 3;
   }
   message JobStats {
     string job_name = 1;
     int32 runs = 2;
     int32 failed = 3;
     google.protobuf.Duration duration_p50 = 4;   // of succeeded runs; unset with none
     google.protobuf.Duration duration_p95 = 5;
     google.protobuf.Duration previous_p50 = 6;   // previous equal-length period; unset unless both periods have >= 5 succeeded runs
     int64 input_tokens = 7;
     int64 output_tokens = 8;
     int64 cost_pusd = 9;
     bool cost_incomplete = 10;
   }
   message GetJobStatsResponse { repeated JobStats jobs = 1; } // jobs with >= 1 run in range, ordered by job_name
   ```

2. **`run.proto` `ListRunsRequest`:** add
   `repeated FailureClass failure_classes = 11;` with the comment
   `// Failed runs whose stored cause is one of these; empty: no filter.`
   If field 11 is taken, use the next free number and record it in the
   report.
3. **Go stubs.** `func (s *InsightsServer) GetFailureStats(...)` and
   `GetJobStats(...)` return `connect.NewError(connect.CodeUnimplemented, ...)`.
   Task 3 replaces them.
4. **Test fakes in `ui/src/test/backend.tsx`:**
   - init keys `failureStats` and `jobStats`, with response inits that
     default to empty;
   - spies `getFailureStats(req)` and `getJobStats(req)`;
   - document them in the header table, as the others are.
   - `listRuns` honours `failureClasses` only by recording the request; the
     spy already exists.
5. **Runs URL helpers.** Move `readFilters` and `toParams` from
   `RunsPage.tsx` into `runsFilters.ts`, exported as
   `readFilters(params: URLSearchParams): Filters` and
   `filtersToParams(f: Filters): URLSearchParams`. Extend `Filters` with
   `classes: FailureClass[]`, where `noFilters.classes = []`. The URL param is
   `class`, repeated, holding the lowercase enum name without its prefix,
   e.g. `timeout` or `rate_limit`. `isFiltered` counts `classes`. RunsPage
   sends `failureClasses` in `ListRuns`. Task 5 adds the toolbar control.

- [ ] **Step 1:** Write a failing Vitest in `ui/src/pages/runsFilters.test.ts`:
  - `filtersToParams({...noFilters, job:"a", statuses:[RunStatus.FAILED], classes:[FailureClass.TIMEOUT], after:"2026-11-01T00:00", before:"2026-11-02T00:00"}).toString()`
    equals
    `"job=a&status=failed&class=timeout&after=2026-11-01T00%3A00&before=2026-11-02T00%3A00"`;
  - `readFilters` of that string round-trips to the same `Filters`;
  - an unknown `class=bogus` is dropped.

  Adjust the param order in the test if `status` comes after `job` in the
  existing encoder, and keep the existing order.
- [ ] **Step 2:** Run `cd ui && npx vitest run src/pages/runsFilters.test.ts`.
  Expected: FAIL, because `filtersToParams` is not exported.
- [ ] **Step 3:** Edit the protos, regenerate (`make generate`, or the repo's
  proto target), add the Go stubs, move the helpers, and add the fakes.
- [ ] **Step 4:** Run `go build ./... && go test ./internal/api/... && cd ui && npm run typecheck && npx vitest run`.
  Expected: all pass. The RunsPage tests still pass, and a new RunsPage test,
  "sends failureClasses from ?class=", passes.
- [ ] **Step 5:** Commit `feat(api): insights failure and job stats contracts; runs class filter param`.

---

### Task 2: Store failure causes (table, classifier loop, ListRuns filter)

**Files:**
- Create: `sql/migrations/00103_run_failure_classes.sql`,
  `sql/queries/failure_classes.sql`,
  `internal/api/failure_classifier.go`,
  `internal/api/failure_classifier_test.go`
- Modify: `internal/api/setup.go` (start the loop),
  `sql/queries/runs.sql` (`ListRuns` filter), the ListRuns handler, and
  regenerate sqlc.

**Interfaces:**
- Consumes: `ListRunsRequest.failure_classes` (Task 1), and
  `(h *handlers) failureInput(ctx, nsID, runRow)` plus `explain.Failure` in
  `internal/api/failures.go`.
- Produces:
  - the table
    `run_failure_classes(namespace_id uuid, run_id uuid, failure_class smallint NOT NULL, task_id text NOT NULL DEFAULT '', classified_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (namespace_id, run_id), FOREIGN KEY (namespace_id, run_id) REFERENCES runs ON DELETE CASCADE)`.
    Use whatever FK form `runs` supports, matching `run_failure_summaries`.
    `failure_class` stores the proto enum number.
  - Queries:
    - `ClaimUnclassifiedFailedRuns(row_limit)` selects failed runs with no
      class row, ordered by `finished_at DESC NULLS LAST`, across namespaces,
      returning namespace_id and id. It uses
      `FOR UPDATE OF runs SKIP LOCKED` inside a transaction, so several API
      replicas never double-work.
    - `InsertFailureClass(namespace_id, run_id, failure_class, task_id)`
      uses `ON CONFLICT DO NOTHING`.
  - `type FailureClassifier struct`, built with
    `NewFailureClassifier(pool, h *handlers, logger, FailureClassifierConfig{Interval time.Duration /* default 30s */, Batch int /* default 100 */})`.
    `Run(ctx)` loops until ctx is done, and `RunOnce(ctx) (int, error)`
    classifies one batch and returns the count.

- [ ] **Step 1:** Write failing tests in `failure_classifier_test.go` with
  `testdb`:
  - `TestClassifierStoresCause`: a failed run whose task error is a timeout
    yields a row with `FAILURE_CLASS_TIMEOUT` and the task id.
  - `TestClassifierSkipsClassified`: a second `RunOnce` returns 0.
  - `TestClassifierNewestFirst`: with `Batch: 1` and two failed runs, the
    newer `finished_at` is classified first.
  - `TestClassifierIgnoresOtherStatuses`: succeeded and cancelled runs get no
    row.
  - `TestListRunsFailureClassFilter`: with two failed runs of different
    classes, `ListRuns{failure_classes:[TIMEOUT]}` returns one, and a run in
    another namespace is never returned.
- [ ] **Step 2:** Run `go test ./internal/api -run 'Classifier|FailureClassFilter'`.
  Expected: FAIL, undefined.
- [ ] **Step 3:** Implement the pieces.
  - Write the migration, queries, classifier and setup wiring. Start the loop
    in the same place `setup.go` starts the Slack sender, and stop it with
    the server context.
  - An error on one run is logged with the run id only, and the loop moves
    on. Insert `FAILURE_CLASS_UNSPECIFIED`, so a broken run is not retried
    forever.
  - Add the ListRuns filter: when `failure_classes` is non-empty, use
    `AND EXISTS (SELECT 1 FROM run_failure_classes c WHERE c.namespace_id = r.namespace_id AND c.run_id = r.id AND c.failure_class = ANY(@failure_classes))`.
- [ ] **Step 4:** Run `go test ./internal/api/... ./internal/migrate/...`.
  Expected: PASS.
- [ ] **Step 5:** Commit `feat(api): store each failed run's cause with a background classifier`.

---

### Task 3: `GetFailureStats` and `GetJobStats`

**Files:**
- Modify: `internal/api/insights_failurestats.go` (replace the stubs),
  `sql/queries/insights.sql`,
  `internal/api/insights_explain_test.go`
- Create: `internal/api/insights_failurestats_test.go`,
  `internal/api/insights_jobstats_test.go`
- Create if the EXPLAIN tests need it: `sql/migrations/00104_insights_failure_idx.sql`

**Interfaces:**
- Consumes: the Task 1 messages and the Task 2 table.
- Produces: real `GetFailureStats` and `GetJobStats`.
  - Validation matches `GetRunStats`: from and to are required, from < to,
    and the range is ≤ 400 days.
  - A bad zone gives InvalidArgument.
  - An unknown job gives NotFound.
  - Percentiles use `percentile_cont` over the same duration definition as
    `GetRunStats`. Cost and tokens use the same sums and the same
    `cost_incomplete` rule as `GetRunStats`; reuse its SQL fragments.

- [ ] **Step 1:** Write failing table-driven tests.
  - **GetFailureStats:**
    - three failed runs on two days for job A and one for B gives the
      `by_job_day` cells `[A d1 2, A d2 1, B d1 1]`;
    - a run at Monday 09:30 local in `Europe/Paris` gives `weekday 0, hour 9`;
    - **DST:** a failure at 2026-03-08 07:30 UTC in `America/New_York` lands
      on day 2026-03-08 at hour 3;
    - one classified TIMEOUT and one unclassified give
      `by_class [TIMEOUT 1]`, `unclassified 1` and `total 2`;
    - succeeded runs are ignored;
    - another namespace's failures are never counted;
    - an empty range gives empty lists and `total 0`;
    - a job filter narrows every list;
    - range > 400 days gives InvalidArgument.
  - **GetJobStats:**
    - two jobs give rows ordered by name, with runs, failed and p50/p95
      matching hand-computed values on synthetic durations;
    - `previous_p50` is unset with fewer than 5 succeeded runs in either
      period, and set with 5 or more;
    - cost and tokens sum, and `cost_incomplete` is true when one run has an
      unpriced call;
    - another namespace is excluded;
    - no runs gives an empty list.
- [ ] **Step 2:** Run `go test ./internal/api -run 'FailureStats|JobStats'`.
  Expected: FAIL with Unimplemented.
- [ ] **Step 3:** Add the SQL queries and handlers. Then add EXPLAIN cases
  for both queries to `insights_explain_test.go`, in the style of the
  existing cases: 50k seeded runs, and assert that no Seq Scan on `runs` is
  used. Add an index in `00104` only if a case needs one.
- [ ] **Step 4:** Run `go test ./internal/api/...`.
  Expected: PASS.
- [ ] **Step 5:** Commit `feat(api): GetFailureStats and GetJobStats`.

---

### Task 4: Insights page shell and trends

**Files:**
- Create:
  - `ui/src/pages/InsightsPage.tsx`;
  - `ui/src/pages/insights/params.ts` (+ `params.test.ts`);
  - `ui/src/pages/insights/Trends.tsx`;
  - `ui/src/pages/insights/drill.ts` (+ test);
  - `ui/src/pages/InsightsPage.test.tsx`.
- Modify: `ui/src/App.tsx` (route `/insights`),
  `ui/src/shell/Sidebar.tsx` (the "Insights" item after Schedules, icon
  `LuChartColumn` or the closest lucide chart icon; update the comment).

**Interfaces:**
- Consumes: the Task 1 fakes and `filtersToParams` / `noFilters` from
  `runsFilters.ts`.
- Produces, for Tasks 5 and 6:
  - `type InsightsRange = { key: "7d"|"30d"|"90d"|"12m"|"custom"; from: Date; to: Date; bucket: StatsBucket }`.
  - `useInsightsParams(): { range: InsightsRange; job: string; setRange(...); setJob(...) }`.
    - URL params are `range=7d|30d|90d|12m|custom`, `from` and `to`
      (`YYYY-MM-DD`, local, custom only), and `job`.
    - The default is `30d`.
    - `to` is the start of tomorrow, local. `from` is `to` minus N days, or
      minus 12 months for `12m`.
    - The bucket is DAY, except WEEK for `12m` and for a custom range over
      120 days.
  - `runsHref(opts: { job?: string; statuses?: RunStatus[]; classes?: FailureClass[]; late?: boolean; from?: Date; to?: Date }): string`
    in `drill.ts`. It returns `/runs?…`, with after and before as local
    `YYYY-MM-DDTHH:mm`.
  - `browserZone(): string`. Use the existing helper if there is one.
  - `InsightsPage` renders, in order:
    1. `<PageHeader title="Insights">` with the range picker and job select.
       The job options come from `ListJobSummaries` or the existing jobs
       list hook.
    2. `<Trends/>`.
    3. A `<FailurePatterns range job/>` slot.
    4. A `<Leaderboards range job/>` slot.

    Tasks 5 and 6 create those two components and add one import line each.
    Until they exist, this task leaves `{/* FailurePatterns: Task 5 */}` and
    `{/* Leaderboards: Task 6 */}` comments in place.
- **Trends** has five chart cards from `GetRunStats` with the browser zone:
  - runs stacked by status;
  - success rate (succeeded ÷ finished, or a gap when nothing finished);
  - p50 and p95;
  - late;
  - cost in dollars, with an "incomplete" marker.

  Clicking a bar navigates to `runsHref` for that bucket's window (and
  status, or `late`). Charts load lazily, as `home/RunsChart` does.

- [ ] **Step 1:** Write failing tests.
  - `params.test.ts`:
    - `30d` on 2026-12-01 local gives from 2026-11-02 and to 2026-12-02;
    - `12m` gives bucket WEEK;
    - a custom range with from after to gives an error message;
    - custom > 400 days gives an error message.
  - `drill.test.ts`: `runsHref({job:"a", statuses:[FAILED], from, to})`
    equals `/runs?job=a&status=failed&after=…&before=…`.
  - `InsightsPage.test.tsx`:
    - the rail has an "Insights" link to `/insights`;
    - `getRunStats` is called with the job, the bucket and a non-empty
      `timeZone`;
    - changing the range to 7d updates the URL and re-queries;
    - an empty response shows "No runs in this range" in each trend card,
      with no "NaN" in the text;
    - a NotFound from `getRunStats` with `?job=ghost` shows "No job named
      ghost";
    - a reversed custom range shows the message and sends no request.
- [ ] **Step 2:** Run `cd ui && npx vitest run src/pages/insights src/pages/InsightsPage.test.tsx`.
  Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run `cd ui && npm run lint && npm run typecheck && npx vitest run`.
  Expected: PASS.
- [ ] **Step 5:** Commit `feat(ui): Insights page with range, job filter and trend charts`.

---

### Task 5: Failure patterns and the Runs page cause filter

**Files:**
- Create:
  - `ui/src/pages/insights/FailurePatterns.tsx`;
  - `ui/src/pages/insights/heatmaps.ts` (+ `heatmaps.test.ts`), for pure
    cell maths;
  - `ui/src/pages/insights/FailurePatterns.test.tsx`.
- Modify:
  - `ui/src/pages/InsightsPage.tsx` (replace the Task 5 comment with the
    component);
  - `ui/src/pages/RunsToolbar.tsx` (a "Cause" multi-select, with labels from
    `classLabel`);
  - the RunsPage tests.

**Interfaces:**
- Consumes: `InsightsRange` and `runsHref` (Task 4), the `getFailureStats`
  fake (Task 1), and the `classes` filter (Task 1).
- Produces: `FailurePatterns({ range, job }: { range: InsightsRange; job: string })`.
  It makes one `GetFailureStats` query and renders four cards.
  - **Job × day heatmap.** CSS grid with rows = jobs and columns = days in
    range. For `12m`, use weeks: sum the days of each week. Colour is a red
    ramp by count. Each cell links to `runsHref({job, statuses:[FAILED], from:day, to:day+1})`.
  - **Hour-of-week heatmap.** 7 rows (Mon–Sun) by 24 columns. It has no
    drill-down, because the Runs page has no hour filter. The tooltip shows
    the count.
  - **Month calendar.** One month grid per month in range, with 3 at most.
    For longer ranges, use the most recent 3. Days are shaded by failures,
    and a day links to the Runs page for that day.
  - **By cause.** Horizontal bars of `by_class` with `classLabel`. Each bar
    links to `runsHref({job, statuses:[FAILED], classes:[c], from, to})`. A
    footer reads "N still being classified" when `unclassified > 0`.
  - Every card shows "No failures in this range" when `total === 0`.

- [ ] **Step 1:** Write failing tests.
  - `heatmaps.test.ts`:
    - `jobDayGrid` fills zeros for missing days;
    - the week roll-up sums correctly;
    - `colorStep(0) === 0` and the maximum count maps to the top step;
    - the month grid starts on Monday.
  - `FailurePatterns.test.tsx`:
    - a cell's link has the right `/runs?…` href;
    - the cause bar for TIMEOUT links with `class=timeout`;
    - `unclassified: 3` shows "3 still being classified";
    - `total 0` shows the empty text in all four cards.
  - A RunsPage test: choosing "Timeout" in Cause sets `?class=timeout` and
    sends `failureClasses: [TIMEOUT]`.
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run `cd ui && npm run lint && npm run typecheck && npx vitest run`.
  Expected: PASS.
- [ ] **Step 5:** Commit `feat(ui): Insights failure heatmaps and causes; filter runs by cause`.

---

### Task 6: Leaderboards

**Files:**
- Create: `ui/src/pages/insights/Leaderboards.tsx`,
  `ui/src/pages/insights/leaders.ts` (+ `leaders.test.ts`),
  `ui/src/pages/insights/Leaderboards.test.tsx`
- Modify: `ui/src/pages/InsightsPage.tsx` (replace the Task 6 comment)

**Interfaces:**
- Consumes: `InsightsRange` and `runsHref` (Task 4), and the
  `getJobStats` and `getTaskStats` fakes.
- Produces: `Leaderboards({ range, job })`.
  - With no job, it shows four DataTables from `GetJobStats`, top 10 each:
    - **Top failing:** failed desc, with failure % as a second column.
      Excludes jobs with 0 failed.
    - **Slowest:** p95 desc.
    - **Getting slower:** (p50 − previous_p50) ÷ previous_p50, desc. Only
      rows with `previous_p50` set and a positive change. Show "+42%".
    - **Most expensive:** cost desc, in dollars with 2 decimals, or "<$0.01".
      Show "incomplete" when flagged.
  - With a job, it shows two tables from `GetTaskStats(job, from, to)`:
    "Slowest tasks" (p95 desc) and "Most expensive tasks".
  - Job names link to `/jobs/<name>`. The failure count links to
    `runsHref({job, statuses:[FAILED], from, to})`.
  - Number columns use `align: "end"`.
  - Empty tables say "Nothing to rank in this range".

- [ ] **Step 1:** Write failing tests.
  - `leaders.test.ts`:
    - the ordering of each list, with ties broken by name;
    - Getting slower drops rows without `previous_p50` and rows that got
      faster;
    - `dollars(5_000_000_000n)` gives `"$0.01"`, and `dollars(1n)` gives
      `"<$0.01"`.
  - `Leaderboards.test.tsx`:
    - with no job there are four tables, and `getJobStats` is called with
      the zone;
    - with `job=a`, `getTaskStats` is called, and the "Slowest tasks" table
      is shown;
    - the failure-count link href is correct;
    - the empty response shows the empty text.
- [ ] **Step 2:** Run the tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run `cd ui && npm run lint && npm run typecheck && npx vitest run`.
  Expected: PASS.
- [ ] **Step 5:** Commit `feat(ui): Insights leaderboards for jobs and tasks`.

---

### Task 7: e2e, docs, demo

**Files:** `ui/e2e/flow.spec.ts`, `docs/running-locally.md` (the UI tour),
and `docs/api.md` (or wherever `InsightsService` is documented). Find it
with grep.

- [ ] **Step 1:** Extend the Playwright flow.
  - Open `/insights`. The trend cards render.
  - After the e2e failing job has run, the by-cause card or the heatmap shows
    a failure within 60 s. The classifier interval may be set lower in
    `compose.test.yaml` through an env var if Task 2 exposed one; otherwise
    wait.
  - Clicking a heatmap cell lands on `/runs` with `status=failed`.
  - Add `/insights` to the no-cron regex pages and to the contrast and
    overflow sweep.
- [ ] **Step 2:** Run the compose suite with
  `SMOKE_PROJECT=ajs-insights-$RANDOM deploy/smoke.sh up && … e2e-jobs && … e2e`,
  then always run `down` and check `docker ps`.
  Expected: every example check passes, and Playwright passes apart from
  project skips.
- [ ] **Step 3:** Update the docs (the Insights section of the UI tour, and
  the two RPCs).
- [ ] **Step 4:** Rebuild the demo stack
  (`docker compose -f deploy/compose.yaml -f deploy/compose.test.yaml -p ajs-demo up -d --build --no-deps api ui`).
  Take screenshots of `/insights` in light and dark at 1440×900 into the
  scratchpad `shots/`.
- [ ] **Step 5:** Run `make test` and `cd ui && npm test`, then commit
  `test(e2e): Insights page; docs`.
