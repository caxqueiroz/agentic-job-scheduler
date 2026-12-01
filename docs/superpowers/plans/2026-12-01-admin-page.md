# Admin Page Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build an Admin page at `/admin` with four tabs, Tokens, Webhooks,
Slack and About, plus the one server change it needs: a webhook list that
covers every job.

**Architecture:**
- **Server:** one new sqlc query, and `ListWebhooks` treats an empty
  `job_name` as "every job".
- **UI:** a new `ui/src/pages/admin/` folder holds `AdminPage.tsx` and one
  file per tab. Two shared parts, `SecretBox` and `ConfirmDialog`, live in
  `ui/src/ui/`.
- **Order:** Tasks 1 and 2 run in parallel. Tasks 3 to 6 run in parallel
  once Task 2 is merged. Task 7 runs last.

**Tech Stack:** Go, Connect-RPC, sqlc v1.31.1 (the installed binary, run from
the repo root; `make generate-sql` is broken), React 19, Chakra UI v3,
TanStack Query via `ui/src/useQuery.ts`, Vitest and Playwright.

**Spec:** `docs/superpowers/specs/2026-12-01-admin-page-design.md`. Its
parent is `docs/superpowers/specs/2026-11-30-ui-redesign-design.md`, item 9.

## Global Constraints

- Every query on job or run data is scoped by namespace.
- Never log secrets, tokens, task inputs that may hold secrets, or personal
  data.
- Synthetic data only in tests, fixtures and examples.
- Never edit generated code. Regenerate with `buf generate` (local plugins)
  and `sqlc generate`.
- A secret, meaning a token secret, a webhook secret or the Slack URL:
  - is never put in the URL, localStorage, sessionStorage, the query cache
    or console output;
  - is shown only in `SecretBox` and is dropped when its dialog closes.
- Every revoke, delete and remove asks first in `ConfirmDialog`.
- Admin-only: everything under `/admin` needs scope ADMIN. Check it with
  `hasScope(session.scopes, Scope.ADMIN)` from `ui/src/api.ts`.
- Copy and look:
  - the Airflow 3.4 style of the existing pages;
  - `PageHeader`, `Panel`, `DataTable`, `When`, `Ago`, `StatusBadge` and
    the like from `ui/src/ui/`;
  - no cron patterns anywhere.
- Tests:
  - each UI file gets a Vitest test that uses `ui/src/test/backend.tsx`;
  - `cd ui && npm test` and `npx tsc -b` must pass;
  - for the server task, `go test ./internal/api/...` must pass.

## Review Focus

1. **Wrong token revoked.** If the token list reloads while the confirm
   dialog is open, revoking must still act on the token whose id was shown,
   never on a row index.
2. **A secret outliving its dialog.** The secret must be gone after close
   and reopen. A test opens the dialog, creates, closes, reopens, and
   asserts the old secret is not in the DOM.
3. **A non-admin token on `/admin` deep links.** Every tab shows "Needs an
   admin token" and makes no admin RPC. A test asserts that the tokens,
   notifications and webhooks spies were not called.
4. **A Slack form that drops what's saved.** Saving with every alert box
   unticked sends `events: []`, which the server reads as all alerts. The
   form must block that, with "Pick at least one alert". The URL field
   starts empty every time.
5. **Two job webhooks.** Creating a run webhook for a job that already has
   one replaces it. The dialog warns before it does, and the table shows one
   row afterwards.

---

### Task 1: `ListWebhooks` over every job

**Files:**
- Modify: `sql/queries/webhooks.sql`, `internal/api/webhooks.go` (`ListWebhooks`), `proto/ajs/v1/webhook.proto` (comments only), `docs/api.md`
- Regenerate: `gen/` (sqlc and buf), plus `ui/src/gen` if the proto comments flow there
- Test: `internal/api/webhooks_test.go`

**Interfaces:**
- Produces: `ListWebhooks{job_name: ""}`, which returns the active webhooks
  of every job in the namespace.
  - **Order:** job name, then the run webhook first, then event webhooks by
    event name.
  - A non-empty `job_name` behaves as before.

