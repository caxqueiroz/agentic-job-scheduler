# Running locally

The local stack runs in Docker Compose: Postgres, Temporal (and its UI), the
API, the orchestrator, the MCP server, a Python worker with the example
jobs, the synthetic tool the `flaky_tool` example calls, the failure
explainer and the UI. Every port is bound to 127.0.0.1. The credentials in
`deploy/compose.yaml` are local defaults, not secrets.

You need Docker with Compose v2, Go (the version in `go.mod`) for the `ajs`
command line, and [uv](https://docs.astral.sh/uv/) for the Python SDK.

## Start it

```bash
make dev     # build and start everything in the background
make logs    # follow the logs
make down    # stop it; the database volume is kept
             # (docker compose -f deploy/compose.yaml down -v removes it)
```

| Service | URL |
|---------|-----|
| UI | http://127.0.0.1:3000 |
| API | http://127.0.0.1:8080 (`/healthz`; see [api.md](api.md)) |
| API metrics | http://127.0.0.1:9090/metrics |
| Orchestrator | http://127.0.0.1:8081/healthz |
| Orchestrator metrics | http://127.0.0.1:9091/metrics |
| Python worker metrics | http://127.0.0.1:9092/metrics |
| MCP server | http://127.0.0.1:8082/mcp (see [mcp.md](mcp.md)) |
| Synthetic inventory tool | http://127.0.0.1:8099/healthz |
| Temporal UI | http://127.0.0.1:8233 |
| Temporal frontend (gRPC) | 127.0.0.1:7233 |
| Postgres | 127.0.0.1:5432 (user, password and database `ajs`) |

## The first token

Every call needs a token. Mint the first admin token of a namespace
straight into Postgres:

```bash
docker compose -f deploy/compose.yaml run --rm ajs token create \
  --bootstrap --namespace default --name me --scopes admin
export AJS_TOKEN=ajs_...   # the token printed above
```

The Python worker needs a token of the namespace whose jobs it serves (scope
`run`); it restarts until it has one:

```bash
AJS_API_TOKEN="$AJS_TOKEN" docker compose -f deploy/compose.yaml up -d python-worker
```

It serves every example module (`examples.research`,
`examples.approval_pipeline`, `examples.scheduled`, `examples.flaky`, `examples.client_reports`, `examples.catalogue` and the
SDK's `examples.e2e`), with the stub language model provider and the
synthetic prices in `examples/prices.json`.

## Deploy and run an example

```bash
make build                       # bin/api, bin/orchestrator, bin/mcp, bin/ajs
export AJS_PYTHON="uv run --project sdk/python python"
bin/ajs deploy examples.research --code-ref local/python-worker:examples
bin/ajs run research --input '{"topic": "tides", "sources": ["a", "b", "c"]}' --wait
bin/ajs status RUN_ID            # every attempt, outputs, tokens and cost
bin/ajs logs RUN_ID --task note --item 1
```

Run `ajs` from the repository root, so the SDK finds the `examples`
package. See [examples/README.md](../examples/README.md) for the other
examples, [cli.md](cli.md) for every command and [writing-jobs.md](writing-jobs.md)
for writing your own.

Sign in to the UI at http://127.0.0.1:3000 with a token that has scope
`read` to follow the runs, their graph, logs and failures.

### The UI

The UI is a React app on Chakra UI v3 with an Airflow-style layout: a
sidebar for Home, Jobs, Runs, Schedules and Calendars, and a header with the
namespace, the token's name, the search and the theme toggle. On a phone the sidebar becomes a drawer behind
the "Menu" button.

- **Home** (`/`, where sign-in lands) is the state of the system at a
  glance. Health tiles show one part each as an icon and a word:
  - *API* and *Postgres* answer this page's own calls.
  - *Temporal* is the server the workflows run on; *Orchestrator* is the
    process that runs them.
  - *Workers* is OK when every active job (one with a pending or running run,
    or a run scheduled within 1 hour) has a Python worker polling its task
    queue; the jobs without one are listed. Down means none do.
  - *Run reconciler*, *Schedule reconciler* and *Slack alerts* show the time
    of their last good pass; they turn amber when it is late and red when it
    is very late (see [deploying.md](deploying.md#component-heartbeats)).
  Below the tiles: *Last 24 hours* (run counts, each linking to the filtered
  Runs list), *Failing now* (jobs whose latest run failed), *Late runs*,
  runs *Waiting for approval* or *for an event*, and *Next runs*.
- **Jobs** (`/jobs`) lists every job with its schedule, next run, latest
  status, a strip of recent runs (each bar links to its run) and the success
  rate over 30 days. A job that never ran shows "No runs yet". With scope
  `run` you can pause or resume a schedule with the Active switch.
- **A job's page** (`/jobs/<name>`, which opens its Overview) has tabs; the
  chosen version (`?version=N`) stays when you move between them:
  - *Overview*: stat tiles, "Runs per day" and "Duration" charts (each with
    a hidden data table of 30 day rows), "Recent failures", "Slowest tasks"
    and "Next runs". A job with no runs shows "No runs in the last 30 days".
  - *Grid*: the last 25 runs (up to 100) as columns and tasks as rows; a cell
    opens that task's page.
  - *Graph*: a run picker and the job's graph coloured by that run's task
    states.
  - *Runs*: the job's runs.
  - *Schedule*: the next 20 run times in the schedule's zone, and pause or
    resume with a note (scope `run`).
  - *Code*: the formatted spec with a Copy button.
  - *Versions*: a side-by-side diff of two versions (`?from=` and `?to=`).
  - *Events*: open waits, recent events (Refresh, Load more) and, for admin
    tokens only, the job's webhooks.
  Grid, Runs and Graph refresh every 5 seconds while a shown run is
  unfinished, and every 30 seconds otherwise.
- **Schedules** (`/schedules`) shows when jobs will run, in a Week or Month
  calendar (holidays marked), above an "All schedules" table. Times show in
  your browser's zone; a schedule's rule text stays in its own zone.
- **Theme:** it follows your system setting. The header toggle switches
  between light, dark and system; the choice is kept in `localStorage`
  under `ajs.colorMode`.
- **Command palette:** press Cmd+K (Ctrl+K on Windows and Linux) from any
  page to jump to a job, run or calendar. Typing a plain `k` in a text
  field never opens it.
- **Times** show in your browser's time zone; hover for UTC.
- **Size:** `npm run size` in `ui/` builds and fails if the JS and CSS that
  the first page load needs go over 500 KB gzip. Pages load on demand.

## Agents

Point an MCP client at http://127.0.0.1:8082/mcp with a bearer token (for
example `ajs token create --name my-agent --scopes read,run,approve`). The
walk-through in [mcp.md](mcp.md#a-walk-through-with-the-examples) starts the
examples, approves a step and explains a failure.

## Slack alerts

Alerts are off in the stack: the API has no `AJS_SECRET_KEY`. The stack
already runs a fake Slack, `fake-slack`, which stores every post it gets
(`GET http://127.0.0.1:8098/messages` lists them), and the API already has
`AJS_UI_URL: http://localhost:3000` for the run links. To try alerts, give
the API the test key and point it at the fake Slack in a compose override,
so nothing reaches Slack:

```yaml
# deploy/compose.slack.yaml
services:
  api:
    environment:
      # The test key of compose.test.yaml (base64 of 32 bytes of 0x01), not a secret.
      AJS_SECRET_KEY: AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=
      AJS_SLACK_URL_OVERRIDE: http://fake-slack:8098
```

Always set both: with a key but no override, alerts go to the real
webhook. Then:

```bash
docker compose -f deploy/compose.yaml -f deploy/compose.slack.yaml up -d api
echo https://hooks.slack.com/services/T0000/B0000/XXXXXXXX | bin/ajs notifications slack set
bin/ajs notifications test
curl -s http://127.0.0.1:8098/messages
```

The URL here is synthetic. `make smoke` and `make e2e-jobs` add the same
two settings through `deploy/compose.test.yaml`. See
[deploying.md](deploying.md#slack-alerts).

## Tests on the stack

```bash
make smoke     # start the stack on Docker-assigned ports, check every service, stop it
make e2e-jobs  # ... and run every example through the API, the CLI and MCP
make e2e       # ... and the UI's Playwright flow in light, dark and phone layouts (npm ci and npm run e2e:install in ui/ first)
```

These add `deploy/compose.test.yaml`, which lets Docker pick every host
port, and use a unique compose project name, so several runs can share a
machine. `make e2e-jobs` builds `ajs` on the host and runs the SDK with uv;
it takes a few minutes, because it waits for a run of the `digest` schedule.
