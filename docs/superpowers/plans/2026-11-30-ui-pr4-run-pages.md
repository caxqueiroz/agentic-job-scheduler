# UI PR 4 — Run and task pages, with every action — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task by task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Give the run page Grid, Graph and Gantt views, a task side panel, and every action, Airflow-style:

- **The run page.** A header shows the run's status, trigger, times and late badge, with Cancel and Retry. Below it are Grid, Graph, Gantt and Details tabs.
- **The task panel.** Clicking a task anywhere opens it. It shows live logs, attempts, inputs and outputs, the error with its class and explanation, and LLM usage. It also holds the task's actions: retry from this task, approve or reject, and send an event.
- **Triggering a run.** A trigger form on the job page builds its fields from the job's input schema.
- **Sending an event.** A dialog sends an event from the job's Events tab or from a task waiting on one.

**Architecture:** The work is UI only. Every action already has an RPC: `StartRun`, `CancelRun`, `RetryRun(from_task_id)`, `Approve`, `Reject` and `SendEvent`, plus `ExplainFailure` and `ListTaskLogs`. The run page becomes a shell with tab routes `/runs/:id/{grid,graph,gantt,details}`. The task panel is a drawer driven by `?task=<id>` (and an optional `&attempt=N`). It replaces today's separate TaskPage, and the old task URLs redirect to it. A pure `schemaForm.ts` module turns a JSON Schema into form fields and form values back into run inputs.

**Tech Stack:** React 19, Chakra UI v3, TanStack Query (through `useQuery`), Vitest and Testing Library, Playwright. No new dependencies.

**Spec:** `docs/superpowers/specs/2026-11-30-ui-redesign-design.md`. Goals 5 (run page) and 6 (actions), and delivery order item 4.

## Global Constraints

- **Scopes:** cancel, retry, trigger and send event need scope `run`; approve and reject need `approve`. The spec says: "The UI hides or disables what the token's scopes do not allow, and says why." A disabled control carries the text or title "Needs a token with the <scope> scope". The UI makes no RPC that the token cannot pass.
- **Polling:** a run that is not finished polls every 5 s, and a finished run doesn't poll. An open task panel on a running task polls its logs (the existing `useTaskLogs` behaviour). A closed panel polls nothing.
- **Status display:** status colours come from `statusStyle`, and every status also has its icon or text. Colour is never the only signal.
- **Times:** shown in the browser's zone, with UTC on hover (`utcTitle`).
- **Redaction:** inputs and outputs are redacted as today, through `ui/src/redact.ts` and the server's redaction.
- **Links that must keep working:**
  - Slack links are `/runs/<id>` (`internal/notify/message.go:78`) and must still open the run.
  - Every existing `/runs/<id>/tasks/<taskId>` link must open the same run with that task's panel.
- **Bundle:** no new npm dependencies. The first load stays under 500 KB gzip (`npm run size`), with recharts kept out of it.
- **Commits:** every commit ends with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>` and `Claude-Session: https://claude.ai/code/session_01BJ2uP8h3sxzq27i6kmTuLc`. Stage only your own paths, and never use `git stash`.

## Review Focus

1. **Old links.** `/runs/<id>` lands on the Grid tab. `/runs/<id>/tasks/<task>` lands on `/runs/<id>/grid?task=<task>` with the panel open. Tests: Task 1.
2. **A trigger form for a schema the form can't model,** such as `oneOf`, nested objects, `$ref` or an array of objects. That field falls back to a JSON text area and never blocks submitting. A job with no input schema submits `{}`. A server InvalidArgument appears inline next to the form. Tests: Task 5.
3. **A token with only read scope.** It sees no enabled action. Each action reads "Needs a token with the run scope" (or the approve scope), and no action RPC is ever called. Tests: Tasks 1 and 4.
4. **A fan-out task in the panel.** Instances are listed with their own statuses. "Retry from this task" uses the base task ID. Tests: Task 4.
5. **Closing the panel on a running task.** Log polling stops. Reopening shows logs from the start, with no duplicates. Tests: Task 4.

---

## File map