- [ ] **Step 1: Write the failing test.** Name it `TestListWebhooksAllJobs`.
  - **Setup:** namespace A has jobs `alpha` (a run webhook plus an event
    webhook "go") and `beta` (a run webhook). Namespace B has job `alpha`
    with a run webhook. Add one revoked webhook in A.
  - **Assert** that `ListWebhooks{}` for A returns exactly 3 webhooks, in
    this order:
    1. alpha run;
    2. alpha "go";
    3. beta run.
  - **Also assert:**
    - every `job_name` is set;
    - nothing comes from B;
    - the revoked webhook is absent.
- [ ] **Step 2: Run it.** `go test ./internal/api/ -run TestListWebhooksAllJobs`. Expected: FAIL, with a job-name validation error.
- [ ] **Step 3: Add the query and the handler branch.**
  - **Query:** `ListActiveNamespaceWebhooks :many` selects `w.*, j.name AS job_name` from `job_webhooks w JOIN jobs j ON j.namespace_id = w.namespace_id AND j.id = w.job_id`, `WHERE w.namespace_id = @namespace_id AND w.revoked_at IS NULL`, `ORDER BY j.name, (w.event_name IS NOT NULL), w.event_name, w.id`.
  - **Handler:** when `job_name` is empty, use the new query.
  - **Proto:** in `webhook.proto`, change the `ListWebhooksRequest.job_name` comment to "Empty lists every job's webhooks."
  - **Regenerate:** run `buf generate` and `sqlc generate`.
- [ ] **Step 4: Run `go test ./internal/api/...`.** Expected: PASS.
- [ ] **Step 5: Document it** in `docs/api.md`, then commit with `feat(api): ListWebhooks lists every job's webhooks when job_name is empty`.

### Task 2: Admin shell, gate and shared parts

**Files:**
- Modify:
  - `ui/src/api.ts`: add the `tokens: TokenService`, `notifications: NotificationService` and `workers: WorkerService` clients.
  - `ui/src/App.tsx`: add the routes `/admin`, which redirects to `/admin/tokens`, and `/admin/:tab`.
  - `ui/src/shell/Sidebar.tsx`: add the Admin item and drop the "Admin comes later" comment.
  - `ui/src/test/backend.tsx`: add the fakes.
- Create:
  - `ui/src/pages/admin/AdminPage.tsx`;
  - the placeholders `ui/src/pages/admin/TokensTab.tsx`, `WebhooksTab.tsx`, `SlackTab.tsx` and `AboutTab.tsx`;
  - `ui/src/ui/SecretBox.tsx` and `ui/src/ui/ConfirmDialog.tsx`.
- Test: `ui/src/pages/admin/AdminPage.test.tsx`, `ui/src/ui/SecretBox.test.tsx`, `ui/src/ui/ConfirmDialog.test.tsx`

**Interfaces:**
- **Produces, the tab components:** `export function TokensTab()`,
  `WebhooksTab()`, `SlackTab()` and `AboutTab()`. Each takes no props and
  renders its own `Panel`s, and each placeholder renders
  `<Text>Coming soon</Text>`. AdminPage renders the tab for
  `useParams().tab`, and an unknown tab shows NotFound.
- **Produces, the tab bar:** in `AdminPage.tsx`, `adminTabs = [{key:"tokens",label:"Tokens"},{key:"webhooks",label:"Webhooks"},{key:"slack",label:"Slack"},{key:"about",label:"About"}] as const`. It renders as links in the same style as the job page's tabs (`ui/src/pages/job/tabs.ts`).
- **Produces, `SecretBox`:** `SecretBox({ label, secret }: { label: string; secret: string })`.
  - It shows the secret in monospace with a Copy button.
  - It shows the warning "Copy this now. You won't see it again."
  - It has `aria-label={label}`.
- **Produces, `ConfirmDialog`:** `ConfirmDialog({ open, title, body, confirmLabel, onConfirm, onClose }: { open: boolean; title: string; body: ReactNode; confirmLabel: string; onConfirm: () => Promise<void>; onClose: () => void })`.
  - It uses a red confirm button.
  - It disables the buttons while `onConfirm` runs.
  - It shows the `errorMessage(err)` of a failure inline and stays open.
  - It closes on success.
