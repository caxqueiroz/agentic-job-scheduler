# ajs — Python SDK

Python SDK for the Agentic Job Scheduler. It defines jobs, builds their
job spec (`proto/ajs/v1/jobspec.proto`) and runs their tasks on Temporal
(`ajs worker`).

```bash
uv sync                  # create .venv with dev tools
uv run pytest            # tests
uv run ruff check .      # lint
uv run ruff format .     # format
uv run mypy src          # type check
uv run ajs spec examples.e2e --job e2e_ok   # print a job's spec (JSON) for deploying
uv run ajs worker examples.e2e              # run the module's tasks (see "Running tasks")
uv run python tests/gen_fixtures.py   # rewrite testdata/jobspec/*.json for the Go tests
```

## Defining a job

```python
from datetime import timedelta

import ajs


@ajs.task(retries=3, start_to_close=timedelta(minutes=5), outputs={"text": {"type": "string"}})
def fetch(url: str) -> dict[str, str]: ...


@ajs.llm_task(model="stub-model", outputs={"summary": {"type": "string"}})
def summarize(text: str, style: str = "short") -> dict[str, str]: ...


@ajs.tool_task(tool="blog.publish", idempotency="keyed", idempotency_key="{run_id}-{task_id}")
def publish(summary: str) -> None: ...


@ajs.job(
    input_schema={"type": "object", "properties": {"url": {"type": "string"}}},
    schedule=ajs.Schedule("0 6 * * MON-FRI", timezone="UTC"),
)
def daily_summary() -> None:
    page = fetch(url=ajs.job_input("url"))
    short = summarize(text=page.output("text"))
    short >> publish(summary=short.output("summary"))


spec = ajs.build(my_module)  # ajs.JobSpec; spec.version is "sha256:..."
```

- **Inputs.** Inside a job body, calling a task records a node instead of
  running it. Pass every argument as a keyword argument: a JSON literal,
  `ajs.job_input("field")`, or `node.output("name")`. Binding an output adds
  the dependency for you.
- **Dependencies.** `a >> b`, `a << b`, `a >> [b, c]` and `[a, b] >> c`.
- **Conditions.** `a.when("output", equals=...) >> b`, or `not_equals=`, `in_=[...]`,
  `is_true=True`, `is_false=True`. When a condition is false, `b` is skipped,
  and so is everything that depends on it.
- **Fan-out.** `task.map(over=..., item="param", max_parallel=4, **inputs)` runs the
  task once per item of a list (a literal, a job input or an upstream output).
  A task bound to the mapped output gets a list in item order; with an empty
  list it gets `[]`.
- **Schedule.** `ajs.Schedule("0 6 * * *", timezone="UTC", overlap="skip")`, or just a
  cron string. `overlap` says what happens when a run is due while the last scheduled
  run is still running: `"skip"` (the default), `"buffer_one"` or `"allow_all"`.
  Scheduled runs start with empty inputs.
- **Approval.** `review = ajs.approval("review", message="Publish?", wait=timedelta(days=2))`.
  It has the outputs `approved` (boolean) and `comment` (string).
- **Idempotency.** Tasks run at least once. `"idempotent"` is the default, except
  for tool tasks, which must choose. `"not_idempotent"` tasks are never retried.
  `"keyed"` tasks get a key built from `{run_id}`, `{task_id}`, `{item_index}`
  and `{input.<name>}`.
- **Reusing a task.** `fetch.with_id("fetch_backup")(url=...)` uses the same function
  under another id.

Calling a task outside a job body runs its function, so you can unit-test it.

## The job-body contract

`ajs.build` runs each job body to record the graph. A body must only declare
tasks and how they connect. It must not do I/O, read the clock or use
randomness. Task functions are never called while building, and building
makes no network calls and writes no files. Task functions must be defined at
module level, so that workers can import them as `module:qualname`.

## Versions

