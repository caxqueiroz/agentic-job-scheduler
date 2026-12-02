# Example jobs

Jobs that show how the scheduler is meant to be used. All data is
synthetic. With the stub language model provider (the default) nothing
leaves the machine.

| Module | Job | What it shows |
|--------|-----|---------------|
| [`research.py`](research.py) | `research` | A research agent: one `llm` task per source (fan-out, at most two at a time), a summary over every note, and token use and cost per attempt and per run |
| [`approval_pipeline.py`](approval_pipeline.py) | `approval_pipeline` | A human approval step: the run waits until someone approves (then `publish` runs) or rejects (then `notify` runs) |
| [`scheduled.py`](scheduled.py) | `digest` | A cron schedule (every minute, so a run comes soon after a deploy) |
| [`catalogue.py`](catalogue.py) | `catalogue` | `late_after`: a run still going two hours after its scheduled time is flagged late, on a business-day calendar (`ajs calendar create br` first); `delay_seconds` makes a run slow |
| [`flaky.py`](flaky.py) | `flaky_tool` | A `tool` task with a flaky HTTP tool: retries, a failure classified `tool_error`, and retry from a task that reuses the upstream task's outputs |

Other files:

- [`flaky_tool_server.py`](flaky_tool_server.py): the synthetic inventory
  tool `flaky_tool` calls. It fails the first `fail_first` calls of each
  idempotency key, or every call in `mode: "broken"` until its SKU is
  healed with `POST /heal`.
- [`tools.json`](tools.json): the worker's `AJS_TOOLS_FILE`, declaring that
  tool at `http://flaky-tool:8099/lookup` (the compose service).
- [`prices.json`](prices.json): the worker's `AJS_LLM_PRICES_FILE`, a
  synthetic price of 3.00 and 15.00 USD per million input and output tokens
  for `stub-model`.

`examples` is a namespace package (no `__init__.py`): the SDK's small
snippets in `sdk/python/examples` are its other portion. The worker image
(`deploy/python-worker.Dockerfile`) copies both to `/app/examples`.

## Run them

Start the stack and the worker as in [docs/running-locally.md](../docs/running-locally.md),
then, with an admin token in `$AJS_TOKEN` and from the repository root:

```bash
export AJS_PYTHON="uv run --project sdk/python python" AJS_CODE_REF=local/python-worker:examples
bin/ajs deploy examples.research
bin/ajs run research --input '{"topic": "tides", "sources": ["source a", "source b"]}' --wait

bin/ajs deploy examples.approval_pipeline
bin/ajs run approval_pipeline --input '{"title": "May release"}'
bin/ajs approve RUN_ID review --comment "looks right"

bin/ajs deploy examples.flaky
bin/ajs run flaky_tool --input '{"sku": "SKU-1", "quantity": 2, "fail_first": 2, "mode": "flaky"}' --wait
bin/ajs run flaky_tool --input '{"sku": "SKU-2", "quantity": 1, "fail_first": 0, "mode": "broken"}' --wait
bin/ajs explain RUN_ID
```

Deploying `examples.scheduled` starts a run every minute until you pause
the schedule (`ScheduleService/PauseSchedule`, scope `run`) or deploy a
version without one; use a real cron such as `"0 6 * * MON-FRI"` for your
own jobs.

## Tests

- `sdk/python/tests/test_examples.py`: every example builds, its graph has
  the shape described above, and the tool server behaves as documented.
- `make e2e-jobs` (and CI's stack job) runs every example through the API,
  the `ajs` command line and the MCP server on the local stack
  (`deploy/e2e_examples.py`): outputs, exact costs, approve and reject, the
  failure explanation, retry from a task, a run started by a webhook, a
  late run (the suite sets `late_after` to 2 s and starts a slow run), and a
  scheduled run (the suite triggers the schedule with the Temporal CLI
  rather than wait for its cron).