- **Produces, the `Backend` fields:**
  - **TokenService:**
    - `tokens: Token[]`;
    - `createToken` and `revokeToken` spies;
    - `createToken` returns `secret: "ajs_new-secret"`;
    - `revokeToken` sets `revokedAt`.
  - **NotificationService:**
    - `notification: NotificationSettings`, defaulting to `slackSet: false`;
    - `setSlackWebhook`, `deleteSlackWebhook` and `sendTestNotification` spies;
    - `sendTestNotification` returns 200, or `slackTestError` if that is set;
    - `setSlackWebhook` sets `slackSet: true`, `slackHost: "hooks.slack.com"` and the events and jobs.
  - **WorkerService:** `getTaskQueue` returns `ajs-<jobName>`.
  - **WebhookService:**
    - `listWebhooks` with an empty `jobName` returns every webhook in the fake;
    - `createWebhook` and `createEventWebhook` replace the same job and event, and return `secret: "whsec_new"`;
    - `deleteWebhook` and `deleteEventWebhook`.
  - **Admin checks:** every new fake RPC throws PermissionDenied without
    ADMIN, except `getTaskQueue`, which needs RUN.

- [ ] **Step 1: Write the failing tests.**
  - **An admin session on `/admin`:**
    - it lands on `/admin/tokens`;
    - the four tab links are present;
    - the rail shows an enabled "Admin" link with `aria-current` set.
  - **A read-only session on `/admin/slack`:**
    - it shows "Needs an admin token";
    - the rail's Admin item has `aria-disabled="true"` and the title "Needs an admin token";
    - the tokens, notifications and webhooks spies were not called.
  - **`/admin/nope`:** shows NotFound.
  - **SecretBox:**
    - Copy calls `navigator.clipboard.writeText` with the secret;
    - the warning text is present.
  - **ConfirmDialog:**
    - when `onConfirm` rejects, the error shows and the dialog stays open;
    - when it resolves, `onClose` is called.
- [ ] **Step 2: Run `cd ui && npx vitest run src/pages/admin src/ui/SecretBox.test.tsx src/ui/ConfirmDialog.test.tsx`.** Expected: FAIL.
- [ ] **Step 3: Implement the files listed.**
  - **Rail item:** the icon is `LuShieldCheck`. It sits in the bottom group, above Docs and the user menu. A non-admin gets a non-link `Box` with `aria-disabled="true"`, opacity 0.4 and the title.
  - **Crumbs:** `usePageChrome({ crumbs: [{ value: "Admin" }, { value: <tab label> }] })`.
  - **Lazy loading:** load the page with the same lazy-route pattern the other pages use in `App.tsx`.
- [ ] **Step 4: Run `cd ui && npm test && npx tsc -b`.** Expected: PASS.
- [ ] **Step 5: Commit** with `feat(ui): Admin page shell, admin gate, SecretBox and ConfirmDialog`.

### Task 3: Tokens tab

**Files:** `ui/src/pages/admin/TokensTab.tsx`, `ui/src/pages/admin/NewTokenDialog.tsx`, `ui/src/pages/admin/TokensTab.test.tsx`

**Interfaces:** consumes `clients.tokens`, `SecretBox`, `ConfirmDialog` and the Task 2 fakes. It reads `session.tokenName` to mark the current token.

