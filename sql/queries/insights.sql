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
