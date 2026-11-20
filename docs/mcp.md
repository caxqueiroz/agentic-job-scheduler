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
| `get_run` | A run with its status, inputs, error and every task attempt | read |
| `list_runs` | Runs, newest first, filtered by job, status and creation time, paged | read |
| `cancel_run` | Ask for a run to be cancelled | run |
| `explain_failure` | Run error, plus each failed task's classified error (`timeout`, `rate_limit`, `tool_error`, `model_refusal`, `invalid_output`, `code_exception`, `cancelled`), attempt history and suggested next steps, with secrets redacted. `source` is `classified` | read |
| `get_task_logs` | Log lines of one task attempt. **Not available yet** (needs AJS-05) | read |
| `approve` | Approve a waiting approval step. **Not available yet** (needs AJS-07) | approve (for now also read) |
| `reject` | Reject a waiting approval step with a reason. **Not available yet** (needs AJS-07) | approve (for now also read) |

`get_task_logs`, `approve` and `reject` already have their final input
schemas and descriptions. They validate their input, and they answer with a
`not_available` error until the API they need exists. `get_task_logs` first
looks up the run, so a token without read, or a run in another namespace,
gets the same answer it will get once logs exist. `approve` and `reject`
first check the token and its scopes with `AuthService.WhoAmI`, so an
unknown or revoked token gets `unauthenticated` and a token without approve
(or admin) gets `permission_denied`. `WhoAmI` needs scope read, so until the
approval API exists these two tools also need read.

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
| `not_found` | No such job or run in the token's namespace |
| `permission_denied` | The token lacks the scope the tool needs |
| `unauthenticated` | No token, or an unknown or revoked one |
| `failed_precondition` | The request conflicts with the current state |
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
