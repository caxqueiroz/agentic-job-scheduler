# Writing jobs with the Python SDK

A job is Python code: a function decorated with `@ajs.job` whose body
declares tasks and how they connect. The SDK turns the module into a job
spec, `ajs deploy` uploads it, and each run executes on Temporal: the
orchestrator walks the graph and Python workers run the task functions.

This guide follows the jobs in [`examples/`](../examples). The SDK reference
(every setting, the worker's environment) is
[`sdk/python/README.md`](../sdk/python/README.md).

## A first job

```python
import ajs


@ajs.task(outputs={"items": {"type": "integer"}})
def collect() -> dict[str, int]:
    return {"items": 3}


@ajs.task(outputs={"digest": {"type": "string"}})
def compose(items: int) -> dict[str, str]:
    return {"digest": f"{items} items today"}


@ajs.job(name="digest", input_schema={"type": "object"})
def digest() -> None:
    found = collect()
    compose(items=found.output("items"))
```

- A task function takes its inputs by name and returns a dict of outputs
  (JSON values), or None. Declare the outputs with JSON Schemas.
- In the job body, calling a task records a node; it does not run the
  function. Pass every argument by keyword: a JSON literal,
  `ajs.job_input("field")` or `node.output("name")`. Binding an output adds
  the dependency. Add others with `a >> b`, `a >> [b, c]` or `[a, b] >> c`.
- The body must only declare tasks: no I/O, clock or randomness. Task
  functions must be defined at module level.
- `input_schema` is the JSON Schema the run's inputs must match. The API
  checks it when a run starts.

Print the spec with `uv run ajs spec my_jobs.digest` (from `sdk/python`, or
any environment with the SDK installed). Calling a task function outside a
job body runs it, so you can unit-test it.

## Fan-out and fan-in

`task.map(over=..., item="param", max_parallel=N, **inputs)` runs a task once
per item of a list: a literal, a job input or an upstream output. A task
bound to the mapped task's output gets a list, in item order. In
[`research.py`](../examples/research.py):

```python
notes = note.map(over=ajs.job_input("sources"), item="source", max_parallel=2,
                 topic=ajs.job_input("topic"))
answer = summary(topic=ajs.job_input("topic"), claims=notes.output("claim"))
```

Fan-out items show up as `note[0]`, `note[1]`, … in runs, logs and the UI.

## Retries, timeouts and idempotency

```python
@ajs.task(
    retries=ajs.RetryPolicy(maximum_attempts=3, initial_interval=timedelta(seconds=1)),
    start_to_close=timedelta(minutes=5),
    heartbeat=timedelta(seconds=30),
)
```

- `retries=3` means three retries after the first attempt;
  `RetryPolicy(maximum_attempts=...)` counts the first attempt.
  `non_retryable_errors=["MyError"]` fails at once on those exception
  classes.
- `start_to_close` bounds one attempt; with `heartbeat`, the worker
  heartbeats for you and a stuck task is retried. `run_timeout` on `@ajs.job`
  bounds the whole run.
- Tasks run at least once. `idempotency="idempotent"` (the default, except
  for tool tasks) says a retry is safe. `"not_idempotent"` tasks are never
  retried. `"keyed"` tasks get a stable key, such as
  `idempotency_key="{run_id}-{task_id}"`, in
  `ajs.current_task().idempotency_key`; pass it to the systems you change.

## Agent tasks

**Language model calls.** An `@ajs.llm_task(model=...)` function returns an
`ajs.Prompt`; the worker calls the deployment's provider, checks the answer
against the declared outputs and returns it as the task's outputs:

```python
@ajs.llm_task(model="stub-model", outputs={"claim": {"type": "string"}})
def note(topic: str, source: str) -> ajs.Prompt:
    return ajs.Prompt(system="Answer in JSON.", user=f"{topic}: {source}")
```

Every call's tokens and cost are recorded for the attempt, also when the
attempt fails. Prices come from the worker's `AJS_LLM_PRICES_FILE`
(`{"<model>": {"input": "3.00", "output": "15.00"}}`, USD per million
tokens); a model without a price records tokens and marks the cost
incomplete. `GetRun`, `ajs status` and the MCP tool `get_run` show the usage
per attempt and the run's total.

The provider is the worker's `AJS_LLM_PROVIDER`: `stub` (the default; it
never leaves the process and answers from the output schema), `anthropic`
or `openai`. Tests and the examples always use the stub.

**Tools.** An `@ajs.tool_task(tool="name", idempotency=...)` function
returns the tool's arguments. The worker validates them against the tool's
declared `input_schema` and calls the HTTP endpoint or MCP tool named in
`AJS_TOOLS_FILE` (see [`examples/tools.json`](../examples/tools.json)), with
the task's idempotency key. Failures are classified: a 5xx answer is a
retryable `ToolError`, a 429 is `RateLimited`, a timeout is `ToolTimeout`.
[`flaky.py`](../examples/flaky.py) shows a tool that fails twice and then
succeeds, and one that keeps failing.

**Approvals.** `ajs.approval("review", message=..., wait=timedelta(hours=1))`
makes the run wait for a decision (scope `approve`): from the UI,
`ajs approve`/`ajs reject`, the MCP tools `approve`/`reject` or the API.
Its outputs are `approved`, `comment`, `decided_by` and `decided_at`;
branch on them:

```python
decision = review(draft=draft.output("draft"))
decision.when("approved", is_true=True) >> publish(draft=draft.output("draft"))
decision.when("approved", is_false=True) >> notify(comment=decision.output("comment"))
```

