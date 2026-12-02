# API

The API is a Go service with Connect-RPC services, defined in
`proto/ajs/v1/`. Clients can speak the Connect protocol, gRPC or gRPC-Web, and
use binary or JSON messages. The UI, the CLI, the MCP server and the Python
SDK all use it.

## Authentication and scopes

Every RPC needs a bearer token, except webhook calls, which carry the
webhook's own secret (see [Webhooks](#webhooks)):

```
Authorization: Bearer ajs_...
```

A request without a token, or with an unknown or revoked token, gets
`unauthenticated`. A token that lacks the scope a method needs gets
`permission_denied`. A method missing from the scope table
(`internal/api/scopes.go`) is always denied.

| Scope | Methods |
|-------|---------|
| `read` | `HealthService.Check`, `AuthService.WhoAmI`, `CalendarService.ListCalendars/GetCalendar`, `JobService.ListJobs/GetJob/ListJobVersions/GetJobVersion`, `RunService.ListRuns/GetRun/ListTaskLogs/ExplainFailure/ListJobEvents/ListJobEventWaits`, `InsightsService.*`, `ScheduleService.GetSchedule` |
| `run` | `RunService.StartRun`, `RunService.CancelRun`, `RunService.RetryRun`, `RunService.SendEvent`, `WorkerService.*`, `ScheduleService.PauseSchedule/ResumeSchedule` |
| `approve` | `RunService.Approve`, `RunService.Reject` |
| `admin` | `JobService.DeployJobVersion/DeleteJob`, `CalendarService.CreateCalendar/UpdateCalendar/SetHolidays/DeleteCalendar`, `TokenService.*`, `WebhookService.*` (including the event webhooks and `ListWebhooks`), and every other scope |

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
caller's token, and `token_name`, the token's name. The UI calls it to
sign in and to show the namespace and the token name.

**InsightsService.** The read-side views behind the UI's Home, Jobs and
Schedules pages. Every RPC needs scope `read` and is scoped to the token's
namespace. The aggregate RPCs take an IANA `time_zone`, and their buckets
start at local midnight or hour in that zone.

- `GetSystemHealth` returns the state of each part (`ok`, `degraded`, `down`,
  `unknown` or `off`) with a short detail that never carries a URL or a
  secret: API, Postgres, Temporal, orchestrator, the run reconciler, the
  schedule reconciler, the Slack sender, and the workers. A job counts
  against worker health only when it has a pending or running run, or a
  scheduled run due within 1 hour; the API caches Temporal's answer about
  pollers for 30 seconds. With Temporal down the call still answers, with
  the Temporal, orchestrator and workers parts `unknown` or `down`.
- `ListJobSummaries` returns one row per job: latest version, schedule,
  next run, the most recent runs and the counts of succeeded, failed and
  cancelled runs over the range. At most 100 recent runs per job
  (`recent_runs`). It filters by name, latest status and whether the job
  has a schedule, and pages with `page_token`.
- `GetRunStats` returns run counts, duration percentiles, tokens and cost per
  bucket (hour, day, week or month) over a range, for one job or the namespace. A
  range is at most 400 days and at most 400 buckets.
- `GetFailureStats` returns where and when failed runs created in a range
  fall, for one job or the namespace: counts by job and day, by hour of the
  week (Monday 0, local hour), by stored failure class, the number still
  without a class (`unclassified`, the classifier has not reached them) and
  the `total`. Only non-zero cells are listed. A range is at most 400 days.
- `GetJobStats` returns, per job with at least one run in the range, run and
  failure counts, duration p50 and p95 of succeeded runs, tokens and cost.
  The previous period's p50 is reported only when both periods have at least
  5 succeeded runs. Jobs are ordered by name.
- `ListSchedules` returns every schedule of the namespace with its run times
  in a window. The window is at most 32 days (768 hours, so a local month
  with a fall-back hour fits) and each schedule gets at most 200 times; when
  there are more, `truncated` is set and `run_dates` lists each local date
  with a run, so a dense schedule such as `* * * * *` still shows on every
  day.