- **Run page:**
  - `ui/src/pages/run/RunPage.tsx` (new shell)
  - `RunHeader.tsx`, `useRun.ts`
  - `GridView.tsx`, `GraphView.tsx` (a wrapper around `ui/src/GraphView.tsx`), `GanttView.tsx`, `DetailsView.tsx`
  - `TaskPanel.tsx`
- **Shared:**
  - `ui/src/TimelineView.tsx` and `ui/src/timeline.ts`, extended for retry waits and an axis
  - `ui/src/schemaForm.ts` (new)
  - `ui/src/TriggerDialog.tsx` (new)
  - `ui/src/SendEventDialog.tsx` (new)
- **Wiring and changes:**
  - `ui/src/App.tsx`: routes and redirects
  - `ui/src/pages/job/JobPage.tsx`: a Trigger button in the header
  - `ui/src/pages/job/EventsTab.tsx`: a Send event button
- **Deleted:** `ui/src/pages/RunPage.tsx` and `ui/src/pages/TaskPage.tsx`. Their content moves into the shell and the panel, and their tests move with them.
- **E2E and docs:** `ui/e2e/flow.spec.ts`, `docs/running-locally.md`

---

### Task 1: Run page shell, header, actions, redirects

**Files:**
- Create: `ui/src/pages/run/{RunPage,RunHeader,useRun,DetailsView}.tsx|ts` plus tests, and placeholder views for Grid, Graph and Gantt.
- Modify: `ui/src/App.tsx`.
- Delete: `ui/src/pages/RunPage.tsx`. Keep `TaskPage.tsx` until Task 4.

**Interfaces it produces:**

- `useRun(id)` returns `{ run, taskRuns, approvals, eventWaits, loading, error, reload }`. It wraps `getRun` under the key `run:${id}`, and polls every 5 s until the run is finished.
- **Routes:**
  - `/runs/:id` redirects to `/runs/:id/grid`, keeping the query.
  - `/runs/:id/:view`, where view is `grid | graph | gantt | details`. Any other value shows "Page not found."
  - `/runs/:id/tasks/:taskId` redirects to `/runs/:id/grid?task=<taskId>`.
- **The shell** shows these, in order:
  - crumbs: Runs, then the job (a link to `/jobs/:name`);
  - `RunHeader`;
  - a tab bar of NavLinks, styled like the job page tabs;
  - an `<Outlet/>`;
  - `<TaskPanel/>`, mounted when `?task` is set. Until Task 4 it wraps today's TaskPage content in a drawer.
- **RunHeader shows:**
  - the status badge, the short ID with a copy button, the job and version, and the trigger;
  - created, started and finished times, with the duration;
  - a late badge "Late by …" when `lateAt` is set, and a "Retry of <short id>" link when `retryOfRunId` is set;
  - **Cancel**, enabled only for pending or running runs with scope `run`. It calls `cancelRun`, then reloads.
  - **Retry run**, enabled only for failed or cancelled runs with scope `run`. It calls `retryRun({ runId, trigger: MANUAL })`, then navigates to the new run.
  - For a failed run, the existing `FailureView` summary, with its explanation and its retry-from-task buttons.
- **DetailsView** holds today's RunPage sections: inputs (redacted), cost by task, approvals, and events.

- [ ] **Step 1: Write the failing tests.**
  - `/runs/r1` redirects to `/runs/r1/grid`. `/runs/r1/tasks/fetch` redirects to `/runs/r1/grid?task=fetch`, and the panel shows "fetch".
  - The header shows the status, the job link, the trigger, and "Late by" when late.
  - A running run with scope `run`: Cancel calls `cancelRun` with the run ID.
  - A failed run: Retry run calls `retryRun` with `trigger` MANUAL and navigates to the new ID.
  - A read-only token: Cancel and Retry are disabled, with "Needs a token with the run scope", and neither RPC is called.
  - A running run polls every 5 s and a finished one doesn't. Assert the `pollMs` function.
  - Unknown view shows "Page not found."
  - Move today's RunPage tests into DetailsView and RunHeader tests, keeping every behaviour they covered.
- [ ] **Step 2:** Run the focused tests. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Run `cd ui && npm test && npm run lint && npx tsc -b && npm run build && npm run size`. Expected: PASS.
- [ ] **Step 5:** Commit: `feat(ui): run page shell with header, actions and tabs`.

### Task 2: Grid and Graph views