Without a decision before `wait`, `on_timeout` (default `"reject"`) applies.
See [`approval_pipeline.py`](../examples/approval_pipeline.py).

## Waiting for an event

`ajs.wait_for_event("month_end_close", timeout=timedelta(hours=10),
accept_since=timedelta(days=5))` makes the run wait until something sends an
event of that name to the job: `ajs event send JOB NAME [--body JSON]`, the
MCP tool `send_event`, `RunService.SendEvent` (scope `run`) or the job's
event webhook (see [api.md](api.md#event-webhooks)). `timeout` is required.
An event stored up to `accept_since` before the step starts also counts
(default 0, at most 20 days), so a sender that finished early does not
leave the run waiting. The name matches `^[a-z][a-z0-9_]{0,62}$`.

Its outputs are `event_id`, `received_at` and `body`, the event's JSON body
(any JSON value of at most 64 KiB). Call the step to get a node and bind
what you need:

```python
month_end_close = ajs.wait_for_event(
    "month_end_close", timeout=timedelta(hours=10), accept_since=timedelta(days=5)
)

close = month_end_close()
close >> build_reports(period=close.output("body"))
```

Without an event before `timeout`, the task fails with `EventNotReceived`
(`event month_end_close was not received within 10h (waited since
2026-12-01T10:00:00Z)`) and the run's failure class is `event_not_received`.
Fan-out, retries, `optional`, `start_to_close` and `heartbeat` are not
allowed on an event step. While it waits, `GetRun` returns the wait as
structured fields (`event_waits`: task, event name, status, window start and
deadline); `ajs status`, the UI and the MCP tool `get_run` show it as
`waiting for event month_end_close since 10:00, times out at 20:00`. See [`client_reports.py`](../examples/client_reports.py), which runs
on the first business day of each month.

## Schedules

```python
@ajs.job(input_schema={"type": "object"},
         schedule=ajs.Schedule("0 6 * * MON-FRI", timezone="UTC", overlap="skip"))
```

Deploying a version with a schedule creates or updates the job's Temporal
Schedule; deploying one without removes it. Scheduled runs start with empty
inputs, so the input schema must accept `{}`. `overlap` decides what
happens when a run is due while the last one still runs: `skip`,
`buffer_one` or `allow_all`. Pause and resume with
`ScheduleService/PauseSchedule` and `ResumeSchedule`. See
[`scheduled.py`](../examples/scheduled.py).

### Business days

A schedule can name a business calendar of the job's namespace (weekend
days plus the holidays your team enters; see
[Calendars](cli.md#calendars)). With a cron expression, the job runs only
at cron times whose local date, in `timezone`, is a business day:

```python
@ajs.job(schedule=ajs.Schedule("0 5 * * *", timezone="America/Sao_Paulo", calendar="br"))
def catalogue(): ...
```

Or run on the Nth business day of each month at a time of day. `n` is 1..23
from the start of the month or -1..-23 from its end (`-1` is the last
business day), and a month without that many business days is skipped:

```python
@ajs.job(schedule=ajs.Schedule.business_day(1, at="10:00",
                                            timezone="America/Sao_Paulo", calendar="br"))
def client_reports(): ...
```

Deploying fails if the calendar doesn't exist. After the holidays a calendar
lists through (`holidays_through`), runs skip only weekends; the schedule
warns about this from 60 days before.

## Late runs

```python
from datetime import timedelta

@ajs.job(late_after=timedelta(hours=2),
         schedule=ajs.Schedule("0 5 * * *", timezone="America/Sao_Paulo", calendar="br"))
def catalogue(): ...
```

A run is late when it is still running `late_after` after its reference
time: the scheduled time for a scheduled run, the start of the run for every
other run (a retry included). The run is not cancelled or changed. It is
flagged once, with `late_at` set to that due time, and shown as `late by 40
min` by `ajs runs`, `ajs status`, the MCP tool `get_run` and the UI; a run
that ends after its due time is late too, whatever its status. Deploying
fails with `late_after must be positive`, or with `late_after (3h) must be
shorter than run_timeout (2h)` when `run_timeout` is set. See
[`catalogue.py`](../examples/catalogue.py).

## Logs and context

Inside a task, `ajs.current_task()` has the run id, task id, fan-out item,
attempt, idempotency key and a `logger`. Everything logged while a task
runs is stored with the attempt and shown by `ajs logs`, the MCP tool
`get_task_logs` and the UI. Never log secrets or personal data.

## Deploy and run

```bash
export AJS_TOKEN=ajs_...          # scope admin to deploy
ajs deploy my_jobs.digest --code-ref registry.example/jobs:1 --python "uv run python"
ajs run digest --wait
```

`--code-ref` names the image or package that holds the job code; the
workers that serve the job must run that code. A worker serves one or more
modules: `ajs worker my_jobs.digest my_jobs.research`. See
[running-locally.md](running-locally.md) and [deploying.md](deploying.md).

## When a run fails

`ajs explain RUN`, the MCP tool `explain_failure`,
`RunService.ExplainFailure` and the UI's failure view say which task failed,
classify the error (`timeout`, `rate_limit`, `tool_error`, `model_refusal`,
`invalid_output`, `code_exception`, `cancelled`), list every attempt and
suggest next steps. After fixing the cause, `RunService.RetryRun` with
`from_task_id` starts a new run that reuses the outputs of the tasks that
succeeded upstream of that task; see [orchestrator.md](orchestrator.md).