The job page's tabs use these RPCs (all `read`, all scoped to the namespace):

- `GetTaskGrid` returns the last `runs` runs of a job (default 25, at most
  100; oldest first) as columns and its tasks as rows: the union of every
  version's tasks, the latest version's order first. A cell is empty for a
  task the run's version did not have. Fan-out instances (`task[i]`) roll up
  under their base task: pending or running wins, then failed, then
  cancelled, else succeeded.
- `GetTaskStats` returns, per task, run counts, duration percentiles, tokens
  and cost over a range of at most 400 days. The previous period's p50 is
  reported only when both periods have at least 5 runs of the task.
- `ListJobFailures` lists a job's recent failed runs with a one-line,
  redacted summary (default 5, at most 20). It never calls the language
  model summarizer.

**JobService.** `DeployJobVersion` stores a job spec (JSON, from the Python
SDK) and a code reference (a container image or package version) as a new,
immutable version. The job is created on its first deploy. Concurrent
deploys of one job get distinct, consecutive version numbers. If the spec has
a top-level `inputSchema` (JSON Schema, drafts 2020-12, 2019-09 or 07; the
proto name `input_schema` is also accepted, but not both), it must compile, and it may only use local references (`"#..."`). The API never
fetches a schema from a URL or a file. `ListJobs`, `GetJob`,
`ListJobVersions` and `GetJobVersion` (version 0 means the latest) read jobs
and versions.

`DeleteJob` (scope `admin`) deletes a job. In one transaction it marks the
job deleted, removes its schedule and revokes all its webhooks, the run
webhook and every event webhook; then the job's Temporal Schedule is
deleted. If Temporal is down, the delete still succeeds with
`schedule_sync_pending` and the reconciler removes the schedule later. A
schedule trigger that still fires before then is refused: the run is
recorded `failed` ("the job was deleted") and no task runs. Like any failed
run, it queues a `run_failed` alert when the namespace's notification
settings select one. After a delete:

- `GetJob`, `ListJobVersions`, `GetJobVersion`, `StartRun`, `SendEvent`,
  `ListRuns` with that `job_name`, the schedule calls and the webhook
  calls answer `not_found` (a webhook URL answers 401). `ListJobs`,
  `ListWebhooks` and the Jobs list (`InsightsService.ListJobSummaries`)
  leave the job out.
- Runs already started are not cancelled: they go on to the end. Cancel
  them first with `CancelRun` if they should stop. A run waiting for an
  event can no longer get one, not even from a later job of the same name,
  so its task fails with `EventNotReceived` at the wait's timeout. Every
  run of the job stays readable with `GetRun`, an unfiltered `ListRuns`,
  `ListTaskLogs` and `ExplainFailure`; `RetryRun` of one answers
  `failed_precondition`.
- The name is free. A later deploy of the same name creates a new job with
  a new schedule ID. Its version numbers continue after the deleted job's,
  so a job name and a version number always mean one spec: looking up an
  old run's version by name answers `not_found` rather than another spec.
  The old job's runs stay with the old job.

Nothing is removed from Postgres: versions are immutable and runs keep
their history.