**Files:** `ui/src/pages/run/GridView.tsx` and `GraphView.tsx`, plus tests. Add an optional `onSelect(taskId)` prop to `ui/src/GraphView.tsx`.

- **GridView** has one row per base task, in DAG order. The order comes from the run's version spec (`getJobVersion({ jobName, version: run.jobVersion })` under the key `version:${name}:${n}`, the same key shape the job tabs use). Tasks not in the spec come after, in first-seen order.
  - Columns:
    - **Task:** a button that opens `?task=`.
    - **Status:** the rolled-up status from `latestAttempts` and `aggregateStatus`.
    - **Attempts:** a small square per attempt, coloured, with an icon and a title of status, time and duration.
    - **Instances:** shown for fan-out tasks.
    - **Started.**
    - **Duration.**
  - The selected task's row is highlighted with `aria-selected`.
- **GraphView** is `ui/src/GraphView.tsx` with `statuses` (memoised) and `onSelect`. Clicking a node sets `?task=`, with no navigation away. If the spec can't be read, show "The graph is unavailable: this version's spec could not be read."

- [ ] **Step 1: Write the failing tests.**
  - Rows come in DAG order.
  - The fan-out row shows "3 instances", and its status is failed when one instance failed.
  - Clicking a row sets `?task=summarize` and the panel opens.
  - Attempt squares carry status labels.
  - In Graph, clicking a node sets `?task=`.
  - The unreadable-spec text shows.
- [ ] **Steps 2–4:** As in Task 1.
- [ ] **Step 5:** Commit: `feat(ui): run Grid and Graph views`.

### Task 3: Gantt view

**Files:** `ui/src/timeline.ts`, `ui/src/TimelineView.tsx`, `ui/src/pages/run/GanttView.tsx`, plus tests.

- **What the timeline adds:**
  - **Retry gaps.** For each task, the gap between one attempt's finish and the next attempt's start is a `gap` segment, labelled "waiting to retry". This is spec decision 2: "run time per attempt and the waits between retries". There is no queue time.
  - **An axis.** It has 4–6 ticks, labelled with local time-of-day, or with elapsed time when the run spans less than 2 minutes.
  - **A now line** while the run is running.
- **Segment styles:**
  - Attempt bars keep their status colour and icon.
  - Gaps are hatched in neutral (`bg.muted`), with "waiting to retry · 12s" in their title.
  - Approval and event waits keep the styles they have today.
- **Clicking a bar** sets `?task=<task>&attempt=<n>`.
- **Interfaces:**
  - `timeline(taskRuns, nowMs)` gains `gaps: { taskId, fromMs, toMs }[]` and `ticks: { atMs, label }[]` on its `Timeline` result.
  - Keep existing callers working.

- [ ] **Step 1: Write the failing tests.**
  - `timeline` with attempts 1 (0–10 s, failed) and 2 (15–20 s) gives one gap of 10–15 s.
  - Ticks are within the range and number 4–6.
  - For a run under 2 minutes, tick labels are elapsed, like "0s" and "30s".
  - GanttView renders the gap with the "waiting to retry" label.
  - Clicking attempt 2's bar sets `?task=lookup&attempt=2`.
  - A now line shows only while running.
- [ ] **Steps 2–4:** As in Task 1.
- [ ] **Step 5:** Commit: `feat(ui): run Gantt with retry waits, an axis and a now line`.

### Task 4: Task side panel

**Files:** `ui/src/pages/run/TaskPanel.tsx` (+ test). Delete `ui/src/pages/TaskPage.tsx`, and move its tests over.

- **Container:**
  - A Chakra `Drawer`, placed at the end, about 680 px wide on md+ and full-screen on phones.
  - Its title is the task ID and status badge.
  - Closing it (button, Esc or overlay) removes `task` and `attempt` from the URL, using replace.
  - It reuses `useRun`'s data. There is no second `getRun`.
