# Admin page — design

This doc was approved in chat on 2026-12-01. It builds item 9 of
`2026-11-30-ui-redesign-design.md`, which is still binding. Below are the
decisions made for this PR.

## Intent

An admin can manage the namespace from the UI without the CLI:

- **Tokens:** create, list and revoke them.
- **Webhooks:** manage every job's run and event webhooks.
- **Slack:** set, test and remove alerts.
- **About:** see the version, the health detail and every job's worker
  queue.

The page uses the Airflow 3.4 look of the rest of the UI.

## What the page shows

- **Rail item.** "Admin" sits at the bottom of the rail, above the user
  menu, and opens `/admin`. Its four tabs live in the URL at
  `/admin/{tokens|webhooks|slack|about}`. `/admin` redirects to
  `/admin/tokens`.
- **Non-admin tokens.** A token without scope ADMIN sees the rail item
  greyed out, titled "Needs an admin token". Opening `/admin` directly shows
  that message instead of the tabs.
- **Tokens.**
  - A table lists every token, newest first: name, scopes, created, last
    used, and status (Active or Revoked).
  - Revoked tokens are hidden behind a "Show revoked" switch.
  - "New token" asks for a name and the scopes, Read, Run, Approve and
    Admin, with Read ticked by default.
  - Each active row has a Revoke action, behind a confirmation. Revoking the
    token in use signs the user out on the next call. The confirmation says
    so when the row is the current token, matched by name.
- **Webhooks.**
  - One table covers every job's active webhooks. Its columns are job (a
    link), kind ("Runs" or "Event: name"), path with a copy button, created
    and last used.
  - "New webhook" asks for a job (a search over job names) and, optionally,
    an event name. With no event name it creates the job's run webhook.
  - Creating one replaces any existing webhook for the same job and event,
    and the dialog says so.
  - Delete sits behind a confirmation.
- **Slack.**
  - **Status:** "Not set", or "Posting to hooks.slack.com" with the alerts
    and the jobs it is limited to and when it was updated.
  - **Settings form:**
    - the webhook URL as a password-type input, never prefilled;
    - three alert checkboxes: run late, run failed and calendar coverage
      ending;
    - an optional list of job names.
  - "Send test" shows the Slack status code or the error. "Remove" sits
    behind a confirmation.
  - The URL is never shown, logged or kept after saving.
- **About.**
  - The API version and when health was checked.
  - One row per component: state, detail, last OK and latency.
  - The worker summary.
  - A paged table of jobs with each one's task queue, with a copy button.
- **Secrets.** A new token or webhook secret appears once, in a copy box
  with "Copy this now. You won't see it again." It is gone when the dialog
  closes, and it is never put in the URL, storage or logs.

## Server

`ListWebhooks` with an empty `job_name` lists the active webhooks of every
job in the caller's namespace. They are sorted by job name, with each job's
run webhook first and then its event webhooks by event name. This takes a
new sqlc query that joins `jobs` for the name and is scoped by namespace.
The call keeps scope ADMIN.

Nothing else changes:

- `ListTokens` already returns revoked tokens with `revoked_at`.
- `GetTaskQueue` is a pure computation for each job.

## Approaches considered

1. **One Admin page with tabs (chosen).** This matches the spec's Admin
   section and Airflow's Admin menu, and it puts all the admin-only screens
   behind one gate.
2. **Spread the screens across the existing pages.** Tokens would go in the
   user menu and webhooks on each job's Events tab. Rejected: there would
   be no single place to audit the namespace, and the spec asks for an
   Admin section.
3. **A new server call for About's queues, returning every job's queue in
   one go.** Rejected for now: the per-job call costs nothing, and the table
   is paged.

## Non-goals

- Calendars stay in their own rail item. They are already restyled.
- No LDAP or user management. LDAP is the next project.
- No editing of existing tokens. Their scopes are fixed at creation.
