# Business calendars, PR 3: event waits — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A job can wait for an outside system to report an event, for example `month_end_close`. The event can arrive through an event webhook, `RunService.SendEvent`, `ajs event send` or an MCP tool. The wait has a timeout; when it passes, the run fails with a plain explanation of what was not received. While a step waits, the API, UI and MCP say what it is waiting for and when it gives up.

**Architecture:** A new task kind, `TASK_KIND_EVENT`, runs inside the `RunJob` workflow the way approvals do: no activity does the waiting. When the step starts, the workflow does three things in order:
1. indexes the wait in `event_waits`;
2. looks for a stored event that matches;
3. if there is none, waits for the `ajs.event` signal or its timeout timer.

Delivering an event works the other way round. The API stores it in `job_events`, then signals every run that has an open wait for that job and event name. Because each side writes before it reads, an event and a wait that arrive at the same moment always meet: either the lookup finds the event, or the signal finds the wait.

**Tech Stack:** Go, Temporal Go SDK (signals, timers, local activities, replay), Connect-RPC, buf (local plugins), Postgres, sqlc, goose, Python 3.12 SDK (uv, pytest), React + TypeScript + Vitest, the e2e suite in `deploy/`.

**Spec:** `docs/superpowers/specs/2026-11-25-business-calendars-design.md`, section "3. Wait for an external event". The spec also says the example `examples/client_reports.py` joins the end-to-end suite in this PR.

