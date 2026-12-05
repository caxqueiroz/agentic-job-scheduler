-- name: InsertJobEvent :one
INSERT INTO job_events (namespace_id, job_id, name, body, source, sent_by_token_id, sent_by_user_id)
VALUES (@namespace_id, @job_id, @name, @body::jsonb, @source, sqlc.narg(sent_by_token_id)::uuid, sqlc.narg(sent_by_user_id)::uuid)
RETURNING id, received_at;

-- name: FindJobEvent :one
-- The newest event of the run's job with this name received at or after
-- since. The job comes from the run, which the workflow activity knows.
SELECT e.* FROM job_events e
JOIN runs r ON r.namespace_id = e.namespace_id AND r.job_id = e.job_id
WHERE e.namespace_id = @namespace_id AND r.id = @run_id AND e.name = @name AND e.received_at >= @since
ORDER BY e.received_at DESC, e.id DESC
LIMIT 1;

-- name: UpsertEventWait :exec
-- Records an event wait step. Only a waiting row changes, so the first
-- outcome the workflow recorded is kept and repeated writes are harmless.
INSERT INTO event_waits (namespace_id, run_id, task_id, job_id, name, since, started_at, deadline, status, event_id, ended_at)
SELECT r.namespace_id, r.id, @task_id, r.job_id, @name, @since, @started_at, @deadline, @status,
       sqlc.narg(event_id)::uuid, sqlc.narg(ended_at)::timestamptz
FROM runs r WHERE r.namespace_id = @namespace_id AND r.id = @run_id
ON CONFLICT (run_id, task_id) DO UPDATE SET
    status = EXCLUDED.status,
    event_id = EXCLUDED.event_id,
    ended_at = EXCLUDED.ended_at
WHERE event_waits.namespace_id = EXCLUDED.namespace_id
  AND event_waits.status = 'waiting';

-- name: ListOpenEventWaits :many
-- The waits an event of this job and name can reach: waiting, on a run that
-- is not finished.
SELECT w.run_id, w.task_id, r.workflow_id
FROM event_waits w
JOIN runs r ON r.namespace_id = w.namespace_id AND r.id = w.run_id
WHERE w.namespace_id = @namespace_id AND w.job_id = @job_id AND w.name = @name
  AND w.status = 'waiting'
  AND r.status NOT IN ('succeeded', 'failed', 'cancelled')
ORDER BY w.started_at, w.run_id, w.task_id;

-- name: ListEventWaits :many
SELECT * FROM event_waits
WHERE namespace_id = @namespace_id AND run_id = @run_id
ORDER BY started_at, task_id;

-- name: ListRunEventWaits :many
-- A run's waits with the receipt time of the event that ended each one.
SELECT w.task_id, w.name, w.status, w.since, w.started_at, w.deadline, w.event_id,
       e.received_at AS received_at
FROM event_waits w
LEFT JOIN job_events e ON e.namespace_id = w.namespace_id AND e.id = w.event_id
WHERE w.namespace_id = @namespace_id AND w.run_id = @run_id
ORDER BY w.started_at, w.task_id;

-- name: ListJobEvents :many
-- A job's events, newest first, optionally of one name
-- (job_events_lookup_idx with a name, job_events_job_received_idx without).
SELECT id, name, received_at, body, source
FROM job_events
WHERE namespace_id = @namespace_id AND job_id = @job_id
  AND (@name::text = '' OR name = @name::text)
  AND (NOT @has_cursor::boolean OR (received_at, id) < (@cursor_received_at::timestamptz, @cursor_id::uuid))
ORDER BY received_at DESC, id DESC
LIMIT @row_limit;

-- name: ListJobEventWaits :many
-- The event waits of a job's runs, newest started first
-- (event_waits_job_started_idx). run_finished marks a wait on a finished run.
-- open_only keeps the waits ListOpenEventWaits would find.
SELECT w.run_id, w.task_id, w.name, w.status, w.since, w.started_at, w.deadline, w.event_id,
       e.received_at AS received_at,
       (r.status IN ('succeeded', 'failed', 'cancelled'))::boolean AS run_finished
FROM event_waits w
JOIN runs r ON r.namespace_id = w.namespace_id AND r.id = w.run_id
LEFT JOIN job_events e ON e.namespace_id = w.namespace_id AND e.id = w.event_id
WHERE w.namespace_id = @namespace_id AND w.job_id = @job_id
  AND (NOT @open_only::boolean OR (w.status = 'waiting' AND r.status NOT IN ('succeeded', 'failed', 'cancelled')))
  AND (NOT @has_cursor::boolean
       OR w.started_at < @cursor_started_at::timestamptz
       OR (w.started_at = @cursor_started_at::timestamptz AND (w.run_id, w.task_id) > (@cursor_run_id::uuid, @cursor_task_id::text)))
ORDER BY w.started_at DESC, w.run_id, w.task_id
LIMIT @row_limit;
