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
Redirects are never followed, so credentials only ever reach the declared
URL: a 3xx answer fails the call with a non-retryable `ToolError`
(model providers likewise). [`flaky.py`](../examples/flaky.py) shows a
tool that fails twice and then succeeds, and one that keeps failing.

**Tools behind mutual TLS.** A tool task can present a client certificate
and trust only a given CA bundle. Name the three files in the definition;
they are mounted from secrets on the worker under `AJS_SECRETS_DIR`, and
only their names go into the job spec:

```python
CLIENT = ajs.ClientTLS(cert="tool-client/tls.crt", key="tool-client/tls.key",
                       ca="tool-ca/ca.crt")


@ajs.tool_task(tool="ranker.rank", idempotency="idempotent", tls=CLIENT)
def rank(items: list[str]) -> dict[str, object]:
    return {"items": items}
```

The tool's URL in `AJS_TOOLS_FILE` must be https. A Connect RPC with the
JSON codec is an `http` tool: `POST` to `https://<host>/<package.Service>/<Method>`;
Connect error codes arrive as HTTP statuses, so `resource_exhausted` (429)
is `RateLimited` and `unavailable` (503) is retried. Names are relative
paths that must stay inside `AJS_SECRETS_DIR` (a Kubernetes secret volume
mounted there works); the files are read for every call, so rotated
certificates are picked up. See [`sdk/python/README.md`](../sdk/python/README.md).

The server's certificate is always verified, against the bundle and by
name; verification cannot be turned off. The name checked is the URL's
host, unless the job names the DNS name the server's certificate carries:
`ajs.ClientTLS(..., server_name="ranker.internal.example.test")` (also sent
as SNI). Use it when the URL's host is not on the certificate, for example
an IP address or an alias.

**Signed caller assertions.** A service may also want a fresh signed
assertion on every call. Add `assertion` to a tool task that uses `tls`;
every request then carries `Authorization: Bearer <JWT>`, an Ed25519
(`EdDSA`) token signed with a key mounted from a secret:

```python
CALLER = ajs.CallerAssertion(
    issuer="ajs.example.test", audience="ranker.example.test",
    tenant="acme", principal="svc-nightly", purpose="nightly-digest",
    key_id="signer-2026-11", signing_key="tool-signer/ed25519.pem", lifetime=60,
)


@ajs.tool_task(tool="ranker.rank", idempotency="idempotent", tls=CLIENT, assertion=CALLER)
def rank(items: list[str]) -> dict[str, object]:
    return {"items": items}
```

- The token follows the service-auth v1 contract, whose test vectors the
  SDK's tests check byte for byte: header `{"alg":"EdDSA","kid":<key_id>,"typ":"JWT"}`
  and claims `iss`, `aud`, `sub`, `tenant`, `principal`, `purpose`, `jti`,
  `iat` and `exp`, as compact JSON with sorted keys. `sub` is not
  configured: it is the SPIFFE ID (`spiffe://...` URI SAN) of the client
  certificate named in `tls`, which must carry exactly one.
- Every request gets its own token, with a new `jti` and a lifetime of at
  most 60 s: an http tool's call is one request, an MCP tool's three, and
  each retry signs again. Tokens are never re-sent; redirects are refused.
- The signing key is an unencrypted Ed25519 key under `AJS_SECRETS_DIR`,
  read for every call: PEM, or base64 of the raw 32-byte seed or 64-byte
  seed-and-public key. A tool whose `headers_from_env` or idempotency
  header sets `Authorization` cannot also send an assertion.
- Tokens, keys and claim values are never logged or put in errors.
- It needs the `serviceauth` extra: `pip install 'ajs[serviceauth]'`
  (brings `cryptography`) wherever the job module is imported, the workers
  included. Without it, defining the job fails with `SpecError`.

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

To deploy a schedule that must not fire yet, deploy it paused:
`ajs deploy my_jobs.digest --code-ref ... --paused --pause-note "waiting for
sign-off"`. A new schedule is created paused, an existing one is paused
before its new cron applies, and nothing runs until someone calls
`ResumeSchedule`.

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

To retire a job, call `JobService.DeleteJob` (scope `admin`). It removes
the job's Temporal Schedule and all its webhooks (run and event webhooks);
a schedule trigger that still fires afterwards runs no task (the run is
recorded failed, which can raise a `run_failed` alert). Runs already
started go on and every run stays readable. A later deploy of the same name
starts a new job, whose version numbers continue after the deleted job's;
`ajs deploy --paused` creates its schedule paused. See
[api.md](api.md#services).

## When a run fails

`ajs explain RUN`, the MCP tool `explain_failure`,
`RunService.ExplainFailure` and the UI's failure view say which task failed,
classify the error (`timeout`, `rate_limit`, `tool_error`, `model_refusal`,
`invalid_output`, `code_exception`, `cancelled`), list every attempt and
suggest next steps. After fixing the cause, `RunService.RetryRun` with
`from_task_id` starts a new run that reuses the outputs of the tasks that
succeeded upstream of that task; see [orchestrator.md](orchestrator.md).
