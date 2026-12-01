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

The UI is a React app on Chakra UI v3, laid out like Airflow 3:

- **Rail.** A 64 px rail on the left holds Home, Jobs, Runs, Schedules and
  Calendars. Docs (when the build sets `VITE_DOCS_URL`) and User are pinned
  to the bottom. User opens a menu with the namespace, the token's name and
  scopes, the theme (light, dark or system) and Sign out. On a phone the rail
  is hidden; the "Menu" button opens the same items in a drawer.
- **Top bar.** Each page's breadcrumbs ("Job / digest", "Run / 2026-12-01
  09:00:00", "Task / fetch") sit on the left. On the right are "Search ⌘K"
  and, on a job's page, the "▷ Trigger" button.
- **States** are a solid colour, an icon and a word: succeeded, failed,
  running, queued, waiting, cancelled, skipped, retrying and upstream failed.
  Colour is never the only signal.
- **Schedules are words** ("Every Monday at 09:00 (UTC)", "Weekdays at
  09:00, business days only"). The raw cron is shown only on a job's Code
  tab and in the Cron row of its Details tab.

The pages:

- **Home** (`/`, where sign-in lands) is the system at a glance:
  - A banner lists any calendar coverage warnings.
  - Four KPI cards each link to the list behind their number: *Failed jobs*,
    *Running now*, *Scheduled jobs* (active and paused), and *Success rate
    (24 h)* with hourly bars.
  - *Runs over time* is a chart by state, over 1 hour to 30 days. *Run
    states* gives the counts for the same range.
  - *Health* has one row per component, each with a word (OK, Degraded,
    Down, Off or Unknown) and a detail:
    - *API* and *Postgres* answer this page's own calls.
    - *Temporal* is the server the workflows run on, and *Orchestrator* is
      the process that runs them.
    - *Run reconciler*, *Schedule reconciler* and *Slack alerts* show the
      time of their last good pass (see
      [deploying.md](deploying.md#component-heartbeats)).
    - The *Workers* bar is the share of active jobs (a pending or running
      run, or a run scheduled within 1 hour) that have a Python worker
      polling. The jobs without one are listed.
  - *Needs attention* lists failed jobs, late runs and runs waiting for an
    approval or an event. *Upcoming* lists each scheduled job once, at its
    next run, grouped by day.
- **Jobs** (`/jobs`) shows one card per job:
  - The name, the Active switch (scope `run`) and "▷ Trigger" are in the
    header.
  - Below them are the schedule in words, the latest run with its state, the
    next run and bars for the recent runs (each bar links to its run).
  - Quick filters (Failed, Running, Succeeded, Paused, Scheduled), a sort and
    a search sit above the cards. The list icon switches to a table.
- **A job's page** (`/jobs/<name>`) has two panes, which you can resize by
  dragging the divider or with the arrow keys:
  - **The left pane** has a Grid | Graph toggle (`?pane=grid|graph`) and
    Options (how many runs).
    - *Grid* puts a duration bar per run above one row of state squares per
      task. A square opens that task in its run.
    - *Graph* has a run picker and the job's graph, coloured by that run's
      task states, with zoom controls and a minimap.
    - The old links `/jobs/<name>/grid` and `/jobs/<name>/graph` open this
      view.
  - **The right pane** starts with a header card: the name, the pause
    switch, and the schedule, latest run, next run, calendar and latest
    version. Below it are the tabs:
    - *Overview*: failed runs and failed tasks with sparklines, the last 10
      runs, stat tiles, "Runs per day" and "Duration" charts, recent
      failures, the slowest tasks and the next runs.
    - *Runs*: the job's runs.
    - *Schedule*: the next run times in the schedule's zone, and pause or
      resume with a note (scope `run`).
    - *Events*: Send event (scope `run`), open waits, recent events, and the
      job's webhooks for admin tokens.
    - *Code*: the formatted spec with a Copy button.
    - *Versions*: a side-by-side diff of two versions (`?from=` and `?to=`).
    - *Details*: the version, code ref, spec digest, cron, time zone and
      input schema.
  - The chosen version (`?version=N`) and the left pane stay when you switch
    tabs.
- **Trigger** opens the "Trigger job" dialog. It builds a form from the
  job's input schema and has a version under "Advanced options". It starts
  a manual run and opens it. It needs scope `run`; without it the button is
  disabled and says why.
- **A run's page** (`/runs/<id>`) also has two panes:
  - **The left pane** is Graph, Grid or Gantt (`?pane=`). The Gantt shows
    each attempt as a bar and the wait before a retry as a hatched gap.
  - **The right pane** has the run's start time and state, Cancel run or
    Retry run, and facts (trigger, start, finish, duration, version).
    - A failed run gets a "Why it failed" card with next steps and "Retry
      from <task>".
    - The tabs are *Task runs*, *Events* (approvals and event waits) and
      *Details* (IDs, cost and inputs).
  - The page refreshes every 5 seconds while the run is unfinished.
- **A task** (`/runs/<id>/tasks/<task>`, opened from the graph, the grid or
  the task table) replaces the right pane:
  - Its actions are *Retry from this task* (on a run that finished without
    succeeding), *Approve* or *Reject* with a comment, and *Send event* for
    the event it waits for.
  - Its tabs are *Logs*, *Attempts*, *Inputs and outputs*, *Error* and
    *Usage*. Logs are numbered lines, `[time] LEVEL - message`, with a
    Level filter (that level and above), an Attempt filter and Full screen.
    Lines appear while the task runs.
- **Runs** (`/runs`) lists every run. Its filters apply at once: the job,
  State and Trigger menus, a time range, Late, and Clear filters. It pages
  with Newer and Older.
- **Schedules** (`/schedules`) opens on a 14-day Timeline, with one row per
  schedule and a dot per run. Holidays are hatched and weekends grey. Week
  and Month views (`?view=week|month`) show the same runs as a calendar.
  "All schedules" has a card per job with its state, description, calendar
  and next 3 runs. Times show in your browser's zone.
- **Insights** (`/insights`) shows how the stack has been doing over a
  range (Range menu: 7, 30 or 90 days, 12 months or a custom from and to;
  Job menu: one job or all). The range and job are kept in the URL
  (`?range=30d&job=...`).
  - *Trends*: Runs, Late runs and Cost as bar charts; Success rate and
    Duration (p50 and p95 of succeeded runs) as line charts. A bar, or a
    point on a line, opens the runs behind it.
  - *Failure patterns*: failures by job and day (by week for long ranges),
    by hour of the week, a month calendar and by cause. A job-and-day cell,
    a calendar day or a cause bar with failures is a link to `/runs`
    filtered to the failed runs behind it (an unknown cause opens
    `class=unspecified`). The hour-of-week cells only show their count on
    hover: `/runs` has no hour filter.
    Causes come from a background classifier in the API
    (`AJS_FAILURE_CLASSIFIER_INTERVAL`, 30s by default; the e2e stack uses
    2s), so a fresh failure shows "N still being classified" for a moment.
  - *Leaderboards*: Top failing, Slowest, Getting slower and Most expensive
    jobs, and the slowest and most expensive tasks.
- **Calendars** (`/calendars`) has a card per business calendar: a year
  heatmap, the business-day and holiday counts, the next holiday, and the
  jobs that use it. A calendar's page has a full year heatmap, the
  upcoming holidays and, for admin tokens, the weekend and holiday editors.
- **Admin** (`/admin/tokens`, `/admin/webhooks`, `/admin/slack`,
  `/admin/about`) needs a token with scope `admin`. With any other token
  every tab says "Needs an admin token" and makes no admin call. It has
  four tabs:
  - *Tokens*: the namespace's API tokens with their scopes, creation and
    last use. "New token" asks for a name and scopes, then shows the
    secret once, in a box with a Copy button; it is gone when you close the
    dialog. "Show revoked" adds revoked tokens. Revoke asks first, and
    revoking the token you are signed in with signs you out.
  - *Webhooks*: every run and event webhook with its path, creation and last
    use. "New webhook" picks a job and, optionally, an event name; the
    secret is shown once. A job has one run webhook, so creating another
    replaces it, and the dialog says so first. Delete asks first.
  - *Slack*: whether Slack alerts are on, the host they post to, which
    alerts and which jobs. Set the webhook URL, pick at least one alert
    and optionally some jobs; the URL is never shown again. "Send test"
    posts a test message and shows what Slack answered; "Remove" asks first
    and turns the alerts off. See [Slack alerts](#slack-alerts).
  - *About*: the API version, the health of each component, how many
    active jobs have workers polling, and the task queue of each job.
- **Theme:** it follows your system setting. You can choose light, dark or
  system in the User menu; the choice is kept in `localStorage` under
  `ajs.colorMode`.
- **Command palette:** press Cmd+K (Ctrl+K on Windows and Linux) from any
  page to jump to a job, run or calendar. Typing a plain `k` in a text
  field never opens it.
- **Times** show as `YYYY-MM-DD HH:mm:ss` in your browser's time zone;
  hover for UTC (and, for a schedule's next runs, the job's zone). The
  Schedule tab also lists the next runs in the schedule's own zone.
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