`spec.version` is `"sha256:"` followed by the hex SHA-256 of the spec's
[RFC 8785](https://www.rfc-editor.org/rfc/rfc8785) canonical JSON. The version
field itself and default values are left out of the hash. The Go service
computes the same hash (`internal/jobspec`), so the same code always gets the
same version. The `function` field holds the import path (`module:qualname`),
so importing a job's module under another name changes its version.

All numbers are IEEE doubles. Integers above 2**53, NaN and infinity are
rejected.

## Running tasks

`ajs worker <module>` (also `python -m ajs worker` or `ajs-worker`) runs the
task functions of every job in a module as Temporal activities:

```bash
export AJS_API_URL=http://127.0.0.1:8080 AJS_API_TOKEN=ajs_...   # scope run
export TEMPORAL_ADDRESS=127.0.0.1:7233
ajs worker my_jobs.daily
```

- **Task queues.** For each job, the worker asks the API for the job's task
  queue (`WorkerService/GetTaskQueue`), so it serves the jobs of its token's
  namespace. `--task-queue` polls one given queue instead.
- **Arguments and outputs.** A task function is called with its arguments
  by name: job inputs and the outputs of upstream tasks (a list, in item
  order, from a fan-out task). It returns a dict of outputs, or None. Outputs
  must be JSON-serialisable and at most `AJS_MAX_OUTPUT_BYTES` (default
  256 KiB) as JSON; otherwise the task fails with `InvalidOutput` or
  `OutputTooLarge`, without retry. Store large data elsewhere and return a
  reference to it. Sync functions run in a thread; `async def` functions run
  on the worker's event loop.
- **Errors.** An exception fails the attempt with the exception's class name
  as error type and `<type>: <message>` as the error in the run index. List a
  class name in `RetryPolicy(non_retryable_errors=[...])` to fail without retry.
- **Heartbeats.** When a task has a `heartbeat` timeout, the worker
  heartbeats for it every quarter of that timeout while the function runs,
  so long tasks stay alive. `ajs.current_task().heartbeat(details)` reports
  progress. A cancel arrives through heartbeats: an `async` task is
  cancelled, and a sync task sees `ajs.current_task().cancelled` set.
- **Idempotency.** Tasks run at least once.
  `ajs.current_task().idempotency_key` is the same on every attempt: the
  resolved key of a `keyed` task, otherwise `<run id>:<task id>`, plus
  `:<item index>` for a fan-out item. Pass it to the systems your task
  changes. `not_idempotent` tasks are never retried.
- **Logs.** Everything logged while a task runs (with
  `ajs.current_task().logger` or any other logger) is stored with the task
  attempt through the API (`RunService/ListTaskLogs` reads it). Lines are
  sent in batches from a bounded buffer (10 000 lines, 8 MiB; the oldest are
  dropped first and a "dropped N log lines" line takes their place; at most
  1 000 ended task attempts keep unsent lines). Heartbeats go on while a
  task waits for its lines. A task
  waits at most `AJS_LOG_FLUSH_TIMEOUT` (default 2 s) for its lines when it
  ends, and the worker at most 5 s at shutdown. Logging never fails a task.
  Do not log secrets.

| Variable | Default | Meaning |
|----------|---------|---------|
| `AJS_API_URL` | (required unless `--task-queue`) | API base URL |
| `AJS_API_TOKEN` | (required with `AJS_API_URL`) | Token with scope `run`; never logged |
| `TEMPORAL_ADDRESS` | `localhost:7233` | Temporal frontend |
| `TEMPORAL_NAMESPACE` | `default` | Temporal namespace |
| `AJS_MAX_CONCURRENT_TASKS` | `16` | Tasks run at once, per task queue |
| `AJS_MAX_OUTPUT_BYTES` | `262144` | Largest task output (JSON bytes) |
| `AJS_LOG_FLUSH_TIMEOUT` | `2s` | How long a finished task waits for its logs to be sent |
| `LOG_LEVEL` | `info` | Level of the worker's own logs and of task logs |

The Python `ajs` command only has `worker` and `spec`. The Go `ajs` command
line (`cmd/ajs`) is a separate tool for tokens and, later, deploy and runs.

## End-to-end test

`make e2e-jobs` starts the compose stack on Docker-assigned ports, starts the
worker with a token, deploys the jobs in `examples/e2e.py` and checks their
runs through the API (`deploy/e2e_check.py`): `e2e_ok` succeeds with the
expected outputs and logs, and `e2e_fail` fails after two attempts with the
task's error in the run index.
