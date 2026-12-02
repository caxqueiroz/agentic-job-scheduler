# Business calendars, event waits, late runs and Slack alerts: design

Status: reviewed, pending approval. Date: 2026-11-25.

## Intent

A team runs three business jobs (entity resolution, the catalogue refresh
and the client reports) on the scheduler, and today's
schedules (one cron expression and a time zone, `internal/schedules/temporal.go`)
cannot express them:

1. **Daily catalogue refresh**, on business days only. It must wait for
   **entity resolution**, which sometimes runs longer than it should. When it
   does, someone must notice; the run is not stopped.
2. **Monthly client recommendation reports** on the **first business day of
   the month**, and only **after month-end close**, which happens in another
   (finance) system. A late or missing close must be visible, never a report
   built on unfinished numbers.

Business days are weekdays minus holidays of one country. The team keeps the
holiday list itself. Alerts go to Prometheus and to Slack.

## Goals

1. **Calendars.** A namespace has named calendars: which weekdays are
   weekends, and a list of holiday dates. Maintained through the API, the
   CLI and shown in the UI.
2. **Business-day schedules.** A job's schedule may name a calendar, and
   then either (a) runs on its cron times that fall on business days, or
   (b) runs on the Nth business day of each month at a time of day.
3. **Wait for an external event.** A task kind that waits until an outside
   system reports an event (e.g. `month_end_close`) through a webhook, with a
   timeout that fails the run with a plain explanation.
4. **Late runs.** A job may say how long a run should take (`late_after`).
   A run past it keeps going but is flagged late in the index, the UI and
   MCP, and counted in a Prometheus metric.
5. **Slack alerts.** A namespace may send alerts (run late, run failed) to a
   Slack incoming webhook. Off unless an admin configures it.

## Non-goals

- Built-in holiday data (countries, markets) or fetching holidays from
  anywhere. The team enters them.
- Combining calendars, half days, business hours.
- Date rules other than the two below, such as "the 15th, or the next
  business day". ("Last business day", `n = -1`, comes free with the Nth
  business day rule.)
- One job waiting on another job. Entity resolution and the catalogue
  refresh are two tasks of one job (`resolve >> refresh`).
- Polling an outside system for an event; email, PagerDuty or other alert
  channels.

## Anti-goals

- A run on a holiday, or no run on a business day, because the holiday list
  silently ran out. Missing future holidays are always visible.
- A report started before its event arrived, or a step that waits forever.
- Anything sent to Slack by default, or a Slack message carrying task
  inputs, outputs, logs, error text or secrets. The Slack URL never appears
  in logs, API responses or the UI.
- Calendar or clock reads inside workflow code (non-determinism).

## Approaches

The open choice was how runs on business-day rules get started.

- **Chosen: we compute the run times; Temporal fires them.** The API turns
  rule + time zone + calendar into exact times over a horizon and writes
  them into the job's Temporal Schedule as calendar entries with one value
  per field. The existing schedule sync (`job_schedules` rows, generations,
  `Syncer`, reconciler) applies them and keeps the horizon extended. Runs are
  real and the next run time can be shown.
- **Rejected: fire daily, check at start.** The workflow would exit "not a
  business day". Leaves a skipped run in the list for every non-business
  day, calendar edits act silently, the UI cannot show the next run.
- **Rejected: our own timer loop.** Duplicates Temporal Schedules and throws
  away the sync and reconcile work.

For Slack the choice was the scheduler posting itself (chosen) versus
Alertmanager doing it from the metric (rejected: generic text, no link to
the run, alert rules to keep in sync with jobs). The metric exists either way.

For the report, the choice was "calendar plus wait for close" (chosen) over
"calendar only" (wrong numbers on a late close) and "webhook only" (a missed
call fails silently).

## Design

### 1. Calendars

Tables (goose migration, sqlc queries, every query scoped by namespace):

- `calendars`: `id`, `namespace_id`, `name` (unique per namespace,
  `^[a-z][a-z0-9-]{0,62}$`), `weekend_days` (set of ISO weekdays, default
  Saturday and Sunday), `holidays_through` (date, see below), timestamps.
- `calendar_holidays`: `calendar_id`, `date`, `name`; primary key
  `(calendar_id, date)`.

**Coverage.** `holidays_through` is the last date the team says the holiday
list is complete for. It is set explicitly (`ajs calendar holidays set
--through 2027-12-31`), not inferred from the last holiday, because a year
may simply have no holidays left. Run times after it are still computed
(weekends only) but are marked `uncovered`; see warnings below.

`CalendarService` (new, `proto/ajs/v1/calendar.proto`):

