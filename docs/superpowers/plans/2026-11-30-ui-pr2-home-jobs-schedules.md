# UI PR 2 — Home, Jobs list and Schedules (with their server side) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ship the first Airflow-style screens the user can see: a Home dashboard (health, 24 h counts, failing jobs, late and waiting runs, next runs, coverage warnings), a Jobs list with run bars and success rates, and a Schedules page with a week and month calendar. The server side behind them lands in the same PR.

**Architecture:** A new Connect service, `InsightsService`, has four read-only RPCs: `GetSystemHealth`, `ListJobSummaries`, `GetRunStats` and `ListSchedules`. All of them are namespace-scoped and backed by sqlc queries. Upcoming run times are computed in Go from the schedule row and its calendar, not read from Temporal. A `component_heartbeats` table records each background loop's last good pass. In the UI, three pages built on the PR 1 shell call these RPCs through the existing `useQuery` hook (TanStack Query). Filters and views live in the URL.

**Tech Stack:** Go 1.25, Connect-RPC, buf (local plugins), sqlc, goose, Postgres, Temporal SDK. The UI uses React 19, Chakra UI v3, TanStack Query and Table, Vitest with Testing Library, and Playwright. It adds no new npm or Go dependencies.

**Spec:** `docs/superpowers/specs/2026-11-30-ui-redesign-design.md`. Task 0 below records the re-cut delivery order: the old PRs 2 and 3 are merged into this one, and the remaining stats RPCs move to the PRs whose pages use them.

## Global Constraints

- Every query on job or run data is scoped by namespace (`WHERE namespace_id = @namespace_id`). The `component_heartbeats` table is system data with no namespace.
- Never log secrets, tokens, task inputs or personal data. Health details never carry URLs or secrets.
- Synthetic data only in tests, fixtures and examples.
- Never edit generated code. Regenerate with `GODEBUG=goindex=0 make generate`, which runs buf for Go and TypeScript plus sqlc. buf uses local plugins only.
- Go style: `log/slog`, wrapped errors (`fmt.Errorf("...: %w", err)`), early returns, table-driven tests, no `any` in interface method parameters.
- No Temporal workflow changes, so no replay test is needed. If one becomes necessary, stop and report.
- Every `InsightsService` RPC requires scope `read` (spec: "`InsightsService` (scope `read`, all namespace-scoped)").
- Every aggregate RPC takes an IANA `time_zone`. Buckets use `date_trunc(..., created_at AT TIME ZONE tz)`, and range filters stay on the existing `created_at` indexes (spec decision 6).
- Upcoming run times: "The window is at most 31 days, with at most 200 times per schedule… The 5-time cap in `GetSchedule` is lifted to 20" (decision 1). Ruling: `ListSchedules` accepts up to 32 days, so a local month that includes a fall-back hour (745 h) fits. See Task 6.
- Heartbeats: "Health shows the newest pass across replicas. It turns amber when the newest pass is older than 3 intervals and red when older than 10" (decision 4).
- Worker health: "A job only counts against health when it has a pending or running run, or a scheduled run due within 1 h… The server caches DescribeTaskQueue results for 30 s" (decision 3).
- `GetRunStats` ranges are capped at 400 days and 400 buckets.
- Polling: "running runs every 5 s, lists every 30 s, and nothing on pages about the past."
- Status colours come from the PR 1 `statusStyle` palette, and every status also has an icon or text, so colour is never the only signal.
- Times show in the browser's time zone, with UTC on hover. A schedule's rule text stays in its own zone.
- The first page load must stay under 500 KB gzip (`npm run size`). No chart library is added in this PR; bars and calendars are plain Chakra boxes.
- Commits end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>` and `Claude-Session: https://claude.ai/code/session_01BJ2uP8h3sxzq27i6kmTuLc`.

## Review Focus

1. **Daylight-saving changes inside the window:** a cron schedule in `America/New_York` must match Temporal. A wall time that doesn't exist (02:30 on 2026-03-08) is skipped. A wall time that happens twice (01:30 on 2026-11-01) yields both instants, because Temporal's `ScheduleSpec` docs say such an action is "triggered twice". The tests are in Task 1, both as unit tests and against Temporal.
2. **A job that never ran and has no schedule:** the Jobs list shows "No runs yet" and a success rate of "—", and worker health does not count the job. Tests are in Tasks 3, 4 and 10.
3. **Temporal down:** Home still renders. Only the Temporal, Orchestrator and Workers tiles go to unknown or down, and `GetSchedule`, `ListSchedules` and `ListJobSummaries` still answer. Tests are in Tasks 1, 3 and 9.
4. **A very dense schedule (`* * * * *`) on the calendar:** each day with runs shows one "every 1 min" entry. The 200-time cap must not leave later days blank. Tests are in Tasks 6 and 11.
5. **Browser zone differs from schedule zone:** a 22:30 `America/Sao_Paulo` run lands on the next day in a UTC browser, and its tooltip shows the schedule-zone time. The test is in Task 11.

---

## File map

- **Server**
  - `proto/ajs/v1/insights.proto` (new): `InsightsService`.
  - `proto/ajs/v1/run.proto`: the `ListRunsRequest` waiting filters.
  - `proto/ajs/v1/auth.proto`: `token_name`.
  - `proto/ajs/v1/schedule.proto`: comment on the 20-time cap.
  - `sql/migrations/00100_component_heartbeats.sql` (new).
  - `sql/queries/heartbeats.sql` (new) and `sql/queries/insights.sql` (new).
  - `sql/queries/runs.sql`: the `ListRuns` waiting filters.
  - `internal/schedules/runtimes.go` (new): the cron matcher, `RunTimes`, `RunDates` and `WantedAt`.
  - `internal/schedules/syncer.go`: uses `WantedAt`, and gains `OnPass`.
  - `internal/heartbeat/heartbeat.go` (new).
  - `internal/runs/service.go` and `internal/notify/sender.go`: `OnPass` hooks.
  - `internal/api/insights.go` (new): handlers.
  - `internal/api/insights_health.go` (new): health and the Temporal adapter with its cache.
  - `internal/api/schedule_view.go` (new): the shared schedule view builder.
  - `internal/api/schedules.go`: `GetSchedule` uses Go times.
  - `internal/api/api.go`, `setup.go` and `scopes.go`: wiring.
  - `internal/api/whoami.go`, `internal/auth/principal.go` and `internal/tokens/*.go`: the token name.
  - `internal/migrate/migrate_test.go`: the table list.
- **UI**
  - `ui/src/api.ts`: the insights client.
  - `ui/src/time.ts` (new).
  - `ui/src/useSearchState.ts` (new).
  - `ui/src/ui/RunBars.tsx` (new) and `ui/src/ui/HealthTile.tsx` (new).
  - `ui/src/shell/Sidebar.tsx`, `Header.tsx` and `CommandPalette.tsx`.
  - `ui/src/App.tsx`.
  - `ui/src/pages/HomePage.tsx` (new) and `JobsPage.tsx` (rewritten).
  - `ui/src/pages/SchedulesPage.tsx` (new), `ScheduleCalendar.tsx` (new) and `scheduleCalendar.ts` (new, pure functions).
  - `ui/src/test/backend.tsx`: the `InsightsService` fake.
  - `ui/e2e/flow.spec.ts`.
- **Docs:** `docs/api.md`, `docs/running-locally.md` and `docs/deploying.md`.

---

### Task 0: Record the re-cut delivery order in the spec

**Files:** Modify `docs/superpowers/specs/2026-11-30-ui-redesign-design.md`, both the "Delivery order" section and decision 5.

- [ ] **Step 1:** Replace items 2 and 3 of the delivery order with the single item below, and renumber the rest to 3–6:

  2. **Home, Jobs list and Schedules**, with their server side:
     - `InsightsService.GetSystemHealth`, `ListJobSummaries`, `GetRunStats` and `ListSchedules`;
     - heartbeats;
     - Go-side run times;
     - the `ListRuns` waiting filters;
     - `WhoAmI.token_name`.

  Add the remaining server work to the items that use it:
  - **Job page tabs:** `GetTaskGrid`, `GetTaskStats`, `ListJobEvents`/`ListEventWaits` and `ListWebhooks`.
  - **Run and task pages:** the `ListRuns` failure-class, finished-range and duration-range filters.
  - **Insights:** `GetFailureStats`.

  Add one line saying why: "Re-cut on 2026-11-30 so every PR ships something visible."
