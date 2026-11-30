# UI PR 4 (revised): Airflow 3.4 design, plain-word schedules, run and task pages

> **For agentic workers:** REQUIRED SUB-SKILL: use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to carry out this plan task by task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Make the UI look and work like Apache Airflow 3.4's UI. That covers:
- the icon rail and top bar;
- Home, the jobs list, and the split job and run pages (grid or graph on the left, details and tabs on the right);
- solid state badges and Airflow's state colours, and its charts.

Schedules read as plain words ("Every day at 05:00"). Cron expressions appear only in Code and Details.

This plan **supersedes Tasks 2–7** of `docs/superpowers/plans/2026-11-30-ui-pr4-run-pages.md`. Its Task 1 (the run page shell, `useRun`, the redirects, and the header actions) is kept and restyled here.

**Architecture:**
- Airflow 3's UI is built on React and Chakra UI v3, as ours is. So the look comes from our Chakra theme (tokens and recipes) plus layout components, not from a new library.
- The job page and run page become two-pane layouts. The left pane is a grid, graph or Gantt that stays visible. The right pane has a header card, facts, and tabs.
- The server gets one change: `schedules.Describe` writes cron in words.

**Tech stack:** as before. No new npm dependencies.

**Spec:** `docs/superpowers/specs/2026-11-30-ui-redesign-design.md`. The user's direction on 2026-12-01: "USE Airflow 3.4 design. charts, views, etc. do not use cron numbers."

## Design reference (Airflow 3.4, from its UI docs screenshots)

These are the binding visual rules. Every UI task follows them, and the reviewers check them.

