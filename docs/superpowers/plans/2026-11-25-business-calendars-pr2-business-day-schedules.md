# Business calendars, PR 2: business-day schedules — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A job's schedule can name a calendar. It then runs either on its cron times that fall on business days, or on the Nth business day of each month at a time of day. The API, CLI, UI and MCP show the rule in words, the next 5 run times and a warning when the holiday list is about to run out.

**Architecture:** The schedule spec gains `calendar` and `business_day`. Deploy checks them and stores them in `job_schedules`, with a foreign key to the calendar, which also guards calendar deletes. The `Syncer`, holding the row lock, loads the calendar and turns the rule into Temporal entries over a 13-month horizon:
- cron + calendar: `Skip` entries for weekend weekdays and holidays;
- business day: one exact `Calendars` entry per run.

A calendar change bumps the generation of the rows that name it. The reconciler bumps rows whose horizon ends within 30 days. Next run times are read back from Temporal (`NextActionTimes`), so what we show is what Temporal will fire.

**Tech Stack:** Go, Temporal Go SDK (Schedules), Connect-RPC, buf (local plugins), Postgres, sqlc, goose, Python 3.12 SDK (uv, pytest), React + TypeScript + Vitest.

**Spec:** `docs/superpowers/specs/2026-11-25-business-calendars-design.md` (sections "1. Calendars": delete guard and generation bump; "2. Business-day schedules").

