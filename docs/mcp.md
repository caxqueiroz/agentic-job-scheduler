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
| `describe_job` | One job version: tasks and dependencies, full spec, and `input_schema` | read |
| `start_run` | Start a run with inputs checked against the input schema. Not idempotent: each call starts a run | run |
| `get_run` | A run with its status, inputs, error, every task attempt and its approval steps (status, who decided, when, comment) | read |
| `list_runs` | Runs, newest first, filtered by job, status and creation time, paged | read |
| `cancel_run` | Ask for a run to be cancelled | run |
| `explain_failure` | Run error, plus each failed task's classified error (`timeout`, `rate_limit`, `tool_error`, `model_refusal`, `invalid_output`, `code_exception`, `cancelled`), attempt history and suggested next steps, with secrets redacted. `source` is `classified` | read |
| `get_task_logs` | Log lines of one task attempt, oldest first, paged | read |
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
when the job declares no input schema.

Inputs are checked against each tool's JSON Schema before anything is sent
to the API: IDs are UUIDs, page sizes are 1 to 500, statuses are one of
`pending`, `running`, `cancelling`, `succeeded`, `failed` or `cancelled`,
and times are RFC 3339. Unknown fields are refused.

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