- **Sections:**
  1. **Actions:**
     - **Retry from this task:** scope `run`, only when the run is finished and not succeeded. It calls `retryRun({ runId, fromTaskId: <base task id>, trigger: MANUAL })`, then navigates to the new run.
     - **Approve / Reject:** scope `approve`, only when the task has a waiting approval. Reuse `Approvals.tsx`, with an optional comment.
     - **Send event:** scope `run`, only when the task has a waiting event wait. It opens `SendEventDialog` (Task 6) with the name prefilled. Until Task 6 lands, render the button disabled with the title "Coming in this PR". Task 6 wires it.
     - Without a scope, each action is disabled with "Needs a token with the <scope> scope".
  2. **Error:** for a failed task, the class badge and explanation from `explainFailure` (`FailureView`'s per-task part), plus the error text.
  3. **Logs:** live, using the existing `TaskLogsView` and `useTaskLogs` for the selected attempt. They stop polling when the panel closes.
  4. **Attempts:** a table of each attempt (and each instance, for fan-out), with status, start, duration and error type. A row selects `&attempt=`.
  5. **Inputs and Outputs:** for the selected attempt, redacted as today.
  6. **Usage:** model, provider, tokens and cost, with the "incomplete" mark.

- [ ] **Step 1: Write the failing tests.**
  - `?task=lookup` opens the panel with "lookup".
  - Close removes `task` from the URL.
  - Retry from this task calls `retryRun` with `fromTaskId: "summarize"`, even when opened from instance `summarize[1]`.
  - Approve with the comment "ok" calls `approve`.
  - Read-only: the actions are disabled with their reason, and no calls are made.
  - Logs poll while running. After the panel closes, no more `listTaskLogs` calls happen (use fake timers or a call-count spy). Reopening starts from the beginning with no duplicate lines.
  - The fan-out instance list shows each instance's status.
  - `&attempt=1` shows attempt 1's inputs.
  - A failed task shows its class badge.
- [ ] **Steps 2–4:** As in Task 1.
- [ ] **Step 5:** Commit: `feat(ui): task side panel with logs, attempts, data, error and actions`.

### Task 5: Trigger form from the input schema

**Files:** `ui/src/schemaForm.ts` (+ test), `ui/src/TriggerDialog.tsx` (+ test), `ui/src/pages/job/JobPage.tsx` (header button).

**Interfaces it produces:**

```ts
export type Field =
  | { kind: "text"; name: string; label: string; required: boolean; description?: string; default?: string; format?: "date" | "date-time" | "email" | "uri"; enum?: string[] }
  | { kind: "number"; name: string; label: string; required: boolean; integer: boolean; description?: string; default?: number; minimum?: number; maximum?: number }
  | { kind: "boolean"; name: string; label: string; required: boolean; description?: string; default?: boolean }
  | { kind: "list"; name: string; label: string; required: boolean; itemKind: "text" | "number"; description?: string; default?: (string | number)[] }
  | { kind: "json"; name: string; label: string; required: boolean; description?: string; default?: unknown };
export function fieldsFromSchema(schema: JsonObject | undefined): { fields: Field[]; extraJson: boolean };
export function inputsFromValues(fields: Field[], values: Record<string, string | boolean>): { inputs: JsonObject; errors: Record<string, string> };
```

- **Which field each property becomes.** Only top-level `properties` of an object schema count.
  - A string becomes text. With an enum, it becomes a select. A format sets the input type.
  - `integer` and `number` become number fields.
  - `boolean` becomes a switch.
  - An array of string or number becomes a list (one item per line).
  - Anything else becomes json: nested objects, arrays of objects, `oneOf`, `anyOf`, `$ref`, and properties with no type.
  - `extraJson` is true when the schema allows `additionalProperties`. The form then adds an "Other inputs (JSON)" area.
- **Labels** come from `title`, or else from the property name.
- **Error messages:**
  - "Required" for a missing required field.
  - "Must be a whole number".
  - "Must be at least N" and "Must be at most N".
  - "Not valid JSON".
- **Empty values.** An optional field left empty is omitted from the inputs.
- **The dialog has these parts:**
  - a version select, defaulting to latest;
  - the fields, with each property's `description` as helper text;
  - Cancel and Start run.
- **On submit,** it calls `startRun({ jobName, version, inputs, trigger: MANUAL })` and navigates to `/runs/:id`.
- **A server error** such as InvalidArgument from input validation shows inline in the dialog. The dialog stays open with its values kept.
- **The header button** reads "Trigger run". It is disabled without scope `run`, with "Needs a token with the run scope".

- [ ] **Step 1: Write the failing tests.**
  - `fieldsFromSchema` maps each type correctly:
    - a string with an enum becomes a select;
    - an integer with a minimum becomes a number field with that minimum;
    - an array of strings becomes a list;
    - a nested object becomes json;
    - `oneOf` becomes json.
  - `fieldsFromSchema(undefined)` gives no fields and `extraJson` false.
  - `inputsFromValues` handles:
    - a missing required field, giving "Required";
    - `"3.5"` for an integer, giving "Must be a whole number";
    - a list split on newlines with blanks dropped;
    - invalid JSON, giving "Not valid JSON";
    - optional empty fields, which are omitted.
  - In the dialog:
    - Submit with valid values calls `startRun` with the parsed inputs and MANUAL, then navigates to the new run.
    - A server InvalidArgument shows inline and the values are kept.
    - A job with no schema submits `{}`.
    - Read-only: the button is disabled with its reason.
- [ ] **Steps 2–4:** As in Task 1.
- [ ] **Step 5:** Commit: `feat(ui): trigger a run from a form built from the input schema`.

### Task 6: Send event dialog

**Files:** `ui/src/SendEventDialog.tsx` (+ test). Modify `ui/src/pages/job/EventsTab.tsx` (a "Send event" button) and `TaskPanel.tsx` (wire up its button).

- **Fields:**
  - Event name. It must match `^[a-z][a-z0-9_]{0,62}$`, with inline "Use lower-case letters, digits and _; start with a letter".
  - Body, as a JSON text area. It defaults to `{}`. Over 64 KiB as compact JSON gives "The body is larger than 64 KiB".
- **Submit** calls `sendEvent({ jobName, name, body })`, shows what `SendEventResponse` reports (read the proto for its fields, for example how many waits it delivered to), and reloads the open waits and events.
- **Scope:** `run`, with the disabled reason without it.

- [ ] **Step 1: Write the failing tests.**
  - The name is validated.
  - The body JSON is validated.
  - The 64 KiB limit gives its error.
  - Sending calls `sendEvent` with the parsed body and shows the result.
  - From the task panel, the name is prefilled with the wait's name.
  - Read-only: the button is disabled.
- [ ] **Steps 2–4:** As in Task 1.
- [ ] **Step 5:** Commit: `feat(ui): send an event from the job page or a waiting task`.

### Task 7: End-to-end checks and docs

**Files:** `ui/e2e/flow.spec.ts`, `docs/running-locally.md`.

- [ ] **Step 1: Update and extend the e2e flow.** First update the existing steps that visit `/runs/<id>` or task pages to the new shell. Then add these checks, in all projects unless noted:
  - **Trigger:** use "Trigger run" on the e2e job with its input schema. Fill the fields, start the run, land on `/runs/<id>/grid`, and the run reaches succeeded.
  - **Views:** Grid shows the tasks. Clicking a task opens the panel, with logs that include a line the example task logs. Gantt shows bars.
  - **Retry:** on a failed run (the suite already produces one; see `flaky_tool` or the e2e failing job), "Retry from this task" makes a new run.
  - **Send event:** send an event from the job Events tab, and it appears under Recent events.
  - **Old links:** `/runs/<id>/tasks/<task>` opens the panel.
  - **Phones:** the panel is full-screen, and nothing overflows sideways.
- [ ] **Step 2: Run the compose suite on a fresh stack.**
  - Use `SMOKE_PROJECT=ajs-uipr4-$RANDOM`.
  - Run `bash deploy/smoke.sh up && bash deploy/smoke.sh check && bash deploy/smoke.sh e2e-jobs && bash deploy/smoke.sh e2e`.
  - Always finish with `bash deploy/smoke.sh down` for that project, then check `docker ps`. Don't touch the `ajs-demo` project.
  - Expected: every example check passes, and Playwright passes apart from the project skips.
- [ ] **Step 3: Update the docs.** In `docs/running-locally.md`, cover the run page views, the task panel, the actions and which scope each needs, and the trigger form and its JSON fallback.
- [ ] **Step 4: Run** `make test` and `cd ui && npm test`. Expected: PASS.
- [ ] **Step 5: Commit.** `test(e2e): run pages, trigger, retry and events; docs`.
