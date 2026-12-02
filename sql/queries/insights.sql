-- name: ListJobsForSummary :many
-- One page of the namespace's live jobs for the Jobs list (deleted jobs are
-- left out): the live schedule (if any) and the latest run's status,
-- filtered and cut after a name.
SELECT j.id, j.name, j.latest_version, (s.job_id IS NOT NULL)::boolean AS has_schedule
FROM jobs j
LEFT JOIN job_schedules s ON s.namespace_id = j.namespace_id AND s.job_id = j.id AND NOT s.deleted
LEFT JOIN LATERAL (
    SELECT r.status FROM runs r
    WHERE r.namespace_id = j.namespace_id AND r.job_id = j.id
    ORDER BY r.created_at DESC, r.id DESC
    LIMIT 1
) latest ON true
WHERE j.namespace_id = @namespace_id
  AND j.deleted_at IS NULL
  AND j.name > @after_name::text
  AND (@name_pattern::text = '' OR j.name ILIKE @name_pattern::text ESCAPE '\')
  AND (cardinality(@latest_statuses::text[]) = 0 OR latest.status = ANY(@latest_statuses::text[]))
  AND (sqlc.narg(has_schedule)::boolean IS NULL OR (s.job_id IS NOT NULL) = sqlc.narg(has_schedule)::boolean)
ORDER BY j.name
LIMIT @row_limit;

-- name: ListRecentRunsForJobs :many
-- The newest per_job runs of each of the jobs.
SELECT r.job_id, r.id, r.status, r.created_at, r.started_at, r.finished_at, (r.late_at IS NOT NULL)::boolean AS late
FROM unnest(@job_ids::uuid[]) AS ids(job_id)
CROSS JOIN LATERAL (
    SELECT * FROM runs
    WHERE namespace_id = @namespace_id AND job_id = ids.job_id
    ORDER BY created_at DESC, id DESC
    LIMIT @per_job::int
) r
ORDER BY r.job_id, r.created_at DESC, r.id DESC;

-- name: CountRunOutcomesForJobs :many
-- Finished runs created since from, by outcome, per job.
SELECT job_id,
    (count(*) FILTER (WHERE status = 'succeeded'))::int AS succeeded,
    (count(*) FILTER (WHERE status = 'failed'))::int AS failed,
    (count(*) FILTER (WHERE status = 'cancelled'))::int AS cancelled
FROM runs
WHERE namespace_id = @namespace_id AND created_at >= @from_time::timestamptz AND job_id = ANY(@job_ids::uuid[])
GROUP BY job_id;

-- name: ListSchedulesForJobs :many
-- The live schedules of the jobs, with the scheduled version number.
SELECT sqlc.embed(s), v.version AS job_version
FROM job_schedules s
JOIN job_versions v ON v.namespace_id = s.namespace_id AND v.id = s.job_version_id
WHERE s.namespace_id = @namespace_id AND NOT s.deleted AND s.job_id = ANY(@job_ids::uuid[]);

-- name: GetRunStats :many
-- Run counts, duration percentiles of succeeded runs, and usage of the runs
-- created in [from, to), per bucket plus one total row (is_total). bucket_local is the bucket's
-- wall-clock start in the zone, the key to match buckets; bucket_start is the instant.
-- A run's cost is incomplete by the GetRunUsage rule: some attempt has
-- cost_complete = false. A NULL job_id means every job. The duration columns
-- are -1 when no succeeded run has both timestamps.
WITH base AS (
    SELECT date_trunc(sqlc.arg(bucket)::text, r.created_at AT TIME ZONE sqlc.arg(tz)::text) AS bucket_local,
        r.status, r.late_at, r.started_at, r.finished_at,
        u.input_tokens, u.output_tokens, u.cost_pusd, u.cost_complete
    FROM runs r
    -- Lateral, so a filter on the runs prunes the task_runs read too (a grouped
    -- subquery would sum every task run of the namespace first).
    LEFT JOIN LATERAL (
        SELECT COALESCE(sum(t.input_tokens), 0) AS input_tokens,
            COALESCE(sum(t.output_tokens), 0) AS output_tokens,
            COALESCE(sum(t.cost_pusd), 0) AS cost_pusd,
            COALESCE(bool_and(t.cost_complete), true) AS cost_complete
        FROM task_runs t
        WHERE t.namespace_id = r.namespace_id AND t.run_id = r.id
    ) u ON true
    WHERE r.namespace_id = @namespace_id
      AND r.created_at >= @from_time::timestamptz AND r.created_at < @to_time::timestamptz
      AND (sqlc.narg(job_id)::uuid IS NULL OR r.job_id = sqlc.narg(job_id)::uuid)
)
SELECT COALESCE(bucket_local, 'epoch'::timestamp)::timestamp AS bucket_local,
    COALESCE(bucket_local AT TIME ZONE sqlc.arg(tz)::text, 'epoch'::timestamptz)::timestamptz AS bucket_start,
    (grouping(bucket_local) = 1)::boolean AS is_total,
    (count(*) FILTER (WHERE status = 'pending'))::int AS pending,
    (count(*) FILTER (WHERE status = 'running'))::int AS running,
    (count(*) FILTER (WHERE status = 'cancelling'))::int AS cancelling,
    (count(*) FILTER (WHERE status = 'succeeded'))::int AS succeeded,
    (count(*) FILTER (WHERE status = 'failed'))::int AS failed,
    (count(*) FILTER (WHERE status = 'cancelled'))::int AS cancelled,
    (count(*) FILTER (WHERE late_at IS NOT NULL))::int AS late,
    COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM finished_at - started_at))
        FILTER (WHERE status = 'succeeded' AND started_at IS NOT NULL AND finished_at IS NOT NULL), -1)::float8 AS duration_p50_seconds,
    COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM finished_at - started_at))
        FILTER (WHERE status = 'succeeded' AND started_at IS NOT NULL AND finished_at IS NOT NULL), -1)::float8 AS duration_p95_seconds,
    COALESCE(sum(input_tokens), 0)::bigint AS input_tokens,
    COALESCE(sum(output_tokens), 0)::bigint AS output_tokens,
    COALESCE(sum(cost_pusd), 0)::bigint AS cost_pusd,
    COALESCE(bool_or(NOT cost_complete), false)::boolean AS cost_incomplete