**Branch:** `feat/business-day-schedules`, stacked on `feat/business-calendars` (PR #29). Open the PR against `feat/business-calendars` until #29 merges.

## Global Constraints

- An empty `calendar` means today's behaviour. Schedules without a calendar must produce exactly the Temporal spec they do today: `CronExpressions` + `TimeZoneName`, with no `Skip` and no `Calendars`.
- `business_day` is exclusive with `cron`, and requires a `calendar`.
- `n` is 1..23, or -1..-23 counted from the end of the month (`calendar.ValidN`). `at` is `HH:MM`, 00:00–23:59, in the schedule's time zone.
- A cron run happens when its **local** date (in the schedule's time zone) is a business day.
- Horizon: 13 months from today's date in the schedule's time zone. The reconciler bumps rows whose `horizon_until` is less than 30 days away.
- Coverage warning text, exactly: `calendar br has holidays only through 2026-12-31; runs after that ignore holidays`. With no `holidays_through`: `calendar br has no holidays entered; runs ignore holidays`. Shown from 60 days before `holidays_through` (today ≥ `holidays_through` − 60 days, today in the schedule's time zone).
- Rule in words, exactly:
  - `1st business day of the month at 10:00, America/Sao_Paulo, calendar br`
  - `last business day of the month at 18:00, UTC, calendar br`
  - `2nd to last business day of the month at 18:00, UTC, calendar br`
  - `0 5 * * * on business days, America/Sao_Paulo, calendar br`
  - a schedule without a calendar: `0 5 * * *, UTC`
  
  Ordinals: 1st, 2nd, 3rd, 4th…20th, 21st, 22nd, 23rd.
- `DeleteCalendar` answers `failed_precondition` while any job's current (not tombstoned) schedule names the calendar: `calendar br is used by the schedules of jobs: catalogue, client-reports` (names sorted, at most 10, then `and N more`).
- Deploy naming a missing calendar: `invalid_argument`, `spec: schedule: calendar "br" does not exist in this namespace`.
- No calendar or clock reads in workflow code. All computing happens in the API and `Syncer`, never in `RunJob`.
- Every query is scoped by `namespace_id`. Migration numbers come from the 00060–00069 range.
- `log/slog`; wrapped errors; table-driven tests; no `any` in interface method parameters; never edit `gen/` or `ui/src/gen/` by hand (`make generate`, `make generate-ui`; run sqlc with `GODEBUG=goindex=0` if the module index is stale).
- Synthetic data only in tests, fixtures and examples.
- Commit messages: `type(scope): subject`, ending with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Calls made in this plan (not fixed by the spec)

- **Next run times come from Temporal** (`ScheduleDescription.Info.NextActionTimes`), not from our own cron evaluator. The repo has a cron validator only. Temporal's day-of-month/day-of-week semantics would have to be copied exactly, and reading them back shows what will actually fire, `Skip` included. Cost: `GetSchedule` makes one Temporal call. If it fails, the response sets `next_run_times_unavailable` and the rest still answers.
- **The spec's `Times(rule, tz, cal, from, to)` becomes `(*Calendar).NthBusinessDays(n, from, to) []Date`**, returning civil dates. Temporal entries need local wall-clock fields, not instants, and cron + calendar uses `Skip`, so no instants are needed.
- **`job_schedules.calendar_id`** with a composite FK `ON DELETE RESTRICT` is the delete guard. A tombstone clears it, so a job redeployed without a schedule no longer blocks a delete.
- **`LockCalendar` becomes `FOR NO KEY UPDATE`.** `FOR UPDATE` conflicts with the `KEY SHARE` lock a deploy's FK check takes. That would deadlock a deploy (holding its `job_schedules` row, waiting on the calendar) against `SetHolidays` (holding the calendar, bumping that `job_schedules` row).
- **Python field names:** `Schedule.business_day(...)` is a classmethod, so the dataclass field is `rule: BusinessDay | None`. A field named `business_day` would shadow the classmethod.

## Review Focus

1. **A business-day job shown as "manual" in the UI:** `scheduleOf` returns null when the spec has no `cron`. A `business_day` schedule must show its rule. Pinned in Task 8.
2. **`Skip` entries that only match midnight:** Temporal's calendar spec defaults hour, minute and second to 0. A holiday skip without full ranges would let a `0 5 * * *` run fire at 05:00 on the holiday. Pinned in Task 5 (against the Temporal dev server).
3. **Local date vs UTC:** `30 23 * * *` in America/Sao_Paulo fires at 02:30 UTC the next day. It must be skipped on the local holiday, not the UTC one. Pinned in Task 5.
4. **Deploy racing `SetHolidays`:** the two must neither deadlock nor return `internal`. Pinned in Task 4.
5. **A job that no longer uses the calendar still blocking its delete:** this covers both a redeploy without a schedule and a redeploy with a schedule without a calendar. Pinned in Task 4.

---

### Task 1: calendar rules for schedules

**Files:**
- Modify: `internal/calendar/calendar.go`
- Test: `internal/calendar/calendar_test.go`

**Interfaces:**
- Consumes: `Date`, `Calendar`, `New`, `NthBusinessDay`, `ValidN` (PR 1).
- Produces:
  - `func (d Date) AddMonths(n int) Date`: normalises like `time.AddDate`.
  - `func (c *Calendar) NthBusinessDays(n int, from, to Date) []Date`: the Nth business day of each month whose date is in `[from, to]`, ascending; months without one are skipped.
  - `func (c *Calendar) MaxBusinessDaysInMonth() int`: the most business days any month can have, ignoring holidays. That is 4·k + min(3, k), where k is the number of non-weekend weekdays.
  - `func Ordinal(n int) string`: "1st", "2nd", "3rd", "4th", …, "11th", "12th", "13th", "21st", "22nd", "23rd".

- [ ] **Step 1: Write the failing tests**

`TestNthBusinessDays`, table-driven, on a Sat+Sun calendar with a synthetic holiday on 2027-01-01 (a Friday):
- n=1, 2026-12-15..2027-03-31 → `2027-01-04, 2027-02-01, 2027-03-01`. December's 1st business day is before `from`, so it's left out.
- n=-1, 2027-01-01..2027-02-28 → `2027-01-29, 2027-02-26`.
- n=23, 2027-01-01..2027-12-31 → `2027-03-31, 2027-12-31` only. Those are the only 2027 months with 23 business days; every other month is skipped.
- `from` after `to` → empty.

`TestMaxBusinessDaysInMonth`: Sat+Sun → 23; Fri+Sat → 23; six weekend days (only Monday open) → 5; no weekend → 31.

`TestOrdinal`: 1→"1st", 2→"2nd", 3→"3rd", 4→"4th", 11→"11th", 12→"12th", 13→"13th", 21→"21st", 22→"22nd", 23→"23rd".

`TestAddMonths`: 2026-11-25 +13 → 2027-12-25.

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/calendar/`
Expected: FAIL, undefined `NthBusinessDays`, `MaxBusinessDaysInMonth`, `Ordinal`, `AddMonths`.

- [ ] **Step 3: Implement the four functions in `internal/calendar/calendar.go`**

`NthBusinessDays` walks month by month from `from`'s month to `to`'s month, calling `NthBusinessDay`.

- [ ] **Step 4: Run the tests to see them pass**

Run: `go test ./internal/calendar/`
Expected: ok

- [ ] **Step 5: Commit**

```bash
git add internal/calendar
git commit -m "feat(calendar): nth business days over a range"
```

---

### Task 2: schedule spec: proto, Go parsing, rule in words

**Files:**
- Modify: `proto/ajs/v1/jobspec.proto` (`Schedule`, new `BusinessDay`)
- Modify: `internal/schedules/schedules.go` (`Spec`, `FromSpec`, new `Describe`)
- Test: `internal/schedules/schedules_test.go`
- Generated: `gen/ajs/v1/`, `ui/src/gen/ajs/v1/` (`make generate`, `make generate-ui`)

**Interfaces:**
- Consumes: `calendar.ValidN`, `calendar.Ordinal` (Task 1).
- Produces:
  - Proto: `Schedule { ...; string calendar = 4; BusinessDay business_day = 5; }` and `message BusinessDay { int32 n = 1; string at = 2; }`. Doc comments say `business_day` is exclusive with `cron` and requires `calendar`. Spec JSON keys are `calendar` and `businessDay`, the latter with `n` and `at`.
  - Go: `type BusinessDay struct { N int; Hour, Minute int }`, with `func (b BusinessDay) At() string` returning `"HH:MM"`.
  - `Spec` gains `Calendar string` and `BusinessDay *BusinessDay`. `Cron` is `""` when `BusinessDay` is set.
  - `func Describe(s Spec) string`: the exact strings from Global Constraints.
  - `var calendarName = regexp.MustCompile("^[a-z][a-z0-9-]{0,62}$")`, unexported in `schedules`. Don't import `internal/api`.

- [ ] **Step 1: Write the failing tests**

`TestFromSpecBusinessDay`, table-driven, on spec JSON:

| schedule | want |
|---|---|
| `{"cron":"0 5 * * *","timezone":"America/Sao_Paulo","calendar":"br"}` | `Spec{Cron:"0 5 * * *", Timezone:"America/Sao_Paulo", Calendar:"br", Overlap:"skip"}` |
| `{"timezone":"America/Sao_Paulo","calendar":"br","businessDay":{"n":1,"at":"10:00"}}` | `BusinessDay{N:1, Hour:10, Minute:0}`, `Cron:""` |
| `{"calendar":"br","businessDay":{"n":-1,"at":"23:59"}}` | tz `UTC`, N -1 |
| `{"cron":"0 5 * * *","calendar":"br","businessDay":{"n":1,"at":"10:00"}}` | error contains `cron or businessDay, not both` |
| `{"businessDay":{"n":1,"at":"10:00"}}` | error contains `businessDay needs a calendar` |
| `{}` (no cron, no businessDay) | error contains `cron` (today's error, unchanged) |
| `businessDay.n` 0, 24, -24 | error contains `business day 0 out of range` (and so on) |
| `businessDay.at` `"24:00"`, `"9:00"`, `"10:00:00"`, `""` | error contains `at must be HH:MM` |
| `calendar` `"BR"` | error contains `invalid calendar name "BR"` |

`TestDescribe`: one case for each exact string in Global Constraints.

- [ ] **Step 2: Run them to see them fail**

Run: `make generate && go test ./internal/schedules/ -run 'TestFromSpecBusinessDay|TestDescribe'`
Expected: FAIL, missing fields and `Describe`.

- [ ] **Step 3: Add the proto fields, run `make generate generate-ui`, implement `FromSpec` and `Describe`**

Error prefixes match today's (`schedule: ...`).

- [ ] **Step 4: Run the package tests to see them pass**

Run: `go test ./internal/schedules/`
Expected: ok. The existing `FromSpec` cases are unchanged.

- [ ] **Step 5: Commit**

```bash
git add proto gen ui/src/gen internal/schedules
git commit -m "feat(schedules): calendar and business-day rule in the schedule spec"
```

---

### Task 3: Python SDK

**Files:**
- Modify: `sdk/python/src/ajs/definition.py` (`Schedule`, new `BusinessDay`)
- Modify: `sdk/python/src/ajs/compiler.py` (`_schedule`)
- Modify: `sdk/python/src/ajs/__init__.py` (export `BusinessDay`)
- Create: `sdk/python/tests/jobs/business_day.py`, a fixture job
- Generated: `testdata/jobspec/business_day.json` (via `sdk/python/tests/gen_fixtures.py`)
- Test: `sdk/python/tests/test_definition.py`, `sdk/python/tests/test_validation.py`
- Modify: `docs/writing-jobs.md` (schedule section)

**Interfaces:**
- Consumes: the JSON shape from Task 2 (`calendar`, `businessDay: {n, at}`).
- Produces:
  - `@dataclass(frozen=True) class BusinessDay: n: int; at: str`.
  - `Schedule` fields: `cron: str = ""`, `timezone: str = "UTC"`, `overlap: OverlapPolicy = "skip"`, `calendar: str | None = None`, `rule: BusinessDay | None = None`. `Schedule("0 5 * * *")` still works positionally.
  - `@classmethod def business_day(cls, n: int, *, at: str, calendar: str, timezone: str = "UTC", overlap: OverlapPolicy = "skip") -> Schedule`.

- [ ] **Step 1: Write the failing tests**

- `test_schedule_with_calendar`: `Schedule("0 5 * * *", timezone="America/Sao_Paulo", calendar="br")` compiles to `{"cron": "0 5 * * *", "timezone": "America/Sao_Paulo", "calendar": "br"}`.
- `test_schedule_business_day`: `Schedule.business_day(1, at="10:00", timezone="America/Sao_Paulo", calendar="br")` compiles to `{"timezone": "America/Sao_Paulo", "calendar": "br", "businessDay": {"n": 1, "at": "10:00"}}`, with no `cron` key.
- `test_schedule_without_calendar_unchanged`: `Schedule("0 5 * * *")` still compiles to `{"cron": "0 5 * * *", "timezone": "UTC"}`.
- Validation problems (in `test_validation.py`), each reported on `schedule` with the Go wording from Task 2:
  - n 0, 24, -24;
  - `at` "24:00" and "9:00";
  - calendar "BR";
  - both `cron` and `rule` set;
  - `rule` without a calendar;
  - neither `cron` nor `rule` set.

- [ ] **Step 2: Run them to see them fail**

Run: `cd sdk/python && uv run pytest tests/test_definition.py tests/test_validation.py -q`
Expected: FAIL, `Schedule` has no `calendar` and no `business_day`.

- [ ] **Step 3: Implement, add the fixture job (`Schedule.business_day(1, at="10:00", timezone="America/Sao_Paulo", calendar="br")`), regenerate the fixtures, update `docs/writing-jobs.md`**

The docs show both examples from the spec, plus one line on what a calendar is, linking `docs/cli.md#calendars`.

- [ ] **Step 4: Run the SDK tests and the Go fixture decode**

Run: `make test-python && go test ./internal/schedules/ ./internal/jobspec/`
Expected: all pass. `test_fixtures_are_up_to_date` passes, and Go decodes `business_day.json`. Add `business_day.json` to the `FromSpec` fixture cases if the Go tests list fixtures by name.

- [ ] **Step 5: Commit**

```bash
git add sdk/python docs/writing-jobs.md testdata/jobspec
git commit -m "feat(sdk): calendar and business-day schedules"
```

---

### Task 4: store the calendar, deploy checks, delete guard, generation bump

**Files:**
- Create: `sql/migrations/00061_schedule_calendars.sql`
- Modify: `sql/queries/schedules.sql`, `sql/queries/calendars.sql`
- Modify: `internal/api/jobs.go` (`DeployJobVersion`), `internal/api/calendars.go` (`UpdateCalendar`, `SetHolidays`, `DeleteCalendar`)
- Test: `internal/migrate/migrate_test.go`, `internal/api/calendars_test.go`, `internal/api/jobs_test.go` (or `schedules_test.go`, wherever deploy-with-schedule tests live)

**Interfaces:**
- Consumes: `schedules.Spec` (Task 2), `calendar.New`, `(*Calendar).MaxBusinessDaysInMonth` (Task 1).
- Produces:
  - Columns on `job_schedules`:
    - `calendar_id uuid NULL`;
    - `business_day_n smallint NULL` with CHECK `business_day_n BETWEEN -23 AND 23 AND business_day_n <> 0`;
    - `business_day_at text NULL` with CHECK `business_day_at ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'`;
    - `horizon_until timestamptz NULL`;
    - FK `(namespace_id, calendar_id) REFERENCES calendars (namespace_id, id) ON DELETE RESTRICT`;
    - index `(namespace_id, calendar_id) WHERE calendar_id IS NOT NULL`.
  - The cron CHECK becomes `length(cron) <= 200`, with a new CHECK `(cron <> '') <> (business_day_n IS NOT NULL)` and CHECK `(business_day_n IS NULL) = (business_day_at IS NULL)`. Drop the old constraint by its generated name, `job_schedules_cron_check`; the Down section restores it.
  - `PutScheduleWanted` gains `calendar_id`, `business_day_n` and `business_day_at`, all nullable, set on conflict too.
  - `TombstoneSchedule` also sets `calendar_id = NULL`.
  - New queries:
    - `GetCalendarByID :one`, by `(namespace_id, id)`;
    - `BumpCalendarSchedules :many`: `UPDATE job_schedules SET generation = generation + 1, updated_at = now() WHERE namespace_id = @namespace_id AND calendar_id = @calendar_id AND NOT deleted RETURNING job_id`;
    - `ListJobNamesUsingCalendar :many`: job names joined from `jobs`, sorted, `LIMIT 11`.
  - `LockCalendar` changes to `FOR NO KEY UPDATE` (see "Calls made").

- [ ] **Step 1: Write the failing tests**

- `TestMigrations` (`migrate_test.go`) gets constraint cases:
  - cron and business day both set → check violation;
  - neither set → check violation;
  - `business_day_at` `'24:00'` → check violation;
  - `calendar_id` pointing at another namespace's calendar → FK violation.
- `TestDeployScheduleCalendar`:
  - A deploy with `calendar: "br"` before `br` exists → `invalid_argument`, with the exact message from Global Constraints.
  - After `CreateCalendar br`, the deploy succeeds, and `GetSchedule` returns `calendar: "br"`. The `JobSchedule.calendar` field is added in Task 6; until then assert on the stored row.
  - The same calendar name in another namespace doesn't count.
- `TestDeployBusinessDayImpossible`: calendar `mon-only` with weekend Tue..Sun, then a deploy with `n: 6` → `invalid_argument` containing `can never have a 6th business day`. `n: 5` and `n: -5` deploy fine.
- `TestDeleteCalendarInUse`:
  - Deploy `catalogue` naming `br`, then `DeleteCalendar br` → `failed_precondition`, message `calendar br is used by the schedules of jobs: catalogue`.
  - Redeploy `catalogue` with a schedule without a calendar, and the delete succeeds.
  - Repeat with a redeploy without a schedule (a tombstone): the delete succeeds.
  - With 12 jobs, the message ends `and 2 more`.
- `TestCalendarChangeBumpsSchedules`: deploy two jobs naming `br` and one without a calendar, then call `SetHolidays` on `br`. The two rows' `generation` goes up by 1 and the third's doesn't. Same for `UpdateCalendar`. Another namespace's rows are untouched.
- `TestDeployRacesSetHolidays`: 20 rounds of concurrent `DeployJobVersion` (naming `br`) and `SetHolidays br`. Every call succeeds, with no `internal` error and no deadlock, inside a 30s test timeout.

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/migrate/ ./internal/api/ -run 'TestMigrations|TestDeploySchedule|TestDeployBusinessDay|TestDeleteCalendarInUse|TestCalendarChangeBumps|TestDeployRaces'`
Expected: FAIL. The columns don't exist, deploy ignores the calendar, and the delete succeeds.

- [ ] **Step 3: Write the migration and queries, then `make generate`**

- [ ] **Step 4: Implement**

- **Deploy:** inside the transaction, before `PutScheduleWanted`, resolve the calendar with `GetCalendarByName`. If it doesn't exist, return `invalid_argument`. For `business_day`, build the calendar with `calendar.New(weekend, nil)` and refuse `|n| > MaxBusinessDaysInMonth()`.
- **`UpdateCalendar` and `SetHolidays`:** call `BumpCalendarSchedules` in the same transaction, after the calendar change. After commit, call `syncSchedule` for each returned job ID.
- **`DeleteCalendar`:** call `ListJobNamesUsingCalendar` first. If there are any, return `failed_precondition`. Also map FK violation `23503` from the delete to the same error, which covers a concurrent deploy.

- [ ] **Step 5: Run the tests to see them pass, then the whole API package**

Run: `go test ./internal/migrate/ ./internal/api/`
Expected: ok. `TestSetHolidaysConcurrent` and `TestSetHolidaysRacingDelete` from PR 1 still pass with `FOR NO KEY UPDATE`.

- [ ] **Step 6: Commit**

```bash
git add sql internal/api internal/migrate gen
git commit -m "feat(api): schedules name a calendar; guard calendar deletes"
```

---

### Task 5: sync the computed times to Temporal; roll the horizon

**Files:**
- Modify: `internal/schedules/schedules.go` (`Wanted`), `internal/schedules/temporal.go` (`spec`), `internal/schedules/syncer.go` (load the calendar, ack the horizon, reconciler roll)
- Modify: `sql/queries/schedules.sql` (`AckScheduleSync` gains `horizon_until`; new `BumpExpiringHorizons`)
- Test: `internal/schedules/temporal_test.go` (Temporal dev server), `internal/schedules/syncer_test.go`

**Interfaces:**
- Consumes: Task 1 (`NthBusinessDays`, `AddMonths`), Task 2 (`Spec`, `BusinessDay`), Task 4 (columns, `GetCalendarByID`, `ListCalendarHolidays`).
- Produces:
  - `Wanted` gains:
    - `Weekend []time.Weekday`, the skip days for cron + calendar;
    - `SkipDates []calendar.Date`, the holidays in the horizon, for cron + calendar;
    - `RunAt []LocalTime`, for business day; when set, `Cron` is empty.
  - `type LocalTime struct { Date calendar.Date; Hour, Minute int }`.
  - `const Horizon = 13` (months) and `const HorizonRenewBefore = 30 * 24 * time.Hour`.
  - `func (s *Syncer) wanted(ctx context.Context, q *db.Queries, row db.JobSchedule) (Wanted, pgtype.Timestamptz, error)` returns the state to apply and the `horizon_until` to ack (NULL without a calendar).
  - `BumpExpiringHorizons :many`: `UPDATE job_schedules SET generation = generation + 1, updated_at = now() WHERE namespace_id = @namespace_id AND calendar_id IS NOT NULL AND NOT deleted AND generation = synced_generation AND horizon_until < @before RETURNING job_id`.

`spec(w)` builds the Temporal spec:
- **No calendar:** `CronExpressions: [cron]`, `TimeZoneName`, and nothing else. This is unchanged.
- **Cron + calendar:** cron as above, plus `Skip`:
  - one entry with `DayOfWeek` set to the weekend days;
  - one entry per holiday with exact `Year`, `Month` and `DayOfMonth`.
  
  Every skip entry sets `Hour {0..23}`, `Minute {0..59}` and `Second {0..59}`.
- **Business day:** no cron. `Calendars` has one entry per `RunAt`, with exact year, month, day, hour and minute, `Second {0}`.

Dates come from today in the schedule's time zone (`cfg.Now().In(loc)`) through `AddMonths(Horizon)`. `horizon_until` is the end of that last date in the zone.

- [ ] **Step 1: Write the failing tests**

Temporal dev server tests (`testtemporal.Client`). Each applies a `Wanted` and checks `Describe(...).Info.NextActionTimes`, with the clock fixed by choosing dates relative to today:
- `TestApplySkipsHolidaysAtCronTime`: `0 5 * * *` in America/Sao_Paulo, with weekend Sat+Sun and a holiday on the first weekday 3+ days from today.
  - No next action time falls on that local date, or on a Saturday or Sunday local date.
  - The 05:00 runs on the days either side are there (Review Focus 2).
- `TestApplySkipsByLocalDate`: `30 23 * * *` in America/Sao_Paulo, with a holiday on day D.
  - D's 23:30 local run (02:30 UTC on D+1) is absent.
  - D−1's run (02:30 UTC on D) is present (Review Focus 3).
- `TestApplyBusinessDayEntries`: `RunAt` set to 3 local times in Europe/Lisbon, one of them on a DST-change date. `NextActionTimes` are exactly those 3 instants.
- `TestApplyLargeSkipList`: 400 holiday skip entries apply without error. This answers the spec-size question.
- `TestApplyWithoutCalendarUnchanged`: the described spec has no `Skip` and no `Calendars`.

Syncer tests (fake scheduler, real Postgres):
- `TestSyncerComputesBusinessDays`: `Now` fixed at 2026-11-25T12:00Z; calendar `br` with Sat+Sun and holidays 2027-01-01 and 2027-02-01; a job with n=1 at 10:00 in America/Sao_Paulo.
  - The applied `Wanted.RunAt` has 13 entries, starting 2026-12-01 10:00, then 2027-01-04 10:00 and 2027-02-02 10:00.
  - The acked `horizon_until` is 2027-12-25 in that zone.
- `TestSyncerCronCalendarSkips`: the applied `Wanted` has `Weekend` [Sat, Sun], plus `SkipDates` for the holidays in the horizon only. A holiday after the horizon is left out.
- `TestReconcilerRollsHorizon`:
  - A synced row whose `horizon_until` is 29 days ahead is re-applied by `ReconcileOnce`.
  - At 31 days ahead it isn't.
  - Rows without a calendar are never bumped.
- `TestSyncerCalendarChangeResyncs`: after `SetHolidays` adds a holiday, the next `Sync` applies a `Wanted` containing it. The Task 4 bump plus this test together cover the change path.

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/schedules/`
Expected: FAIL, missing `Wanted` fields and wrong spec.

- [ ] **Step 3: Implement `wanted`, the `spec(w)` branches, the `horizon_until` ack, and `BumpExpiringHorizons` in `ReconcileOnce` before `ListUnsyncedSchedules`, then `make generate`**

- [ ] **Step 4: Run the tests to see them pass**

Run: `go test ./internal/schedules/ ./internal/api/`
Expected: ok.

- [ ] **Step 5: Commit**

```bash
git add internal/schedules sql gen
git commit -m "feat(schedules): sync business-day schedules with a rolling horizon"
```

---

### Task 6: next run times, the rule in words and the coverage warning in the API

**Files:**
- Modify: `proto/ajs/v1/schedule.proto` (`JobSchedule`)
- Modify: `internal/schedules/temporal.go` (`Scheduler.NextTimes`), `internal/schedules/syncer.go` (`Syncer.NextTimes`), `internal/schedules/schedules.go` (`CoverageWarning`)
- Modify: `internal/api/schedules.go` (`schedule`)
- Modify: the fakes `internal/schedules/syncer_test.go` (`fakeScheduler`) and `internal/api/schedules_test.go` (`memScheduler`)
- Modify: `docs/api.md` ("Schedules" and "Calendars" sections)
- Test: `internal/schedules/schedules_test.go`, `internal/api/schedules_test.go`

**Interfaces:**
- Consumes: Task 2 `Describe`, Task 4 columns, Task 5 sync.
- Produces:
  - `JobSchedule` gains:
    - `string calendar = 11;`
    - `BusinessDay business_day = 12;`
    - `string description = 13;`
    - `repeated google.protobuf.Timestamp next_run_times = 14;` (at most 5)
    - `bool next_run_times_unavailable = 15;`
    - `string coverage_warning = 16;`
  - `Scheduler` gains `NextTimes(ctx context.Context, scheduleID string) ([]time.Time, error)`. It returns `Describe().Info.NextActionTimes`, and nil for a missing schedule.
  - `func (s *Syncer) NextTimes(ctx context.Context, scheduleID string) ([]time.Time, error)`, bounded by `cfg.Timeout`.
  - `func CoverageWarning(calendarName string, holidaysThrough *calendar.Date, today calendar.Date) string`: `""` when no warning is due.

- [ ] **Step 1: Write the failing tests**

`TestCoverageWarning`, with through 2026-12-31:
- today 2026-10-31 (61 days before) → `""`;
- today 2026-11-01 (exactly 60 days before) → `calendar br has holidays only through 2026-12-31; runs after that ignore holidays`;
- today 2027-01-05 → warning;
- no through → the "no holidays entered" text.

`TestGetScheduleBusinessDay` (API, `memScheduler` returning 7 fixed times): a deployed n=1 job.
- `GetSchedule` returns `calendar "br"`, `business_day {n:1, at:"10:00"}`, `description "1st business day of the month at 10:00, America/Sao_Paulo, calendar br"`, and the first 5 times.
- `coverage_warning` is set when `holidays_through` is within 60 days, and empty after `SetHolidays` extends it.

`TestGetScheduleNextTimesUnavailable`: `memScheduler.NextTimes` errors, so `next_run_times` is empty and `next_run_times_unavailable` is true. The call still succeeds.

`TestDeployResponseHasNextRuns`: the deploy response's `schedule` carries `description`, `next_run_times` and `coverage_warning`.

`TestGetScheduleWithoutCalendar`: a plain cron schedule gets `description "0 5 * * *, UTC"`, no warning, and an empty `calendar`.

- [ ] **Step 2: Run them to see them fail**

Run: `make generate && go test ./internal/schedules/ ./internal/api/ -run 'TestCoverageWarning|TestGetSchedule|TestDeployResponseHasNextRuns'`
Expected: FAIL.

- [ ] **Step 3: Implement, update both fakes, and document the new fields in `docs/api.md`**

The docs give one example of each rule, the warning and the delete guard. Also remove the "(Schedules will name a calendar …)" future-tense line.

- [ ] **Step 4: Run the tests to see them pass**

Run: `go test ./internal/...`
Expected: ok.

- [ ] **Step 5: Commit**

```bash
git add proto gen ui/src/gen internal docs/api.md
git commit -m "feat(api): next run times, rule and coverage warning on schedules"
```

---

### Task 7: CLI deploy output and MCP `describe_job`

**Files:**
- Modify: `internal/cli/deploy.go` (the view printed after deploy), plus its golden files under `internal/cli/testdata/golden/`
- Modify: `internal/mcpserver/tools.go` (`DescribeJobOutput`, `describeJob`), plus the MCP server's schedule client wiring
- Modify: `docs/cli.md`, `docs/mcp.md`
- Test: `internal/cli/deploy_test.go` (or wherever deploy is tested), `internal/mcpserver/tools_test.go`

**Interfaces:**
- Consumes: `JobSchedule` from Task 6.
- Produces:
  - After a deploy with a schedule, the text output adds these lines:
    - `schedule: <description>`
    - `next runs: <up to 3, RFC 3339 in the schedule's zone, comma-separated>`, or `next runs: unavailable` / `next runs: none in the next 13 months`
    - `warning: <coverage_warning>`, only when set
  - `--json` gains `schedule: {description, next_run_times, coverage_warning}`.
  - `DescribeJobOutput` gains `Schedule *ScheduleSummary` with `Description string`, `NextRunTimes []string` and `CoverageWarning string`. It's absent when the job has no schedule (`not_found` from `GetSchedule` is not an error).

- [ ] **Step 1: Write the failing tests**

- A deploy golden for the n=1 job, with a warning, in text and JSON.
- `describe_job` on that job returns `schedule.description` and `schedule.coverage_warning`.
- `describe_job` on a job without a schedule has no `schedule` key.

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/cli/ ./internal/mcpserver/`
Expected: FAIL.

- [ ] **Step 3: Implement, regenerate goldens with the package's update flag, update the docs**

- [ ] **Step 4: Run the tests to see them pass**

Run: `go test ./internal/cli/ ./internal/mcpserver/`
Expected: ok.

- [ ] **Step 5: Commit**

```bash
git add internal/cli internal/mcpserver docs/cli.md docs/mcp.md
git commit -m "feat(cli,mcp): show schedule rule, next runs and coverage warning"
```

---

### Task 8: UI job page

**Files:**
- Modify: `ui/src/spec.ts` (`scheduleOf`), `ui/src/pages/JobPage.tsx`, `ui/src/api.ts` (schedules client), `ui/src/test/backend.tsx` (fake `ScheduleService`)
- Test: `ui/src/JobSchedule.test.tsx`, `ui/src/lib.test.ts` (`scheduleOf`)

**Interfaces:**
- Consumes: `JobSchedule` from Task 6 (`ui/src/gen/ajs/v1/schedule_pb.ts`).
- Produces:
  - `scheduleOf(spec)` describes `businessDay` specs with the same words as Go's `Describe`.
  - The job page has a "Schedule" section from `GetSchedule`: the description, up to 5 next run times (formatted in the schedule's time zone with `Intl.DateTimeFormat` and `timeZone`), "Next runs unavailable" when flagged, and the coverage warning as `role="alert"` with the `.warning` style from PR 1.

- [ ] **Step 1: Write the failing tests**

`lib.test.ts`:
- `scheduleOf` of `{timezone:"America/Sao_Paulo", calendar:"br", businessDay:{n:1, at:"10:00"}}` is `1st business day of the month at 10:00, America/Sao_Paulo, calendar br` (Review Focus 1).
- The n=-1 and cron + calendar cases match the Go strings.
- Plain cron is unchanged.

`JobSchedule.test.tsx`, with the fake backend returning a `JobSchedule`:
- The page shows the description and the next run `2026-12-01T13:00:00Z` as `Tue, Dec 1, 2026, 10:00` (America/Sao_Paulo, with tests running at TZ America/Sao_Paulo).
- A second case with `timezone: "Europe/Lisbon"` shows the Lisbon wall time, not the browser's.
- The coverage warning shows in an alert.
- A job without a schedule (`not_found`) shows "manual" and no alert.

- [ ] **Step 2: Run them to see them fail**

Run: `cd ui && npx vitest run src/lib.test.ts src/JobSchedule.test.tsx`
Expected: FAIL.

- [ ] **Step 3: Implement**

- [ ] **Step 4: Run all UI tests and lint**

Run: `cd ui && npx vitest run && npm run lint`
Expected: all pass.

- [ ] **Step 5: Commit**

```bash
git add ui
git commit -m "feat(ui): business-day schedules on the job page"
```

---

### Task 9: full verification

- [ ] **Step 1:** `GODEBUG=goindex=0 make lint test check-generated && (cd ui && npx vitest run)`
  Expected: 0 lint issues; all Go packages ok; all Python tests pass; all UI tests pass; generated code clean.
- [ ] **Step 2:** Report to the user, and ask before pushing. Once they say so, push `feat/business-day-schedules` and open the PR against `feat/business-calendars`. The description lists the "Calls made in this plan".