- [ ] **Step 2:** Edit decision 5 to say its server work now lands in the PRs named above, not all in PR 2.
- [ ] **Step 3: Commit.** `git commit -m "docs(spec): ship each UI page with its server side"`

---

### Task 1: Upcoming run times computed in Go

**Files:**
- Create: `internal/schedules/runtimes.go` and `internal/schedules/runtimes_test.go`.
- Modify: `internal/schedules/syncer.go`, so that `wanted` calls `WantedAt`.
- Modify: `internal/schedules/temporal_test.go`, for the compatibility test.
- Modify: `internal/api/schedules.go`, `internal/api/schedules_test.go` and `proto/ajs/v1/schedule.proto` (comment only).

**Interfaces:**
- Produces:
  - `schedules.MaxRunTimes = 200`
  - `func RunTimes(w Wanted, from, to time.Time, max int) (times []time.Time, truncated bool, err error)`: the times in `[from, to)`, ascending and de-duplicated, at most `max`. `truncated` is true when more exist. It uses `w.Cron`, `w.Timezone`, `w.Weekend`, `w.SkipDates` and `w.RunAt`, and ignores `w.Paused`; the caller decides.
  - `func RunDates(w Wanted, from, to time.Time) ([]calendar.Date, error)`: the local dates in `w.Timezone` that have at least one run in `[from, to)`. It needs no cap, because there are at most 32 dates in a 31-day window.
  - `type CalendarData struct { Name string; Weekend []time.Weekday; Holidays []calendar.Holiday; HolidaysThrough *calendar.Date }`.
  - `func LoadCalendar(ctx context.Context, q *db.Queries, nsID, calID uuid.UUID, from calendar.Date) (CalendarData, error)`: the calendar row, plus its holidays from `from` through `from.AddMonths(Horizon)`.
  - `func BuildWanted(row db.JobSchedule, cal *CalendarData, now time.Time) (Wanted, pgtype.Timestamptz, error)`: pure, with no I/O. `cal` is nil when the row has no calendar. It ignores holidays before today in the schedule's zone.
  - `func WantedAt(ctx context.Context, q *db.Queries, row db.JobSchedule, now time.Time) (Wanted, pgtype.Timestamptz, error)`: `LoadCalendar` (from today in the row's zone) followed by `BuildWanted`. This is today's `Syncer.wanted`, split up. `Syncer.wanted` becomes `return WantedAt(ctx, q, row, s.cfg.Now())`.
  - API callers that handle many schedules (Tasks 3, 4 and 6) call `LoadCalendar` once per distinct calendar ID per request, from yesterday in UTC so every zone's today is covered, and then call `BuildWanted` per row. They never call `WantedAt` in a loop.
  - The API constant `maxNextRunTimes = 20`, and `nextRunWindow = 400 * 24 * time.Hour`.

The cron matcher parses the expressions `ValidateCron` accepts, reusing `cronFields` for ranges and names:
- `*`, values, ranges and steps;
- MON–SUN and JAN–DEC names, matched case-insensitively exactly as `checkItem` does;
- day of week 7 meaning Sunday.

It walks local dates in `w.Timezone` from `from`'s date to `to`'s date. For each date that matches month and day, it skips the date when its weekday is in `Weekend` or the date is in `SkipDates`. On the remaining dates it builds `time.Date(y, m, d, h, min, 0, 0, loc)` for every hour and minute in the sets.
- It drops a built time whose `Hour()` or `Minute()` differs from what was asked: that time falls in a spring-forward gap and doesn't exist, and Temporal doesn't fire it.
- A wall time that happens twice, in the fall-back hour, yields both instants. Detect it by checking whether `t.Add(-time.Hour)` or `t.Add(time.Hour)` shows the same wall clock in `loc`.
- It returns instants ascending, with no exact duplicates.

For a business-day rule, `w.RunAt` gives the times directly, and the same gap and fall-back rules apply.

Day-of-month and day-of-week must both match, as must every other field. Temporal's `CalendarSpec` docs say: "the special case that some cron implementations have for treating day_of_month and day_of_week as 'or' instead of 'and' when both are set is not implemented." So this follows Temporal, not classic cron.

- [ ] **Step 1: Write the failing tests** in `runtimes_test.go`, as table-driven `TestRunTimes`. Each case gives `from = 2026-12-01T00:00:00Z` and `to = from + 7 days` unless noted, `max = 200`, and checks the listed times exactly:
  - `"*/15 9 * * *"` in UTC: 4 times per day, 28 in total. The first two are `2026-12-01T09:00Z` and `09:15Z`.
  - `"0 9 * * MON-FRI"` in `America/Sao_Paulo`: 5 times. The first is `2026-12-01T12:00Z`, a Tuesday at 09:00 −03:00.
  - `"0 0 * * 7"` in UTC: 1 time, `2026-12-06T00:00Z` (a Sunday).
  - `"0 9 1 * MON"` with `from = 2026-12-01Z` and `to = from + 100 days`: only the 1st that is a Monday. That gives exactly 1 time, `2027-02-01T09:00Z`, because both fields must match.
  - Cron with a calendar, `"0 10 * * *"` in UTC with `Weekend = [Saturday, Sunday]` and `SkipDates = [2026-12-03]`: Dec 1, 2, 4 and 7 (Dec 3 is a holiday, and Dec 5 and 6 are the weekend).
  - Business day, with `RunAt = [{2026-12-01 10:00}, {2027-01-04 10:00}]` in `America/Sao_Paulo` and `to = from + 31 days`: only `2026-12-01T13:00Z`.
  - Cap: `"* * * * *"` in UTC over 1 day with `max = 200` gives 200 times and `truncated = true`.
  - Daylight saving: `"30 2 * * *"` in `America/New_York` from `2026-03-07T00:00Z` to `2026-03-10T00:00Z` gives 2 times, Mar 7 and Mar 9. Mar 8 at 02:30 doesn't exist.
  - Daylight saving: `"30 1 * * *"` in `America/New_York` from `2026-10-31T00:00Z` to `2026-11-03T00:00Z` gives 4 times: `2026-10-31T05:30Z`, `2026-11-01T05:30Z`, `2026-11-01T06:30Z` and `2026-11-02T06:30Z`.
  - An invalid zone `"Mars/Base"` returns an error.

  Also write `TestRunDates`: `"* * * * *"` in UTC over Dec 1–4 returns the 3 dates Dec 1, 2 and 3. A weekend-skipping calendar over Dec 1–8 returns the 5 weekdays.
- [ ] **Step 2: Run** `go test ./internal/schedules -run 'TestRunTimes|TestRunDates'`. Expected: it fails to compile, because `RunTimes` is undefined.
- [ ] **Step 3: Implement** `RunTimes`, `RunDates` and `WantedAt` as described above, and make `Syncer.wanted` delegate to `WantedAt`.
- [ ] **Step 4: Run** `go test ./internal/schedules`. Expected: PASS, including the existing syncer tests.
- [ ] **Step 5: Temporal compatibility test.** Add `TestRunTimesMatchTemporal` to `temporal_test.go`, using the existing dev-server client.
  - For each rule below, apply a schedule through `TemporalScheduler.Apply`, read `NextTimes`, and compare the first `n = min(len(temporal), 10)` entries with `RunTimes(w, now, now+400d, 10)`:
    - `*/15 * * * *`
    - `0 9 * * MON-FRI` in `America/Sao_Paulo`
    - `30 6 1 * *`
    - `0 9 1 * MON`
    - `0 0 * * 7`
    - `0 10 * * *` with `Weekend` Sat/Sun and one `SkipDates` entry 3 days from now
    - a `RunAt` list of three times over the next 3 months
    - `30 2 * 3 SUN` in `America/New_York`: Sundays in March. The 2027 clock change on Mar 14 is in the list, where 02:30 doesn't exist.
    - `30 1 * 11 SUN` in `America/New_York`: Sundays in November. The 2027 clock change on Nov 7 is in the list, where 01:30 happens twice.

    These last two put real clock changes inside Temporal's next-10 list, so the gap and fall-back rules are checked against Temporal itself.
  - Delete each schedule in a cleanup.
  - Run: `go test ./internal/schedules -run TestRunTimesMatchTemporal`. Expected: PASS. A failure means the Go matcher is wrong, unless it's the day-of-month/day-of-week rule; then follow the ruling note above.
- [ ] **Step 6: Make `GetSchedule` use Go times.** In `internal/api/schedules.go`:
  - Replace `nextRunTimes` with a function that loads the row's `Wanted` via `schedules.WantedAt(ctx, h.q, row, h.now())`.
  - It fills `next_run_times` from `RunTimes(w, now, now+nextRunWindow, maxNextRunTimes)`, and leaves them empty when the schedule is paused.
  - It sets `next_run_times_unavailable` only when that computation returns an error, and logs it at warn.
  - Update the proto comment to read "The next (at most 20) times a run starts, computed from the schedule and its calendar."

  Tests in `schedules_test.go`:
  - `TestGetScheduleNextTimesFromGo`: a `*/5 * * * *` schedule returns exactly 20 times, spaced 5 minutes apart, from a handler whose `Schedules` dep is nil. This proves Temporal isn't asked.
  - `TestGetSchedulePausedHasNoNextTimes`.

  Update any existing test that expected 5 times or `NextRunTimesUnavailable` from a nil syncer.
- [ ] **Step 7: Check every caller.** Run `grep -rn "NextRunTimes\|next_run_times\|maxNextRunTimes" internal/cli internal/mcpserver deploy/*.py sdk docs`, and update whatever assumed at most 5 times or Temporal as the source. Then run `make test`. Expected: PASS, with all Go packages ok and all Python tests passing.
- [ ] **Step 8: Regenerate and commit.** Run `GODEBUG=goindex=0 make generate`, then `git commit -m "feat(schedules): compute upcoming run times in Go; GetSchedule shows 20"`.

---

### Task 2: Component heartbeats

**Files:**
- Create: `sql/migrations/00100_component_heartbeats.sql`, `sql/queries/heartbeats.sql`, `internal/heartbeat/heartbeat.go` and `internal/heartbeat/heartbeat_test.go`.
- Modify:
  - `internal/runs/service.go` (`Config.OnPass`) and `internal/schedules/syncer.go` (`Config.OnPass`);
  - `internal/notify/sender.go` (`SenderConfig.OnPass`);
  - `internal/api/setup.go` (wiring);
  - `internal/migrate/migrate_test.go` (add `component_heartbeats` to `tables`).

**Interfaces:**
- Produces:
  - Constants `heartbeat.RunReconciler = "run_reconciler"`, `heartbeat.ScheduleReconciler = "schedule_reconciler"` and `heartbeat.SlackSender = "slack_sender"`.
  - `type State int` with `OK`, `Degraded` and `Down`.
  - `func StateOf(lastOK time.Time, interval time.Duration, now time.Time) State`: OK when the age is at most 3 intervals, Degraded when it is at most 10, Down otherwise.
  - `type Beater struct`.
  - `func New(pool *pgxpool.Pool, logger *slog.Logger) *Beater`: the replica ID is a `uuid.New()` per process.
  - `func (b *Beater) Beat(ctx context.Context, component string, interval time.Duration)`: on failure it logs at warn and returns nothing.
  - `func (b *Beater) OnPass(component string) func(context.Context, time.Duration)`.
  - sqlc: `ListComponentHeartbeats(ctx) ([]ListComponentHeartbeatsRow{Component string, LastOkAt time.Time, IntervalMs int64}, error)`. It returns the newest row per component (`DISTINCT ON (component) … ORDER BY component, last_ok_at DESC`).
  - Each loop's `OnPass func(ctx context.Context, interval time.Duration)` is called after a pass that returned a nil error, with the loop's own interval. A nil hook is skipped.

Migration:

```sql
CREATE TABLE component_heartbeats (
    component   text        NOT NULL CHECK (component IN ('run_reconciler', 'schedule_reconciler', 'slack_sender')),
    replica_id  uuid        NOT NULL,
    interval_ms bigint      NOT NULL CHECK (interval_ms > 0),
    last_ok_at  timestamptz NOT NULL,
    PRIMARY KEY (component, replica_id)
);
```

The table adds `interval_ms` to the spec's three columns, so the reader knows what "3 intervals" means for each loop. `BeatComponent :exec` is an upsert on `(component, replica_id)`. In the same statement, a data-modifying CTE deletes this component's rows whose `last_ok_at` is more than 1 day before the new beat; those come from dead replicas.

- [ ] **Step 1: Write the failing tests.**
  - `TestStateOf` is table-driven with a 30 s interval. Ages of 0 s, 90 s and 91 s give OK, OK and Degraded. Ages of 300 s and 301 s give Degraded and Down.
  - `TestBeatUpsertsAndPrunes` uses `testdb`. Two beats from one `Beater` leave one row with the newer time. A row inserted for another replica 2 days old is gone after a beat.
  - Loop tests:
    - In `internal/runs`: `TestRunReconcilerCallsOnPass`, with a 10 ms interval. The hook is called with interval 10 ms after a successful pass. A pass whose claim fails, using a closed pool or the package's existing failure seam, does not call it.
    - In `internal/schedules`: the same, as `TestSyncerReconcilerCallsOnPass`.
    - In `internal/notify`: `TestSenderCallsOnPassAfterSendPass`, where the hook gets `SenderConfig.Interval`.
- [ ] **Step 2: Run** `go test ./internal/heartbeat ./internal/runs ./internal/schedules ./internal/notify`. Expected: FAIL, because of undefined symbols.
- [ ] **Step 3: Implement** the migration, queries, package and hooks. In `setup.go`, create one `heartbeat.New(pool, logger)` and pass `b.OnPass(heartbeat.RunReconciler)` into `runs.Config{OnPass: …}`, and so on. Then run `GODEBUG=goindex=0 make generate`.
- [ ] **Step 4: Run** `go test ./internal/heartbeat ./internal/runs ./internal/schedules ./internal/notify ./internal/migrate ./internal/api`. Expected: PASS.
- [ ] **Step 5: Commit.** `git commit -m "feat(health): component heartbeats from the reconcilers and the slack sender"`

---

### Task 3: `InsightsService.GetSystemHealth` and `WhoAmI.token_name`

**Files:**
- Create: `proto/ajs/v1/insights.proto`, `internal/api/insights_health.go`, `internal/api/insights_health_test.go` and `internal/api/insights.go`.
- Modify:
  - `proto/ajs/v1/auth.proto`;
  - `internal/auth/principal.go` (`TokenName string`);
  - `internal/tokens/*.go` (fill `TokenName` from the token row's `name`);
  - `internal/api/whoami.go` and `whoami_test.go`;
  - `internal/api/api.go` (`Deps.Temporal`, `Deps.OrchestratorTaskQueue`, and service registration);
  - `internal/api/scopes.go`;
  - `internal/api/setup.go`.

**Interfaces:**
- Consumes: from Task 2, `ListComponentHeartbeats` and `heartbeat.StateOf`; from Task 1, `schedules.LoadCalendar`, `BuildWanted` and `RunTimes`.
- Produces: the proto below (Tasks 4–6 add their RPCs to the same service).
  - `type TemporalHealth interface { Check(ctx context.Context) error; Pollers(ctx context.Context, queue string, kind PollerKind) (int, error) }`, with `PollerKind` being `WorkflowPollers` or `ActivityPollers`.
  - `func NewTemporalHealth(c client.Client, now func() time.Time) TemporalHealth`. It uses `c.CheckHealth` and `c.DescribeTaskQueue`, and caches each `Pollers` answer by `(queue, kind)` for 30 s. `Check` is not cached. Each call has a 2 s timeout.

```proto
// InsightsService answers the web UI's overview pages. Every call works in
// the namespace of the caller's token and requires scope read.
service InsightsService {
  rpc GetSystemHealth(GetSystemHealthRequest) returns (GetSystemHealthResponse) {}
}

enum HealthState {
  HEALTH_STATE_UNSPECIFIED = 0;
  HEALTH_STATE_OK = 1;
  HEALTH_STATE_DEGRADED = 2; // shown amber
  HEALTH_STATE_DOWN = 3;     // shown red
  HEALTH_STATE_UNKNOWN = 4;  // could not tell, e.g. Temporal unreachable or no pass yet
  HEALTH_STATE_OFF = 5;      // turned off by configuration
}

message ComponentHealth {
  // api, postgres, temporal, orchestrator, run_reconciler,
  // schedule_reconciler or slack_sender.
  string component = 1;
  HealthState state = 2;
  // Short text for people ("2 pollers", "last pass 4m ago"). Never a URL or secret.
  string detail = 3;
  google.protobuf.Timestamp last_ok_at = 4;
  google.protobuf.Duration latency = 5;
}

message WorkerHealth {
  HealthState state = 1;
  // Jobs with a pending, running or cancelling run, or a scheduled run due within 1 h.
  int32 active_jobs = 2;
  int32 active_jobs_with_workers = 3;
  // At most 20, by name.
  repeated string jobs_without_workers = 4;
}

message GetSystemHealthRequest {}

message GetSystemHealthResponse {
  string api_version = 1;
  // All seven components, in the order listed on ComponentHealth.component.
  repeated ComponentHealth components = 2;
  WorkerHealth workers = 3;
  google.protobuf.Timestamp checked_at = 4;
}
```

`auth.proto` gains `string token_name = 4;` on `WhoAmIResponse`, with the comment "Name of the token (never the secret)".

Health rules. A single RPC failure never fails the call; it makes a component unknown or down instead.

- **api:** OK, with the detail `version.Version` (or whatever `internal/version` exports).
- **postgres:** `pool.Ping` with a 2 s timeout. Success is OK with the latency; failure is DOWN, with the detail "unreachable".
- **temporal:**
  - a nil `Deps.Temporal` is UNKNOWN, "not configured";
  - a `Check` error is DOWN, "unreachable";
  - otherwise OK, with the latency.
- **orchestrator:** `Pollers(OrchestratorTaskQueue, WorkflowPollers)`.
  - 1 or more is OK, "N pollers".
  - 0 is DOWN, "no orchestrator polling".
  - When Temporal is down or nil, UNKNOWN.
- **The three loops:** read from `ListComponentHeartbeats`.
  - No row is UNKNOWN, "no pass yet".
  - Otherwise the state is `StateOf`, with the detail "last pass 4m ago".
  - `slack_sender` is OFF, "AJS_SECRET_KEY not set", when `h.secretKey == nil`.
  - If Postgres is down, all three are UNKNOWN.
- **workers:**
  - **Active jobs** are the distinct job names from a new query, `ListJobsWithLiveRuns`. It covers statuses pending, running and cancelling, uses `runs_namespace_status_created_idx`, and is namespace-scoped. Added to them are the jobs whose non-paused, non-deleted schedule has `RunTimes(w, now, now+1h, 1)` non-empty. That comes from a new query, `ListNamespaceSchedules`, which Task 6 reuses.
  - **Queue:** `h.taskQueueOverride` if set, else `orchestrator.TaskQueueFor(ns, job)`, the same rule `logs.go` uses. Check each distinct queue's `ActivityPollers`, at most 8 at a time.
  - **State:**
    - with 0 active jobs, OK;
    - when all active jobs have workers, OK;
    - when some do, DEGRADED;
    - when none do, DOWN;
    - when Temporal is down or nil, UNKNOWN.

- [ ] **Step 1: Write the failing tests** in `insights_health_test.go`. Use the package's `testdb` harness and a `fakeTemporal{checkErr error; pollers map[string]int; calls int}`.
  - `TestHealthAllGood`: all seven components are OK except `slack_sender`. In this harness Slack is OFF when the test passes no secret key, so assert OFF, then give a key in a subtest and assert OK.
  - `TestHealthTemporalDown`: Temporal is DOWN, orchestrator and workers are UNKNOWN, and postgres is still OK. The response has no error.
  - `TestHealthHeartbeatThresholds`: a `run_reconciler` row aged 100 s with a 30 s interval is DEGRADED, and one aged 400 s is DOWN. A component with no row is UNKNOWN.
  - `TestWorkerHealthCountsOnlyActiveJobs`. Set up four jobs:
    - `idle`: no runs, no schedule. It is not counted.
    - `busy`: a running run, with a queue that has 0 pollers. It is counted and listed.
    - `soon`: a `*/10 * * * *` schedule and pollers 1. It is counted and has workers.
    - `paused`: a paused schedule. It is not counted.

    Expect `active_jobs = 2`, `active_jobs_with_workers = 1`, `jobs_without_workers = ["busy"]` and DEGRADED.
  - `TestWorkerHealthNamespaceScoped`: a running run in another namespace does not appear.
  - `TestTemporalHealthCachesPollers`: uses `NewTemporalHealth` over a fake whose clock is injected through `now`. Two calls within 29 s hit the fake once; a call at 31 s hits it again.
  - `TestWhoAmITokenName` in `whoami_test.go`: the response's `token_name` equals the token's name.
  - The scopes table test, if the package has one that checks every procedure is mapped, must cover `InsightsServiceGetSystemHealthProcedure → read`. Otherwise, add `TestInsightsScopesAreRead`.
- [ ] **Step 2: Run** `go test ./internal/api -run 'Health|WhoAmI|Insights'`. Expected: FAIL to compile.
- [ ] **Step 3: Implement** the proto, generation, handler, adapter, scopes and wiring. In `setup.go`, pass `Temporal: NewTemporalHealth(tc, time.Now)` and `OrchestratorTaskQueue: cfg.TaskQueue`.
- [ ] **Step 4: Run** `go test ./internal/api ./internal/auth ./internal/tokens`. Expected: PASS.
- [ ] **Step 5: Commit.** `git commit -m "feat(api): InsightsService.GetSystemHealth, and WhoAmI.token_name"`

---

### Task 4: `ListJobSummaries`

**Files:**
- Create: `internal/api/schedule_view.go` and `internal/api/insights_jobs_test.go`.
- Modify: `proto/ajs/v1/insights.proto`, `sql/queries/insights.sql`, `internal/api/insights.go` and `internal/api/schedules.go`. In `schedules.go`, `schedule()` uses the shared builder.

**Interfaces:**
- Consumes: `schedules.LoadCalendar`, `BuildWanted` and `RunTimes` (Task 1).
- Produces:
  - `func (h *handlers) scheduleView(ctx context.Context, row db.JobSchedule, jobName string, version int32, cal *db.Calendar) (*ajsv1.JobSchedule, schedules.Wanted, error)`. It builds every `JobSchedule` field except `next_run_times`, and returns the `Wanted` for time computation. Both `GetSchedule` and the insights RPCs use it.
  - The proto messages `RunBrief` and `JobSummary`, defined below.

```proto
message RunBrief {
  string id = 1;
  RunStatus status = 2;
  google.protobuf.Timestamp created_at = 3;
  google.protobuf.Timestamp started_at = 4;
  google.protobuf.Timestamp finished_at = 5;
  // finished_at - started_at; for a run still going, now - started_at;
  // unset before the run starts.
  google.protobuf.Duration duration = 6;
  // The run went past its job's late_after.
  bool late = 7;
}

message JobSummary {
  string name = 1;
  int32 latest_version = 2;
  // Unset when the job has no schedule. Its next_run_times is left empty.
  JobSchedule schedule = 3;
  // Unset without a schedule, when paused, or when no run falls in the next 400 days.
  google.protobuf.Timestamp next_run_at = 4;
  // Newest first, at most recent_runs. The latest run is recent_runs[0].
  repeated RunBrief recent_runs = 5;
  // Runs created since range_from that finished with each outcome.
  int32 succeeded = 6;
  int32 failed = 7;
  int32 cancelled = 8;
}

message ListJobSummariesRequest {
  // Default 25, at most 100.
  int32 recent_runs = 1;
  // Default 30 days ago.
  google.protobuf.Timestamp range_from = 2;
  // Case-insensitive substring of the job name; % and _ match themselves.
  string name_contains = 3;
  // Only jobs whose latest run has one of these statuses (jobs with no runs never match).
  repeated RunStatus latest_statuses = 4;
  // Only jobs with (true) or without (false) a schedule.
  optional bool has_schedule = 5;
  // Default 100, at most 500.
  int32 page_size = 6;
  string page_token = 7;
}

message ListJobSummariesResponse {
  // By name.
  repeated JobSummary jobs = 1;
  string next_page_token = 2;
}
```

Queries, all namespace-scoped:
- **`ListJobsForSummary`:** jobs, left-joined with the non-deleted `job_schedules` and a LATERAL latest run. It applies the filters and a name cursor (`j.name > @after_name`), orders by name, and limits to the page size plus 1.
- **`ListRecentRunsForJobs`:** `unnest(@job_ids::uuid[])` CROSS JOIN LATERAL, taking the newest `@per_job` runs of each job by `(created_at DESC, id DESC)`. That uses `runs_namespace_job_created_idx`.
- **`CountRunOutcomesForJobs`:** per job, `count(*) FILTER (WHERE status = …)` for succeeded, failed and cancelled, over runs with `created_at >= @from` and `job_id = ANY(@job_ids)`.
- **`ListSchedulesForJobs`:** the schedule rows for `@job_ids`, each with its version number and calendar row. Load each distinct calendar once per request with `schedules.LoadCalendar`, then call `BuildWanted` per row.

Escape `%`, `_` and `\` in `name_contains`, and use `ILIKE … ESCAPE '\'`. Page tokens follow `internal/api/pagination.go`. The success rate is not in the proto; the UI computes it as succeeded ÷ (succeeded + failed). Cancelled runs are excluded, because a deliberate stop is not a failure.

- [ ] **Step 1: Write the failing tests** in `insights_jobs_test.go`, using the harness.
  - Seed namespace A with jobs:
    - `alpha`: 30 runs, created one per hour back from now. Statuses cycle succeeded, succeeded, failed. The newest is running, with `started_at` 2 minutes ago. One run has `late_at` set. Two runs are older than 31 days: 1 succeeded and 1 cancelled.
    - `beta`: 1 cancelled run, and a `0 9 * * *` UTC schedule.
    - `gamma_%x`: no runs, no schedule.

    Seed namespace B with a job `alpha`.
  - `TestJobSummariesDefaults`:
    - The jobs come back as `[alpha, beta, gamma_%x]`.
    - `alpha` has 25 `recent_runs`, newest first. `recent_runs[0].status` is RUNNING, and its duration is about 2 m (±5 s).
    - `alpha` counts only runs in the last 30 days.
    - `beta.next_run_at` is the next 09:00 UTC.
    - `gamma_%x` has 0 runs and no schedule.
    - No row comes from namespace B.
  - `TestJobSummariesFilters`:
    - `name_contains: "_%"` returns only `gamma_%x`, because the characters are literal.
    - `name_contains: "ALP"` returns `alpha`.
    - `latest_statuses: [RUNNING]` returns `alpha`.
    - `latest_statuses: [CANCELLED]` returns `beta`.
    - `has_schedule: true` returns `[beta]`; `false` returns `[alpha, gamma_%x]`.
  - `TestJobSummariesLimits`:
    - `recent_runs: 101` is InvalidArgument; `recent_runs: 3` gives 3.
    - `page_size: 2` returns 2 jobs and a token, and the second page returns `[gamma_%x]` with no token.
  - `TestJobSummariesPausedHasNoNextRun`.
  - `TestJobSummariesLateFlag`: exactly one `RunBrief` within the 25 has `late = true`, if the seeded late run falls within them. Seed it at index 3.
- [ ] **Step 2: Run** `go test ./internal/api -run JobSummaries`. Expected: FAIL.
- [ ] **Step 3: Implement** the queries, generation, `scheduleView` refactor and handler. `GetSchedule` keeps passing its own tests.
- [ ] **Step 4: Run** `go test ./internal/api`. Expected: PASS.
- [ ] **Step 5: Commit.** `git commit -m "feat(api): InsightsService.ListJobSummaries"`

---

### Task 5: `GetRunStats`

**Files:**
- Modify: `proto/ajs/v1/insights.proto`, `sql/queries/insights.sql` and `internal/api/insights.go`.
- Test: `internal/api/insights_stats_test.go`.

**Interfaces:**
- Produces: the RPC and messages below.

```proto
enum StatsBucket {
  STATS_BUCKET_UNSPECIFIED = 0;
  STATS_BUCKET_HOUR = 1;
  STATS_BUCKET_DAY = 2;
  STATS_BUCKET_WEEK = 3;  // ISO weeks, starting Monday
  STATS_BUCKET_MONTH = 4;
}

message RunStats {
  // Start of the bucket in the request's time zone; unset on the total.
  google.protobuf.Timestamp start = 1;
  int32 pending = 2;
  int32 running = 3;
  int32 cancelling = 4;
  int32 succeeded = 5;
  int32 failed = 6;
  int32 cancelled = 7;
  int32 late = 8;
  // Of succeeded runs (finished_at - started_at); unset when there are none.
  google.protobuf.Duration duration_p50 = 9;
  google.protobuf.Duration duration_p95 = 10;
  int64 input_tokens = 11;
  int64 output_tokens = 12;
  // Picodollars, as task usage stores them.
  int64 cost_pusd = 13;
  // Some run in the bucket has a call without a price (the GetRunUsage rule).
  bool cost_incomplete = 14;
}

message GetRunStatsRequest {
  // Empty: every job.
  string job_name = 1;
  // Required; runs created in [from, to).
  google.protobuf.Timestamp from = 2;
  // Required; after from, at most 400 days later.
  google.protobuf.Timestamp to = 3;
  // Required; at most 400 buckets.
  StatsBucket bucket = 4;
  // IANA zone for bucket boundaries; empty means UTC.
  string time_zone = 5;
}

message GetRunStatsResponse {
  // Every bucket from the one holding from to the one holding the instant
  // before to, in order, empty buckets included.
  repeated RunStats buckets = 1;
  RunStats total = 2;
}
```

The SQL groups by `date_trunc(@bucket, r.created_at AT TIME ZONE @tz) AT TIME ZONE @tz` with `GROUPING SETS ((1), ())`, so one query returns both the buckets and the total. Percentiles use `percentile_cont` over `extract(epoch FROM finished_at - started_at)`, filtered to succeeded runs. Tokens and cost are summed from `task_runs` per run, joined as a pre-aggregated subquery. `cost_incomplete` mirrors `GetRunUsage`'s rule exactly; read that query's comment.

Go fills empty buckets by walking the starts in the zone: add 1 hour, day, week or month in `time.LoadLocation(tz)`. Go validates the zone with `time.LoadLocation` before the query runs. A job name that doesn't exist is NotFound.

Ruling recorded here: duration percentiles use succeeded runs only. Failed runs are often cut short and would hide slowdowns.

- [ ] **Step 1: Write the failing tests** in `insights_stats_test.go`.
  - `TestRunStatsDayBucketsInZone`: with `time_zone = America/Sao_Paulo` (−03:00), a run created at `2026-03-02T01:00Z` counts in the bucket starting `2026-03-01T03:00Z`. Use `from = 2026-02-28T03:00Z`, `to = 2026-03-03T03:00Z` and DAY: 3 buckets, and the empty ones are zero-filled.
  - `TestRunStatsCountsAndPercentiles`: seed 4 succeeded runs of 10 s, 20 s, 30 s and 40 s, 1 failed and 1 late running run.
    - p50 is 25 s.
    - p95 is 38.5 s, from `percentile_cont`'s linear interpolation.
    - `late` is 1, `failed` is 1 and `running` is 1.
    - The total equals the sum of the buckets.
  - `TestRunStatsCost`: two task runs with `cost_pusd` 5 and 7 give 12. A task run with `cost_complete = false` sets `cost_incomplete`.
  - `TestRunStatsValidation`, each case InvalidArgument:
    - a missing `from` or `to`;
    - `to <= from`;
    - `to - from` of 401 days;
    - HOUR over 17 days, which is more than 400 buckets;
    - an unknown zone, `Mars/Base`;
    - an unspecified bucket.

    An unknown job is NotFound.
  - `TestRunStatsNamespaceScoped`: runs in another namespace are not counted.
- [ ] **Step 2: Run** `go test ./internal/api -run RunStats`. Expected: FAIL.
- [ ] **Step 3: Implement** the query and handler.
- [ ] **Step 4: Run** `go test ./internal/api`. Expected: PASS.
- [ ] **Step 5: Commit.** `git commit -m "feat(api): InsightsService.GetRunStats"`

---

### Task 6: `ListSchedules`, and the `ListRuns` waiting filters

**Files:**
- Modify: `proto/ajs/v1/insights.proto`, `proto/ajs/v1/run.proto`, `sql/queries/insights.sql`, `sql/queries/runs.sql`, `internal/api/insights.go` and `internal/api/runs.go`.
- Test: `internal/api/insights_schedules_test.go` and `internal/api/runs_waiting_test.go`.

**Interfaces:**
- Consumes:
  - `ListNamespaceSchedules` (Task 3): all non-deleted schedule rows of a namespace, with the job name, version and calendar. Extend it here if Task 3 left it minimal.
  - `scheduleView` (Task 4).
  - `RunTimes`, `RunDates` and `MaxRunTimes` (Task 1).

```proto
message ScheduledJob {
  // next_run_times is left empty.
  JobSchedule schedule = 1;
  // Run start times in the window, ascending, at most 200. Empty when paused.
  repeated google.protobuf.Timestamp run_times = 2;
  // More than 200 runs fall in the window.
  bool truncated = 3;
  // Local dates (YYYY-MM-DD, schedule's zone) with at least one run in the
  // window. Empty when paused. Lets a dense schedule show on every day.
  repeated string run_dates = 4;
  // Holidays of the schedule's calendar dated in the window (schedule's zone).
  repeated Holiday holidays = 5;
}

message ListSchedulesRequest {
  // Default now. Run times start at max(from, now): past runs are on the Runs page.
  google.protobuf.Timestamp from = 1;
  // Required; after from, at most 32 days (768 h) later.
  google.protobuf.Timestamp to = 2;
}

message ListSchedulesResponse {
  // Every schedule in the namespace, by job name; at most 1000.
  repeated ScheduledJob schedules = 1;
}
```

`run.proto` `ListRunsRequest` gains these fields:
- `bool waiting_for_approval = 9;`: only runs with an approval in status `waiting`.
- `bool waiting_for_event = 10;`: only runs with an event wait in status `waiting`.
- When both are set, the call returns runs waiting for either.

In SQL these are `EXISTS` sub-selects on `approvals` and `event_waits`, scoped by `namespace_id` and `run_id`.

- [ ] **Step 1: Write the failing tests.**
  - `TestListSchedulesWindow`:
    - A `0 9 * * *` UTC schedule over `[now, now+7d)` gives exactly 7 times, because a 7-day half-open window always holds seven 09:00s.
    - A paused schedule is present, with empty `run_times` and `run_dates`.
    - A deleted schedule is absent.
    - Another namespace's schedules are absent.
  - `TestListSchedulesDense`: `* * * * *` over `[now, now+3d)` gives 200 times, `truncated = true`, and 3 or 4 `run_dates`.
  - `TestListSchedulesHolidays`: a calendar `br` with a holiday 2 days from now and one 40 days from now. A cron schedule on it, over `[now, now+7d)`, returns only the first holiday, with its name. That day has no run time.
  - `TestListSchedulesValidation`: `to` missing, `to <= from`, and `to - from = 769h` are each InvalidArgument. `to - from = 745h` is accepted: a 31-day local month with a fall-back hour is 745 h.

  Ruling recorded here: the window cap is 32 days rather than the spec's 31, so the UI's local-month window always fits. It costs a slightly larger maximum response.
  - `TestListSchedulesPastFromClamped`: `from = now - 10 days` returns no run times before now.
  - `TestListRunsWaitingFilters`: seed run A with a waiting approval, run B with a waiting event wait, run C with an approved approval, and run D plain.
    - `waiting_for_approval` gives `[A]`.
    - `waiting_for_event` gives `[B]`.
    - Both give `[A, B]` (newest first).
    - Neither gives all four.
    - Runs from another namespace never appear.
- [ ] **Step 2: Run** `go test ./internal/api -run 'ListSchedules|Waiting'`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./internal/api`. Expected: PASS.
- [ ] **Step 5: Commit.** `git commit -m "feat(api): InsightsService.ListSchedules, and ListRuns waiting filters"`

---

### Task 7: Query plans on 50k seeded runs

**Files:**
- Create: `internal/api/insights_explain_test.go`.
- Possibly create: `sql/migrations/00101_insights_indexes.sql`.

The spec says "New indexes go in as needed, each with an `EXPLAIN` checked in a test on seeded data (50k runs)." This task is that test.

- [ ] **Step 1: Write the test.** `TestInsightsQueryPlans` seeds the data with one `INSERT … SELECT … FROM generate_series(1, 50000)`:
  - 50,000 runs across 200 jobs in namespace A over 90 days;
  - 5,000 runs in namespace B;
  - task runs for 10% of namespace A's runs.

  It then runs `ANALYZE`, and runs `EXPLAIN (FORMAT JSON)` for each query below with realistic parameters, walking the JSON plan tree recursively.
  - **Selective queries:** assert that the plan has no `Seq Scan` node on `runs` or `task_runs`.
    - `ListRecentRunsForJobs` (10 job IDs, 25 per job);
    - `CountRunOutcomesForJobs` (10 jobs, 30 days);
    - the `GetRunStats` query for one job over 90 days with DAY buckets;
    - `ListJobsWithLiveRuns`, where only 20 runs are live;
    - `ListRuns` with `waiting_for_approval`.
  - **Broad aggregates:** for `GetRunStats` over all jobs for 30 days, and `CountRunOutcomesForJobs` over 200 jobs, log the plan with `t.Log` and assert only that the query finishes within 2 s. An aggregate over most of a namespace can rightly use a seq scan.
- [ ] **Step 2: Run** `go test ./internal/api -run TestInsightsQueryPlans -v`. Note which queries fail.
- [ ] **Step 3: Add indexes.** For each failure, add the narrowest index in `00101_insights_indexes.sql` that fixes it. A likely one is `task_runs (namespace_id, run_id)`, if the existing `task_runs_namespace_run_idx` isn't picked. Keep a `-- +goose Down` that drops them. If every query passes in Step 2, add no migration, and note that in the commit message.
- [ ] **Step 4: Run** `go test ./internal/api ./internal/migrate`. Expected: PASS.
- [ ] **Step 5: Commit.** `git commit -m "test(api): insights query plans on 50k runs"`, plus `perf(db): …` if an index was added.

---

### Task 8: UI groundwork — client, time helpers, URL state, RunBars, HealthTile, shell

**Files:**
- Create:
  - `ui/src/time.ts` and `ui/src/time.test.ts`;
  - `ui/src/useSearchState.ts` and `ui/src/useSearchState.test.tsx`;
  - `ui/src/ui/RunBars.tsx` and `ui/src/ui/HealthTile.tsx`.
- Modify:
  - `ui/src/ui/ui.test.tsx`;
  - `ui/src/api.ts`;
  - `ui/src/test/backend.tsx`, adding an `InsightsService` fake with settable responses, following the file's existing pattern;
  - `ui/src/shell/Sidebar.tsx`, `Header.tsx` and `CommandPalette.tsx`;
  - `ui/src/App.tsx`, adding the `/` and `/schedules` routes, each with a temporary placeholder page until Tasks 9 and 11;
  - `ui/src/App.test.tsx`.

**Interfaces:**
- Produces:
  - `Clients.insights: Client<typeof InsightsService>`.
  - `time.ts`:
    - `relativeTime(at: Date, now: Date): string`. It returns "now" within ±30 s, "in 5m", "in 3h 5m", "in 2d 4h", "4m ago" or "1d 2h ago". It uses at most two units, and minutes are the smallest.
    - `utcTitle(at: Date): string`, giving `"2026-12-01 13:00 UTC"`.
    - `zoneTime(at: Date, timeZone: string): string`, giving `"10:00 America/Sao_Paulo"`.
    - `localDayKey(at: Date): string`, giving YYYY-MM-DD in the browser zone.
  - `useSearchState<T extends Record<string, string>>(defaults: T): [T, (patch: Partial<T>) => void]`. It reads and writes URL search params, and drops keys equal to their default, so a clean URL means the defaults. It replaces the history entry rather than pushing one.
  - `<RunBars runs={RunBrief[]} />`. It takes runs newest first and draws them oldest to newest, left to right.
    - Each bar is an `AppLink` to `/runs/:id`.
    - Bar height is `max(15%, duration ÷ the longest duration in the strip)`. A run with no duration is drawn at 15%.
    - Colour comes from `statusStyle`.
    - `aria-label` and `title` read `"<Status> · <duration or 'not started'> · <local time>"`.
    - The container has `role="list"` and the label "Recent runs".
    - An empty strip renders the text "No runs yet".
  - `<HealthTile label detail state lastOkAt? />`. The state icon comes from `react-icons/lu`:
    - OK is `LuCircleCheck` (green);
    - DEGRADED is `LuTriangleAlert` (amber);
    - DOWN is `LuCircleX` (red);
    - UNKNOWN is `LuCircleHelp` (grey);
    - OFF is `LuCircleMinus` (grey).

    The visible state word ("OK", "Degraded", "Down", "Unknown" or "Off") is always rendered.
  - Sidebar order: Home (`LuHouse`, `/`), Jobs, Runs, Schedules (`LuCalendarClock`, `/schedules`), Calendars. Insights and Admin are added by their own PRs. Home is active only on exactly `/`.
  - The Header shows the token name, and the scopes as small badges, next to the namespace. The session gets `tokenName` from `WhoAmI`.
  - The command palette's pages list gets Home and Schedules.

- [ ] **Step 1: Write the failing tests.**
  - `time.test.ts`: table cases for `relativeTime`, using the outputs above. `utcTitle(new Date("2026-12-01T13:00:00Z"))` is `"2026-12-01 13:00 UTC"`. `zoneTime` of the same instant in `America/Sao_Paulo` is `"10:00 America/Sao_Paulo"`.
  - `useSearchState.test.tsx`:
    - Setting `{q: "nightly"}` writes `?q=nightly`.
    - Setting it back to the default removes the param.
    - The initial values are read from the URL.
  - `ui.test.tsx`, with these cases:
    - RunBars renders 3 links in oldest-to-newest order.
    - The longest run's bar has height 100%, and a 1/10 run's bar has 15%.
    - The failed bar's label starts with "Failed".
    - An empty strip shows "No runs yet".
    - HealthTile shows the "Degraded" text and its icon.
  - `App.test.tsx`:
    - The sidebar has Home, Jobs, Runs, Schedules and Calendars, in that order.
    - `/` renders the Home placeholder, no longer the `/jobs` redirect.
    - The header shows the token name from `WhoAmI`.
- [ ] **Step 2: Run** `cd ui && npx vitest run src/time.test.ts src/useSearchState.test.tsx src/ui/ui.test.tsx src/App.test.tsx`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `cd ui && npm test && npm run lint && npx tsc -b`. Expected: all pass.
- [ ] **Step 5: Commit.** `git commit -m "feat(ui): insights client, run bars, health tiles, Home and Schedules in the shell"`

---

### Task 9: Home page

**Files:**
- Create: `ui/src/pages/HomePage.tsx` and `ui/src/pages/HomePage.test.tsx`.
- Modify: `ui/src/App.tsx`, replacing the placeholder.

**Interfaces:**
- Consumes: Task 8's `RunBars` (not used here), `HealthTile`, `relativeTime`, `utcTitle` and `Clients.insights`, and PR 1's `PageHeader`, `Section`, `DataTable`, `StatusBadge`, `AppLink` and `States`.

The page has the following sections, top to bottom. Each section loads on its own query, so one failing call shows an inline error with Retry in that section only. Every query polls every 30 s.

1. **Coverage warnings.** The distinct, non-empty `schedule.coverageWarning` values from `listSchedules({from: now, to: now+7d})`, each shown as a warning alert. The section is hidden when there are none.
2. **"Health":**
   - `HealthTile`s in this order, each label mapped from its component: API, Postgres, Temporal, Orchestrator, Workers, Run reconciler, Schedule reconciler, Slack alerts.
   - The Workers detail reads "N of M active jobs have workers polling". When M is 0, it reads "No active jobs".
   - The Workers tile lists `jobsWithoutWorkers`, each name linking to `/jobs/:name`.
3. **"Last 24 hours":** count tiles for Succeeded, Failed, Running, Pending, Cancelled and Late, from `getRunStats({from: now-24h, to: now, bucket: HOUR, timeZone: browser}).total`. Each tile links to `/runs`, using the RunsPage URL filters: `status=<name>&after=<ISO of now-24h>`, or `late=1&after=…` for Late.
4. **"Failing now":** from `listJobSummaries({latestStatuses: [FAILED], recentRuns: 1})`. Columns are Job (a link), Failed (relative time with a UTC title) and Run (a link to `/runs/:id`). When empty, the section shows "No job's latest run failed."
5. **"Late runs":** from `listRuns({late: true, createdAfter: now-24h, pageSize: 10})`. Columns are Job, Run, Status (badge) and Late by.
6. **"Waiting for approval"** and **"Waiting for an event":** two small tables, from `listRuns({waitingForApproval: true, pageSize: 10})` and `listRuns({waitingForEvent: true, pageSize: 10})`. Columns are Job, Run and Since (relative time of `startedAt`).
7. **"Next runs":**
   - From the same `listSchedules` call as section 1.
   - It flattens the `runTimes` of non-paused schedules, sorts them, and takes the first 10.
   - Columns are Job (a link), When (relative time with a title of `utcTitle`, plus `zoneTime` in the schedule's zone) and Rule (`schedule.description`).
   - When empty: "No runs scheduled in the next 7 days."

- [ ] **Step 1: Write the failing tests** in `HomePage.test.tsx`, using `backend.tsx` fakes.
  - `renders every health tile in order`, with the eight labels in order.
  - `workers tile says how many active jobs have workers`, showing "1 of 2 active jobs have workers polling" and a link to `/jobs/busy`.
  - `temporal down still renders the rest`:
    - Health returns Temporal DOWN and orchestrator UNKNOWN.
    - The tiles show "Down" and "Unknown".
    - The "Last 24 hours" counts still render.
  - `24h tiles link to filtered runs`: the Failed tile's href contains `status=` with the failed status name, and `after=`.
  - `failing now lists jobs whose latest run failed`. Also `empty failing now says so`.
  - `next runs shows the earliest 10 across schedules, skipping paused`: two schedules with 8 times each, plus a paused one, give 10 rows sorted ascending, with none from the paused job.
  - `coverage warning shows once per distinct text`.
  - `a failing section shows its own error and Retry`: `getRunStats` rejects, the error appears in "Last 24 hours", and Health still renders.
- [ ] **Step 2: Run** `cd ui && npx vitest run src/pages/HomePage.test.tsx`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `cd ui && npm test && npm run lint && npx tsc -b`. Expected: PASS.
- [ ] **Step 5: Commit.** `git commit -m "feat(ui): Home page with health, 24h counts, failing, late, waiting and next runs"`

---

### Task 10: Jobs list

**Files:**
- Rewrite: `ui/src/pages/JobsPage.tsx`.
- Create or replace: `ui/src/pages/JobsPage.test.tsx`. Move or delete any old Jobs list tests that no longer apply, and keep the behaviours they covered that still exist, such as name search.

**Interfaces:**
- Consumes: `listJobSummaries`, `schedules.pauseSchedule` and `resumeSchedule`, `RunBars`, `useSearchState`, `relativeTime`, `utcTitle`, `zoneTime`, `hasScope` and `DataTable` (with its sorting).

**URL state** uses `useSearchState({q: "", status: "", scheduled: "", sort: "name", desc: ""})`:
- `q` is the name search, debounced by 300 ms;
- `status` is a run status name, mapped to `latestStatuses: [s]`;
- `scheduled=1` maps to `hasSchedule: true`;
- `sort` and `desc` hold the column sort.

The page loads with `pageSize: 500`, and a "Load more" button follows `nextPageToken`. It polls every 30 s.

**Columns:**
- **Job:** a link to `/jobs/:name`.
- **Schedule:**
  - `schedule.description`, plus a "Paused" badge when paused;
  - without a schedule, "—".
- **Next run:**
  - `relativeTime(nextRunAt)`, with a title of `utcTitle` plus `zoneTime` in the schedule's zone;
  - "—" when unset.
- **Latest:** a `StatusBadge` for `recentRuns[0]`, or "—".
- **Recent runs:** `<RunBars runs={recentRuns} />`.
- **Success (30d):**
  - `"92% · 23 of 25"`, which is succeeded ÷ (succeeded + failed), rounded;
  - "—" when that sum is 0;
  - a title that also counts cancelled runs.
- **Active:** a Chakra `Switch`, checked when not paused, with the label "Active".
  - Toggling it calls pause or resume, then reloads the list.
  - Without a schedule, the column shows "—".
  - Without scope `run`, the switch is disabled, with the title "Needs a token with the run scope".
  - A pause or resume error shows as an inline alert above the table: `Couldn't pause <job>: <message>`.

Sorting is client-side, over the loaded rows. Next run sorts unset values last, and Success sorts by rate with "—" last.

- [ ] **Step 1: Write the failing tests:**
  - `shows schedule in words, next run, latest status, bars and success rate`, using one summary of each kind: a job with runs, a job with a schedule, and a job with nothing.
  - `job with no runs shows No runs yet and a dash for success`.
  - `typing a name filters through the URL`: after the debounce, the URL has `q=night` and the request carries `nameContains: "night"`.
  - `status and scheduled filters go to the request and the URL`.
  - `opening /jobs?status=failed&scheduled=1 restores the filters`.
  - `clicking a run bar opens the run`: the location becomes `/runs/<id>`.
  - `pause toggle calls PauseSchedule and reloads`. Also `resume calls ResumeSchedule`.
  - `pause toggle is disabled without the run scope, and says why`.
  - `pause error shows inline`.
  - `sort by next run puts unscheduled jobs last`.
- [ ] **Step 2: Run** `cd ui && npx vitest run src/pages/JobsPage.test.tsx`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `cd ui && npm test && npm run lint && npx tsc -b`. Expected: PASS.
- [ ] **Step 5: Commit.** `git commit -m "feat(ui): Jobs list with run bars, success rate and pause toggle"`

---

### Task 11: Schedules page with week and month calendar

**Files:**
- Create: `ui/src/pages/scheduleCalendar.ts` and `ui/src/pages/scheduleCalendar.test.ts`.
- Create: `ui/src/pages/ScheduleCalendar.tsx`, `ui/src/pages/SchedulesPage.tsx` and `ui/src/pages/SchedulesPage.test.tsx`.
- Modify: `ui/src/App.tsx`.

**Interfaces:**
- Produces, as pure functions in `scheduleCalendar.ts`:
  - `type CalEntry = { job: string; at?: Date; label: string; timeZone: string }`. `label` is `"10:00 nightly"`, or `"nightly every 5 min"` for a truncated schedule.
  - `monthGrid(year: number, month: number): Array<Array<{ key: string; inMonth: boolean }>>`: weeks starting Monday, 4 to 6 rows, with keys YYYY-MM-DD in the browser zone.
  - `weekDays(anchorKey: string): string[]`: the 7 day keys from the anchor's Monday.
  - `windowFor(view: "week" | "month", anchorKey: string): { from: Date; to: Date }`.
    - For month: from the 1st at 00:00 local up to the 1st of the next month at 00:00 local.
    - For week: Monday 00:00 local, plus 7 days.
    - Both stay within 31 days, so the server accepts them.
  - `placeRuns(scheduled: ScheduledJob[]): Map<string, CalEntry[]>`.
    - Non-paused schedules only.
    - Each run time goes under its browser-local day key, sorted by time.
    - A truncated schedule instead gets one entry per `runDates` date, with the label `"<job> every N min"`, where N is the minute gap between its first two run times.
  - `holidaysByDay(scheduled: ScheduledJob[]): Map<string, string[]>`. It returns names as `"<calendar>: <holiday name>"`, de-duplicated.

**Page:**
- **URL state:** `useSearchState({view: "month", date: ""})`. An empty `date` means today.
- **Toolbar:**
  - a Week/Month segmented control;
  - "‹", "Today" and "›" buttons, which move by a week or a month;
  - the range title, "December 2026" or "Nov 30 – Dec 6, 2026".
- **Calendar:**
  - Month view: a grid of the month. Days outside the month are dimmed and carry no entries.
  - Day cells:
    - Holiday days are shaded, with the holiday names shown and in their title.
    - A cell shows up to 4 entries, then a "+N more" button that expands the cell.
    - Each entry links to `/jobs/:name`.
    - An entry's title is `utcTitle` plus `zoneTime` in the schedule's zone.
  - Week view: 7 columns, each listing all of that day's entries.
  - On the base breakpoint (phones), both views render as a day-by-day agenda list. That list skips days with no entries and no holiday.
- **"All schedules" table:** Job (a link), Rule (`description`), Next run (the first of `runTimes`, as a relative time), Calendar, and State. State is "Active" or "Paused" plus the pause note, with a warning icon and title when there's a `coverageWarning`.
- **Fetching:** one `listSchedules(windowFor(view, date))` call per view change. It does not poll: these are future plans, and the user navigates.

- [ ] **Step 1: Write the failing tests.** In `scheduleCalendar.test.ts`, the browser zone is UTC; `vitest.config` sets `test.env.TZ = "UTC"` if it isn't already, so ledger it.
  - `monthGrid(2026, 12)`: the first row starts with `2026-11-30` (Monday), which has `inMonth = false`. There are 5 rows. The last real day is `2026-12-31`.
  - `windowFor("month", "2026-12-15")` is `{from: 2026-12-01T00:00Z, to: 2027-01-01T00:00Z}`. `windowFor("week", "2026-12-03")` starts at `2026-11-30T00:00Z`.
  - `placeRuns` puts a São Paulo 22:30 run (`2026-12-02T01:30Z`) under `2026-12-02`. This is Review Focus 5.
  - `placeRuns` with a truncated `* * * * *` schedule, `runDates = [2026-12-01, 2026-12-02, 2026-12-03]`, and first times 1 minute apart: one entry per date, with the label `"ping every 1 min"`. This is Review Focus 4.
  - `placeRuns` skips paused schedules.
  - `holidaysByDay` de-duplicates the same holiday across two schedules on one calendar.

  In `SchedulesPage.test.tsx`:
  - `month view shows runs on their days and shades holidays`.
  - `+N more expands a busy day`, with 6 entries on one day.
  - `next and previous move the window and the URL`: clicking "›" sets `date` to next month, and the request's `from` is the next month's 1st.
  - `week view lists 7 days`.
  - `all schedules table shows paused state and coverage warning`.
  - `opening /schedules?view=week&date=2026-12-03 restores the view`.
- [ ] **Step 2: Run** `cd ui && npx vitest run src/pages/scheduleCalendar.test.ts src/pages/SchedulesPage.test.tsx`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `cd ui && npm test && npm run lint && npx tsc -b && npm run build && npm run size`. Expected: all pass, and the first load is under 500 KB.
- [ ] **Step 5: Commit.** `git commit -m "feat(ui): Schedules page with week and month calendar"`

---

### Task 12: End-to-end checks and docs

**Files:**
- Modify: `ui/e2e/flow.spec.ts`, `docs/api.md`, `docs/running-locally.md` and `docs/deploying.md`.

- [ ] **Step 1: Update the existing flow, then extend it.** Sign-in now lands on Home (`/`), not `/jobs`, and the Jobs list's markup changed in Task 10. So first fix every existing step in `flow.spec.ts` that assumed the old landing page or the old Jobs list selectors. Then add these checks, for all projects unless noted:
  - **Home:**
    - The "Health" section shows the API tile with "OK".
    - "Last 24 hours" shows a number.
    - After the suite's existing runs, the Failed tile links to `/runs?…status=`.
  - **Jobs:**
    - The list shows a row for an example job that the existing e2e already deploys and runs.
    - Its "Recent runs" list has at least one link.
    - Clicking the first bar opens `/runs/<id>`, and the run page shows its status.
  - **Schedules:**
    - The page shows the month title.
    - The "All schedules" table lists the scheduled example job that the e2e deploys. Check `deploy/e2e_examples.py` or the examples for the job with a schedule. If none is scheduled in the compose stack, ledger it, and assert the empty state "No schedules" instead.
  - **Dark and phone projects:** the existing contrast and layout checks run on Home too.
- [ ] **Step 2: Run** the compose suite on a fresh stack. Use `SMOKE_PROJECT=ajs-uipr2-$RANDOM`, then run `bash deploy/smoke.sh up && bash deploy/smoke.sh check && bash deploy/smoke.sh e2e-jobs && bash deploy/smoke.sh e2e`, and always finish with `bash deploy/smoke.sh down`. Expected: every example check passes, the Playwright tests pass with only the project-specific skips, and nothing is left running.
- [ ] **Step 3: Update the docs.**
  - `docs/api.md`:
    - the `InsightsService` RPCs, with their caps (31 days and 200 times; 400 days and 400 buckets; recent runs ≤ 100);
    - the `ListRuns` waiting filters;
    - `WhoAmI.token_name`;
    - `GetSchedule`'s 20 times, computed from the schedule.
  - `docs/running-locally.md`: Home, Jobs and Schedules in the UI tour, and what each health tile means.
  - `docs/deploying.md`: the `component_heartbeats` table, the amber and red thresholds (3 and 10 loop intervals), and that a replica's rows older than 1 day are pruned.
- [ ] **Step 4: Run** `make test` and `cd ui && npm test`. Expected: PASS.
- [ ] **Step 5: Commit.** `git commit -m "test(e2e): home, jobs and schedules; docs for insights"`