FROM base
GROUP BY GROUPING SETS ((bucket_local), ())
ORDER BY is_total, bucket_local;

-- name: ListRecentRunsOfJob :many
-- The newest row_limit runs of one job, newest first.
SELECT r.id, r.status, r.created_at, r.started_at, r.finished_at, (r.late_at IS NOT NULL)::boolean AS late
FROM runs r
WHERE r.namespace_id = @namespace_id AND r.job_id = @job_id
ORDER BY r.created_at DESC, r.id DESC
LIMIT @row_limit::int;

-- name: ListTaskRunsForRuns :many
-- Every attempt of every task of the runs, in the order the rows were made
-- (task_runs_namespace_run_idx).
SELECT t.run_id, t.task_id, t.attempt, t.status, t.started_at, t.finished_at, t.reused_from_run_id
FROM task_runs t
WHERE t.namespace_id = @namespace_id AND t.run_id = ANY(@run_ids::uuid[])
ORDER BY t.run_id, t.created_at, t.task_id, t.attempt;

-- name: GetTaskStats :many
-- Per base task (fan-out instances "<task>[<i>]" roll up under "<task>") over
-- the runs of one job created in [prev_from, to_time): counts, duration
-- percentiles of succeeded roll-ups, tokens and cost. Current is
-- created_at >= from_time, previous is before it. Step 1 rolls up each
-- (run, base task): the final status follows rollUp in insights_grid.go
-- (running, waiting, pending, failed, cancelled, succeeded, else skipped) over
-- the latest attempt of each instance; start is the first start and finish the
-- last finish of those attempts; usage sums every attempt. Skipped roll-ups are
-- not runs. The duration columns are -1 when there is no succeeded roll-up with
-- both timestamps. cost_incomplete follows the GetRunUsage rule.
WITH att AS (
    SELECT r.id AS run_id, r.created_at,
        regexp_replace(t.task_id, '\[[0-9]+\]$', '') AS base_id,
        t.status, t.started_at, t.finished_at,
        t.input_tokens, t.output_tokens, t.cost_pusd, t.cost_complete,
        (t.attempt = max(t.attempt) OVER (PARTITION BY t.run_id, t.task_id)) AS is_final
    FROM runs r
    JOIN task_runs t ON t.namespace_id = r.namespace_id AND t.run_id = r.id
    WHERE r.namespace_id = @namespace_id AND r.job_id = @job_id
      AND r.created_at >= sqlc.arg(prev_from)::timestamptz AND r.created_at < sqlc.arg(to_time)::timestamptz
),
rolled AS (
    SELECT run_id, base_id, min(created_at) AS created_at,
        CASE
            WHEN bool_or(status = 'running') FILTER (WHERE is_final) THEN 'running'
            WHEN bool_or(status = 'waiting') FILTER (WHERE is_final) THEN 'waiting'
            WHEN bool_or(status = 'pending') FILTER (WHERE is_final) THEN 'pending'
            WHEN bool_or(status = 'failed') FILTER (WHERE is_final) THEN 'failed'
            WHEN bool_or(status = 'cancelled') FILTER (WHERE is_final) THEN 'cancelled'
            WHEN bool_or(status = 'succeeded') FILTER (WHERE is_final) THEN 'succeeded'
            ELSE 'skipped'
        END AS status,
        min(started_at) FILTER (WHERE is_final) AS started_at,
        max(finished_at) FILTER (WHERE is_final) AS finished_at,
        sum(input_tokens) AS input_tokens, sum(output_tokens) AS output_tokens,
        sum(cost_pusd) AS cost_pusd, bool_and(cost_complete) AS cost_complete
    FROM att
    GROUP BY run_id, base_id
)
SELECT base_id::text AS task_id,
    (count(*) FILTER (WHERE created_at >= sqlc.arg(from_time)::timestamptz AND status <> 'skipped'))::int AS runs,
    (count(*) FILTER (WHERE created_at >= sqlc.arg(from_time)::timestamptz AND status = 'failed'))::int AS failed,
    (count(*) FILTER (WHERE created_at < sqlc.arg(from_time)::timestamptz AND status <> 'skipped'))::int AS previous_runs,
    COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM finished_at - started_at))
        FILTER (WHERE created_at >= sqlc.arg(from_time)::timestamptz AND status = 'succeeded'
                AND started_at IS NOT NULL AND finished_at IS NOT NULL), -1)::float8 AS duration_p50_seconds,
    COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM finished_at - started_at))
        FILTER (WHERE created_at >= sqlc.arg(from_time)::timestamptz AND status = 'succeeded'
                AND started_at IS NOT NULL AND finished_at IS NOT NULL), -1)::float8 AS duration_p95_seconds,
    COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM finished_at - started_at))
        FILTER (WHERE created_at < sqlc.arg(from_time)::timestamptz AND status = 'succeeded'
                AND started_at IS NOT NULL AND finished_at IS NOT NULL), -1)::float8 AS previous_p50_seconds,
    (COALESCE(sum(input_tokens) FILTER (WHERE created_at >= sqlc.arg(from_time)::timestamptz), 0))::bigint AS input_tokens,
    (COALESCE(sum(output_tokens) FILTER (WHERE created_at >= sqlc.arg(from_time)::timestamptz), 0))::bigint AS output_tokens,
    (COALESCE(sum(cost_pusd) FILTER (WHERE created_at >= sqlc.arg(from_time)::timestamptz), 0))::bigint AS cost_pusd,
    COALESCE(bool_or(NOT cost_complete) FILTER (WHERE created_at >= sqlc.arg(from_time)::timestamptz), false)::boolean AS cost_incomplete
