# Business calendars, PR 1: calendars — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A namespace has named calendars: which weekdays are weekends, a list of holidays, and how far the list is complete. They're managed through `CalendarService`, the `ajs calendar` CLI and shown in the UI.

**Architecture:** A pure Go package `internal/calendar` holds dates and business-day rules (used by PR 2's schedules). Two Postgres tables, sqlc queries scoped by namespace, a Connect `CalendarService` in `internal/api` following `WebhookServer`'s shape, CLI subcommands in `internal/cli`, read-only pages in the UI. No schedule uses calendars yet; that is PR 2.

**Tech Stack:** Go, Connect-RPC, buf (local plugins), Postgres, sqlc, goose, React + TypeScript + Vitest, Connect-Web.

**Spec:** `docs/superpowers/specs/2026-11-25-business-calendars-design.md` (section "1. Calendars").

## Global Constraints

- Every query on calendar data is scoped by `namespace_id`; another namespace's calendar answers `not_found`.
- Calendar names: `^[a-z][a-z0-9-]{0,62}$`. Names are immutable: `UpdateCalendar` changes weekend days only.
- Weekend days default to Saturday and Sunday. A calendar with all seven days as weekend is refused (`invalid_argument`).
- Dates are civil dates, `YYYY-MM-DD`, with no time zone, end to end (Postgres `date`, proto `string`, UI). Never parse them with `new Date("YYYY-MM-DD")` in the UI.
- `holidays_through` is set explicitly, never inferred from the last holiday.
- Scopes: `ListCalendars`, `GetCalendar` need `read`; `CreateCalendar`, `UpdateCalendar`, `SetHolidays`, `DeleteCalendar` need `admin`.
- `log/slog`; wrapped errors; table-driven tests; no `any` in interface method parameters; never edit `gen/` or `ui/src/gen/` by hand (`make generate`, `make generate-ui`).
- Synthetic data only in tests and fixtures (holiday names like "Synthetic Day").
- Commit messages: `type(scope): subject`, ending with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Review Focus

1. **Time zones in the UI:** "2026-12-25" must show as Dec 25 in a browser at UTC−3. JS parses it as UTC midnight, which shows Dec 24 there. Pinned in Task 6.
2. **CSV files from spreadsheets:** files with a UTF-8 BOM, CRLF line endings, a `date,name` header row, blank lines or a trailing newline must load. A bad line is reported with its line number. Pinned in Task 5.
3. **Re-running the yearly update:** `SetHolidays` with the same file twice gives the same result. Holidays outside `[from, to]` are untouched. Pinned in Task 4.
4. **Same name in two namespaces:** both can exist. Neither sees or changes the other's. Pinned in Task 3.
5. **Holidays on weekends:** they're stored, and count once. `NthBusinessDay` isn't thrown off by them. Pinned in Task 1.

---

### Task 1: `internal/calendar` package

**Files:**
- Create: `internal/calendar/calendar.go`
- Test: `internal/calendar/calendar_test.go`

**Interfaces:**
- Produces:
  - `type Date struct{ Year int; Month time.Month; Day int }`
  - `func ParseDate(s string) (Date, error)`: strict `YYYY-MM-DD`, rejects `2026-02-30`.
  - `func (d Date) String() string`, `func (d Date) Weekday() time.Weekday`, `func (d Date) AddDays(n int) Date`, `func (d Date) Before(o Date) bool`.
  - `type Holiday struct{ Date Date; Name string }`
  - `type Calendar struct` (unexported fields), `func New(weekend []time.Weekday, holidays []Holiday) (*Calendar, error)`: errors on all seven weekdays as weekend, and on duplicate holiday dates.
  - `func (c *Calendar) IsBusinessDay(d Date) bool`
  - `func ValidN(n int) error`: allows 1..23 and −23..−1.
  - `func (c *Calendar) NthBusinessDay(year int, month time.Month, n int) (Date, bool)`: n > 0 counts from the 1st, n < 0 from the last day. Returns false when the month has fewer business days.
  - `func ParseWeekday(s string) (time.Weekday, error)`: accepts `mon`..`sun` and full names, case-insensitive.

- [ ] **Step 1: Write the failing tests** (table-driven):
  - `TestParseDate`: `"2026-12-25"` ok; `"2026-2-5"`, `"2026-02-30"`, `"26-12-25"`, `""` error.
  - `TestNew`: all seven weekdays → error; two holidays on `2026-12-25` → error.
  - `TestIsBusinessDay` (Sat/Sun weekend, holiday `2026-12-25`): `2026-12-24` true, `2026-12-25` false, `2026-12-26` (Sat) false.
  - `TestNthBusinessDay` (Sat/Sun weekend, holidays `2026-01-01` and `2026-02-07` (a Saturday)):
    - `(2026, Jan, 1)` → `2026-01-02`
    - `(2026, Feb, 5)` → `2026-02-06`. The Saturday holiday changes nothing.
    - `(2026, Feb, -1)` → `2026-02-27`
    - `(2026, Feb, 23)` → `false`
    - weekend Fri/Sat, `(2026, Mar, 1)` → `2026-03-01` (a Sunday)
  - `TestValidN`: 0, 24, −24 error; 1, 23, −1, −23 ok.

- [ ] **Step 2: Run** `go test ./internal/calendar/...`. Expected: FAIL (package doesn't compile).
- [ ] **Step 3: Implement** in `internal/calendar/calendar.go`. Compute with `time.Date(..., time.UTC)` internally; `Date` never carries a zone. Holidays are a `map[Date]string`; weekends a `[7]bool`.
- [ ] **Step 4: Run** `go test ./internal/calendar/...`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(calendar): civil dates and business-day rules`

### Task 2: Tables and queries

**Files:**
- Create: `sql/migrations/00060_calendars.sql`, `sql/queries/calendars.sql`
- Generated: `gen/db/` (via `make generate-sql`)
- Test: `internal/migrate/migrate_test.go` (exists: check it still passes up and down)

**Interfaces:**
- Produces tables:
  - `calendars(id uuid PK default gen_random_uuid(), namespace_id uuid NOT NULL REFERENCES namespaces, name text NOT NULL CHECK (name ~ '^[a-z][a-z0-9-]{0,62}$'), weekend_days smallint[] NOT NULL DEFAULT '{6,7}' CHECK (weekend_days <@ '{1,2,3,4,5,6,7}' AND cardinality(weekend_days) < 7), holidays_through date, created_at, updated_at timestamptz NOT NULL DEFAULT now(), UNIQUE (namespace_id, name), UNIQUE (namespace_id, id))`. Weekdays are ISO numbers, 1 = Monday.
  - `calendar_holidays(namespace_id uuid NOT NULL, calendar_id uuid NOT NULL, date date NOT NULL, name text NOT NULL, PRIMARY KEY (calendar_id, date), FOREIGN KEY (namespace_id, calendar_id) REFERENCES calendars (namespace_id, id) ON DELETE CASCADE)`.
- Produces queries, all filtering on `namespace_id = @namespace_id`:
  - `InsertCalendar :one`, `GetCalendarByName :one`, `ListCalendars :many` (`name > @after_name::text ORDER BY name LIMIT @row_limit`, as `ListJobs`)
  - `UpdateCalendarWeekend :one` (also sets `updated_at = now()`), `SetCalendarHolidaysThrough :exec`, `DeleteCalendar :execrows`
  - `ListCalendarHolidays :many` (`date BETWEEN @from_date AND @to_date ORDER BY date`)
  - `DeleteCalendarHolidaysInRange :exec`, `InsertCalendarHoliday :exec`

- [ ] **Step 1: Write the migration and queries** (goose `Up`/`Down`, comment style as `00032_job_webhooks.sql`).
- [ ] **Step 2: Run** `make generate-sql && go build ./...`. Expected: builds; new methods in `gen/db/calendars.sql.go`.
- [ ] **Step 3: Run** `go test ./internal/migrate/...`. Expected: PASS (up, down, up).
- [ ] **Step 4: Commit** `feat(db): calendars and their holidays`

### Task 3: `CalendarService`: proto, scopes, create/get/list/update/delete

**Files:**
- Create: `proto/ajs/v1/calendar.proto`, `internal/api/calendars.go`, `internal/api/calendars_test.go`
- Modify: `internal/api/api.go` (register like `WebhookServer`), `internal/api/scopes.go`, `internal/api/auth_test.go` (`calls` map), `internal/api/harness_test.go` (`clients.calendars`)
- Generated: `gen/ajs/v1/`, `ui/src/gen/ajs/v1/` (`make generate-proto generate-ui`)

**Interfaces:**
- Consumes: `calendar.ParseDate`, `calendar.ParseWeekday`, `calendar.New` (Task 1); the queries from Task 2.
- Produces (proto, package `ajs.v1`):
  - `enum Weekday { WEEKDAY_UNSPECIFIED = 0; WEEKDAY_MONDAY = 1; … WEEKDAY_SUNDAY = 7; }`
  - `message Holiday { string date = 1; string name = 2; }`
  - `message Calendar { string name = 1; repeated Weekday weekend_days = 2; string holidays_through = 3; /* "" when unset */ repeated Holiday holidays = 4; google.protobuf.Timestamp created_at = 5; google.protobuf.Timestamp updated_at = 6; }`
  - `CreateCalendar({name, weekend_days})`: empty `weekend_days` means Sat+Sun. → `{calendar}`
  - `GetCalendar({name, int32 year})`: year 0 means all holidays. → `{calendar}`
  - `ListCalendars({page_size, page_token})` → `{calendars, next_page_token}`. No holidays in the list.
  - `UpdateCalendar({name, weekend_days})` → `{calendar}`
  - `SetHolidays({name, from, to, holidays, holidays_through})` → `{calendar}`. Declared here, implemented in Task 4. Until then the handler returns `connect.CodeUnimplemented`.
  - `DeleteCalendar({name})` → `{}`. Note in a comment that PR 2 adds the "named by a schedule" guard.
- Produces (Go): `type CalendarServer struct{ *handlers }`; `func (h *handlers) calendarByName(ctx context.Context, nsID uuid.UUID, name string) (db.Calendar, error)` (`invalid_argument` on a bad name, `not_found` if missing); `func calendarToProto(c db.Calendar, hs []db.CalendarHoliday) *ajsv1.Calendar`.

- [ ] **Step 1: Write the proto.** Run `make generate-proto generate-ui`; `buf lint` must pass.
- [ ] **Step 2: Write the failing tests** in `internal/api/calendars_test.go`:
  - `TestCreateCalendar`: create `br` → weekend `[SATURDAY, SUNDAY]`, `holidays_through` `""`. Create again → `CodeAlreadyExists`. Name `"BR"` → `CodeInvalidArgument`. All seven weekdays → `CodeInvalidArgument`. `WEEKDAY_UNSPECIFIED` in the list → `CodeInvalidArgument`.
  - `TestCalendarNamespaces`: `br` in team-a and team-b both created. team-b's `UpdateCalendar` to Fri/Sat leaves team-a's at Sat/Sun. team-b `GetCalendar("only-a")` → `CodeNotFound`.
  - `TestListCalendars`: three calendars, `page_size` 2 → two, then one with an empty `next_page_token`.
  - `TestUpdateAndDeleteCalendar`: update → new weekend, `updated_at` later. Delete → Get `CodeNotFound`. Delete again → `CodeNotFound`.
  - Add each new procedure to `calls` in `auth_test.go`, so `TestScopeTableCoversEveryProcedure` and `TestScopeEnforcement` cover them.
- [ ] **Step 3: Run** `go test ./internal/api/ -run 'Calendar|Scope'`. Expected: FAIL.
- [ ] **Step 4: Implement** `internal/api/calendars.go` and register it. Log `calendar created/updated/deleted` with `namespace_id` and `calendar` (name) at Info.
- [ ] **Step 5: Run** `go test ./internal/api/...`. Expected: PASS.
- [ ] **Step 6: Commit** `feat(api): CalendarService for named calendars`

### Task 4: `SetHolidays` and API docs

**Files:**
- Modify: `internal/api/calendars.go`, `internal/api/calendars_test.go`, `docs/api.md` (scopes table, a "Calendars" section)

**Interfaces:**
- Consumes: Task 3's `calendarByName`, `calendarToProto`.
- Produces the semantics later tasks rely on: in one transaction, delete the calendar's holidays with `from ≤ date ≤ to`, insert the given ones, set `holidays_through` and `updated_at`. Validation, all `invalid_argument` naming the offending field or date:
  - `from`, `to`, `holidays_through` and every holiday date must parse, and `from ≤ to`;
  - `to − from` is at most 3660 days;
  - every holiday's date is within `[from, to]`;
  - no duplicate dates;
  - at most 400 holidays;
  - names are 1–100 characters with no control characters.

- [ ] **Step 1: Write the failing tests**:
  - `TestSetHolidays`: set 2026 (`2026-01-01`..`2026-12-31`, two holidays, through `2026-12-31`) → Get returns both, sorted. Set 2027 (one holiday) → Get with `year: 2026` returns the two 2026 ones, with `year: 2027` the one. Set 2026 again with the same input → identical result (idempotent).
  - `TestSetHolidaysReplacesRange`: set 2026 with `2026-05-01`; set again with only `2026-06-01` → May is gone, June is there.
  - `TestSetHolidaysInvalid` (table): date outside the range; `from > to`; duplicate date; `"2026-13-01"`; name `""`; name with `"\n"`; 401 holidays; a range of 3661 days. Each → `CodeInvalidArgument`, and the calendar is unchanged.
  - `TestSetHolidaysOnWeekend`: `2026-02-07` (a Saturday) is accepted and returned.
- [ ] **Step 2: Run** `go test ./internal/api/ -run SetHolidays`. Expected: FAIL.
- [ ] **Step 3: Implement** with `pgx.BeginFunc` as in `CreateWebhook`. Validate everything before the transaction opens.
- [ ] **Step 4: Run** `go test ./internal/api/...`. Expected: PASS.
- [ ] **Step 5: Document**: add `CalendarService` to the scopes table in `docs/api.md`, plus a "Calendars" section covering names, weekend days, `SetHolidays` replacing a range, `holidays_through`, and a note that schedules use calendars from PR 2.
- [ ] **Step 6: Commit** `feat(api): set a calendar's holidays for a date range`

### Task 5: `ajs calendar` CLI

**Files:**
- Create: `internal/cli/calendar.go`, `internal/cli/calendar_test.go`, `internal/cli/holidays.go` (file parsing), `internal/cli/holidays_test.go`, golden files `internal/cli/testdata/golden/calendar_show.txt`, `calendar_show.json`, `calendar_list.txt`
- Modify: `internal/cli/cli.go` (usage text, `"calendar"` in `commands`), `internal/cli/common.go` (`clients.calendars`), `internal/cli/golden_test.go`, `docs/cli.md`

**Interfaces:**
- Consumes: the `CalendarService` client.
- Produces commands. Every one takes `--api` and `--json`, like the others.
  - `ajs calendar create NAME [--weekend sat,sun]`
  - `ajs calendar list`
  - `ajs calendar show NAME [--year YYYY]`
  - `ajs calendar set-weekend NAME --weekend fri,sat`
  - `ajs calendar holidays set NAME --file PATH (--year YYYY | --from DATE --to DATE) [--through DATE]`. `--year` means Jan 1..Dec 31. `--through` defaults to `--to`.
  - `ajs calendar delete NAME`
- Produces `func parseHolidays(name string, data []byte) ([]*ajsv1.Holiday, error)`. A `.json` extension means a JSON array of `{"date","name"}`. Otherwise it's CSV `date,name`: optional header row `date,name`, UTF-8 BOM stripped, CRLF accepted, blank lines skipped, names may be quoted and contain commas. Errors say `line N: ...`.
- `show` text output: name, weekend days, "holidays entered through 2026-12-31" (or "holidays not entered yet"), then one `DATE  Weekday  NAME` line per holiday.

- [ ] **Step 1: Write the failing tests**:
  - `TestParseHolidays` (table): plain CSV; with header; BOM + CRLF; blank lines and trailing newline; quoted name `"Synthetic Day, observed"`; JSON form; `line 3: invalid date "2026-02-30"`; `line 2: expected 2 fields`.
  - `TestCalendarCommands` against `newTestAPI`: create → list shows `br` → `holidays set br --file <tmp csv> --year 2026` → `show br --year 2026` prints both holidays and `holidays entered through 2026-12-31` → delete → `show` exits 1 with `not_found`.
  - `TestCalendarUsage` (table): `holidays set` without `--file`, with both `--year` and `--from`, or `--weekend xyz` → exit 2.
  - Golden: add `calendar_show.txt`, `calendar_show.json` and `calendar_list.txt` from fixed synthetic data to `TestGoldenOutput`. Run once with `-update` and review the files by eye.
- [ ] **Step 2: Run** `go test ./internal/cli/ -run 'Calendar|Holidays|Golden'`. Expected: FAIL.
- [ ] **Step 3: Implement** with `encoding/csv` (`FieldsPerRecord = 2`, `TrimLeadingSpace`).
- [ ] **Step 4: Run** `go test ./internal/cli/...`. Expected: PASS.
- [ ] **Step 5: Document** the commands in `docs/cli.md`, including a sample CSV with synthetic names.
- [ ] **Step 6: Commit** `feat(cli): ajs calendar commands`

### Task 6: Calendars in the UI

**Files:**
- Create: `ui/src/pages/CalendarsPage.tsx`, `ui/src/pages/CalendarPage.tsx`, `ui/src/civilDate.ts`, `ui/src/CalendarsPage.test.tsx`
- Modify: `ui/src/api.ts` (`calendars: createClient(CalendarService, transport)`), `ui/src/App.tsx` (routes `/calendars`, `/calendars/:name`; a nav link), `ui/src/test/backend.tsx` (fake `listCalendars`, `getCalendar` and a `calendar()` fixture)

**Interfaces:**
- Consumes: `CalendarService` from `ui/src/gen/ajs/v1/calendar_pb`.
- Produces `civilDate.ts`:
  - `formatCivilDate(s: string): string`, e.g. `"Fri, Dec 25, 2026"`. It builds the date with `Date.UTC` and formats with `timeZone: "UTC"`.
  - `daysUntil(s: string, today: Date): number`
- Pages:
  - The list shows name, weekend days and "holidays through".
  - The detail page shows holidays grouped by year with a year picker, defaulting to the current year.
  - When `holidaysThrough` is empty, or less than 60 days after today, the detail page shows a warning: "Holidays are entered only through {date}. Runs after that ignore holidays." Read-only: editing is by the CLI or API.

- [ ] **Step 1: Write the failing tests** in `ui/src/CalendarsPage.test.tsx`:
  - The list renders `br` with "Sat, Sun".
  - The detail renders "Fri, Dec 25, 2026" for `2026-12-25`. Run the test with `process.env.TZ = "America/Sao_Paulo"`, or assert on `formatCivilDate` under a mocked offset, so the Dec 24 bug would fail it.
  - A warning appears when `holidaysThrough` is 30 days away, and not when it's 90 days away. Inject today, don't use the real clock.
  - An unknown calendar shows the not-found message used elsewhere.
- [ ] **Step 2: Run** `make test-ui`. Expected: FAIL.
- [ ] **Step 3: Implement** the pages, reusing `Loading`, `ErrorBox` and `useQuery` like `JobsPage`.
- [ ] **Step 4: Run** `make test-ui && make lint-ui`. Expected: PASS.
- [ ] **Step 5: Commit** `feat(ui): calendars pages`

### Task 7: Whole-PR check

- [ ] **Step 1: Run** `make check-generated check-generated-ui && make lint && make test`. Expected: all pass.
- [ ] **Step 2: Run** `git log --oneline main..` and check there's one commit per task, with messages in the house format.
