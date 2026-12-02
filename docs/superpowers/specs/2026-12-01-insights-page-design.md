# Insights page — design

Approved in chat on 2026-12-01. This builds item 8 of
`2026-11-30-ui-redesign-design.md` (the "Insights page (patterns)" list and
"Cost and tokens are in"). That spec is still binding. This doc records the
calls made for this PR.

## Intent

You can see patterns across runs, such as what fails, when it fails, what is
slow, what is getting slower and what costs money. You can also click from
any chart to the runs behind it. The page uses the Airflow 3.4 look of the
rest of the UI. No cron patterns appear on the page.

## What the page shows

- **Header controls** live in the URL:
  - a range of 7, 30 or 90 days, 12 months, or a custom from and to;
  - a job filter, where empty means all jobs.
- **Trends:**
  - runs per bucket, stacked by status;
  - success rate;
  - duration p50 and p95;
  - late runs;
  - cost.

  Buckets are days, except that 12 months and custom ranges over 120 days use
  weeks. *(My call: 365 daily bars are unreadable.)*
- **Failure patterns:**
  - a job × day heatmap;
  - an hour-of-week heatmap (7 × 24);
  - a month calendar heatmap;
  - failures by cause.
- **Leaderboards:**
  - top failing jobs;
  - slowest jobs (p95);
  - jobs getting slower (p50 against the previous period of the same length);
  - most expensive jobs.

  With a job selected, the slowest tasks and the most expensive tasks come
  from `GetTaskStats`. *(My call: tasks across every job would be a long,
  mixed list.)*
- **Drill-down:** every bar, cell and row links to `/runs` with the matching
  filters. These are job, status, after and before (the cell's window), late,
  and the new failure-cause filter.

## Server

- **Storing the failure cause.**
  - A new table, `run_failure_classes`, holds namespace_id, run_id, class,
    task_id and classified_at. The primary key is (namespace_id, run_id).
  - A background classifier loop in the API process takes failed runs that
    have no row, newest first, in batches. It classifies each one with the
    existing `failureInput` + `explain.Failure` and inserts the row.
  - The same loop works through the backlog of old runs, so no one-off
    backfill is needed.
  - The classifier never calls a language model.
  - `ListJobFailures` stays as it is.
- **`GetFailureStats(job?, from, to, time_zone)`.** Over failed runs created
  in [from, to), it returns:
  - per (job, day) counts;
  - per (day of week, hour) counts;
  - per class counts;
  - an `unclassified` count of failures that have no stored class yet. The UI
    shows this as "N still being classified".
- **`GetJobStats(from, to, time_zone)`.** Per job, it returns runs, failed,
  p50, p95, previous_p50, tokens and cost, with the same rules as
  `TaskStats`.
- **`ListRunsRequest.failure_classes`.** Repeated. It filters runs through
  `run_failure_classes`.
- **Rules carried over from the existing aggregates:**
  - Ranges are capped at 400 days.
  - Everything is scoped by namespace.
  - Buckets are computed in the request's IANA zone.
  - New indexes are added only with an EXPLAIN test on 50k seeded runs.

## Approaches considered

1. **Classify on every read.** No storage is needed, but 90 days of failures
   means rebuilding every failure input on every page load. Rejected.
2. **Classify inside the orchestrator when a run fails.** This is the
   freshest, but the classifier's inputs are built in the API package. Moving
   them means a Temporal-side change and a replay test, and old runs would
   still need a backfill.
3. **A background classifier in the API, with stored results (chosen).** It
   reuses the existing code, backfills for free, and a fresh failure shows up
   within one loop interval.

## Non-goals

- No language-model summaries on this page.
- The Admin page and LDAP sign-in are not part of this PR.
- No new chart library. Use the existing `ui/Chart` (recharts), and CSS grids
  for the heatmaps, as the calendar year heatmap does.
