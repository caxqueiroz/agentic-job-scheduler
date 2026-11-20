# ajs — Python SDK

Python SDK for the Agentic Job Scheduler. It defines jobs and builds their
job spec (`proto/ajs/v1/jobspec.proto`). A later ticket adds the Temporal
task worker.

```bash
uv sync                  # create .venv with dev tools
uv run pytest            # tests
uv run ruff check .      # lint
uv run ruff format .     # format
uv run mypy src          # type check
uv run ajs-worker        # placeholder worker: logs and waits for SIGTERM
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
