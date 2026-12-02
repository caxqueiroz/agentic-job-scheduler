# Slack Alerts Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A namespace admin can point alerts (run late, run failed, calendar coverage ending) at a Slack incoming webhook; nothing is sent unless they do.

**Architecture:** The admin stores the webhook URL through a new `NotificationService`. The URL is sealed with AES-256-GCM under the deployment key `AJS_SECRET_KEY`. Every statement that can make a run late or failed (`OrchestratorMarkRunLate`, `OrchestratorFinishRun`, `FinishScheduledRun`, `MarkRunStartFailed`) gains a data-modifying CTE that inserts an outbox row into `notifications` in the same statement, only when the namespace has settings that select the event and job. A sender loop in the API claims due rows per namespace (`FOR UPDATE SKIP LOCKED` plus a lease), builds the message from the database at send time, posts it, and retries with backoff for up to 24 h. The same loop runs an hourly coverage pass that enqueues `calendar_coverage_ending`. Workflow code does not change. Not in this PR (the spec does not ask for them): a UI page and MCP tools for the settings; admins use the CLI or the API.

**Tech Stack:** Go, Connect-RPC (buf, local plugins), Postgres (sqlc, goose), `crypto/aes` + `crypto/cipher`, OTel metrics, `net/http/httptest`, compose e2e (Python).

**Spec:** `docs/superpowers/specs/2026-11-25-business-calendars-design.md` §5 "Slack alerts" (and Goals 5, Anti-goals).

**Branch:** `feat/slack-alerts`, from `feat/business-calendars` (PR #29).

## Global Constraints

- Events, exactly: `run_late`, `run_failed` (any trigger; `EventNotReceived` is a failure; `cancelled` is not), `calendar_coverage_ending`. Empty event list on set means all three.
- Optional job filter (job names); empty means all jobs of the namespace. The filter applies to run events only.
- URL must be `https://hooks.slack.com/...`: scheme `https`, host exactly `hooks.slack.com`, no port, no userinfo, path starting `/services/`. Anything else is `invalid_argument`.
- Stored encrypted with AES-256-GCM under `AJS_SECRET_KEY` (base64 of exactly 32 bytes). Without the key, `SetSlackWebhook` and `SendTestNotification` answer `failed_precondition` and the sender loop never starts.
- The URL never appears in logs, API responses, the CLI, error messages or metrics. `GetNotificationSettings` returns only "set" and the host.
- Outbox rows are unique on `(namespace_id, dedupe_key)`; retries and replays alert once.
- Sender: retry with backoff, give up 24 h after the row was created (status `failed`). Many API replicas claim rows with `FOR UPDATE SKIP LOCKED`.
- Message: job name, run ID, the event in words, link `AJS_UI_URL/runs/<id>` (omitted when `AJS_UI_URL` is unset). Never inputs, outputs, logs, error text, or task names.
- Metric `ajs_notifications_total{event, outcome}` (OTel name `ajs_notifications`), no namespace/job/run labels.
- Tests post to a local `httptest` server; no test ever reaches Slack. Synthetic data only (`https://hooks.slack.com/services/T0000/B0000/XXXXXXXX`-style URLs).
- Every query on job or run data is scoped by namespace. Never edit generated code. Commit or push only when the plan's commit steps say so (the user approved the plan's commits).
- All NotificationService procedures require scope `admin`.

## Review Focus

1. Settings deleted, or the URL replaced, while rows are pending: a deleted setting drops the row (`dropped`, never sent); a replaced URL is used for every later send (the URL is opened at send time, never copied into the row). Test in Task 5.
2. Two API replicas running the sender at once: each row is posted exactly once. Test in Task 5 (two senders on one database, one fake Slack, count posts).
3. Slack down, rate-limited or the hook revoked: 429 and 5xx retry with backoff until 24 h; 400/403/404/410 fail at once; a transport error retries. Test in Task 5.
4. The orchestrator activity retried after its statement committed, and replays: one row, and the late flag and its row commit together. Test in Task 4.
5. A failing run whose error text holds a secret-looking value, and a job name with `<`, `>` or `&`: the message has neither the error text nor raw markup. Test in Task 2 (text) and Task 5 (end to end through the database).

---

### Task 1: Secret box and API configuration

**Files:**
- Create: `internal/secretbox/secretbox.go`, `internal/secretbox/secretbox_test.go`
- Modify: `internal/api/setup.go` (Config, ConfigFromEnv), its config test