**Tool tasks calling mutual-TLS services.** Client certificates
(`ajs.ClientTLS`, with an optional expected server name) and a fresh
signed caller assertion on every request (`ajs.CallerAssertion`, the
service-auth v1 contract) are set in the job definition and used by the
Python task workers; the API only stores them in the job spec, as names of
files mounted on the workers, never key material. See
[writing-jobs.md](writing-jobs.md) ("Tools behind mutual TLS" and "Signed
caller assertions") and [deploying.md](deploying.md) for `AJS_SECRETS_DIR`.

**RunService.** `StartRun` validates the inputs against the version's
input schema. Errors name the input location and the failed keyword, never
the value. It records the run, then starts the `RunJob` Temporal workflow on
the `ajs-orchestrator` task queue with workflow ID `run-<run id>` (see
[orchestrator.md](orchestrator.md) for what the workflow does).
`ListRuns` filters by job, statuses, triggers, creation time, `late`
(only runs that went past their job's `late_after`), `waiting_for_approval`
(runs with an approval still waiting), `waiting_for_event` (runs waiting
for an event) and `failure_classes` (failed runs whose stored cause is one of
these), newest first. A background classifier in the API stores each failed
run's cause in `run_failure_classes` with the same rules as
`ExplainFailure` (never a language model), one namespace at a time. When
the API starts it works through each namespace's failed runs without a
cause, newest first, a batch per pass; once done it reads only failures
settled since its last pass (less a 10-minute margin), and the next start
picks up any older run still left. A run it cannot explain is stored as
`FAILURE_CLASS_UNSPECIFIED`; a run it could not read for a database error
is tried again on the next pass. Once the backlog is done, a fresh failure
matches the filter within one `AJS_FAILURE_CLASSIFIER_INTERVAL`.
A late run has `Run.late_at`, the time it was due, and `Run.late_by`, how
late it is: until it ends, now minus `late_at`; after, `finished_at` minus
`late_at`.
`GetRun` returns the run with its task attempts, the outputs of each
succeeded attempt, and the inputs each attempt was started with as the
orchestrator recorded them, with secrets redacted the same way as in
`ExplainFailure`. `CancelRun` asks Temporal to cancel the workflow.
`ListTaskLogs` returns the log lines of a run's tasks in (task, fan-out item,
attempt, seq) order, optionally for one task, item or attempt. Each line has
a `task_row_id` that matches the task attempt in `GetRun` (`fetch[2]` for item
2 of a fan-out task).

`SendEvent` (scope `run`; request `{job_name, name, body}`) stores an event
for a job and signals every run of that job that is waiting for an event of
this name. The answer is `{event_id, delivered_to}`, the IDs of the runs
signalled; it is empty when none was waiting, and the event still counts for
waits that start within their `accept_since`. The name matches
`^[a-z][a-z0-9_]{0,62}$`. The body is any JSON value of at most 64 KiB
(larger is `invalid_argument`, `event body is larger than 64 KiB`); unset is
`null`. The body goes through `google.protobuf.Value`: integers above 2^53
lose precision (they become doubles) and object keys are stored sorted, not
in the sender's order. The order is fixed: store the event, list the open waits, signal
them, so a wait that opens in between finds the stored event. A run that
finished between the listing and the signal is left out without an error.
`GetRun` returns the run's `event_waits` (task, event name, status
`waiting`, `received`, `timed_out` or `cancelled`, the window start, the
deadline and, once received, the event's ID and time). Event bodies are
never logged.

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

### Failures

`ExplainFailure` says why a run failed, from the run index:

- the failed task (the one the run error names, else the first required
  task whose last attempt failed) and the `path` of tasks that led to it;
- its error, classified as `TIMEOUT`, `RATE_LIMIT`, `TOOL_ERROR`,
  `MODEL_REFUSAL`, `INVALID_OUTPUT`, `CODE_EXCEPTION` or `CANCELLED`, with
  suggested next steps for that class;
- every attempt, the last 20 log lines of the last attempt, the task's
  inputs and the run's inputs;
- other failed tasks (optional tasks, other fan-out items).

Classification uses the recorded error type: `Timeout`/`ToolTimeout` and run
timeouts are timeouts; `RateLimited` and a `ProviderError` with HTTP 429 are
rate limits; `ToolError`, `InvalidToolArguments` and `UnknownTool` are tool
errors; `ModelRefusal` is a refusal; `InvalidModelOutput`, `InvalidOutput`,
`OutputTooLarge` and `InvalidTaskResult` are invalid output; anything else
with an error (a Python exception, another provider error, an agent
configuration error) is a code exception.

Secrets are redacted everywhere in the answer: values under secret-looking
keys (the UI's rule: `secret`, `token`, `password`, `api_key`,
`authorization`, `credential`, `private_key`, `cookie`, `session`) and token
shapes inside text (`Bearer …`, `ajs_…`, `sk-…`, GitHub, AWS and Slack keys,
JWTs, `key=value` pairs with a secret-looking key). The orchestrator redacts
task inputs before it writes them to the index, so they never reach it.

With `include_llm_summary` and `AJS_EXPLAIN_LLM_SUMMARY=true` (off by
default), the API also asks for a language model summary: it starts the
`ajs.SummarizeFailure` workflow, which runs the Python explainer
(`python -m ajs.explainer`, task queue `ajs-explain`) with the deployment's
AJS-07 provider (`AJS_LLM_PROVIDER`, `stub` by default). Only the redacted
explanation is sent, without inputs. Summaries are cached per explanation;
`llm_summary_status` is `DISABLED`, `OK` or `UNAVAILABLE` (no answer within
`AJS_EXPLAIN_TIMEOUT`, or a refusal).

`RetryRun` starts a new run of a `failed` or `cancelled` run's job version
with the same inputs; the new run records `retry_of_run_id`. With
`from_task_id`, the retried run's own Temporal state (the
`ajs.reuse_snapshot` query on its `RunJob` workflow, never the index) decides
what is reused: every task that succeeded and is not the given task or after
it keeps its outputs (a fan-out only when every item succeeded, with its
merged outputs as they were); the given task and everything after it run
again. Reused attempts show `reused_from_run_id`. The retry is refused with
`failed_precondition`, and no run is created, when the history is no longer
in Temporal, the run has not settled, its recorded tasks do not match the
spec, an upstream task of the given task did not succeed (retry from that
task instead), or the outputs to reuse exceed 1 MiB; `unavailable` when
Temporal does not answer.

