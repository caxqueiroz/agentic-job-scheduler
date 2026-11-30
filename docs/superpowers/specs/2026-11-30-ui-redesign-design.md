# Web UI redesign (Airflow-style): design

Status: draft for approval. Date: 2026-11-30.

## Intent

The owner finds today's UI poor and wants one like Apache Airflow's
(<https://airflow.apache.org/docs/apache-airflow/stable/ui.html>). In their
words: "an easy way to see the jobs, see the schedules, see the failures,
understand patterns over week, month etc. Everything that Airflow shows in
the UI." Size does not matter to them.

Success: someone opening the UI can answer, without the CLI and in a few
clicks:
- is the system healthy?
- what failed, and is it still failing?
- what runs next?
- which jobs or tasks are getting slower or failing more, this week against
  last month?

## Today

- **Stack:** React 19, react-router 7 and Connect-Web. The styling is about
  500 lines of hand-written CSS with no component library.
- **Screens:** Jobs, Job, Runs, Run, Task, Calendars, and Calendar.
- **Existing views to keep:** a React Flow graph (`GraphView.tsx`), a run
  timeline (`TimelineView.tsx`), failure explanations, approvals, event
  waits, and late badges.
- **Server data:** runs (status, trigger, created/started/finished,
  late_at, retry links), task attempts (status, times, error type, usage),
  job versions (spec), schedules (rule, next run times, coverage warning),
  failure explanations (`internal/explain`), calendars, tokens, webhooks,
  events, and Slack settings (PR 5).
- **Missing on the server:**
  - aggregate queries;
  - task results for many runs at once;
  - a namespace-wide schedule list;
  - health of the parts behind the API.

## Goals

1. **App shell like Airflow 3.**
   - A left sidebar: Home, Jobs, Runs, Schedules, Insights, Calendars,
     Admin.
   - A header with the namespace and the user.
   - Light and dark theme, following the system setting with a toggle.
   - ⌘K / Ctrl+K search across jobs, runs (by ID) and pages.
2. **Home.**
   - Health of each part: API, Postgres, Temporal, orchestrator workers
     (pollers on its task queue), Python workers (pollers per namespace
     queue), the schedule reconciler, and the Slack sender.
   - Run counts by status for the last 24 h.
   - Jobs failing now (latest run failed).
   - Late runs.
   - Runs waiting for approval or an event.
   - The next 10 runs.
   - Calendar coverage warnings.
3. **Jobs list.** One row per job:
   - name;
   - schedule in words ("1st business day of the month at 10:00, America/Sao_Paulo, calendar br");
   - next run;
   - latest run status;
   - a strip of bars for the last 25 runs (height is the duration, colour
     is the status, clicking a bar opens the run);
   - success rate over 30 days;
   - a paused or active toggle.

   The list can be filtered by name, status and "has schedule". It is
   sortable, and the filters are kept in the URL.
4. **Job page, with tabs.**
   - **Overview:** success rate, runs and failures for 30 days, a duration
     trend (p50/p95), recent failures with their explanation class, the
     slowest tasks, and the next runs.
   - **Grid:** the last 25 runs (up to 100) as columns and tasks as rows. A
     cell shows the status, its tooltip shows times and attempts, and
     clicking a cell opens that task attempt.
   - **Graph:** the existing DAG view, coloured by the selected run.
   - **Runs:** a filtered table.
   - **Schedule:**
     - the rule in words;
     - the next 20 times;
     - pause and resume;
     - the calendar, with its coverage warning.
   - **Code:** the deployed job spec of the selected version, as formatted
     JSON.
   - **Versions:** the list of versions, with a side-by-side diff between
     any two.
   - **Events and webhooks:** event webhooks, recent events, and open
     waits.
5. **Run page.**
   - A header with status, trigger, times, late badge and actions.
   - Grid, Graph and Gantt views of the run's tasks. The Gantt grows from
     the current timeline: bars per attempt, with queue time and run time.
   - A task side panel holding:
     - logs, live while running;
     - attempts;
     - inputs and outputs, redacted as today;
     - the error class and explanation;
     - LLM usage.
6. **Actions** wherever they apply:
   - a trigger form that builds its fields from the job's input schema;
   - retry the run from a task;
   - cancel;
   - approve or reject;
   - send an event;
   - pause or resume a schedule.

   The UI hides or disables what the token's scopes do not allow, and says
   why.
7. **Schedules page.**
   - Every scheduled job with its rule, next run, paused state and
     calendar.
   - A week and month calendar of upcoming runs, with holidays shaded.
8. **Insights page (patterns).** A range picker (7, 30 or 90 days, 12
   months, or custom) and a job filter, with:
   - runs per day stacked by status;
   - success rate trend;
   - duration p50/p95 trend;
   - a failure heatmap of job × day;
   - a failures-by-hour-of-week heatmap, for weekly patterns;
   - a month calendar heatmap of failures;
   - failures by explanation class;
   - late runs per day;
   - the top failing jobs;
   - the slowest jobs and tasks, and the ones getting slower (this period
     against the previous one).
9. **Admin.**
   - Tokens: list, create (shown once) and revoke.
   - Run and event webhooks.
   - Calendars: the existing pages, restyled.
   - Slack settings: set, test and delete. The URL is never shown.
   - About: version and health detail.

## Non-goals

- Marking a run or task state by hand, and backfill. Both need new workflow
  behaviour, so they get their own design later.
- Editing jobs in the UI. Jobs stay code deployed with the SDK.
- A data assets view like Airflow's. There is no asset concept here.
- Sign-in changes. Token sign-in stays, and LDAP is the next project. The
  sign-in page is built so a username and password form can be added
  later.
- Copying Airflow's look pixel for pixel, or its branding. The aim is its
  information and workflow.

## Anti-goals

- **Secrets on screen:** a page that shows secrets, unredacted task data, or
  the Slack URL.
- **Unscoped data:** a query that reads another namespace's data. Every new
  query is scoped by namespace.
- **Slow pages:** a page that gets slow as history grows. Aggregates run in
  SQL over bounded ranges, never by fetching all runs into the browser.
- **Pretty but empty:** charts that look good but can't answer "what broke
  and since when". Every chart drills down to the runs behind it.
- **Lost features:** losing anything today's UI does. That covers approvals,
  event waits, late badges, failure explanations, logs, calendars and the
  Playwright e2e flow.

## Approaches

1. **Chosen: rebuild on a component library, with new aggregate APIs.**
   - Chakra UI v3, which is what Airflow 3's UI uses and comes with dark
     mode and accessible parts.
   - Apache ECharts for the charts. It is Apache-2.0 licensed and does
     heatmaps, calendars, Gantt-style bars and large series.
   - TanStack Query for fetching, caching and polling, and TanStack Table
     for the lists.
   - cmdk for the ⌘K search.
   - Keep @xyflow/react for the graph.
   - Add a read-only `InsightsService` to the API for aggregates.

   This is the only route to "everything Airflow shows", with pages that
   stay fast.
2. **Rejected: restyle today's CSS and add pages one by one.** It is
   cheaper at first, but every chart, table, theme and accessible part
   would be hand-built. It would end up as a home-grown component library
   that looks worse.
3. **Rejected: Grafana dashboards for the patterns.** No drill-down to runs,
   a second tool to run and sign in to, and it doesn't fix the job and run
   pages.

## Design

### Server: `InsightsService` (scope `read`, all namespace-scoped)

- **`GetSystemHealth`:**
  - API version.
  - Postgres reachable, with latency.
  - Temporal reachable.
  - Pollers on the orchestrator task queue and on each namespace's worker
    queue, through Temporal's DescribeTaskQueue.
  - Last successful pass of the run reconciler, the schedule reconciler and
    the Slack sender.
- **`ListJobSummaries`:** per job, the schedule in words, next run,
  paused, latest run, the last N runs (id, status, duration, created_at;
  N ≤ 100) and the success rate over a range.
- **`GetRunStats(job?, from, to, bucket)`:** with bucket set to hour, day,
  week or month, it returns per bucket the counts by status, late count,
  and duration p50 and p95. Ranges are capped at 400 days and 400 buckets.
- **`GetFailureStats(job?, from, to)`:** failures by job × day, by hour of
  week, and by explanation class.
- **`GetTaskGrid(job, runs ≤ 100)`:** tasks in DAG order, and for each run
  and task the status, attempts and times.
- **`GetTaskStats(job, from, to)`:** per task, duration p50/p95, failure
  rate and the change against the previous period.
- **`ListSchedules(from, to)`:** every job's schedule, with its run times
  in the window (at most 31 days) and the holidays of its calendar.
- New indexes go in as needed, each with an `EXPLAIN` checked in a test on
  seeded data (50k runs).
- If the explanation class is not stored per failed run today, it is
  stored when the run fails, using the existing classifier. Old runs are
  classified by a one-off backfill in the migration or on read, as the
  builder chooses.

### UI

- **Routes:**
  - `/` Home
  - `/jobs`
  - `/jobs/:name/{overview,grid,graph,runs,schedule,code,versions,events}`
  - `/runs`
  - `/runs/:id/{grid,graph,gantt}`, with `?task=` for the side panel
  - `/schedules`
  - `/insights`
  - `/calendars`, `/calendars/:name`
  - `/admin/{tokens,webhooks,slack,about}`

  Old URLs redirect.
- **State lives in the URL** (filters, range, tab, selected task), so every
  view can be linked and shared in Slack messages. Slack links stay
  `/runs/<id>`.
- **Polling:** running runs every 5 s, lists every 30 s, and nothing on
  pages about the past.
- **Status colours** are one palette in both themes, and each status also
  has an icon, so colour is never the only signal.
- **Times** show in the browser's time zone, with UTC on hover. A schedule
  shows times in its own zone.

### Quality

- Each page and component has Vitest and Testing Library tests. Each
  aggregate query is tested against seeded Postgres.
- Playwright e2e covers home, jobs, job tabs, run, trigger, retry from
  task, insights, and the admin pages, in both themes.
- Basic accessibility: keyboard navigation, focus, labels, and contrast in
  both themes.
- The production bundle is split per route, and the first load stays under
  500 KB gzip.

### Decisions from the builder check (the designer's calls)

1. **Upcoming run times are computed in Go**, not read from Temporal per
   page load.
   - Business-day schedules reuse the times the API already computes.
   - Plain cron uses a cron parser library (`robfig/cron/v3` style).
   - A test checks both against Temporal's own `NextTimes` for a set of
     rules.
   - The window is at most 31 days, with at most 200 times per schedule. A
     denser schedule is shown as "every N minutes" on the calendar.
   - The 5-time cap in `GetSchedule` is lifted to 20.
2. **The Gantt shows run time per attempt and the waits between retries.**
   It does not show queue time, which would need a new worker timestamp:
   that is out of scope, with no workflow change.
3. **Worker health is one tile per namespace**, for example "Workers: 12 of
   12 jobs have workers polling".
   - A job only counts against health when it has a pending or running
     run, or a scheduled run due within 1 h.
   - Admin > About lists every job's queue.
   - The server caches DescribeTaskQueue results for 30 s.
4. **Heartbeats go in a new table**, `component_heartbeats(component,
   replica_id, last_ok_at)`.
   - The run reconciler, the schedule reconciler and the Slack sender each
     write their own row after every successful pass.
   - Health shows the newest pass across replicas. It turns amber when the
     newest pass is older than 3 intervals and red when older than 10.
5. **Server work outside `InsightsService` is in scope.** Each piece lands
   in the PR whose page uses it (see the delivery order):
   - `ListRuns` filters: waiting for approval, waiting for event, failure
     class, finished range and duration range.
   - `RunService.ListJobEvents(job)` and `ListEventWaits(job, open)`, with
     scope `read`.
   - `WebhookService.ListWebhooks`, with scope `admin`.

   The Events tab shows webhooks only to admin tokens, and shows events and
   waits to everyone.
6. **Every aggregate RPC takes an IANA `time_zone`.**
   - The UI sends the browser's zone.
   - Buckets use `date_trunc(..., created_at AT TIME ZONE tz)`.
   - Range filters stay on the existing `created_at` indexes.
7. **Cost and tokens are in.**
   - `GetRunStats` and `GetTaskStats` return cost and tokens per bucket and
     per task.
   - Insights gets a "cost per day" chart and "most expensive jobs and
     tasks".
   - Job Overview shows cost per run.
   - Runs with incomplete cost are marked, as the CLI does today.
8. **The header shows the token's name and scopes.** `WhoAmI` gains
   `token_name`.

## Delivery order (stacked PRs; each with tests and docs)

1. **Foundation:**
   - Chakra and the theme;
   - the app shell (sidebar, header, ⌘K, theme toggle);
   - TanStack Query;
   - today's pages moved into the shell, with no feature change and the
     e2e suite green.
2. **Home, Jobs list and Schedules page**, with their server side:
   `InsightsService.GetSystemHealth`, `ListJobSummaries`, `GetRunStats` and
   `ListSchedules`; heartbeats; Go-side run times; the `ListRuns` waiting
   filters; and `WhoAmI.token_name`.
3. **Job page tabs:** overview, grid, graph, runs, schedule, code,
   versions diff, and events. With `GetTaskGrid`, `GetTaskStats`,
   `ListJobEvents`/`ListEventWaits` and `ListWebhooks`.
4. **Run and task pages:** grid, graph and Gantt, the task panel and live
   logs, and every action, including the trigger form from the input
   schema. With the `ListRuns` failure-class, finished-range and
   duration-range filters.
5. **Insights page:** the patterns, with drill-down. With `GetFailureStats`.
6. **Admin:** tokens, webhooks, Slack settings and about; restyle
   calendars.

Re-cut on 2026-11-30 so every PR ships something visible: the server work
moved from one server-only PR into the PRs whose pages use it.

The work starts once Slack alerts (business calendars PR 5) are merged,
because the Admin PR needs its `NotificationService`.

## Left to the builder

- Exact layout, spacing and the chart choice inside each panel, within
  Chakra's defaults.
- Which statistic backs "getting slower": p50 change, with a minimum run
  count.
- Library versions, pinned exactly as today's `package.json` does.

## Design direction (2026-12-01)

The user asked for Airflow 3.4's design, "charts, views, etc.", and for no
cron numbers. The look follows Airflow 3.4's UI:

- an icon rail, and a top bar with crumbs;
- solid state badges in Airflow's state colours;
- cards for jobs, with recent-run bars;
- two-pane job and run pages: grid, graph or Gantt on the left, and a
  header card, facts and tabs on the right;
- Airflow-style compact charts.

Schedules are described in words everywhere. The cron expression appears
only in Code and in a Details tab. The binding visual rules are in
`docs/superpowers/plans/2026-12-01-ui-pr4-airflow-design.md`, under
"Design reference".