FROM rolled
GROUP BY base_id
HAVING count(*) FILTER (WHERE created_at >= sqlc.arg(from_time)::timestamptz AND status <> 'skipped') > 0
    OR count(*) FILTER (WHERE created_at < sqlc.arg(from_time)::timestamptz AND status <> 'skipped') > 0;

-- name: GetFailureStats :many
-- The failed runs created in [from, to), counted per (job, local day), per
-- (local weekday, hour) and per stored failure class, plus one total row, in
-- one pass. kind names the grouping set: 'job_day', 'hour', 'class' or
-- 'total'. day_start is the instant the local day starts in the zone; weekday is 0 = Monday ... 6 = Sunday. failure_class is the
-- ajs.v1.FailureClass number, or -1 for runs with no run_failure_classes row
-- yet (unclassified). A NULL job_id means every job. Unused columns of a row
-- hold placeholders ('', epoch, -1).
WITH base AS (
    SELECT j.name AS job_name,
        date_trunc('day', r.created_at AT TIME ZONE sqlc.arg(tz)::text) AS day_local,
        (extract(isodow FROM r.created_at AT TIME ZONE sqlc.arg(tz)::text) - 1)::int AS weekday,
        extract(hour FROM r.created_at AT TIME ZONE sqlc.arg(tz)::text)::int AS hour,
        COALESCE(c.failure_class::int, -1) AS failure_class
    FROM runs r
    JOIN jobs j ON j.namespace_id = r.namespace_id AND j.id = r.job_id
    LEFT JOIN run_failure_classes c ON c.namespace_id = r.namespace_id AND c.run_id = r.id
    WHERE r.namespace_id = @namespace_id AND r.status = 'failed'
      AND r.created_at >= @from_time::timestamptz AND r.created_at < @to_time::timestamptz
      AND (sqlc.narg(job_id)::uuid IS NULL OR r.job_id = sqlc.narg(job_id)::uuid)
)
SELECT (CASE
        WHEN grouping(job_name, day_local) = 0 THEN 'job_day'
        WHEN grouping(weekday, hour) = 0 THEN 'hour'
        WHEN grouping(failure_class) = 0 THEN 'class'
        ELSE 'total'
    END)::text AS kind,
    COALESCE(job_name, '')::text AS job_name,
    COALESCE(day_local AT TIME ZONE sqlc.arg(tz)::text, 'epoch'::timestamptz)::timestamptz AS day_start,
    COALESCE(weekday, -1)::int AS weekday,
    COALESCE(hour, -1)::int AS hour,
    (CASE WHEN grouping(failure_class) = 0 THEN failure_class ELSE -1 END)::int AS failure_class,
    count(*)::int AS failed