**Interfaces:**
- Produces: `secretbox.ParseKey(s string) (*Box, error)` (base64 std or raw-std, exactly 32 bytes decoded; error text never echoes the value); `(*Box).Seal(plaintext, aad []byte) []byte` (output is 12-byte random nonce followed by GCM ciphertext); `(*Box).Open(sealed, aad []byte) ([]byte, error)`.
- Produces: `api.Config` fields `SecretKey *secretbox.Box` (`AJS_SECRET_KEY`, nil when unset), `UIURL string` (`AJS_UI_URL`, trailing `/` trimmed, must parse as absolute http(s) URL), `SlackURLOverride string` (`AJS_SLACK_URL_OVERRIDE`, local stacks only: the sender posts to this base with the stored URL's path).

- [ ] **Step 1: Write failing tests** `TestSealOpenRoundTrip`, `TestOpenWrongAADFails`, `TestOpenTamperedFails`, `TestSealUsesFreshNonce` (two seals of the same plaintext differ), `TestParseKeyRejects` (table: empty, not base64, 16 bytes, 33 bytes; assert the error string does not contain the input), and in the API config test: `AJS_SECRET_KEY` unset gives nil box; a bad key fails `ConfigFromEnv` with `invalid AJS_SECRET_KEY`; `AJS_UI_URL=ftp://x` fails; `AJS_UI_URL=https://ajs.example.test/` becomes `https://ajs.example.test`.
- [ ] **Step 2:** `go test ./internal/secretbox/ ./internal/api/ -run 'Seal|Open|ParseKey|Config'` → FAIL (undefined).
- [ ] **Step 3:** Implement with `aes.NewCipher` + `cipher.NewGCM`, nonce from `crypto/rand`.
- [ ] **Step 4:** Same command → PASS.
- [ ] **Step 5: Commit** `feat(secretbox): aes-256-gcm sealing and the api's secret key config`

### Task 2: Slack messages and posting (`internal/notify`)

**Files:**
- Create: `internal/notify/slack.go`, `internal/notify/message.go`, tests beside them

**Interfaces:**
- Produces: `notify.Event` string constants `EventRunLate = "run_late"`, `EventRunFailed = "run_failed"`, `EventCoverageEnding = "calendar_coverage_ending"`, `notify.AllEvents []Event`, `notify.ParseEvent(string) (Event, error)`.
- Produces: `notify.CheckSlackURL(raw string) (host string, err error)` per Global Constraints; the error never contains the URL (say `slack webhook URL must be https://hooks.slack.com/services/...`).
- Produces: `notify.RunMessage{Event Event; Job string; RunID string; DueAt, FinishedAt *time.Time; LateAt *time.Time; WaitedEvent string; Now time.Time}` and `func (m RunMessage) Text(uiURL string) string`; `notify.CalendarMessage{Calendar string; HolidaysThrough *calendar.Date}.Text() string`; `notify.TestMessage(namespace string) string`.
- Produces: `notify.Slack{Client *http.Client; Override string}` and `func (s Slack) Post(ctx context.Context, webhookURL, text string) (status int, err error)`; JSON body `{"text": ...}`, 10 s timeout from the client; `err` describes the failure without the URL (wrap `*url.Error` as its `.Err` only). With `Override` set, scheme and host come from the override, path from the webhook URL.
- Produces: `notify.Permanent(status int) bool` → true for 400, 403, 404, 410.

Exact texts (job name and calendar name escaped: `&`→`&amp;`, `<`→`&lt;`, `>`→`&gt;`; `<link|Open run>` appended after a space when `uiURL != ""`, link `uiURL + "/runs/" + RunID`):
- run_late, still running: `Run late: <job> is still running past its due time <DueAt UTC "2006-01-02 15:04"> UTC (late by <runs.LateBy(Now-LateAt)>). Run <id>.`
- run_late, finished by send time: `Run late: <job> finished late by <runs.LateBy(FinishedAt-LateAt)>. Run <id>.`
- run_failed: `Run failed: <job> failed. Run <id>.`; with `WaitedEvent != ""`: `Run failed: <job> failed: event <name> not received. Run <id>.`
- calendar: `Calendar <name>: holidays end <YYYY-MM-DD>; runs after that ignore holidays.`; with no holidays: `Calendar <name> has no holidays entered; runs ignore holidays.` (no link).
- test: `Test alert from ajs: Slack alerts for namespace <ns> are set up.`

- [ ] **Step 1: Write failing tests:** a table test `TestRunMessageText` covering every form above with fixed times (`DueAt` 2026-11-30 07:00 UTC, `LateAt` = DueAt, `Now` = +40 min → `late by 40 min`), with and without `uiURL`; `TestMessageEscapesNames` (job `a<b>&c` → `a&lt;b&gt;&amp;c`); `TestCheckSlackURL` table (accepts `https://hooks.slack.com/services/T0000/B0000/XXXX`; rejects `http://hooks.slack.com/services/x`, `https://hooks.slack.com.evil.test/services/x`, `https://user@hooks.slack.com/services/x`, `https://hooks.slack.com:8443/services/x`, `https://hooks.slack.com/other`, `not a url`; no error string contains `T0000`); `TestPostSendsTextToOverride` (httptest server, `Override` = server URL, asserts path `/services/T0000/B0000/XXXX`, content type JSON, body text); `TestPostErrorOmitsURL` (closed server; `err.Error()` lacks `XXXX`); `TestPermanent`.
- [ ] **Step 2:** `go test ./internal/notify/` → FAIL.
- [ ] **Step 3:** Implement. `RunMessage` has no field for error text, by design.
- [ ] **Step 4:** `go test ./internal/notify/` → PASS.
- [ ] **Step 5: Commit** `feat(notify): slack message text, url check and poster`

### Task 3: Schema and NotificationService

**Files:**
- Create: `sql/migrations/00090_notifications.sql`, `sql/queries/notifications.sql`, `proto/ajs/v1/notification.proto`, `internal/api/notifications.go`, `internal/api/notifications_test.go`
- Modify: `internal/api/api.go` (register handler; `Deps` gains `SecretKey *secretbox.Box`, `UIURL string`, `Slack notify.Slack`), `internal/api/scopes.go`, `internal/api/setup.go` (pass config), `internal/migrate/migrate_test.go` (range 90–99); regenerate (`make generate`, then `make check-generated`)

**Interfaces:**
- Schema:
  - `notification_settings`: `namespace_id uuid PRIMARY KEY REFERENCES namespaces ON DELETE CASCADE`, `slack_url_sealed bytea NOT NULL`, `slack_host text NOT NULL`, `events text[] NOT NULL`, `jobs text[] NOT NULL DEFAULT '{}'`, `updated_at timestamptz NOT NULL DEFAULT now()`.
  - `notifications`: `id uuid PK DEFAULT gen_random_uuid()`, `namespace_id uuid NOT NULL`, `event text NOT NULL CHECK (event IN ('run_late','run_failed','calendar_coverage_ending'))`, `dedupe_key text NOT NULL`, `run_id uuid` (FK `(namespace_id, run_id)` → runs ON DELETE CASCADE), `calendar_id uuid` (FK `(namespace_id, calendar_id)` → calendars ON DELETE CASCADE), `status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','sent','failed','dropped'))`, `attempts int NOT NULL DEFAULT 0`, `next_attempt_at timestamptz NOT NULL DEFAULT now()`, `created_at timestamptz NOT NULL DEFAULT now()`, `finished_at timestamptz`, `last_status_code int`, `UNIQUE (namespace_id, dedupe_key)`, `CHECK ((run_id IS NULL) <> (calendar_id IS NULL))`; index `notifications_due_idx (namespace_id, next_attempt_at) WHERE status = 'pending'`.
  - Dedupe keys: `run_late:<run_id>`, `run_failed:<run_id>`, `calendar_coverage_ending:<calendar_id>:<holidays_through YYYY-MM-DD or none>` (a new holiday list re-arms the alert).
- Proto `NotificationService`: `SetSlackWebhook(url, repeated events, repeated jobs)` → `NotificationSettings`; `GetNotificationSettings()` → `NotificationSettings{bool slack_set, string slack_host, repeated string events, repeated string jobs, Timestamp updated_at}`; `DeleteSlackWebhook()` → empty (also deletes the namespace's pending rows: status `dropped`); `SendTestNotification()` → `{int32 slack_status}`. All four in `Scopes` as `auth.ScopeAdmin`.
- Queries (sqlc, all namespace-scoped): `UpsertNotificationSettings`, `GetNotificationSettings`, `DeleteNotificationSettings`, `DropPendingNotifications`.

Behaviour: `SetSlackWebhook` with `SecretKey == nil` → `failed_precondition` "alerts need AJS_SECRET_KEY on the API". Bad URL → `invalid_argument` with `CheckSlackURL`'s message. Unknown event → `invalid_argument` naming it. Unknown job name → `invalid_argument` "unknown job <name>". Empty events → all three stored. Seal with AAD = the namespace ID's 16 bytes. `SendTestNotification` without settings → `failed_precondition` "no Slack webhook is set"; Slack non-2xx → `unavailable` "slack answered HTTP <n>"; counts `ajs_notifications_total{event="test", outcome}`.

- [ ] **Step 1: Write failing tests** in `notifications_test.go` (existing API harness, httptest Slack via `Deps.Slack.Override`): `TestSetSlackWebhookNeedsSecretKey`; `TestSetSlackWebhookRejectsBadURL`; `TestSetSlackWebhookStoresSealedURL` (row's `slack_url_sealed` does not contain the URL bytes; `Open` with the namespace AAD gives it back); `TestGetNotificationSettingsHidesURL` (marshal the whole response to JSON; it lacks `/services/`; `slack_host == "hooks.slack.com"`; events default to all three); `TestSetSlackWebhookUnknownJob`; `TestDeleteSlackWebhookDropsPending`; `TestSendTestNotificationPosts` (fake Slack receives the test text); `TestSendTestNotificationSlackRefuses` (fake answers 404 → `unavailable`, message lacks the URL); `TestNotificationServiceNeedsAdmin` (a `run` token gets `permission_denied`); other namespace's settings are invisible.
- [ ] **Step 2:** `go test ./internal/api/ -run Notification|SlackWebhook` → FAIL.
- [ ] **Step 3:** Write the migration (with Down), proto, queries; `make generate`; implement handlers; register; bump the migrate test range to 90–99.
- [ ] **Step 4:** `go test ./internal/api/ ./internal/migrate/` and `make check-generated` → PASS.
- [ ] **Step 5: Commit** `feat(api): notification settings with a sealed slack webhook`

### Task 4: The orchestrator enqueues alerts

**Files:**
- Modify: `sql/queries/runs.sql` (`OrchestratorMarkRunLate`, `OrchestratorFinishRun`, `FinishScheduledRun` (the orchestrator's scheduled run that failed before it was indexed), `MarkRunStartFailed` (the API's reconciler, a start Temporal rejected)), regenerate
- Test: `internal/orchestrator/db_test.go`, `internal/runs` reconciler tests for `MarkRunStartFailed`

**Interfaces:**
- Consumes: tables from Task 3.
- Produces: no Go signature change, checked by the `gen/` diff showing only query text and comments (if sqlc changes a row type's nullability, adjust the callers and say so in the report). Each statement becomes `WITH upd AS (UPDATE runs … RETURNING namespace_id, id, job_id, status, <existing returned columns>), ins AS (INSERT INTO notifications (namespace_id, event, dedupe_key, run_id) SELECT upd.namespace_id, '<event>', '<event>:' || upd.id, upd.id FROM upd JOIN notification_settings s ON s.namespace_id = upd.namespace_id JOIN jobs j ON j.namespace_id = upd.namespace_id AND j.id = upd.job_id WHERE '<event>' = ANY(s.events) AND (cardinality(s.jobs) = 0 OR j.name = ANY(s.jobs)) [AND upd.status = 'failed' for run_failed] ON CONFLICT (namespace_id, dedupe_key) DO NOTHING) SELECT <existing columns> FROM upd`. The returned columns, and so the generated row types, stay as they are.

No workflow code changes, so no new replay history; the existing replay tests must still pass.

- [ ] **Step 1: Write failing tests** in `db_test.go` (real Postgres): `TestMarkRunLateQueuesAlert` (settings with `run_late` → one pending row `run_late:<id>`); `TestFinishRunFailedQueuesAlert`; `TestFinishRunSucceededOrCancelledQueuesNothing`; `TestNoSettingsQueuesNothing`; `TestEventNotSelectedQueuesNothing`; `TestJobFilterSkipsOtherJobs`; `TestRepeatedWriteQueuesOnce` (call `IndexRunLate` and `IndexRunFinished` twice each → one row per event); `TestLateFlagAndAlertCommitTogether` (after `IndexRunLate`, `late_at` set iff the row exists, in the same transaction snapshot); `TestFinishScheduledRunFailedQueuesAlert`; `TestStartFailedQueuesAlert` (in `internal/runs`, through `MarkRunStartFailed`); namespace isolation (settings in namespace B do not queue rows for A's run).
- [ ] **Step 2:** `go test ./internal/orchestrator/ -run 'Queue|QueuesOnce|CommitTogether'` → FAIL.
- [ ] **Step 3:** Change the two queries; `make generate`.
- [ ] **Step 4:** `go test ./internal/orchestrator/` (all, including replay) and `make check-generated` → PASS.
- [ ] **Step 5: Commit** `feat(orchestrator): queue slack alerts with the late and failed index writes`

### Task 5: Sender loop, coverage pass and metric

**Files:**
- Create: `internal/notify/sender.go`, `internal/notify/sender_test.go`, `internal/notify/metrics.go`
- Modify: `sql/queries/notifications.sql` (claim, mark, coverage queries), `internal/api/setup.go` (start the loop when `SecretKey != nil`, wait for it on shutdown), regenerate

**Interfaces:**
- Produces: `notify.NewSender(pool *pgxpool.Pool, box *secretbox.Box, slack Slack, logger *slog.Logger, cfg SenderConfig) *Sender`; `SenderConfig{UIURL string; Interval time.Duration (default 5s); Batch int (default 20); Lease time.Duration (default 2m); GiveUpAfter time.Duration (default 24h); CoverageEvery time.Duration (default 1h); Now func() time.Time}`; `(*Sender).SendOnce(ctx) (sent int, err error)`; `(*Sender).CheckCoverageOnce(ctx) (queued int, err error)`; `(*Sender).Run(ctx)`.
- Queries: `ClaimDueNotifications` (per namespace: `UPDATE notifications SET next_attempt_at = @lease_until, attempts = attempts + 1 WHERE id IN (SELECT id FROM notifications WHERE namespace_id = @namespace_id AND status = 'pending' AND next_attempt_at <= @now ORDER BY next_attempt_at LIMIT @row_limit FOR UPDATE SKIP LOCKED) RETURNING …`), `FinishNotification` (status, finished_at, last_status_code), `RetryNotification` (next_attempt_at, last_status_code), `GetRunAlertFacts` (job name, late_at, finished_at, status, and the event name of a `timed_out` event wait whose task attempt has `error_type = 'EventNotReceived'`, if any), `ListCoverageCalendars` (calendars named by a current `job_schedules` row in a namespace whose settings select `calendar_coverage_ending`), `EnqueueCalendarNotification` (`ON CONFLICT DO NOTHING`), `ListNotificationNamespaces`.

Rules:
- Per claimed row: first, `now - created_at >= GiveUpAfter` → `failed` without posting (a row left pending through a long outage or a missing key is never sent days late). Then load settings; none → `dropped`. `Open` fails → `failed` (log notification id and "cannot open the slack webhook", nothing else). Build the text from `GetRunAlertFacts` or the calendar at send time (`DueAt` = `late_at`). Post.
- 2xx → `sent`. `Permanent(status)` → `failed`. Otherwise (429, 5xx, transport error) → retry at `now + min(30s · 2^(attempts-1), 30m)`, unless `now - created_at >= GiveUpAfter` → `failed`.
- Metric `ajs_notifications_total{event, outcome}`, outcome one of `sent`, `retry`, `failed`, `dropped`.
- Logs carry notification id, namespace id, event, HTTP status; never the URL or message text.
- Coverage pass: for each listed calendar, `schedules.CoverageWarning(name, through, today)` with today in UTC; non-empty → enqueue with the calendar dedupe key.

- [ ] **Step 1: Write failing tests** (real Postgres, httptest Slack via `Slack.Override`, injected `Now`): `TestSenderPostsLateAlert` (text has job name, run ID, `late by`, link); `TestSenderOmitsErrorText` (failed run with `error` = `token=sk-test-0000`, text lacks it; review focus 5); `TestSenderEventNotReceivedText`; `TestSenderDropsWhenSettingsDeleted`; `TestSenderUsesReplacedURL` (set URL A, queue, set URL B, send → fake sees path B); `TestSenderRetriesThenSends` (503 then 200; second `SendOnce` before backoff sends nothing, after it sends); `TestSenderGivesUpAfter24h`; `TestSenderNeverPostsStaleRow` (row created 25 h ago, first claim → `failed`, fake Slack sees nothing); `TestSenderPermanentFailure` (410 → `failed` after one post); `TestTwoSendersPostOnce` (20 rows, two senders' `SendOnce` concurrently, fake counts 20); `TestCoverageQueuesOncePerHolidayList` (twice → one row; extend holidays → still within window → a second row with the new key); `TestCoverageIgnoresUnusedCalendars`; metric counts via the test meter like `internal/orchestrator/metrics_test.go`.
- [ ] **Step 2:** `go test ./internal/notify/` → FAIL.
- [ ] **Step 3:** Implement; wire into `Setup` (loop goroutine like the reconcilers; skip with an info log "slack alerts off: AJS_SECRET_KEY is not set").
- [ ] **Step 4:** `go test ./internal/notify/ ./internal/api/` and `make lint` → PASS.
- [ ] **Step 5: Commit** `feat(notify): outbox sender with retries and the calendar coverage alert`

### Task 6: CLI and docs

**Files:**
- Create: `internal/cli/notifications.go`, `internal/cli/notifications_test.go`, goldens under `internal/cli/testdata/golden/notifications_*`
- Modify: `internal/cli/cli.go` (register `notifications`), `docs/cli.md`, `docs/api.md`, `docs/deploying.md`, `docs/running-locally.md`, `docs/orchestrator.md` (observability: the new metric)

**Interfaces:**
- `ajs notifications show` → `Slack: set (hooks.slack.com)` or `Slack: not set`, then `Events:` and `Jobs:` (`all` when empty); `--json`.
- `ajs notifications slack set [--events run_late,run_failed] [--jobs a,b] [--url-file PATH]`: the URL is read from `--url-file` or from stdin (first line, trimmed), never from an argument, so it stays out of shell history and process lists. Prints the settings like `show`.
- `ajs notifications slack delete`, `ajs notifications test` (`Sent a test alert (Slack answered 200).`).
- Docs: `deploying.md` gets `AJS_SECRET_KEY` (how to make one: `openssl rand -base64 32`), `AJS_UI_URL`, the warning that losing the key means setting the webhook again, and one rollout order, replacing PR 4's note in the same file: (1) apply migration 00090, (2) upgrade the orchestrators (their index statements read the new tables; before the migration they fail and a late flag can be lost), (3) upgrade the API.

- [ ] **Step 1: Write failing tests:** golden tests for `show` (set and not set), `slack set` from stdin, `test`; `TestSlackSetRejectsURLArgument` (a positional argument is a usage error that does not echo it).
- [ ] **Step 2:** `go test ./internal/cli/ -run Notification` → FAIL.
- [ ] **Step 3:** Implement following `internal/cli/calendar.go`; update goldens with the repo's update flag; write the docs.
- [ ] **Step 4:** `go test ./internal/cli/` → PASS.
- [ ] **Step 5: Commit** `feat(cli): ajs notifications, and docs for slack alerts`

### Task 7: End-to-end

**Files:**
- Create: `deploy/fake_slack.py`, and add `COPY deploy/fake_slack.py ./deploy/` to `deploy/python-worker.Dockerfile` (the image copies only `sdk/python` and `examples` today) (stdlib HTTP server: `POST /services/...` stores `{path, body}`; `GET /messages` returns them; `GET /healthz`)
- Modify: `deploy/compose.yaml` (service `fake-slack`, run with the python-worker image like `flaky-tool`; API env `AJS_UI_URL: http://localhost:3000`, the UI's local address), `deploy/compose.test.yaml` (API env `AJS_SECRET_KEY` = a fixed synthetic test key, `AJS_SLACK_URL_OVERRIDE: http://fake-slack:8098`; fake-slack host port `127.0.0.1::8098`), `deploy/smoke.sh` (wait for fake-slack, pass `--slack <url>`), `deploy/e2e_examples.py`

**Interfaces:**
- e2e cells, before the late cells run: set the webhook for namespace `e2e-jobs` (synthetic URL `https://hooks.slack.com/services/T0000/B0000/E2E0000`) with events `run_late,run_failed` and jobs `catalogue`; `GetNotificationSettings` JSON lacks `/services/`; `SendTestNotification` → fake Slack has the test text at path `/services/T0000/B0000/E2E0000`. After the late cells: within 60 s fake Slack has `Run late: catalogue` with the late run's ID and link `…/runs/<id>`. Through the CLI: `ajs notifications show` prints `Slack: set (hooks.slack.com)`. At the end delete the webhook so later cells send nothing.

- [ ] **Step 1:** Add the cells and the fake server.
- [ ] **Step 2:** `bash deploy/smoke.sh up && bash deploy/smoke.sh e2e-jobs; bash deploy/smoke.sh down` (with a unique `SMOKE_PROJECT`) → all cells pass, the new ones included.
- [ ] **Step 3:** `make test`, `make lint`, `make check-generated` → PASS.
- [ ] **Step 4: Commit** `test(e2e): slack alerts against a fake slack`