| Method | Scope | Notes |
|--------|-------|-------|
| `ListCalendars`, `GetCalendar` | read | Get includes holidays (optionally by year) |
| `CreateCalendar`, `UpdateCalendar` | admin | create sets name and weekend days; update changes weekend days only. Names are immutable, because immutable job versions refer to calendars by name |
| `SetHolidays` | admin | replaces the holidays of a date range and sets `holidays_through`; one transaction |
| `DeleteCalendar` | admin | `failed_precondition` while any job's current schedule names it |

CLI: `ajs calendar create|list|show|holidays set|delete`. `holidays set`
reads a file (CSV `date,name` or JSON) so the yearly update is one command.
UI: a Calendars page per namespace (list, holidays by year, coverage date).

A change to weekends or holidays bumps the generation of every
`job_schedules` row that names the calendar, in the same transaction, so the
syncer recomputes their times (the existing "write row, then apply under the
row lock" path).

Pure package `internal/calendar`: `IsBusinessDay(date)`,
`NthBusinessDay(year, month, n)` (n in 1..23 or -1..-23), and
`Times(rule, tz, cal, from, to) []time.Time`. Table-driven tests including
DST changes, holidays on weekends, months where n does not exist (skipped,
and refused at deploy if it can never exist).

### 2. Business-day schedules

`Schedule` in `jobspec.proto` gains:

- `calendar` (string): calendar name. Empty means today's behaviour, and
  everything below is unused.
- `business_day` (message, optional, exclusive with `cron`):
  `n` (int32, as above) and `at` (`HH:MM` in the schedule's time zone).

With a calendar and a `cron`, a run happens at every cron time whose local
date is a business day. With a calendar and `business_day`, at `at` on the
Nth business day of each month.

Python SDK:

```python
@job(schedule=ajs.Schedule("0 5 * * *", timezone="America/Sao_Paulo", calendar="br"))
def catalogue(): ...

@job(schedule=ajs.Schedule.business_day(1, at="10:00",
                                        timezone="America/Sao_Paulo", calendar="br"))
def client_reports(): ...
```

Deploy checks: the calendar exists in the namespace (`invalid_argument`
naming it), `cron` xor `business_day`, `n` and `at` valid. The deploy
response's schedule includes the next run times and any coverage warning.

**Sync.** The encoding depends on the rule, so that the number of entries
stays small however often a cron fires:

- *Cron + calendar:* `spec()` keeps `CronExpressions` and adds
  `ScheduleSpec.Skip` entries: one per weekend weekday (a day-of-week entry)
  and one per holiday date in the horizon (exact year, month, day). Entries
  grow with holidays, not with runs, so sub-daily crons are fine.
- *Business day:* `spec()` emits `ScheduleSpec.Calendars` with one entry per
  run time (exact year, month, day, hour, minute, second 0) in the
  schedule's time zone, about 13 entries for 13 months.

Horizon: 13 months from now. `job_schedules` stores `horizon_until`. The
reconciler, on each pass, bumps the generation of rows whose
`horizon_until` is less than 30 days away, so the window rolls forward
without a deploy. A 13-month horizon means the API can be down for almost a
year before runs are affected. Schedules without a calendar are untouched.
(Call made after review: an earlier draft used one entry per run for both
rules, which breaks for sub-daily crons.)

**Visible.** `GetSchedule` and the UI show the calendar, the rule in words
("1st business day of the month at 10:00, America/Sao_Paulo, calendar br")
and the next 5 run times. Coverage warning, shown by `GetSchedule`, the UI
job page, `ajs` deploy output and MCP's job description: "calendar br has
holidays only through 2026-12-31; runs after that ignore holidays". It
starts 60 days before `holidays_through`, so the yearly update gets done in
time.

### 3. Wait for an external event

New task kind `TASK_KIND_EVENT`, run in the workflow like approvals
(`internal/orchestrator/approval.go` is the model): no activity does the
waiting.

```python
close = ajs.wait_for_event("month_end_close",
                           timeout=timedelta(hours=10),
                           accept_since=timedelta(days=5))
close >> build_reports
```

- `name`: `^[a-z][a-z0-9_]{0,62}$`. `timeout`: required.
  `accept_since`: an event received up to this long before the step started
  also counts (default 0). This covers close finishing before the report run
  starts; last month's event is never in range as long as it is under ~28
  days (deploy refuses more than 20 days).
- Step order, which makes the race between event and wait harmless: (1) an
  activity indexes the wait (`event_waits`: run, task, job, name, since,
  deadline); (2) an activity looks for a matching stored event; (3) if none,
  the workflow waits for the `ajs.event` signal or the timeout timer.
- On an event the step succeeds; its output is the event's JSON body
  (at most 64 KiB, the existing redaction rules apply in the UI and MCP).
- A close that arrives after the timeout does not start anything by
  itself. The failure alert goes to Slack; an operator retries the run from
  the wait step (`RetryRun`), and the stored event matches if it is within
  `accept_since` of the retried step's start. Event-triggered runs are not
  in scope.
- On timeout the run fails with error type `EventNotReceived` and the
  explanation "event month_end_close was not received within 10h (waited
  since <time>)". The failure classifier (`internal/explain`) gets this as
  its own class.

**Delivering an event.** Tables `job_events` (namespace, job, name,
received_at, body) and `event_waits` (above). Two ways in:

- Event webhooks: `WebhookService.CreateEventWebhook(job, event name)` gives
  a path and secret like run webhooks (same hashing, rotation, `401` rules,
  1 MiB body limit). `POST /webhooks/v1/<namespace>/events/<id>` stores the
  event, then signals every run of that job with an open wait for that
  name. Answer: `{"eventId": ..., "deliveredTo": [run ids]}`.
- `RunService.SendEvent(job, name, body)` with scope `run`, and
  `ajs event send` and an MCP tool, so an operator or agent can unblock a run
  when the finance system cannot call.

UI and MCP show a waiting step as "waiting for event month_end_close since
10:00, times out at 20:00", like approval waits.

### 4. Late runs

Job spec gains `late_after` (Duration, optional). Measured from the run's
scheduled time for scheduled runs (Temporal's scheduled time, not the actual
start) and from the start otherwise.

- The `RunJob` workflow starts a timer for the remaining time. When it fires
  and the run is not finished, an activity sets `runs.late_at`, increments
  `ajs_runs_late_total{trigger}` and queues a `run_late` alert. When
  the run finishes, `finished_late_by` is recorded. Replay test required;
  runs of versions without `late_after` must replay unchanged (versioning
  via `workflow.GetVersion`).
- The UI's runs list and run page show "late by 40 min"; `ListRuns` can
  filter on late; MCP run status includes `late` and `late_by`.
- The metric keeps the existing rule (`docs/orchestrator.md#observability`):
  no run, namespace or job label. Prometheus says that runs are late; Slack,
  the UI and MCP say which. (Decided in review.)

### 5. Slack alerts

`NotificationService` (admin): `SetSlackWebhook(url, events, jobs)`,
`GetNotificationSettings` (never returns the URL, only "set" and its host),
`DeleteSlackWebhook`, `SendTestNotification`.

- Events: `run_late`, `run_failed` (any trigger; `EventNotReceived` is a
  failure), `calendar_coverage_ending`. Optional job filter, default all
  jobs of the namespace.
- The URL must be `https://hooks.slack.com/...`. It is stored encrypted
  (AES-256-GCM) with a deployment key `AJS_SECRET_KEY`. Without that key,
  `SetSlackWebhook` answers `failed_precondition` and nothing is ever sent.
- Delivery is an outbox: the orchestrator's index activities and the
  coverage check insert `notifications` rows (unique on run or calendar +
  event, so retries and replays alert once). A sender loop in the API posts
  them with retry and backoff, and gives up after 24 h, marking the row
  failed. Many API replicas claim rows with `FOR UPDATE SKIP LOCKED`.
- Message: job name, run ID, event in words ("late by 40 min", "failed:
  event month_end_close not received", "calendar br holidays end
  2026-12-31") and a link `AJS_UI_URL/runs/<id>`. No inputs, outputs, logs,
  error text or task names chosen by the user beyond the job name.
- Tests post to a local `httptest` server; no test ever reaches Slack.
  Metric `ajs_notifications_total{event, outcome}`.

## Delivery order (stacked PRs, each with tests and docs)

1. Calendars: `internal/calendar`, tables, `CalendarService`, CLI, UI page.
2. Business-day schedules: proto and SDK, deploy checks, sync with computed
   times, horizon rolling in the reconciler, next runs and coverage
   warnings in the API, UI and MCP.
3. Event waits: task kind, SDK, workflow step and replay tests, event
   webhooks, `SendEvent`, CLI and MCP, UI waiting state, explain class.
4. Late runs: `late_after`, workflow timer and replay tests, index, metric,
   UI, MCP.
5. Slack alerts: settings, encryption, outbox and sender, messages.

An example job, `examples/client_reports.py`, with synthetic data, joins the
end-to-end suite in PR 3 (sending the event by webhook), and the catalogue
example in PR 4.

## Left to the builder

- Temporal's limit on schedule spec size: check that 13 months of entries
  fits; shorten the horizon if not.
- Names of tables, fields and RPCs beyond those fixed above.
- The exact file formats `ajs calendar holidays set` accepts, as long as
  CSV `date,name` works.
- UI layout of the Calendars page and the late and waiting badges.