Every run records its trigger: `manual`, `schedule`, `webhook`, `agent` or
`api`. A `StartRun` caller says which of `MANUAL` (the UI and CLI), `AGENT`
(the MCP server) or `API` (the default) it is; `SCHEDULE` and `WEBHOOK` are
refused there, because only the server starts those runs. The trigger a
caller declares is not checked: tokens do not say whether they belong to a
person, a program or an agent.

**CalendarService.** See [Calendars](#calendars).

**ScheduleService.** See [Schedules](#schedules).

**WebhookService** (admin). See [Webhooks](#webhooks).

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

## Calendars

A business calendar says which days of a namespace are business days: not
a weekend day and not a holiday. Teams enter their own holidays; nothing is
built in or fetched. A schedule can name a calendar to run on business days
only (see [Schedules](#schedules)).

- Names are 1-63 lower-case letters, digits or `-`, starting with a letter,
  unique in the namespace, and never change. Another namespace's calendar
  answers `not_found`.
- Weekend days are ISO weekdays (`WEEKDAY_MONDAY` ... `WEEKDAY_SUNDAY`);
  `CreateCalendar` without any means Saturday and Sunday. At least one day
  of the week must stay a business day. `UpdateCalendar` changes only the
  weekend days.
- Dates are civil dates, `YYYY-MM-DD`, with no time zone.
- `SetHolidays` replaces the holidays between `from` and `to` (inclusive,
  at most 3660 days apart) with the ones given (at most 400, each inside the
  range, names of 1-100 characters without control characters) and sets
  `holidays_through`, in one transaction. Holidays outside the range are
  kept, so the yearly update is one call per year and can be repeated.
- `holidays_through` is the last date the team says the list is complete
  for. It is set explicitly, never guessed from the last holiday, since a
  year may have no holidays left. Empty means no holidays were entered.
- `GetCalendar` returns the holidays, all of them or (`year`) one year's.
  `ListCalendars` pages by name and leaves the holidays out.

## Notifications

**NotificationService** (admin) manages a namespace's Slack alerts: `run_late`,
`run_failed` (any trigger; a run waiting for an event that never came is a
failure, a cancelled run is not) and `calendar_coverage_ending`.

- `SetSlackWebhook` takes `url`, `events` (empty: all three) and `jobs`
  (empty: every job; the filter applies to run alerts only; an unknown job
  is `invalid_argument`), replacing earlier settings. The URL must be
  `https://hooks.slack.com/services/...` (no port, no userinfo), else
  `invalid_argument`. It is stored encrypted; `GetNotificationSettings`
  returns only `slack_set`, `slack_host`, `events`, `jobs` and
  `updated_at`, and the URL never appears in a response, log or error.
- `DeleteSlackWebhook` removes the settings and drops alerts not yet sent;
  with nothing set it answers `not_found`.
- `SendTestNotification` posts a test alert now and returns `slack_status`.
  With no webhook it is `failed_precondition` ("no Slack webhook is set");
  when Slack refuses it is `unavailable` ("slack answered HTTP 404").
- Without `AJS_SECRET_KEY` on the API, set and test answer
  `failed_precondition`.

Alerts are queued once per event (retries and replays do not repeat them)
and sent by the API with retries for 24 hours.

## Schedules

A job spec may have a `schedule`: a five-field cron expression, an IANA time
zone (default `UTC`) and an overlap policy. Deploying a version with a
schedule creates or updates the job's Temporal Schedule
(`ajs-<namespace id>-<job id>`), which then starts the version just deployed.
Deploying a version without a schedule removes it, and so does
`JobService.DeleteJob`. The deploy response includes the schedule.

- Overlap policies say what happens when a run is due while an earlier
  scheduled run is still running: `skip` it (the default), start it when the
  running one ends (`buffer_one`, at most one waiting), or start it at once
  (`allow_all`).
- Scheduled runs start with empty inputs, so deploying a scheduled job whose
  input schema rejects `{}` fails with `invalid_argument`, as do an invalid
  cron expression, time zone or overlap policy.
- `PauseSchedule` (with an optional note) and `ResumeSchedule` need scope
  `run`. A paused schedule stays paused across deploys until it is resumed.
- **Deploy paused.** `DeployJobVersion` with `pause_schedule` (and an
  optional `pause_note`, at most 1000 bytes) leaves the schedule paused, so
  it never starts a run before someone resumes it. A new schedule is created
  paused: the first state Temporal gets is paused. A schedule that already
  exists is paused before its new cron goes in. Without `pause_schedule` a
  deploy keeps the pause state; `pause_note` without it is
  `invalid_argument`. A version without a schedule ignores the flag.
- A scheduled run is recorded by its own workflow when it starts, already
  `running`, with trigger `schedule` and the workflow ID Temporal gave it
  (`<schedule id>-<time>`). The API's reconciler never starts it.

### Business days

A schedule can name a `calendar` of the namespace. With a `cron`, the job
runs at every cron time whose local date (in the schedule's time zone) is a
business day. With `businessDay` instead of `cron`, it runs on the Nth
business day of each month at a time of day; `n` is 1..23, or -1..-23 from
the end of the month, and a month without that many business days is
skipped:

```json
{"cron": "0 5 * * *", "timezone": "America/Sao_Paulo", "calendar": "br"}
{"timezone": "America/Sao_Paulo", "calendar": "br", "businessDay": {"n": 1, "at": "10:00"}}
```

- Deploying fails with `invalid_argument` when the calendar doesn't exist
  in the namespace, when `cron` and `businessDay` are both set, when
  `businessDay` has no calendar, or when the calendar's weekend days leave
  no month with that many business days.
- The API computes the run times 13 months ahead and writes them into the
  Temporal Schedule: skipped weekend days and holidays for a cron, one
  entry per run for a business day. Changing the calendar's weekend days or
  holidays re-applies every schedule that names it, and the reconciler
  re-applies a schedule 30 days before its 13 months run out.
- `GetSchedule` (and the deploy response) show the `calendar`,
  `businessDay`, the rule in words (`description`, e.g. "1st business day of
  the month at 10:00 (America/Sao_Paulo, calendar br)") and the next 20 run
  times (`next_run_times`). The API computes them from the schedule and its
  calendar, so they are there when Temporal is down and they skip holidays
  the same way the Temporal Schedule does.
- After the calendar's `holidays_through`, runs skip weekend days only.
  From 60 days before, the schedule carries a `coverage_warning`: "calendar
  br has holidays only through 2026-12-31; runs after that ignore holidays".
- `CalendarService.DeleteCalendar` fails with `failed_precondition` while a
  job's current schedule names the calendar, naming the jobs.

How changes reach Temporal: deploys, pauses and resumes only change the
job's row in `job_schedules` and bump its generation. The API then applies the
row to Temporal while holding the row's lock and marks that generation
synced. Syncs of one job never overlap, even across API replicas, and a
write waits for a sync in progress, so the newest row is always the last state
written to Temporal. Temporal calls in a sync time out after 10 seconds, so a
deploy or pause may wait that long while Temporal is slow. If Temporal is
down, the deploy or pause still succeeds and the schedule shows
`sync_pending`; the reconciler (`AJS_RECONCILE_INTERVAL`) applies it later.
For an hour after a delete, the reconciler also checks that Temporal has no
schedule for the job, in case a create whose outcome was unknown landed late.
Each pass handles up to 100 schedules per namespace; unsynced schedules that
keep failing and tombstones checked most recently go last, so every one gets
its turn.

## Job events and waits

`RunService.ListJobEvents` (scope `read`) lists the events a job received,
newest first, optionally only those of one event `name`. Page size is 50 by
default and at most 200; page with `page_token`. Event bodies pass through
the same redaction as task inputs before they leave the server, so a
secret-looking field comes back masked. `RunService.ListJobEventWaits`
(scope `read`) lists the event waits of a job's runs, newest started first;
`open_only` keeps only waits still waiting on runs that are not finished.
Page size is 50 by default and at most 200.

`WebhookService.ListWebhooks` (scope `admin`, request `{job_name}`) lists a
job's active webhooks: the run webhook first, then the event webhooks by
event name. With an empty `job_name` it lists the active webhooks of every job
in the namespace, ordered by job name, then the run webhook first, then the
event webhooks by event name; each carries its `job_name`. It returns paths
only and never a secret. The UI calls it for admin tokens only: a job's
Events tab lists that job's webhooks, and Admin > Webhooks lists every job's.

## Webhooks

`WebhookService.CreateWebhook` gives a job a webhook URL path and a secret.
The secret is shown once and only its SHA-256 is stored. Creating a webhook
again rotates it: the old one stops working. `GetWebhook` shows it (never the
secret), `DeleteWebhook` revokes it.

A sender starts a run by posting a JSON object to the path with the secret
in a header:

```bash
curl -X POST "$AJS_API/webhooks/v1/team-a/<webhook id>" \
  -H "Content-Type: application/json" \
  -H "Ajs-Webhook-Secret: ajsw_..." \
  -d '{"topic": "weather"}'
# {"runId": "..."}
```

- The body becomes the run's inputs and is validated against the input
  schema of the job's latest version (`400 invalid_argument`, naming the
  failed location and keyword). Bodies are at most 1 MiB. The content type
  must be `application/json`.
- The namespace name and webhook ID in the path are looked up together, so
  a webhook is never found under another namespace. An unknown namespace or
  webhook, a revoked webhook and a missing or wrong secret all get the same
  `401 unauthenticated` answer, before the body is read.
- The path is an alias of the Connect RPC `WebhookIngestService.Deliver`,
  which can also be called directly with the namespace and webhook ID in the
  `Ajs-Webhook-Namespace` and `Ajs-Webhook-Id` headers. On the alias, the
  path always wins over those headers. Errors are Connect JSON errors.
- Runs started this way record trigger `webhook`. Neither the body nor the
  secret is logged.

### Event webhooks

`WebhookService.CreateEventWebhook`, `GetEventWebhook` and
`DeleteEventWebhook` (admin; request `{job_name, event_name}`) manage a
webhook per job and event name. Secrets, hashing and rotation work as for run
webhooks; rotating one event's webhook leaves the job's run webhook and the
other events' webhooks alone. An event webhook posts to
`/webhooks/v1/<namespace>/events/<webhook id>`:

```bash
curl -X POST "$AJS_API/webhooks/v1/team-a/events/<webhook id>" \
  -H "Content-Type: application/json" \
  -H "Ajs-Webhook-Secret: ajsw_..." \
  -d '{"period": "2026-11"}'
# {"eventId": "...", "deliveredTo": ["<run id>"]}
```

- The body is the event's body: any JSON value of at most 64 KiB (larger is
  `400 invalid_argument`, `event body is larger than 64 KiB`). An empty body
  is `null`. The request limit stays 1 MiB.
- The event is stored with source `webhook` and signals the runs waiting for
  that event name; `deliveredTo` lists the runs signalled.
- A run webhook's ID is refused on the events path and an event webhook's ID
  on the run path, with the same `401` answer as a wrong secret.
- Managing them (admin), with `curl`; there is no CLI command:

  ```bash
  curl -X POST "$AJS_API/ajs.v1.WebhookService/CreateEventWebhook" \
    -H "Authorization: Bearer $AJS_TOKEN" -H "Content-Type: application/json" \
    -d '{"jobName": "client_reports", "eventName": "month_end_close"}'
  # {"webhook": {"id": "...", "path": "/webhooks/v1/team-a/events/<id>", ...}, "secret": "ajsw_..."}
  ```

  Creating again for the same job and event name rotates the secret.
- The alias of the Connect RPC `WebhookIngestService.DeliverEvent`. Event
  bodies are never logged.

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
| `AJS_FAILURE_CLASSIFIER_INTERVAL` | `30s` | How often failed runs get their cause stored for the Insights page and the `failure_classes` filter |
| `AJS_TASK_QUEUE_OVERRIDE` | unset | Task queue `GetTaskQueue` returns for every job (local development only; must match the orchestrator's) |
| `AJS_SECRET_KEY` | unset | Base64 of 32 bytes (`openssl rand -base64 32`) that seals Slack webhook URLs. Unset: Slack alerts are off |
| `AJS_UI_URL` | unset | UI base URL for the run link in alerts |
| `AJS_SLACK_URL_OVERRIDE` | unset | Post alerts here instead of to Slack (local stacks only) |
| `AJS_EXPLAIN_LLM_SUMMARY` | `false` | `true` lets `ExplainFailure` ask the explainer for a language model summary |
| `AJS_EXPLAIN_TASK_QUEUE` | `ajs-explain` | The explainer's task queue |
| `AJS_EXPLAIN_TIMEOUT` | `30s` | How long `ExplainFailure` waits for a summary |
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
  `ajs_run_reconcile_actions_total`, `ajs_notifications_total` and Go runtime
  metrics. `ajs_notifications_total{event, outcome}` counts Slack alerts:
  `event` is `run_late`, `run_failed`, `calendar_coverage_ending` or `test`
  (from `SendTestNotification`); `outcome` is `sent`, `retry`, `failed` or
  `dropped`. It has no namespace, job or run label.

## Tests

Database tests start `postgres:17-alpine` in Docker on a Docker-picked port
(`internal/testdb`). They skip when Docker is not available, unless
`AJS_REQUIRE_DOCKER=1`, which CI sets. `AJS_TEST_DATABASE_URL` points them at
an existing server instead.

Schedule tests in `internal/schedules` and `internal/api` also use a Temporal
dev server (`internal/testtemporal`, the same pinned CLI as the orchestrator
tests, with the same `AJS_TEMPORAL`, `AJS_REQUIRE_TEMPORAL` and
`AJS_TEMPORAL_CLI` settings).