FROM base
GROUP BY GROUPING SETS ((job_name, day_local), (weekday, hour), (failure_class), ())
ORDER BY kind, job_name, day_start, weekday, hour, failed DESC, failure_class;

-- name: GetJobStats :many
-- Per job over the runs created in [prev_from, to_time): current is
-- created_at >= from_time, previous is before it. Counts, duration
-- percentiles of succeeded runs and usage of the current period, the number
-- of succeeded runs with a duration in each period, and the previous period's
-- p50. Durations, usage and cost_incomplete follow GetRunStats (same lateral
-- usage sum and the GetRunUsage rule). The duration columns are -1 when no
-- succeeded run has both timestamps. Jobs with no current run are left out.
WITH base AS (
    SELECT r.job_id, (r.created_at >= sqlc.arg(from_time)::timestamptz) AS cur,
        r.status, r.started_at, r.finished_at,
        u.input_tokens, u.output_tokens, u.cost_pusd, u.cost_complete
    FROM runs r
    -- As GetRunStats; the usage of previous-period runs is never read.
    LEFT JOIN LATERAL (
        SELECT COALESCE(sum(t.input_tokens), 0) AS input_tokens,
            COALESCE(sum(t.output_tokens), 0) AS output_tokens,
            COALESCE(sum(t.cost_pusd), 0) AS cost_pusd,
            COALESCE(bool_and(t.cost_complete), true) AS cost_complete
        FROM task_runs t
        WHERE t.namespace_id = r.namespace_id AND t.run_id = r.id
          AND r.created_at >= sqlc.arg(from_time)::timestamptz
    ) u ON true
    WHERE r.namespace_id = @namespace_id
      AND r.created_at >= sqlc.arg(prev_from)::timestamptz AND r.created_at < sqlc.arg(to_time)::timestamptz
)
SELECT j.name::text AS job_name,
    (count(*) FILTER (WHERE cur))::int AS runs,
    (count(*) FILTER (WHERE cur AND b.status = 'failed'))::int AS failed,
    (count(*) FILTER (WHERE cur AND b.status = 'succeeded' AND started_at IS NOT NULL AND finished_at IS NOT NULL))::int AS succeeded,
    (count(*) FILTER (WHERE NOT cur AND b.status = 'succeeded' AND started_at IS NOT NULL AND finished_at IS NOT NULL))::int AS previous_succeeded,
    COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM finished_at - started_at))
        FILTER (WHERE cur AND b.status = 'succeeded' AND started_at IS NOT NULL AND finished_at IS NOT NULL), -1)::float8 AS duration_p50_seconds,
    COALESCE(percentile_cont(0.95) WITHIN GROUP (ORDER BY extract(epoch FROM finished_at - started_at))
        FILTER (WHERE cur AND b.status = 'succeeded' AND started_at IS NOT NULL AND finished_at IS NOT NULL), -1)::float8 AS duration_p95_seconds,
    COALESCE(percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM finished_at - started_at))
        FILTER (WHERE NOT cur AND b.status = 'succeeded' AND started_at IS NOT NULL AND finished_at IS NOT NULL), -1)::float8 AS previous_p50_seconds,
    (COALESCE(sum(input_tokens) FILTER (WHERE cur), 0))::bigint AS input_tokens,
    (COALESCE(sum(output_tokens) FILTER (WHERE cur), 0))::bigint AS output_tokens,
    (COALESCE(sum(cost_pusd) FILTER (WHERE cur), 0))::bigint AS cost_pusd,
    COALESCE(bool_or(NOT cost_complete) FILTER (WHERE cur), false)::boolean AS cost_incomplete
FROM base b
JOIN jobs j ON j.namespace_id = @namespace_id AND j.id = b.job_id
GROUP BY j.name
HAVING count(*) FILTER (WHERE cur) > 0
ORDER BY j.name;