- **Navigation rail.**
  - Fixed on the left, 64 px wide.
  - Light theme background `#E8EEF6`. Dark theme background `#0F172A`.
  - Logo at the top. Each item is a 20 px line icon above a 12 px label, centred, 64 px tall.
  - The active item has a solid brand fill (`#2B4C7E` in light, `#3B6CB4` in dark) with a white icon and label. Hover gives a subtle tint.
  - Items, top to bottom: Home, Jobs, Runs, Schedules, Calendars. Admin and Insights come later.
  - Pinned to the bottom: Docs (links to the repo's docs folder on GitHub, or hide it if there is no URL) and User. User opens a menu with namespace, token name, scopes, theme (light/dark/system), and Sign out.
  - On phones the rail is hidden and a menu button opens the same items in a drawer.
- **Top bar,** about 56 px tall, in each page header:
  - On the left, breadcrumbs. Each crumb is a small 11 px muted label ("Job", "Run", "Task") stacked over a 14 px value link. Crumbs are separated by a thin slash.
  - On the right, a "Search ⌘K" button (light brand-tint background) and a contextual primary button, "▷ Trigger", on job pages.
- **Typography and density.**
  - Inter, or the system sans-serif. Body 14 px; tables and metadata 13 px; section titles 15 px semibold; page titles 18 px semibold.
  - Compact spacing: 8 px grid, 12 px card padding.
- **Cards and sections.**
  - White (dark theme: `#111827`) with a 1 px `#E2E8F0` border (dark: `#1F2937`) and 6 px radius.
  - A section label is a small icon plus a 12 px semibold muted title above the content (for example "⌂ Stats", "♡ Health", "⏱ History").
- **Links.** Brand blue `#1D4ED8` (dark: `#60A5FA`), not underlined until hover.
- **State colours.** Each state is a solid fill with white text and icon. These replace today's palette mapping:

  | State | Colour | Icon |
  |---|---|---|
  | succeeded | `#008000` | check |
  | failed | `#DC2626` | x |
  | running | `#0891B2` | activity |
  | pending / queued | `#78716C` | list-start |
  | waiting (approval or event) | `#9333EA` | hourglass |
  | cancelled / cancelling | `#64748B` | ban |
  | skipped | `#DB2777` | skip-forward |
  | retrying (an attempt failed and another follows) | `#CA8A04` | rotate |
  | upstream failed (a task that never ran because an upstream failed) | `#EA580C` | alert-circle |
  | unknown or did not run | `#CBD5E1` outline | (none) |

- **State components.**
  - `StateBadge` is a pill: radius full, 2 px × 8 px padding, 12 px, icon plus label.
  - `StateIcon` is a 16 px filled circle with a white icon. It goes next to timestamps, as in Airflow's "2025-09-23 17:25:37 ✕".
  - A count badge is a solid pill holding a number ("✕ 9").
- **Run bars ("recent runs" charts).** Thin vertical bars, 4 px wide with a 3 px gap, coloured by state. Height is proportional to duration, with a minimum of 15%. They are bottom-aligned in a 40 px box (jobs list) or a 60 px box (grid header).
- **Grid.**
  - The top band is a duration bar chart with one bar per run, a 6 px column and 4 px gap, and an axis showing the maximum duration ("5s").
  - Below it, one row per task: task name on the left in 13 px; then one 14 px square per run with rounded corners, the state colour, and a white mini icon.
  - The selected run's column is highlighted with a light brand tint.
- **Graph (React Flow).**
  - Each node is 180 px × 52 px, with a white background and a 2 px border in the task's state colour.
  - Inside: the task ID (13 px, semibold), the kind in 11 px muted text (for example "python", "llm" or "tool"), and a small `StateBadge`.
  - Edges are grey, stepped (smoothstep). Zoom controls sit bottom-left, a minimap bottom-right, and the background is a dot grid.
- **Tables.** Header row 12 px semibold muted, rows 13 px, zebra striping on hover only, 40 px rows. A state column shows a `StateBadge`. Dates are shown as `YYYY-MM-DD HH:mm:ss` in local time, with UTC on hover.
- **Charts.**
  - Airflow's style is small titled cards: "Last 10 runs" bars with a legend ("Queued time", "Run time"), and stat cards with a red count badge plus a tiny red sparkline ("2 Failed runs").
  - Use the existing `Chart` wrapper (recharts), given compact axes, a 12 px legend, and no chart borders.

## Global Constraints

- Everything in the previous plan's Global Constraints still applies:
  - scopes, with disabled-with-reason;
  - polling (5 s while running, otherwise 30 s or none);
  - colour plus icon, so colour is never the only signal;
  - times in the browser's zone with UTC on hover;
  - redaction;
  - old links keep working;
  - first load under 500 KB gzip, with recharts kept out of it;
  - commit trailers;
  - stage your own paths only, and never `git stash`.
- **No cron numbers anywhere in the UI** except the Code tab (the raw spec) and a "Cron" row in a Details tab. Every schedule shown elsewhere uses `JobSchedule.description`, which Task 1 makes plain words.
- The design reference above is binding. Each UI task's tests assert the structure: rail items, crumbs, the presence of state badges with labels, and the two-pane regions with their landmarks. Visual faithfulness is judged in Task 9 from real-browser screenshots.

## Review focus

1. **Every cron shape the API accepts gets a sensible sentence,** including:
   - steps: `*/15 * * * *`;
   - lists: `0 9,17 * * *`;
   - ranges: `0 9 * * MON-FRI`;
   - day-of-month together with month: `0 0 1 1 *`;
   - Sunday written as both `0` and `7`;
   - shapes nothing matches, which fall back to a precise generic sentence and never to raw cron.

   Tested in Task 1.
2. **Dark theme.** Every new surface uses the dark colours above, with text contrast of at least 4.5:1. Tested in Task 9 by the existing e2e contrast checks on all pages.
3. **Phones.** The rail becomes a drawer, and two-pane pages stack: the left pane collapses into a "Grid | Graph" toggle above the details. Nothing overflows sideways. Tested in Task 9.
4. **Long names.** A long job or task ID in a card header, node or grid row truncates with an ellipsis and a title. It never pushes buttons off screen. Tested in Tasks 5–7.
5. **Old links.** `/jobs/:name/grid` and `/jobs/:name/graph` (PR 3) open the job page with that left-pane view. `/runs/:id/tasks/:task` still opens the task. Tested in Tasks 6 and 7.

---

### Task 1: Schedules in plain words (server)

**Files:** `internal/schedules/describe.go` (new) and `describe_test.go`. Modify `internal/schedules/schedules.go` (`Describe`), plus the golden files and docs that quote old descriptions (`internal/cli` golden, `docs/api.md`, `docs/writing-jobs.md`).

**Interfaces:**
- `func CronText(expr string) string`. The expression is assumed valid (it went through `ValidateCron`).
- `Describe(s Spec)` returns:
  - without a calendar: `CronText(s.Cron) + " (" + s.Timezone + ")"`;
  - with a calendar and cron: `CronText(s.Cron) + ", business days only (" + s.Timezone + ", calendar " + s.Calendar + ")"`;
  - a business-day rule: as today ("1st business day of the month at 10:00"), followed by `" (" + tz + ", calendar " + cal + ")"`.

**CronText outputs.** Table-test exactly these:

| Input | Output |
|---|---|
| `* * * * *` | Every minute |
| `*/5 * * * *` | Every 5 minutes |
| `0 * * * *` | Every hour |
| `30 * * * *` | Every hour at minute 30 |
| `0 */2 * * *` | Every 2 hours |
| `0 9 * * *` | Every day at 09:00 |
| `30 6,18 * * *` | Every day at 06:30 and 18:30 |
| `0 9 * * MON-FRI` | Weekdays at 09:00 |
| `0 9 * * 1-5` | Weekdays at 09:00 |
| `0 10 * * SAT,SUN` | Weekends at 10:00 |
| `0 9 * * 1` | Every Monday at 09:00 |
| `0 9 * * 1,3` | Every Monday and Wednesday at 09:00 |
| `0 0 * * 7` | Every Sunday at 00:00 |
| `0 0 * * 0` | Every Sunday at 00:00 |
| `0 9 1 * *` | Every month on the 1st at 09:00 |
| `0 9 1,15 * *` | Every month on the 1st and 15th at 09:00 |
| `0 0 1 1 *` | Every year on January 1 at 00:00 |
| `0 9 * 1-3 *` | Every day from January to March at 09:00 |
| `*/15 9-17 * * MON-FRI` | Every 15 minutes from 09:00 to 17:59 on weekdays |
| `5 4 * * *` | Every day at 04:05 |
| `0 9 1 * MON` | At 09:00 on the 1st when it is a Monday |

The last row follows the ANDed day rule Temporal uses. Anything not covered falls back to a generic sentence built from each field, for example `"At minute 7 past hours 3 and 15, on days 1–7 of the month"`. The fallback never returns the raw expression.

- [ ] **Step 1:** Write `TestCronText` (the table above) and `TestDescribe` (the three shapes). Run them and watch them fail.
- [ ] **Step 2:** Implement `CronText` by parsing with the existing `cronFields` and item parsing (cron.go and runtimes.go). Update `Describe`.
- [ ] **Step 3:** Run `make test`. Update the CLI golden files and docs strings that quote old descriptions (`go test ./internal/cli -update` if the golden helper supports it; check first). Regenerate nothing, because there are no proto changes.
- [ ] **Step 4:** Commit: `feat(schedules): describe cron schedules in plain words`.

### Task 2: Airflow theme, state colours and state components

**Files:**
- Modify: `ui/src/theme.ts`, `ui/src/status.ts` (or wherever `statusStyle` lives), `ui/src/ui/StatusBadge.tsx`.
- Create: `ui/src/ui/StateIcon.tsx`, `ui/src/ui/CountBadge.tsx`.
- Tests: `ui/src/theme.test.ts`, `ui/src/ui/ui.test.tsx`.

**What to build:**
- **Tokens.** Add the design reference's tokens as Chakra semantic tokens with light and dark values:
  - `brand.solid`, `brand.tint`, `rail.bg`, `rail.active`, `card.bg`, `card.border`, `link`;
  - `state.<name>.solid` for each state in the table.
- **Recipes:**
  - `StatusBadge` becomes the solid pill described in the reference.
  - `StateIcon` is the filled circle.
  - `CountBadge` is the solid count pill.
- **`statusStyle`** maps every run status and task-run status (including waiting, skipped, upstream-failed, and retrying, derived when a later attempt exists) to the state table.
- **Fonts and density.** Set the body to 14 px, set font sizes and line heights for tables (13 px), and use `Inter, system-ui, sans-serif`. Inter is a CSS font stack only; do not bundle a font file.
- **Contrast.** Keep the existing contrast test (`theme.test.ts`) and extend it. White on every state solid must reach 4.5:1. If an Airflow colour fails, darken it as little as needed, and note the hex you chose.

- [ ] **Step 1:** Write the tests first:
  - Every state maps to its colour and icon.
  - White text on every solid passes 4.5:1.
  - `StatusBadge` renders the label and icon.
  - `StateIcon` has an accessible name, "failed".
  - Watch them fail.
- [ ] **Step 2:** Implement.
- [ ] **Step 3:** Run `cd ui && npm test && npm run lint && npx tsc -b`.
- [ ] **Step 4:** Commit: `feat(ui): Airflow 3 theme, state colours and state badges`.

### Task 3: Shell with icon rail and top bar

**Files:**
- Modify: `ui/src/shell/AppShell.tsx`, `Sidebar.tsx` (which becomes the rail), and `Header.tsx` (which becomes the top bar with crumbs).
- Create: `ui/src/shell/UserMenu.tsx`, `ui/src/ui/Crumbs.tsx` (rewritten as label-over-value).
- Tests: the shell tests and `App.test.tsx`.

**What to build:**
- The rail as specified.
- The top bar: crumbs come from each page through a small `usePageChrome({ crumbs, actions })` hook. Wire it into a context, so pages declare their crumbs and the primary action. The Search button opens the existing command palette.
- The user menu moves the namespace, token, scope badges, theme toggle and sign-out out of the old header.
- Phones: a menu button opens the rail items in a drawer.

- [ ] **Step 1:** Write the tests first:
  - The rail lists Home, Jobs, Runs, Schedules and Calendars, each with an icon and a label, and the active item has `aria-current`.
  - The user menu shows the namespace and token name, and holds Sign out.
  - Crumbs render label over value for a job page ("Job" over the job name).
  - Search ⌘K opens the palette.
  - On a phone, the rail is hidden and the menu opens a drawer.
  - Watch them fail.
- [ ] **Step 2:** Implement.
- [ ] **Step 3:** Run the full UI checks: test, lint, tsc, build and size.
- [ ] **Step 4:** Commit: `feat(ui): Airflow-style icon rail, top bar and user menu`.

### Task 4: Home in Airflow's layout

**Files:** `ui/src/pages/HomePage.tsx` (+ test).

**Layout, top to bottom:**
1. **"Stats".** Three pill buttons, each with a `CountBadge` and a chevron:
   - "✕ N Failed jobs" goes to `/jobs?status=failed`;
   - "N Running jobs" goes to `/jobs?status=running`;
   - "N Active jobs" (scheduled and not paused) goes to `/jobs?scheduled=1`.

   The counts come from `listJobSummaries`, using its existing filters.
2. **"Health".** One green, amber or red pill per component, with a check, warning or x icon and the component name ("API", "Postgres", "Temporal", "Orchestrator", "Run reconciler", "Schedule reconciler", "Slack alerts"). Beside them, a wide "Workers" bar shows N of M jobs with workers as a green fill, styled like Airflow's Pool Slots bar. The detail text of each pill shows on hover.
3. **"History".**
   - A range select: Last hour, Last 12 hours, Last 24 hours (default), Last 7 days, Last 30 days. Next to it, the resolved date range as text.
   - A card, "N Runs". It has one row per state (pending, running, succeeded, failed, cancelled), each with a `CountBadge`, the label, a percentage on the right, and a thin state-coloured bar. This is from `getRunStats(...).total`.
   - A right-hand card, "Late and waiting". It lists late runs, runs waiting for approval, and runs waiting for an event, newest first, each with a `StateIcon`, the job and the time.
4. **"Next runs".** A compact table: job, when (relative, with the local time), and schedule in words.
5. **Coverage warnings.** They stay, shown as alerts at the top.

Keep each block's independent loading and error behaviour.

- [ ] **Step 1:** Update the tests first:
  - The three stat pills show their counts and link correctly.
  - The health pills show their states.
  - Changing the range re-queries with the right `from`.
  - The runs card shows percentages that add up to 100% (allow rounding).
  - "Late and waiting" lists both kinds.
  - Watch them fail.
- [ ] **Step 2:** Implement.
- [ ] **Step 3:** Run the UI checks.
- [ ] **Step 4:** Commit: `feat(ui): Home in Airflow's layout`.

### Task 5: Jobs list in Airflow's layout

**Files:** `ui/src/pages/JobsPage.tsx` (+ test).

**What to build:**
- **Top tabs:** "Jobs" and "Runs". Runs links to `/runs`, with the same tab bar shown on RunsPage.
- **Search:** a full-width input with placeholder "Search jobs" and an "Advanced search ⌘K" hint on the right that opens the palette.
- **Filter pills:**
  - **Quick filters:** All, Failed, Running, Succeeded, Paused, Scheduled. Each has a `StateIcon` in its colour, the active one gets a brand tint, and they map to the existing URL filters.
  - **Count:** "N jobs".
  - **View toggle:** card or table icons, kept in the URL as `?view=cards|table`. Cards is the default.
  - **Sort:** a dropdown with Name, Latest run and Next run.
- **Card view,** one card per job:
  - A header strip in a light grey tint holding:
    - the job name as a brand link, truncated with a title;
    - on the right, the pause switch (scope `run`, disabled with its reason otherwise);
    - "▷" Trigger, which opens the trigger dialog from Task 8 (until then, it links to `/jobs/:name` and is labelled "Trigger").
  - A body with four columns:
    - Schedule: a calendar icon plus the description in words, or "—".
    - Latest run: local date-time link plus `StateIcon`.
    - Next run: local date-time.
    - On the right, `RunBars` at 40 px.
- **Table view:** today's table, restyled with the reference's table rules.

- [ ] **Step 1:** Update the tests first:
  - Cards render name, schedule words, latest run with state icon, next run and bars.
  - The view toggle round-trips through `?view=`.
  - The quick filters set the existing URL params.
  - A long name truncates and carries a title.
  - Pause and trigger behave as before.
  - Watch them fail.
- [ ] **Step 2:** Implement.
- [ ] **Step 3:** Run the UI checks.
- [ ] **Step 4:** Commit: `feat(ui): jobs list as Airflow cards with quick filters`.

### Task 6: Job page as two panes

**Files:**
- `ui/src/pages/job/JobPage.tsx` (the shell)
- `GridTab.tsx` and `GraphTab.tsx`, which become left-pane views
- `OverviewTab.tsx`
- `ui/src/App.tsx` (routes)
- tests

**Layout:**
- **Top bar:** crumbs "Job / <name>", plus the "▷ Trigger" action.
- **Left pane.** 40% wide and resizable with a drag handle. Its minimum is 320 px and its width is stored in localStorage.
  - A toolbar with a Grid | Graph icon toggle (`?pane=grid|graph`, grid by default) and an "Options" menu (number of runs: 10/25/50/100).
  - Grid as specified in the reference: duration bars on top, rows of squares.
    - Clicking a square opens `/runs/:id/tasks/:task`.
    - Clicking a bar opens `/runs/:id`.
  - Graph: the job's DAG with nodes styled as specified, coloured by the latest run, with the run picker as today.
- **Right pane:**
  - **A header card** with:
    - a job icon, the name, and the pause switch;
    - a facts row: Schedule (in words), Latest run (date plus `StateIcon`), Next run, Calendar, Latest version.
  - **Tabs** below the header: Overview, Runs, Schedule, Events, Code, Versions, Details.
    - **Details** is new. It holds the job spec facts: description, version, code ref, digest, the cron expression (the one place cron is shown, labelled "Cron"), time zone, and input schema.
- **Overview, restyled to Airflow's:**
  - a range select;
  - "N Failed runs" and "N Failed tasks" stat cards, each with a red `CountBadge` and a tiny red sparkline of failures per day;
  - a "Last 10 runs" bar chart of run duration per run, with bars coloured by state and the x axis showing run times;
  - "Recent failures" and "Slowest tasks" as compact tables;
  - "Next runs".
- **Routes:**
  - `/jobs/:name/grid` redirects to `/jobs/:name/overview?pane=grid`.
  - `/jobs/:name/graph` redirects to `/jobs/:name/overview?pane=graph`.
  - The other tabs stay.
- **Phones:** the panes stack, with the left pane collapsed behind a "Show grid" toggle.

- [ ] **Step 1:** Write the tests first:
  - Both panes render, with landmarks "Runs grid" and "Job details".
  - The pane toggle round-trips.
  - A grid square links to the task.
  - A duration bar links to the run.
  - The header facts show the schedule in words, with no cron text anywhere outside Details or Code (assert that no `* * *` pattern is rendered).
  - Details shows "Cron".
  - Both redirects.
  - The Overview stat cards and the "Last 10 runs" chart table.
  - A long task name truncates.
  - Watch them fail.
- [ ] **Step 2:** Implement.
- [ ] **Step 3:** Run the UI checks.
- [ ] **Step 4:** Commit: `feat(ui): job page as Airflow's two panes with grid, graph and details`.

### Task 7: Run and task pages as two panes, with task actions

**Files:**
- `ui/src/pages/run/*`, the Task 1 shell, restyled.
- `ui/src/TaskPanel.tsx` becomes the right-pane task view.
- `ui/src/TimelineView.tsx` and `ui/src/timeline.ts`, which gain the Gantt additions.
- tests

**Layout:**
- **Crumbs:** "Job / <name>", then "Run / <local start time>", then "Task / <task id>" when a task is open.
- **Left pane:**
  - A Graph | Grid | Gantt toggle (`?pane=`; graph is the default, as in Airflow's run view).
    - **Graph:** the run's own version DAG, coloured by state. A click opens the task.
    - **Grid:** the run's tasks, one row each, with attempt squares.
    - **Gantt:** one bar per attempt, with the retry waits as hatched gaps ("waiting to retry · 12s"), an axis, and a now line while running. A click opens the task and attempt.
- **Right pane, with no task selected:**
  - **A header:** the local start time plus a `StateBadge`. On the right, the actions: "Cancel run" (when running) and "Retry run" (when failed or cancelled). Scope rules as before.
  - **A facts row:** trigger, started, finished, duration, version, "late by" (when late), "retry of" (when set).
  - **For a failed run,** a red-bordered "Why it failed" card with the class badge, the explanation, and the "Retry from <task>" buttons. This is FailureView, restyled.
  - **Tabs:**
    - Task runs: a table of task ID, `StateBadge`, start, end, duration, attempt and model, with a row click that opens the task.
    - Events: approvals and event waits.
    - Details: inputs (redacted), cost by task, and IDs.
- **Right pane, with a task selected** (`/runs/:id/tasks/:task`, with `?attempt=`; this route renders the task view in the right pane):
  - **A header:** task ID, the local attempt start, and a `StateBadge`.
  - **Actions:**
    - "Retry from this task", using the base task ID for fan-out (scope `run`, when the run is finished and not succeeded).
    - "Approve" and "Reject", with a comment (scope `approve`, when an approval is waiting).
    - "Send event" (scope `run`, when an event wait is waiting). It opens Task 8's dialog; until then it is disabled with the title "Coming in this PR".
  - **A facts row:** kind, start, end, duration, attempt, model.
  - **Tabs:**
    - **Logs (the default):** Airflow's log viewer, with a level filter (All, Info, Warning, Error), monospace 12 px lines, line numbers, coloured level words, live while running, and a fullscreen toggle.
    - **Attempts:** fan-out instances are listed with their states.
    - **Inputs and outputs:** redacted.
    - **Error:** class badge, explanation, error text.
    - **Usage.**
  - **A "✕" button** returns to the run (it removes the task segment from the URL).
- **Polling:** the run polls every 5 s until it is finished. Logs poll only while their tab is open and the attempt is running.
- **Old links:** `/runs/:id/tasks/:task` is now the real route, so no redirect is needed. `/runs/:id` keeps working.

- [ ] **Step 1:** Write the tests first:
  - landmarks for both panes;
  - the pane toggle;
  - a graph node click navigates to the task URL;
  - the Gantt gap label;
  - the header actions and their scope reasons;
  - the failed-run card;
  - the task view's header and actions:
    - retry from the base ID for fan-out;
    - approve with a comment;
    - read-only disables everything;
  - the log level filter hides Info lines;
  - logs stop polling when you leave the task;
  - ✕ returns to the run.

  Move the old TaskPage tests over, and watch them fail.
- [ ] **Step 2:** Implement. Delete `ui/src/pages/TaskPage.tsx`.
- [ ] **Step 3:** Run the UI checks.
- [ ] **Step 4:** Commit: `feat(ui): run and task pages as Airflow's two panes, with actions`.

### Task 8: Trigger dialog and Send event dialog

**Files:**
- `ui/src/schemaForm.ts` (+ test), `ui/src/TriggerDialog.tsx` (+ test), `ui/src/SendEventDialog.tsx` (+ test)
- Wiring in the job header, the job cards, the Events tab and the task view.

**The trigger dialog, in Airflow's style:**
- **Title:** "Trigger job – <name>".
- **Mode cards:** a single card, "Single run: Start one run of this job", selected. There is no backfill.
- **"Inputs":** the fields built from the input schema. Field mapping, validation messages and the JSON fallback follow `docs/superpowers/plans/2026-11-30-ui-pr4-run-pages.md` Task 5, which stays binding.
- **"Advanced options":** collapsed by default. It holds the version select.
- **The "▷ Trigger" primary button** calls `startRun({ trigger: MANUAL })`, then navigates to the new run.
- **Errors:** a server InvalidArgument shows inline.
- **Scope:** `run`. Without it, the button is disabled and gives the reason.

**The Send event dialog:** as specified in the old plan's Task 6. It checks the name pattern, parses the body as JSON, enforces the 64 KiB limit, and shows the result.

- [ ] **Step 1:** Write the tests listed in the old plan's Tasks 5 and 6. They stay binding. Add a test that the Trigger dialog opens from the job card's ▷. Watch them fail.
- [ ] **Step 2:** Implement.
- [ ] **Step 3:** Run the UI checks.
- [ ] **Step 4:** Commit: `feat(ui): trigger and send-event dialogs`.

### Task 9: Real-browser visual check, e2e and docs

**Files:** `ui/e2e/flow.spec.ts`, `docs/running-locally.md`, and screenshots in the scratchpad (not committed).

- [ ] **Step 1: Update the e2e flow** to the new layout. Add:
  - Trigger a run from the dialog.
  - Open a task, see its logs, and use the log filter.
  - Retry from a task on a failed run.
  - Send an event.
  - Check that no page outside Code and Details shows a cron pattern: run `/\s\*\s\*\s/` against `main`'s text on Home, Jobs, Schedules and the job page.
  - Run the existing contrast and overflow checks on every new page in light, dark and phone.
- [ ] **Step 2: Run the compose suite** on a fresh stack, with `SMOKE_PROJECT=ajs-uipr4-$RANDOM`.
  - Always run `down` for that project afterwards, then check `docker ps`.
  - Expected: every example check passes, and Playwright passes apart from its project skips.
- [ ] **Step 3: Take screenshots.**
  - Rebuild the demo stack's UI with `docker compose -f deploy/compose.yaml -f deploy/compose.test.yaml -p ajs-demo up -d --build --no-deps api ui`. The api is included because Task 1 changed descriptions.
  - In light and dark, at 1440×900, capture: Home, the jobs cards, the job page (Overview with the grid pane, and the graph pane), a run page (graph and Gantt), a task view with logs, and the trigger dialog.
  - Save them to the scratchpad `shots/` folder as `pr4-*.png`.
- [ ] **Step 4: Update the docs.** Rewrite `docs/running-locally.md`'s UI tour for the new layout.
- [ ] **Step 5: Run** `make test` and `cd ui && npm test`, then commit: `test(e2e): Airflow-style pages; docs`.

### Task 10: Business calendar pages in Airflow's style (added 2026-12-01 at the user's request)

**Files:** `ui/src/pages/CalendarsPage.tsx`, `ui/src/pages/CalendarPage.tsx`, any helper under `ui/src/pages/calendar/` (new), and tests.

**No server change.** Every action uses `CalendarService`:
- read needs `read`;
- create, update weekend, set holidays and delete need `admin`.

"Jobs using this calendar" comes from `insights.listSchedules`: filter by `schedule.calendar`, using a 31-day window from today.

**List (`/calendars`)**
- Crumbs: "Calendars".
- Primary action: "+ New calendar", shown to admins only. It opens a dialog with the name (lower-case letters, digits and hyphens) and weekend-day checkboxes, defaulting to Saturday and Sunday.
- One card per calendar, styled like the jobs cards:
  - **Header strip:** the name as a link, and on the right a coverage pill:
    - green "Holidays through 2027-12-31";
    - amber "Ends in N days" when 60 days or less remain;
    - red "No holidays entered" when the list is empty.
  - **Body columns:**
    - Weekend: day chips, for example "Sat" and "Sun".
    - Holidays this year: a count.
    - Next holiday: the date and its name, for example "Dec 25 · Christmas".
    - Used by: N jobs, shown as links.
- An empty state with a short explanation and the create button.

**Detail (`/calendars/:name`)**
- Crumbs: "Calendar / <name>".
- **Header card:**
  - name, the coverage pill, created and updated dates;
  - admin actions: "Edit weekend" (a dialog), "Edit holidays" (below), and "Delete". Delete opens a confirm dialog and is refused with the server's message when jobs still use the calendar.
- **Left, "Year" view:**
  - A year selector, with ‹ and › buttons around the year.
  - 12 mini month grids, Monday first.
  - Weekend days are shaded in grey, and holidays are filled in the state colour for "waiting", or a calendar accent of your choice, with the holiday name in a title or tooltip. Today is outlined.
  - A legend explains the colours: "Business day", "Weekend", "Holiday".
- **Right, three tabs:**
  - **Holidays:** a table of date, weekday and name for the selected year.
  - **Jobs:** the jobs whose schedule uses this calendar. Each row shows the schedule in plain words and the next run.
  - **Coverage:** where the list ends, plus the warning text the server gives (`coverage_warning`).
- **Edit holidays (admin):**
  - An editable table for the selected year, with rows of date and name: add a row, delete a row, inline editing, and validation that every date falls within the year.
  - A "Paste" button takes lines like `2027-01-01, New Year's Day`.
  - Saving calls `setHolidays({ name, from: <year>-01-01, to: <year>-12-31, holidays, holidaysThrough })`. `holidaysThrough` defaults to `<year>-12-31`, or the calendar's existing date if it is later.
  - A server error shows inline.
- Without admin, every edit control is hidden and a short note reads "Only admin tokens can change calendars."

- [ ] **Step 1: Write the tests first.**
  - The coverage pill shows green, amber and red at the right thresholds.
  - Cards show the weekend chips, the holiday count, the next holiday, and the used-by count.
  - The year view shades weekends and holidays and shows titles.
  - The year selector changes the `getCalendar` year.
  - Edit holidays: adding a row and saving calls `setHolidays` with the right range and `holidaysThrough`.
  - Paste parses lines and rejects a bad date with an inline error.
  - Delete confirms, and a refusal shows the server's message.
  - Read-only users see no edit controls.

  Watch these tests fail.
- [ ] **Step 2:** Implement, following the design reference: cards, crumbs, state badges, compact tables.
- [ ] **Step 3:** Run the UI checks.
- [ ] **Step 4:** Commit: `feat(ui): business calendar pages in Airflow's style`.

## Polish wave (added 2026-12-01, after the user reviewed the live demo: "better, but not great. Business calendar still poor. Home also not great. Runs and schedules either.")

These five tasks run in parallel. Each builder must check its pages in a real browser against live data:

- **Start the dev server** from your worktree: `cd ui && AJS_API_URL=http://127.0.0.1:57682 npx vite --port <your port> --strictPort`.
- **Sign in** with the demo token in `scratchpad/demo-token.txt`. Never print it and never commit it.
- **Screenshot** with Playwright (`@playwright/test` chromium, 1440×900) in both light and dark. Open the PNGs and look at them. Fix whatever looks unpolished, then save the final screenshots to `scratchpad/pr4/shots/<task>-*.png`.
- **Ports:** Task 11 uses 5181, Task 12 uses 5182, Task 13 uses 5183, Task 14 uses 5184, Task 15 uses 5185.

### Task 11: Global polish

Files: `ui/src/theme.ts` (`linkStyle`), `ui/src/ui/DataTable.tsx`, `ui/src/ui/PageHeader.tsx`, `ui/src/ui/Chart.tsx`, and `ui/src/pages/job/GridTab.tsx` (axis only).

- **Links:** no underline at rest. The underline appears on hover and on focus-visible. Use the brand link colour. Apply this everywhere: table cells, cards, crumbs.
- **Tables:**
  - Header row: 12 px semibold muted text on a `bg.subtle` background, sticky while the table scrolls.
  - Body rows: 40 px tall, 13 px text, with a hover tint.
  - Every column left-aligned except number columns, which align right.
  - No zebra striping.
- **Page titles:** 18 px semibold with less vertical space. A list page that has a tab bar drops its H1 entirely; the tab bar is the title, as in Airflow. Tests may look for headings, so keep an `aria-label` or a visually hidden heading where they rely on one.
- **Charts:**
  - Series colours come from the state solids. There are no dark variants, so "Failed" is `state.failed.solid` rather than maroon.
  - Legend: 12 px, with friendly names ("Succeeded", "Failed", "Run time", "Queued time"), no units in the legend text, and units on the axis.
  - Axis labels must not overlap: reduce the ticks, and shorten dates to `Nov 3` style.
- **Job grid:** the duration axis labels (for example "1s" and "3s") overlap the bars. Give the axis its own column, with labels right-aligned and never clipped.
- **Done when:** the job page, Home, and Jobs look clean in both themes.

### Task 12: Home v2

File: `ui/src/pages/HomePage.tsx` (and `pages/home/*`).

1. **KPI cards row.** Four cards, each clickable through to the filtered list behind it. Numbers are 28 px semibold, with a label and a small icon:
   - "Failed jobs", in red;
   - "Running now", in teal;
   - "Active schedules", in blue;
   - "Success rate (24 h)", in green, as a percentage with an hourly sparkline.
2. **"Runs over time".** A full-width card with a stacked bar chart by state. Bucket per hour for 1 h, 12 h and 24 h, and per day for 7 d and 30 d. It reads `getRunStats` buckets, and the range select sits in the card header. **Load the chart lazily** (`React.lazy` plus `Suspense`) so recharts stays out of the first load. `npm run size` must still pass, and the chunk list must not show recharts in first load.
3. **Two columns:**
   - Left, "Run states": the state rows with their bars.
   - Right, "Health": a vertical list with one row per component. Each row has a status dot, the name, its detail ("last pass 27 s ago") in muted text, and the state word. The Workers bar sits at the bottom.
4. **Two columns:**
   - Left, "Needs attention": one list that merges jobs whose latest run failed, late runs, and runs waiting for approval or an event. Each row has a `StateIcon`, the job, a reason badge ("Failed", "Late", "Waiting for approval" or "Waiting for event"), and the relative time. Show at most 8 rows, then "View all".
   - Right, "Upcoming": the next 8 runs, grouped under "Today" and "Tomorrow" with the time, the job, and the schedule in words (muted).
5. **Coverage warnings** become one compact banner at the top.

Keep the panel isolation and the existing tests' behaviour. Update the tests to the new layout.

### Task 13: Runs list, Airflow-style

File: `ui/src/pages/RunsPage.tsx` (and `RunsBrowser`, `RunsTable`). Keep the URL params (`job`, `status`, `trigger`, `after`, `before`, `late`) so old links keep working. The job page's Runs tab reuses this component through `RunsBrowser`.

- **Toolbar.** Filters apply immediately; there is no Apply button.
  - "Filter by job" search, debounced.
  - "State" menu button: a multi-select with state icons. It shows "State · 2" when two are selected.
  - "Trigger" menu: a multi-select with icons for manual, schedule, webhook, agent and api.
  - Time range: Last hour, 24 h, 7 d, 30 d, All, or Custom…. Custom opens two datetime inputs.
  - A "Late" toggle pill.
  - A "Clear filters" link, shown only when at least one filter is set.
- **Summary line:** "N runs", plus a pulsing "Live" dot while the list is polling.
- **Table columns:**
  - State, as a badge.
  - Run, as a monospace short ID link.
  - Job, as a link, followed by a muted `vN`.
  - Trigger, as an icon plus the word.
  - Started, as local `YYYY-MM-DD HH:mm:ss` with UTC in the title.
  - Duration, as the number plus a thin inline bar scaled to the longest run on the page and coloured by state.
  - Late, as a "late 3m" badge when the run was late.

  A click anywhere on a row opens the run.
- **Pagination footer:** "‹ Newer" and "Older ›" buttons, a page size select (25, 50 or 100), and a "Page N" indicator.

### Task 14: Schedules v2

File: `ui/src/pages/SchedulesPage.tsx` (and `ScheduleCalendarView.tsx`, `scheduleCalendar.ts`). Keep the 32-day request windows. The timeline view can request two windows if it needs to.

- **Header:** a view switch between Timeline (the default), Week and Month, the date navigation, and the range title.
- **Timeline:**
  - One row per scheduled job. Each row shows the job name, the schedule in words beneath it (muted), and a calendar chip.
  - Columns are the next 14 days.
  - Cells:
    - A cell shows small dots, one per run, up to 4, and "×N" beyond that.
    - A truncated (dense) schedule shows an "every N min" pill instead.
    - Hovering a cell lists its times.
  - Column and row styling:
    - Weekend columns have a light grey background.
    - Holiday cells (from that job's calendar) are hatched purple, with the holiday name in a tooltip.
    - Today's column is highlighted.
    - Paused rows are dimmed and carry a "Paused" badge.
- **Month:**
  - Day cells hold coloured chips. Each job gets a stable colour, hashed from its name into a palette of 8 hues.
  - Chip text reads like "16:00 catalogue", with no underlines. Show at most 3 chips, then "+N more".
  - Holidays appear as a thin stripe at the top of the day, with the holiday name.
- **Week:**
  - A time grid: 24 hour rows by 7 day columns.
  - Chips are positioned at their time.
  - A dense schedule is a tinted full-height band labelled "every 1 min".
- **Below the views:** schedule cards, one per schedule, showing:
  - the job and its schedule in words;
  - the next 3 runs;
  - a calendar chip;
  - the state;
  - a coverage warning icon with its text, when there is one.

### Task 15: Calendars v2

Files: `ui/src/pages/CalendarsPage.tsx` and `CalendarPage.tsx` (and `pages/calendar/*`).

- **List page.** A grid of cards, 2–3 per row. Each card has:
  - the name and the coverage pill;
  - a micro year heatmap of 53×7 squares, 6 px each: holidays purple, weekends grey, today ringed;
  - a stats line, for example "252 business days in 2026 · 0 holidays · Next: Christmas, in 24 days";
  - "Used by" job chips.

  The whole card links to the calendar. The empty state has an icon, one sentence explaining business calendars, and "+ New calendar" (admin only).
- **Detail page:**
  - **Header card:** the name and the pill, a KPI row (Business days in <year>, Holidays in <year>, Weekend, Holidays entered through), and the admin actions.
  - **Left column:**
    - A GitHub-style year heatmap: 53 week columns by 7 rows of 14 px squares, with month labels across the top and Mon/Wed/Fri labels down the left.
    - Square colours: business days are white or `bg` with a border, weekends grey, holidays purple, and today has a brand ring. Each square's title gives the date and the holiday name.
    - A legend.
    - The year switcher.
    - An "Upcoming holidays" timeline below the heatmap. Each entry is a date badge (month above day), the name, the weekday, and "in N days".
  - **Right column:** the tabs Holidays (the editable table), Jobs (each with its next run) and Coverage.
- **Keep:** every admin flow and its tests, including the paste, `setHolidays` range, delete confirmation, and read-only note.