**Branch:** `feat/event-waits`, stacked on `feat/business-calendars` (PR #29, which now also holds PR 2). Open the PR against `feat/business-calendars` until #29 merges.

## Global Constraints

- Event name: `^[a-z][a-z0-9_]{0,62}$`. `timeout` is required and must be > 0. `accept_since` defaults to 0, and deploy refuses more than 20 days (`480h`).
- The step's window opens at `since = step start − accept_since`, where the step start is `workflow.Now`. A stored event counts if `received_at >= since`.
- Step order, fixed: (1) index the wait, (2) look up a stored event, (3) wait for the signal or the timer. The API's order is also fixed: store the event, then list open waits, then signal them.
- Signal name: `ajs.event`. Fan-out, retries, `optional`, `start_to_close` and `heartbeat` are refused for event tasks, both in the SDK and at deploy.
- Event body: any JSON value of at most 64 KiB (65536 bytes, as compact JSON). An empty webhook body is `null`. A larger body is `invalid_argument`: `event body is larger than 64 KiB`. The webhook request limit stays 1 MiB.
- Timeout error type: `EventNotReceived`. Message, exactly: `event month_end_close was not received within 10h (waited since 2026-12-01T10:00:00Z)`.
  - The duration is Go's `Duration.String()` with trailing zero units removed: `10h`, `1h30m`, `45m`, `30s`.
  - The time is the step start, in UTC, as RFC 3339 to the second.
- Failure class: `FAILURE_CLASS_EVENT_NOT_RECEIVED` (class name `event_not_received`).
- Event webhook path: `POST /webhooks/v1/<namespace>/events/<id>`. Secrets, hashing, rotation, the `401` rules and the 1 MiB limit are the same as run webhooks. The answer is `{"eventId": "...", "deliveredTo": ["<run id>", ...]}`.
- `SendEvent` scope: `run`. Event webhook management (`CreateEventWebhook`, `GetEventWebhook`, `DeleteEventWebhook`) scope: `admin`.
- Waiting text in the UI and MCP, exactly: `waiting for event month_end_close since 10:00, times out at 20:00`. The UI formats both times with `formatTime`.
- Event bodies are never logged. A log line names the job, event name, event ID and run IDs only.
- Workflow code stays deterministic: no clock reads except `workflow.Now`, and no DB access outside activities. Runs without event tasks must replay unchanged; every existing history in `testdata/histories` must still pass.
- Every query is scoped by `namespace_id`. Migration numbers come from the 00070–00079 range.
- `log/slog`; wrapped errors; table-driven tests; no `any` in interface method parameters; never edit `gen/` or `ui/src/gen/` by hand (`make generate`, `make generate-ui`; run sqlc with `GODEBUG=goindex=0` if the module index is stale).
- Synthetic data only in tests, fixtures and examples.
- Commit messages: `type(scope): subject`, ending with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Calls made in this plan (not fixed by the spec)

- **The step's outputs** are `{"event_id": string, "received_at": RFC 3339 string, "body": <the JSON body>}`. The spec says "its output is the event's JSON body". Task outputs must be a JSON object, but a body can be any JSON value, so the body goes in `body` and a downstream task binds `close.output("body")`.
- **Event config is checked at deploy in Go too** (`jobspec.CheckEventTasks`). Today approval checks live only in the Python compiler, but the API can be called without the SDK, and the spec says "deploy refuses more than 20 days". The workflow checks again at run time, like approvals.
- **The index write and the lookup must succeed.** If either fails after its retries, the task fails with error type `EventWaitUnavailable`. A lost index row would otherwise turn into a silent timeout hours later: the anti-goal "a step that waits forever" gets the mirror case "a step that times out though the event came".
- **A signalled event is accepted by every open wait for that name in the run.** The `since` window applies only to the stored lookup. The API signals only waits that were open when the event was stored, and a second check would refuse a correct delivery whenever the API and Temporal clocks differ.
- **The lookup takes the most recent matching event** (`received_at DESC, id DESC`).
- **Event webhooks reuse `job_webhooks`** through a new nullable `event_name` column, with one active webhook per job and event name. The run path refuses an event webhook's ID with `401`, and the event path refuses a run webhook's ID with `401`. The repo has no CLI command for webhooks today, so event webhooks are managed through the API only (documented with `curl`), like run webhooks.
- **`delivered_to`** lists the runs whose signal succeeded. A run that finished between the listing and the signal is left out without an error.
- **No retention for `job_events` in this PR.** Events are small and infrequent; a cleanup is a follow-up.

## Review Focus

1. **An event and a wait arriving at the same moment:** the event is stored just after the step's lookup but before the API lists open waits. The step must still succeed. Pinned in Task 4 with a test that interleaves the two through the store.
2. **Two runs of the same job waiting at once,** for example a retry next to the original run: one event unblocks both, and `delivered_to` names both. Pinned in Task 4.
3. **A retry from the wait step (`RetryRun from_task_id`):** the new run waits again, and an event already stored within `accept_since` of the retried step's start satisfies it at once. Pinned in Task 3 (dev server).
4. **Cancel or run timeout while waiting:** the wait row ends `cancelled`, or the run fails with the run-timeout message rather than `EventNotReceived`, and nothing waits on afterwards. Pinned in Task 3.
5. **An event webhook ID used on the run path, or a run webhook ID on the event path:** both must answer `401` with the usual message, and neither may start a run or store an event. Pinned in Task 5.

---

### Task 1: spec, SDK and deploy checks

**Files:**
- Modify: `proto/ajs/v1/jobspec.proto`: `TASK_KIND_EVENT = 5`; `Timeouts.event_wait = 4` (Duration)
- Create: `internal/jobspec/events.go`, `internal/jobspec/events_test.go`
- Modify: `internal/api/jobs.go` (`DeployJobVersion` calls the check)
- Modify: `sdk/python/src/ajs/definition.py`, `compiler.py`, `normalize.py`, `__init__.py`
- Create: `sdk/python/tests/jobs/event_wait.py`, `testdata/jobspec/event_wait.json` (through `tests/gen_fixtures.py`)
- Test: `sdk/python/tests/test_validation.py`, `test_definition.py`, `test_fixtures.py`; `internal/jobspec/jobspec_test.go` (`TestDecodePythonFixtures`)

**Interfaces:**
- Produces:
  - **Task config:** `config` is `{"name": "<event name>", "accept_since": "<seconds>s"}` (`accept_since` only when > 0), and `timeouts.event_wait` is the timeout.
  - **Go names:**
    - `jobspec.EventNameRE = regexp.MustCompile("^[a-z][a-z0-9_]{0,62}$")`
    - `jobspec.MaxAcceptSince = 480 * time.Hour`
    - `type jobspec.EventConfig struct { Name string; AcceptSince, Timeout time.Duration }`
    - `func jobspec.EventTaskConfig(t *ajsv1.TaskSpec) (EventConfig, error)`
    - `func jobspec.CheckEventTasks(spec *ajsv1.JobSpec) error`
  - **Python:**
    - `ajs.wait_for_event(name: str, *, timeout: DurationLike, accept_since: DurationLike | None = None, task_id: str | None = None) -> Task`; `task_id` defaults to `name`.
    - `EVENT_OUTPUTS = {"event_id": {"type": "string"}, "received_at": {"type": "string"}, "body": {}}`.

- [ ] **Step 1: Write the failing Go tests.** `TestCheckEventTasks`, table-driven. Each case is a spec with one event task, and the expected error (exact text, `task "close": ` prefix):
  - valid `month_end_close`, 10h timeout, 5-day `accept_since` → nil
  - name `Month` → `event name "Month" must match ^[a-z][a-z0-9_]{0,62}$`
  - no `event_wait` → `an event task needs a timeout`
  - `accept_since` 481h → `accept_since must be at most 20 days`
  - negative `accept_since` → `accept_since must not be negative`
  - fan-out → `an event task cannot fan out`
  - retry policy set → `event tasks are not retried; remove retries`
  - `optional` → `event tasks cannot be optional`
  - `start_to_close` set → `event tasks take a timeout, not start_to_close or heartbeat`
  - `event_wait` on a python task → `only event tasks have an event wait`

  `TestEventTaskConfig` parses `accept_since` `"432000s"` → 120h.

  In `internal/api`, `TestDeployRefusesBadEventTask` checks that a deploy with `accept_since` 21 days gets `invalid_argument` with the text `spec: task "close": accept_since must be at most 20 days`.
- [ ] **Step 2: Run the Go tests and see them fail.** Run `go test ./internal/jobspec ./internal/api -run 'EventTask|BadEventTask'`. Expected: build failure (undefined `CheckEventTasks`).
- [ ] **Step 3: Implement.**
  - Add the proto fields and run `make generate`.
  - Write `internal/jobspec/events.go`.
  - Call `CheckEventTasks` in `DeployJobVersion` right after `schedules.FromSpec`, with the same `invalidArgument("spec: %v", err)` wrapping.
- [ ] **Step 4: Write the failing Python tests.**
  - `test_validation.py`: the same refusals in the compiler's `problems` style, for example `task 'close': accept_since must be at most 20 days`.
  - `test_definition.py`: `wait_for_event("month_end_close", timeout=timedelta(hours=10), accept_since=timedelta(days=5))` compiles to kind `TASK_KIND_EVENT`, `config == {"name": "month_end_close", "accept_since": "432000s"}` and `timeouts == {"eventWait": "36000s"}`. Its outputs are `EVENT_OUTPUTS`, and binding `close.output("body")` downstream works.
  - The fixture job `tests/jobs/event_wait.py` (`wait >> report`) is added to `gen_fixtures.JOB_MODULES`. `TestDecodePythonFixtures` gains an `event_wait` case asserting the kind, config and `event_wait`.
- [ ] **Step 5: Implement the SDK.**
  - Add `"event"` to `Kind` and `KINDS`, and `event_wait` to `Task.__init__` and `normalize.py`.
  - Emit `eventWait` in `_timeouts`.
  - Add the checks next to the approval ones in `compiler.py`. An event task has no function, like an approval.
  - The worker needs no change: it collects only tasks with functions. Assert this in `test_worker.py`, mirroring the approval case.
- [ ] **Step 6: Run `make test check-generated`.** Expected: PASS.
- [ ] **Step 7: Commit** as `feat(jobspec,sdk): event wait tasks`.

### Task 2: tables and queries

**Files:**
- Create: `sql/migrations/00070_event_waits.sql`
- Create: `sql/queries/events.sql`; modify: `sql/queries/webhooks.sql`
- Test: the migration test file that holds the constraint cases for 00060/00061 (same style)

**Interfaces:**
- **Tables:**
  - `job_events`: `id uuid PK`, `namespace_id`, `job_id`, `name text CHECK (name ~ '^[a-z][a-z0-9_]{0,62}$')`, `received_at timestamptz NOT NULL DEFAULT now()`, `body jsonb NOT NULL`, `source text CHECK (source IN ('webhook','api'))`, `sent_by_token_id uuid NULL`. It has a FK `(namespace_id, job_id) → jobs ON DELETE CASCADE` and an index `(namespace_id, job_id, name, received_at DESC)`.
  - `event_waits`: `namespace_id`, `run_id`, `task_id`, `job_id`, `name`, `since timestamptz`, `started_at timestamptz`, `deadline timestamptz`, `status text CHECK IN ('waiting','received','timed_out','cancelled')`, `event_id uuid NULL REFERENCES job_events(id) ON DELETE SET NULL`, `ended_at timestamptz NULL`. PK `(run_id, task_id)`, FK `(namespace_id, run_id) → runs ON DELETE CASCADE`, and a partial index `(namespace_id, job_id, name) WHERE status = 'waiting'`.
  - `job_webhooks` gains `event_name text NULL` (same check). The unique active index becomes `(job_id, coalesce(event_name, '')) WHERE revoked_at IS NULL`.
- **Queries (sqlc names):**
  - `InsertJobEvent :one` returns `id, received_at`.
  - `FindJobEvent :one` takes `namespace_id, job_id, name, since` and returns the newest row with `received_at >= since`.
  - `UpsertEventWait :exec` uses INSERT…SELECT FROM runs, like `UpsertApproval`. The `job_id` comes from the run, and ON CONFLICT updates only while `status = 'waiting'`.
  - `ListOpenEventWaits :many` takes `namespace_id, job_id, name` and returns `run_id, task_id, runs.workflow_id`. It joins `runs` and requires runs that are not finished.
  - `ListEventWaits :many` takes `namespace_id, run_id`, ordered by `started_at, task_id`.
  - Webhook queries:
    - `InsertJobWebhook` and `RevokeJobWebhooks` gain `event_name`; revoke matches `event_name IS NOT DISTINCT FROM`.
    - `GetActiveJobWebhook` likewise.
    - `GetWebhookForDelivery` returns `event_name`.

- [ ] **Step 1: Write the failing migration tests.**
  - An event wait for another namespace's run is refused.
  - Two active webhooks for the same job and event name are refused.
  - A run webhook plus an event webhook for the same job are allowed.
  - A body that is a JSON string is stored.
  - A bad status or name is refused.
  - `FindJobEvent` returns the newest of three events, and nothing for `since` after all of them.
- [ ] **Step 2: Run them and see them fail.** Run the migration test package. Expected: FAIL (relation `job_events` does not exist).
- [ ] **Step 3: Write the migration** (Up and Down; Down drops in reverse order and restores the old unique index) and the queries. Run `GODEBUG=goindex=0 sqlc generate`. Adjust the existing `CreateWebhook` call sites to pass a null `event_name`.
- [ ] **Step 4: Run `go test ./...`.** Expected: PASS, with the existing webhook tests unchanged.
- [ ] **Step 5: Commit** as `feat(db): job events and event waits`.

### Task 3: the workflow step

**Files:**
- Create: `internal/runs/event.go`; `internal/orchestrator/event.go`, `event_test.go`
- Modify:
  - `internal/orchestrator/workflow.go`: runner fields, `startTask` case, selector cases, `kindName` → `"event"`, cancel on shutdown
  - `activities.go`: `IndexStore` gains `UpsertEventWait` and `FindJobEvent`
  - `worker.go`: register the activities
  - `metrics.go`: `knownErrorTypes`
- Test: `internal/orchestrator/devserver_agent_test.go` (records `event_wait`); `replay_test.go` (`replayShapes` gains `"event_wait"`); `db_test.go`

**Interfaces:**
- **`runs` package:**
  - `const EventSignalName = "ajs.event"`
  - `type EventSignal struct { EventID, Name string; ReceivedAt time.Time; Body json.RawMessage }`
  - status constants `EventWaiting = "waiting"`, `EventReceived = "received"`, `EventTimedOut = "timed_out"`, `EventCancelled = "cancelled"`
- **Activities:**
  - `ActivityEventWait = "ajs.IndexEventWait"`: `IndexEventWait(ctx, EventWaitUpdate) error`
  - `ActivityFindEvent = "ajs.FindEvent"`: `FindEvent(ctx, FindEventInput) (*runs.EventSignal, error)`, nil when none
  - `EventWaitUpdate{NamespaceID, RunID, TaskID, Name string; Since, StartedAt, Deadline time.Time; Status, EventID string; EndedAt *time.Time}`
  - `FindEventInput{NamespaceID, RunID, Name string; Since time.Time}`: the job comes from the run.
- **Error types:** `ErrTypeEventNotReceived = "EventNotReceived"`, `ErrTypeEventWaitUnavailable = "EventWaitUnavailable"`, `ErrTypeInvalidEvent = "InvalidEventConfig"`.

The step, in `startEvent(id, t)`:
1. Parse the config with `jobspec.EventTaskConfig`. An error is `failNow` with `ErrTypeInvalidEvent`; fan-out is `ErrTypeUnsupportedFanOut`.
2. Set `start := workflow.Now`, `since := start − accept_since`, `deadline := start + timeout`.
3. Run the `IndexEventWait` local activity with `.Get`. An error is `failNow` with `EventWaitUnavailable`, message `could not record the wait for event <name>: <err>`.
4. Index the attempt `waiting`.
5. Run the `FindEvent` local activity. An error is handled like step 3, with `could not look up event <name>: <err>`. A found event resolves at once.
6. Otherwise, add the wait to `r.eventWaits` and arm the timer on `r.graphCtx`, like an approval.

`addEventCases` receives on the `ajs.event` channel. Each signal resolves every waiting entry with the same `Name`, in start order. Unknown names and duplicate `EventID`s are ignored and logged with the event ID only. When a signal and the timer land in the same workflow task, the signal wins: drain first, like `drainApprovals`.

- On receipt: index the wait `received` with the `event_id`, index the attempt succeeded with the outputs from "Calls made", and `handle`.
- On timeout: index the wait `timed_out`, then `failNow` with `EventNotReceived` and the exact message.
- On shutdown: end every waiting entry `cancelled`, like `cancelApprovals`.

- [ ] **Step 1: Write the failing unit tests** in `event_test.go`, using the test workflow env and fake activities, like `approval_test.go`:
  - `TestEventReceivedBySignal`: outputs equal `{event_id, received_at, body}` from the signal.
  - `TestEventFoundAtStart`: `FindEvent` returns an event; no timer waits, and the run succeeds with no signal.
  - `TestEventTimesOut`: run status failed, attempt error type `EventNotReceived`, message exactly `event month_end_close was not received within 10h (waited since 2026-12-01T10:00:00Z)` (env start time set to that instant). The wait row ends `timed_out`.
  - `TestEventSignalJustBeforeTimeout`: the signal wins.
  - `TestEventSignalForOtherNameIgnored` and `TestEventDuplicateSignalIgnored`.
  - `TestEventSignalResolvesAllWaitsForName`: two event tasks with the same name both succeed on one signal.
  - `TestEventIndexFailureFailsTask`: error type `EventWaitUnavailable`.
  - `TestCancelWhileWaitingForEvent`: the wait row ends `cancelled`.
  - `TestRunTimeoutWhileWaitingForEvent`: the run message is the run-timeout one.
  - `TestEventConfigErrors`.
  - `TestHumanDuration`: `10h`, `1h30m`, `45m`, `30s`, `1h0m30s`.
- [ ] **Step 2: Run `go test ./internal/orchestrator -run Event`.** Expected: build failure (undefined `startEvent`).
- [ ] **Step 3: Implement** `internal/runs/event.go`, `internal/orchestrator/event.go` and the wiring listed above. Name the duration formatter `humanDuration(time.Duration) string`. Register the signal channel in `run()` next to `r.approvals`: registering a channel adds no commands.
- [ ] **Step 4: Run the unit tests.** Expected: PASS.
- [ ] **Step 5: Add the dev-server tests** in `devserver_agent_test.go`:
  - `TestDevServerEventWait`: a job `wait >> report`. The event is inserted into `job_events` and the signal sent, then the run succeeds and the report task receives `body`. The history is recorded as `event_wait`.
  - `TestDevServerEventRetryFromWait` (Review Focus 3): the first run times out (timeout 2s). An event is stored, then `RetryRun` from the wait step runs; the new run succeeds through the lookup, without a signal.

  Also add `db_test.go` `TestIndexEventWait`: the first ended status is kept.
- [ ] **Step 6: Record and replay.** Run `go test ./internal/orchestrator -run TestDevServer -args -record-histories`, add `"event_wait"` to `replayShapes`, then run `go test ./internal/orchestrator`. Expected: PASS, with every older history replaying unchanged. `git status` must show no other history file changed; if one did, the change touched existing paths, so stop and fix that.
- [ ] **Step 7: Commit** as `feat(orchestrator): wait for an external event`.

### Task 4: delivering events through the API, and the explain class

**Files:**
- Modify: `proto/ajs/v1/run.proto`:
  - `rpc SendEvent(SendEventRequest) returns (SendEventResponse)`
  - `SendEventRequest{job_name, name, google.protobuf.Value body}`
  - `SendEventResponse{event_id, repeated string delivered_to}`
  - `message EventWait{task_id, name, EventWaitStatus status, since, started_at, deadline, received_at, event_id}`
  - `enum EventWaitStatus { UNSPECIFIED, WAITING, RECEIVED, TIMED_OUT, CANCELLED }`
  - `GetRunResponse.repeated EventWait event_waits = <next>`
  - `FailureClass.FAILURE_CLASS_EVENT_NOT_RECEIVED = 8`
- Modify:
  - `internal/runs/launcher.go`: `Launcher` gains `SignalEvent(ctx, workflowID string, sig EventSignal) error`; NotFound → `ErrNotFound`
  - `internal/runs/event.go`: `(*Service).DeliverEvent`
  - `internal/api/events.go` (new): `SendEvent`
  - `internal/api/runs.go`: `GetRun` fills `event_waits`
  - `internal/api/convert.go`; `internal/api/scopes.go`: `SendEvent` → `auth.ScopeRun`
  - `internal/explain/classify.go`: `"EventNotReceived"` → the new class, with suggestions
- Test: `internal/runs/event_test.go`, `internal/api/events_test.go`, `internal/explain/classify_test.go`

**Interfaces:**
- `func (s *Service) DeliverEvent(ctx, nsID, jobID uuid.UUID, name string, body json.RawMessage, source string, tokenID *uuid.UUID) (DeliveredEvent, error)`, where `type DeliveredEvent struct { ID uuid.UUID; ReceivedAt time.Time; DeliveredTo []uuid.UUID }`. It inserts (and commits) the event, then lists the open waits, then signals each one. A signal that fails with `ErrNotFound` is skipped; any other error is logged and skipped. It returns `ErrEventTooLarge` for a body over 65536 bytes.
- Event webhooks in Task 5 call `DeliverEvent`.
- Explain suggestions for the class, in order:
  1. `Check that the outside system sent event <name> (an event webhook call or ajs event send).`
  2. `Once the event has been sent, retry the run from the waiting task (RetryRun with from_task_id); an event within accept_since of the retried step's start counts.`

- [ ] **Step 1: Write the failing tests.**
  - `TestDeliverEventInterleaving` (Review Focus 1), with a fake store that records call order: insert happens before the open-waits listing, and a wait indexed between the insert and the listing is signalled.
  - `TestDeliverEventTwoRuns` (Review Focus 2): `delivered_to` holds both runs. A third run that has finished is not signalled.
  - `TestDeliverEventSkipsFinishedRun`: `SignalEvent` returns `ErrNotFound`, so the run is not in `delivered_to` and there is no error.
  - API tests in `events_test.go`:
    - `TestSendEvent` (scope `run` works, `read` is `permission_denied`)
    - an unknown job → `not_found` `job`
    - a bad name → `invalid_argument`
    - a 70 KiB body → `invalid_argument` `event body is larger than 64 KiB`
    - namespace isolation: an event for job `a` in namespace `x` never signals runs in namespace `y`
    - `TestGetRunEventWaits`: `GetRun` lists the wait with its status and times
  - `TestClassifyEventNotReceived`.
  - `auth_test.go` already fails if `SendEvent` is missing from `Scopes`.
- [ ] **Step 2: Run `go test ./internal/runs ./internal/api ./internal/explain`.** Expected: build failures (undefined `SendEvent`, `DeliverEvent`).
- [ ] **Step 3: Implement** the proto, run `make generate generate-ui`, then write the code listed above. Log `event delivered` with `job`, `event`, `event_id`, `delivered` (a count); never the body.
- [ ] **Step 4: Run `make test`.** Expected: PASS.
- [ ] **Step 5: Commit** as `feat(api): send events to waiting runs`.

### Task 5: event webhooks

**Files:**
- Modify: `proto/ajs/v1/webhook.proto`:
  - `WebhookService` gains `CreateEventWebhook`, `GetEventWebhook` and `DeleteEventWebhook`. Each request is `{job_name, event_name}`; the responses mirror the run webhook ones.
  - `Webhook.event_name = 6`
  - `WebhookIngestService` gains `DeliverEvent(google.protobuf.Value) returns (DeliverEventResponse{event_id, repeated string delivered_to})`
- Modify:
  - `internal/api/webhooks.go`:
    - Factor the create, get and delete code so run and event webhooks share it.
    - `checkWebhook` takes the expected kind: the run route requires a null `event_name`, the events route a non-null one, and a mismatch is `errWebhookAuth`.
    - `DeliverEvent` calls `runs.DeliverEvent` with source `webhook`.
  - `internal/api/api.go`: route `POST /webhooks/v1/{namespace}/events/{webhook_id}` through an `eventWebhookAlias` that rewrites to the `DeliverEvent` procedure and turns an empty body into `null`
  - `internal/api/scopes.go`: the three new management RPCs → admin
- Test: `internal/api/webhooks_test.go`

**Interfaces:**
- **Path:** an event webhook's `path` is `/webhooks/v1/<namespace>/events/<id>`.
- **Answer:** Connect JSON `{"eventId": "...", "deliveredTo": [...]}`.

- [ ] **Step 1: Write the failing tests.**
  - `TestEventWebhookDeliversEvent`: create, then POST `{"period": "2026-11"}` to a waiting run. The answer names the run, and the stored body equals the posted JSON.
  - `TestEventWebhookEmptyBody`: the stored body is `null`.
  - `TestEventWebhookBadSecretIsRefused`: the same 401 table as run webhooks, including after rotation and after delete.
  - `TestWebhookKindMismatch` (Review Focus 5): both directions answer `401` `unknown webhook or wrong secret`, no run starts and no event is stored.
  - `TestEventWebhookPerEventName`: two event names on one job have two independent secrets, and rotating one leaves the other working.
  - `TestEventWebhookTooLarge`: 70 KiB → HTTP 400 with `event body is larger than 64 KiB`; 2 MiB → refused by the 1 MiB limit.
  - `TestEventWebhookAdminIsNamespaced`.
- [ ] **Step 2: Run `go test ./internal/api -run 'EventWebhook|KindMismatch'`.** Expected: FAIL.
- [ ] **Step 3: Implement** the proto and the Go code, then run `make generate`.
- [ ] **Step 4: Run `go test ./internal/api`.** Expected: PASS, with the existing webhook tests unchanged.
- [ ] **Step 5: Commit** as `feat(webhooks): event webhooks`.

### Task 6: CLI and MCP

**Files:**
- Create: `internal/cli/event.go`. Modify: `cli.go` (the `"event"` command and its help line), `output.go` (event wait lines in `ajs status`)
- Golden files: `event_send.txt`, `event_send.json`, `status_event_wait.txt`
- Modify: `internal/mcpserver/tools.go` (`ToolSendEvent = "send_event"`, `SendEventInput{JobName, Name string; Body any}`, `SendEventOutput{EventID string; DeliveredTo []string}`), `convert.go` (`EventWait` in `GetRunOutput.EventWaits`, plus a `Waiting string` field with the waiting text), `server.go` (scope text)
- Test: `internal/cli/golden_test.go` cases, `internal/mcpserver/events_test.go`

**Interfaces:**
- `ajs event send JOB NAME [--body JSON | --body-file PATH]`. Without a body flag, the body is `null`. The text output is:
  ```
  Event:      <id>
  Delivered:  2 runs: <run id>, <run id>
  ```
  When no run is waiting, the second line reads `Delivered:  no run is waiting for it; it will count for waits that accept it (accept_since)`.
- `ajs status` prints, for a waiting event task: `close  waiting for event month_end_close since 10:00, times out at 20:00`. Times are in local time, `15:04`.
- The waiting text comes from one Go helper, `runs.WaitingText(name string, started, deadline time.Time, loc *time.Location) string`, used by both the CLI and MCP. MCP uses UTC.

- [ ] **Step 1: Write the failing tests.**
  - The golden cases above, against the fake API.
  - Bad JSON in `--body` → exit code 2 and the message `--body is not valid JSON`.
  - MCP `TestSendEvent` (input validation: name rule, body passed through as JSON) and `TestGetRunShowsEventWait`.
- [ ] **Step 2: Run `go test ./internal/cli ./internal/mcpserver`.** Expected: FAIL.
- [ ] **Step 3: Implement.** Write the code, then run `go test ./internal/cli -run TestGoldenOutput -update` once, read every new golden file against the exact texts above, and commit them.
- [ ] **Step 4: Run `go test ./internal/cli ./internal/mcpserver`.** Expected: PASS.
- [ ] **Step 5: Commit** as `feat(cli,mcp): send events and show event waits`.

### Task 7: UI waiting state

**Files:**
- Modify:
  - `ui/src/status.ts`: `TaskRunStatus.WAITING` becomes the generic label `waiting`. A new `eventWaitStatuses` map mirrors `approvalStatuses`.
  - `ui/src/pages/RunPage.tsx`: an "Events" section next to Approvals; a task row whose id has an event wait shows `waiting for event`, and one with an approval shows `waiting for approval`.
  - `ui/src/pages/TaskPage.tsx`
  - `ui/src/test/backend.tsx`: event waits on the fake `GetRun`
- Create: `ui/src/EventWaits.tsx`
- Test: `ui/src/EventWaits.test.tsx`; update the `App.test.tsx` approval cases if they assert the old label

**Interfaces:** `function EventWaits({ waits }: { waits: EventWait[] })`. A waiting row reads `waiting for event month_end_close since {formatTime(startedAt)}, times out at {formatTime(deadline)}`. A received row reads `received {formatTime(receivedAt)}`, a timed-out row `not received; timed out {formatTime(deadline)}`, and a cancelled row `cancelled`.

- [ ] **Step 1: Write the failing tests.**
  - The waiting text is exact.
  - A run with an approval and an event wait labels each task correctly.
  - The received, timed-out and cancelled rows.
  - The body is not rendered in the Events section; it appears only in the task's outputs, through `JsonView`, which redacts.
- [ ] **Step 2: Run `cd ui && npx vitest run`.** Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run `cd ui && npx vitest run && cd .. && make check-generated-ui`.** Expected: PASS.
- [ ] **Step 5: Commit** as `feat(ui): show event waits`.

### Task 8: example, end-to-end and docs

**Files:**
- Create: `examples/client_reports.py`:
  - schedule `Schedule.business_day(1, at="10:00", timezone="America/Sao_Paulo", calendar="br")`
  - `close = ajs.wait_for_event("month_end_close", timeout=timedelta(hours=10), accept_since=timedelta(days=5))`
  - `close >> build_reports(period=close.output("body"))`
  - all data synthetic
- Modify: `deploy/smoke.sh` (`e2e_examples` pairs gain `client_reports`), `deploy/e2e_examples.py` (`event_cells`, added to `main`)
- Modify docs:
  - `docs/writing-jobs.md`: a "Waiting for an event" section after Approvals
  - `docs/api.md`: `SendEvent`, event webhooks under "## Webhooks", and the scope table
  - `docs/cli.md`: `ajs event send`
  - `docs/mcp.md`: `send_event` and event waits in `get_run`
  - `docs/orchestrator.md`: the event step, plus a fix for the stale line "Approval tasks are not supported yet"
- Test: `sdk/python/tests/test_examples.py` (the example compiles)

The e2e cells, in `event_cells(c, api, cli, mcp, base, namespace)`:
1. Create calendar `br` with no holidays, so the schedule deploys.
2. Deploy `client_reports` and start a run by hand.
3. Wait until `GetRun` shows the event wait `WAITING`.
4. `CreateEventWebhook`, then POST `{"period": "2026-11"}` with the secret. `deliveredTo` holds the run.
5. The run succeeds, and `build_reports` received the body.
6. A second run with the event already stored succeeds at once, through `accept_since`.
7. `ajs event send` with no run waiting prints the "no run is waiting" line.

- [ ] **Step 1: Write the example and `test_examples.py` case;** run `cd sdk/python && uv run pytest tests/test_examples.py`. Expected: PASS.
- [ ] **Step 2: Add the e2e cells and run `make e2e-jobs`.** Expected: every cell passes. If Docker isn't available, say so in the ledger and in the final report; never claim the cells passed.
- [ ] **Step 3: Write the docs.**
- [ ] **Step 4: Run `make lint test check-generated check-generated-ui`.** Expected: PASS.
- [ ] **Step 5: Commit** as `docs(events): event waits, example and e2e`.
