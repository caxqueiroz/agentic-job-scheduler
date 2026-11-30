-- name: ListJobsForSummary :many
-- One page of the namespace's jobs for the Jobs list: the live schedule (if
-- any) and the latest run's status, filtered and cut after a name.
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
