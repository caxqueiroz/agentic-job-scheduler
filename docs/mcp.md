# MCP server

`cmd/mcp` lets AI agents use the scheduler over the
[Model Context Protocol](https://modelcontextprotocol.io). It is built on the
official Go SDK (`github.com/modelcontextprotocol/go-sdk`). It is a client of
the [API](api.md) and keeps no state of its own. Every tool call and resource
read goes to the API with the caller's API token, so the API's namespace and
scope rules apply unchanged.

## Transports and authentication

| Transport | How to start | Token |
|-----------|--------------|-------|
| Streamable HTTP (default) | `AJS_MCP_TRANSPORT=http`, served at `http://HOST:PORT/mcp` (port 8082 by default; `/healthz` too) | `Authorization: Bearer ajs_...` on every request. A missing, malformed, unknown or revoked token gets HTTP 401. A session is bound to the token that opened it. |
| stdio | `AJS_MCP_TRANSPORT=stdio` | `AJS_TOKEN=ajs_...`, fixed for the process. The server refuses to start without it. Logs go to stderr. |

`AJS_API_URL` is the API base URL (default `http://localhost:8080`; in
`deploy/compose.yaml` it is `http://api:8080`).

Mint a token for an agent with only the scopes it needs, e.g. read and run
(with an admin token of the namespace in `$AJS_TOKEN`):

```bash
ajs token create --name my-agent --scopes read,run
```

An MCP client configuration for stdio:

```json
{
  "mcpServers": {
    "ajs": {
      "command": "/path/to/bin/mcp",
      "env": {
        "AJS_MCP_TRANSPORT": "stdio",
        "AJS_API_URL": "http://127.0.0.1:8080",
        "AJS_TOKEN": "ajs_..."
      }
    }
  }
}
```

For HTTP, point the client at `http://127.0.0.1:8082/mcp` and configure the
bearer header.

## Tools

| Tool | What it does | Scope |
|------|--------------|-------|
| `list_jobs` | Jobs in the namespace with their latest version, paged | read |
| `describe_job` | One job version: tasks and dependencies, full spec, `input_schema`, and the job's current schedule | read |
| `start_run` | Start a run with inputs checked against the input schema. Not idempotent: each call starts a run | run |
| `get_run` | A run with its status, trigger, inputs and error; every task attempt with its status, error, outputs, model and token use and cost (and `reused_from_run_id` for a task reused by a retry); the run's total `usage`; its approval steps (status, who decided, when, comment) and its `late` flag and `late_by` (`40 min`) when it went past the job's `late_after`; its event waits (`event_waits`: task, event name, status, window start, deadline, and the event's ID and time once received, plus the text `waiting for event month_end_close since 10:00, times out at 20:00` while waiting) | read |
| `list_runs` | Runs, newest first, filtered by job, status, creation time and `late` (only late runs), paged | read |
| `cancel_run` | Ask for a run to be cancelled | run |
| `retry_run` | Start a new run that retries a failed or cancelled run with the same job version and inputs: the whole job, or from `from_task_id`, reusing the tasks that succeeded upstream of it. The new run has `retry_of_run_id` (and `retry_from_task_id`) and `trigger: "agent"`. Not idempotent: each call starts a run | run |
| `explain_failure` | Run error, plus each failed task's classified error (`timeout`, `rate_limit`, `tool_error`, `model_refusal`, `invalid_output`, `code_exception`, `event_not_received`, `cancelled`), attempt history and suggested next steps, with secrets redacted. `source` is `classified` | read |
| `get_task_logs` | Log lines of one task attempt, oldest first, paged | read |
| `send_event` | Send a named event, with an optional JSON body, to the runs of a job that wait for it. Returns the stored `event_id` and `delivered_to`, the IDs of the runs that got it (empty when none was waiting) | run |
| `approve` | Approve a waiting approval step, with an optional comment | approve |
| `reject` | Reject a waiting approval step with a reason | approve |

### Task logs

`get_task_logs` takes a `task_id` as `get_run` shows it: `fetch`, or
`fetch[2]` for item 2 of a fan-out task. Without `attempt` it reads the
latest attempt recorded for that task. A task with no attempts gets
`not_found`. `limit` is 1 to 500 lines (default 200). Each line has `seq`,
`time`, `level` (`debug`, `info`, `warning` or `error`) and `message`.

When `next_page_token` is present, call again with the same `run_id` and
`task_id` and the token as `page_token`. The token keeps the attempt the
first page used. If a retry starts between calls, the next pages still come
from that attempt, so no lines are skipped. Passing a different `attempt`
together with a token gets `invalid_argument`.

### Event waits

A run that waits for an event (`ajs.wait_for_event`) shows it in `get_run`
under `event_waits`, with status `waiting` until the event arrives, the
deadline passes (`timed_out`) or the run stops (`cancelled`). `send_event`
`{"job_name": "client_reports", "name": "month_end_close", "body":
{"period": "2026-11"}}` stores the event and signals every run of that job
that is waiting for the name; the waiting task gets `event_id`,
`received_at` and `body`. The name matches `^[a-z][a-z0-9_]{0,62}$` and the
body is any JSON value of at most 64 KiB. With no run waiting, the event is
still stored and counts for waits that accept it (`accept_since`). The tool
is not idempotent: each call stores a new event.

### Approvals

`approve` and `reject` act on an approval step whose status in `get_run` is
`waiting`. A step that is decided, timed out or cancelled, or a finished
run, gets `failed_precondition`. An unknown step gets `not_found`. The
reject `reason` is recorded as the decision's comment. Comments and reasons
are at most 2000 characters and 4096 bytes.

The API records the name and ID of the caller's API token as the decider.
The tools return a `request_id` once the decision is submitted. The run's
workflow applies the first decision it receives, so read the outcome,
`decided_by` and `decided_at` from `get_run`.

Over HTTP, the server checks each bearer token with `AuthService.WhoAmI`. A
valid token without read (e.g. only run) is still accepted; the API then
checks its scopes on each call.

`describe_job` returns `input_schema` exactly as deployed: an object
(including `{}`), or the boolean schemas `true` and `false`. It is absent only
when the job declares no input schema. When the job has a schedule,
`schedule` gives the rule in words, the next run times and, when the
calendar's holiday list is about to run out, a `coverage_warning`.

Inputs are checked against each tool's JSON Schema before anything is sent
to the API: IDs are UUIDs, page sizes are 1 to 500, statuses are one of
`pending`, `running`, `cancelling`, `succeeded`, `failed` or `cancelled`,
and times are RFC 3339. Unknown fields are refused.

### Costs

A task attempt that called a language model has `usage`: `input_tokens`,
`output_tokens`, `cost_pusd` (pico-USD, 1e-12 USD, exact), `cost_usd` (the
same amount as a decimal string) and `cost_complete` (false when a model had
no configured price). `get_run`'s top-level `usage` is the total over every
attempt, failed ones included. Attempts and runs that called no model have
no `usage`.

## A walk-through with the examples

An agent with a token holding `read`, `run` and `approve`, in a namespace
where the [examples](../examples/README.md) are deployed, can do this. Each
step is one `tools/call`; arguments are shown as JSON.

1. **Find a job and its inputs.** `list_jobs {}` lists `research`,
   `approval_pipeline`, `digest` and `flaky_tool`. `describe_job
   {"job_name": "research"}` shows the tasks `note` (a fan-out over
   `sources`), `summary` (depends on `note`) and `report`, and the
   `input_schema`: `topic` and `sources` are required.
2. **Start a run and follow it.** `start_run {"job_name": "research",
   "inputs": {"topic": "tides", "sources": ["a", "b", "c"]}}` returns the run
   with `trigger: "agent"`. Call `get_run {"run_id": ...}` until `status` is
   `succeeded`, `failed` or `cancelled`. The task attempts `note[0]` to
   `note[2]` and `summary` have `outputs` and `usage`; `report`'s outputs
   hold the summary; the run's `usage` is the total cost.
3. **Read what a task logged.** `get_task_logs {"run_id": ...,
   "task_id": "note[1]"}`.
4. **Decide an approval.** `start_run {"job_name": "approval_pipeline",
   "inputs": {"title": "May release"}}`, then `get_run` until `approvals`
   has `review` with status `waiting` (its `message` says what is asked).
   `approve {"run_id": ..., "task_id": "review", "comment": "checked"}`, or
   `reject {"run_id": ..., "task_id": "review", "reason": "needs a date"}`.
   `get_run` then shows who decided, and `publish` (approved) or `notify`
   (rejected) running.
5. **Explain a failure.** `start_run {"job_name": "flaky_tool", "inputs":
   {"sku": "SKU-2", "quantity": 1, "fail_first": 0, "mode": "broken"}}`
   fails after three attempts of `lookup`. `explain_failure {"run_id": ...}`
   returns `classification: "tool_error"`, the failed task `lookup` with its
   three attempts and the suggested next steps. With `"mode": "flaky"` and
   `"fail_first": 2` the same job succeeds on the third attempt, and
   `get_run` shows the two failed attempts before it.

6. **Retry it.** `retry_run {"run_id": ...}` runs the whole job again;
   `retry_run {"run_id": ..., "from_task_id": "lookup"}` reuses
   `prepare_order`'s outputs and runs only `lookup` again. A retry
   from a task needs the failed run's history in Temporal; once that is
   gone the call fails with `failed_precondition`, and a retry without
   `from_task_id` still works. Follow the new run with `get_run`.

## Errors

A tool error is an MCP tool result with `isError` set. Its text starts with
a stable code, then `: ` and a message:

| Code | Meaning |
|------|---------|
| `invalid_argument` | The input fails the schema or the job's input schema |
| `not_found` | No such job, run, task or approval step in the token's namespace |
| `permission_denied` | The token lacks the scope the tool needs |
| `unauthenticated` | No token, or an unknown or revoked one |
| `failed_precondition` | The request conflicts with the current state, e.g. an approval step that is not waiting |
| `unavailable` | The API cannot be reached; retry later |
| `not_available` | The tool exists but this version of the scheduler cannot do it yet; do not retry |
| `internal` | Unexpected server error |

Go callers can use `mcpserver.ParseToolError` and
`errors.Is(err, mcpserver.ErrNotAvailable)`.

## Resources

Resources are read-only JSON, need scope read, and only show the token's
namespace.

| URI | Content |
|-----|---------|
| `ajs://jobs` | First page of jobs (as `list_jobs`) |
| `ajs://runs` | The 50 most recent runs (as `list_runs`) |
| `ajs://jobs/{job_name}` | Latest version of a job (as `describe_job`) |
| `ajs://runs/{run_id}` | A run with its task attempts (as `get_run`) |