- [ ] **Step 1: Write the failing tests** against a fake with tokens `ci` (Run, active), `old` (Read, revoked) and `admin-ui` (Admin, active, the session's `tokenName`).
  - **The table:**
    - by default it lists `ci` and `admin-ui`, and `admin-ui` carries a "This token" badge;
    - turning on "Show revoked" adds `old` with a Revoked badge;
    - the scopes show as text badges.
  - **New token:**
    - the name is required and at most 200 characters (`tokens.MaxNameLength`), otherwise the error reads "Name is required" or "At most 200 characters";
    - at least one scope is required, otherwise the error reads "Pick at least one scope";
    - Read is ticked by default;
    - submitting `deploy-bot` with Read and Run calls `createToken({name:"deploy-bot", scopes:[READ, RUN]})`;
    - afterwards SecretBox shows `ajs_new-secret`, and the table reloads with `deploy-bot`;
    - after closing and reopening, no `ajs_new-secret` is in the DOM.
  - **Revoke:**
    - revoking `ci` opens a confirm naming `ci`;
    - confirming calls `revokeToken({id: <ci id>})`;
    - the row leaves the default view.
  - **Revoking the current token:** the confirm body includes "You are signed in with this token. Revoking it signs you out."
  - **Review Focus 1:** while the confirm is open, the fake list changes order and reloads. Confirming still revokes `ci`'s id.
- [ ] **Step 2: Run the tests.** Expected: FAIL.
- [ ] **Step 3: Implement.**
  - Fetch with `useQuery("admin-tokens", ...)`, at page size 100, following `nextPageToken` with a "Load more" button.
  - Hold the token to revoke as a `Token` object in state, never as an index.
- [ ] **Step 4: Run `cd ui && npm test && npx tsc -b`.** Expected: PASS.
- [ ] **Step 5: Commit** with `feat(ui): Admin tokens tab`.

### Task 4: Webhooks tab

**Files:** `ui/src/pages/admin/WebhooksTab.tsx`, `ui/src/pages/admin/NewWebhookDialog.tsx`, `ui/src/pages/admin/WebhooksTab.test.tsx`

**Interfaces:** consumes `clients.webhooks`, which includes Task 1's `listWebhooks({jobName: ""})`. It also uses `clients.jobs.listJobs` for the job picker, plus `SecretBox` and `ConfirmDialog`.

- [ ] **Step 1: Write the failing tests** against a fake with webhooks alpha (run), alpha "go" (event) and beta (run).
  - **The table:**
    - it shows three rows;
    - each job cell links to `/jobs/<name>/events`;
    - the kind reads "Runs" or "Event: go";
    - each path has a Copy button.
  - **New webhook:**
    - pick job `beta` with no event name;
    - before submitting, the dialog warns "beta already has a run webhook. Creating a new one replaces it.";
    - submitting calls `createWebhook({jobName:"beta"})`;
    - SecretBox shows `whsec_new`, and the table still has exactly one beta run row;
    - with event `ready`, it calls `createEventWebhook({jobName:"beta", eventName:"ready"})`.
  - **Delete:**
    - deleting alpha "go" confirms, then calls `deleteEventWebhook({jobName:"alpha", eventName:"go"})`;
    - deleting beta run calls `deleteWebhook({jobName:"beta"})`.
  - **No webhooks:** the empty state reads "No webhooks yet."
- [ ] **Step 2: Run the tests.** Expected: FAIL.
- [ ] **Step 3: Implement.**
  - **Job picker:** a searchable `<select>`, or a Chakra Combobox if one is already used, over the job names from `listJobs`, paged up to 500 names.
  - **Event name:** validate it with `jobspec.EventNameRE`, `^[a-z][a-z0-9_]{0,62}$`. The error reads "Event names use lower-case letters, digits and _".
- [ ] **Step 4: Run `cd ui && npm test && npx tsc -b`.** Expected: PASS.
- [ ] **Step 5: Commit** with `feat(ui): Admin webhooks tab`.

### Task 5: Slack tab

**Files:** `ui/src/pages/admin/SlackTab.tsx`, `ui/src/pages/admin/SlackTab.test.tsx`

**Interfaces:** consumes `clients.notifications` and `ConfirmDialog`.

- [ ] **Step 1: Write the failing tests.**
  - **Not set:** the status reads "Slack alerts are off". The form is shown with all three alerts ticked and an empty URL.
  - **Saving:** typing `https://hooks.slack.com/services/T000/B000/XXXX`, unticking "Calendar coverage ending", adding the job `nightly-report` and saving calls `setSlackWebhook({url, events:["run_late","run_failed"], jobs:["nightly-report"]})`.
  - **After saving:**
    - the status reads "Posting to hooks.slack.com";
    - it lists "Run late" and "Run failed" and "Only nightly-report";
    - the URL input is empty again;
    - the URL text appears nowhere in the DOM.
  - **No alerts ticked:** with all boxes unticked, saving shows "Pick at least one alert" and makes no call.
  - **A bad URL:** a URL not starting `https://hooks.slack.com/` shows "Use a Slack incoming webhook URL (https://hooks.slack.com/…)" and makes no call.
  - **Send test:** shows "Slack answered 200". With `slackTestError` set, it shows the error message.
  - **Remove:** confirms, then calls `deleteSlackWebhook`, and the status returns to off.
  - **Settings already saved:** the URL field's placeholder reads "Saved. Enter a new URL to replace it.", and saving with an empty URL is blocked with "Enter the webhook URL". The server needs the URL on every set.
- [ ] **Step 2: Run the tests.** Expected: FAIL.
- [ ] **Step 3: Implement.**
  - **Event keys and labels:** `run_late` is "Run late", `run_failed` is "Run failed", and `calendar_coverage_ending` is "Calendar coverage ending".
  - **URL input:** `type="password"` and `autoComplete="off"`. Clear it on success.
- [ ] **Step 4: Run `cd ui && npm test && npx tsc -b`.** Expected: PASS.
- [ ] **Step 5: Commit** with `feat(ui): Admin Slack tab`.

### Task 6: About tab

**Files:** `ui/src/pages/admin/AboutTab.tsx`, `ui/src/pages/admin/AboutTab.test.tsx`

**Interfaces:** consumes `clients.insights.getSystemHealth`, `clients.insights.listJobSummaries` (paged) and `clients.workers.getTaskQueue`. Reuse the existing component-label and state mapping from `ui/src/pages/home/Health.tsx` and `ui/src/ui/HealthTile.tsx`. Export a shared helper from there rather than copying it.

- [ ] **Step 1: Write the failing tests.**
  - **Version:** shows "API version <api_version>" and "Checked <When>".
  - **Components:** a table with 7 rows, one per component, showing state, detail, last OK and latency in ms. Labels come from the shared mapping.
  - **Workers:** "Workers: 3 of 4 active jobs have workers polling", followed by a list of the `jobs_without_workers`.
  - **Queues:** a table with job and task queue (`ajs-alpha`), each with a copy button, and "Load more" when there is a `nextPageToken`.
  - **A broken queue lookup:** if `getTaskQueue` fails for one job, that cell shows "—" with the error in its title. The other rows still render.
- [ ] **Step 2: Run the tests.** Expected: FAIL.
- [ ] **Step 3: Implement.**
  - Fetch the queues for the jobs on the current page with one `useQuery` that runs `Promise.allSettled` over that page.
  - Poll health every 30 s.
- [ ] **Step 4: Run `cd ui && npm test && npx tsc -b`.** Expected: PASS.
- [ ] **Step 5: Commit** with `feat(ui): Admin about tab`.

### Task 7: e2e, docs and demo

**Files:** `ui/e2e/flow.spec.ts`, `docs/running-locally.md`. Screenshots go in the scratchpad and are not committed.

- [ ] **Step 1: Write the e2e flow** with the admin token.
  - Open Admin, then Tokens. Create the token `e2e-bot` (Read), see the secret once, close the dialog, then revoke `e2e-bot`.
  - On Webhooks, create a run webhook for an existing e2e job, see its row and path, then delete it.
  - On Slack, the status shows. Do not set a real URL: e2e never calls Slack.
  - About shows the API version and at least one queue row.
  - Run the existing contrast and overflow checks on the four tabs, in light, dark and phone.
- [ ] **Step 2: Run the compose suite.** Use `SMOKE_PROJECT=ajs-uiadmin-$RANDOM bash deploy/smoke.sh up`, then `e2e`, then **always** `down`, then check `docker ps`. Expected: Playwright passes, apart from its project skips.
- [ ] **Step 3: Update the docs.** Add an Admin section to the UI tour in `docs/running-locally.md`.
- [ ] **Step 4: Run `make test` and `cd ui && npm test`,** then commit with `test(e2e): Admin page; docs`.
