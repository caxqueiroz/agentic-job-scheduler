-- name: InsertRun :one
-- A run the API starts (manual, api, agent or webhook). It is pending until
-- its workflow start is confirmed.
INSERT INTO runs (id, namespace_id, job_id, job_version_id, inputs, workflow_id, triggered_by)
VALUES (@id, @namespace_id, @job_id, @job_version_id, @inputs, @workflow_id, @triggered_by)
RETURNING *;

-- name: InsertRetryRun :one
-- A run RetryRun starts: the retried run's version and inputs, and, for a
-- retry from a task, the frozen reuse snapshot. Pending, as InsertRun.
INSERT INTO runs (id, namespace_id, job_id, job_version_id, inputs, workflow_id, triggered_by,
                  retry_of_run_id, retry_from_task_id, reuse)
SELECT @id, s.namespace_id, s.job_id, s.job_version_id, s.inputs, @workflow_id, @triggered_by,
       s.id, sqlc.narg(retry_from_task_id)::text, sqlc.narg(reuse)::jsonb
FROM runs s
WHERE s.namespace_id = @namespace_id AND s.id = @retry_of_run_id
RETURNING *;

-- name: GetFailureSummary :one
SELECT * FROM run_failure_summaries
WHERE namespace_id = @namespace_id AND run_id = @run_id AND explanation_hash = @explanation_hash;

-- name: InsertFailureSummary :exec
INSERT INTO run_failure_summaries (namespace_id, run_id, explanation_hash, summary, provider, model)
SELECT r.namespace_id, r.id, @explanation_hash, @summary, @provider, @model
FROM runs r WHERE r.namespace_id = @namespace_id AND r.id = @run_id
ON CONFLICT DO NOTHING;

-- name: InsertScheduledRun :execrows
-- Called by a workflow a Temporal Schedule started: the run is recorded
-- already running with its workflow's IDs, so the reconciler never starts
-- it. Repeating it (an activity retry) inserts nothing.
INSERT INTO runs (id, namespace_id, job_id, job_version_id, inputs, workflow_id, temporal_run_id,
                  status, start_attempts, started_at, triggered_by)
SELECT @id, v.namespace_id, v.job_id, v.id, '{}'::jsonb, @workflow_id, @temporal_run_id::text,
       'running', 1, @started_at::timestamptz, 'schedule'
FROM job_versions v
WHERE v.namespace_id = @namespace_id AND v.id = @job_version_id
ON CONFLICT DO NOTHING;

-- name: ScheduledVersionJobDeleted :one
-- Whether a scheduled version's job was deleted. A Temporal Schedule can
-- still fire after DeleteJob, until the schedule's removal reaches Temporal;
-- such a stale trigger must not run the job.
SELECT (j.deleted_at IS NOT NULL)::boolean AS job_deleted
FROM job_versions v
JOIN jobs j ON j.namespace_id = v.namespace_id AND j.id = v.job_id
WHERE v.namespace_id = @namespace_id AND v.id = @job_version_id;

-- name: GetRun :one
SELECT r.*, j.name AS job_name, v.version AS job_version
FROM runs r
JOIN jobs j ON j.namespace_id = r.namespace_id AND j.id = r.job_id
JOIN job_versions v ON v.namespace_id = r.namespace_id AND v.id = r.job_version_id
WHERE r.namespace_id = @namespace_id AND r.id = @id;

-- name: ListRuns :many
SELECT r.*, j.name AS job_name, v.version AS job_version
FROM runs r
JOIN jobs j ON j.namespace_id = r.namespace_id AND j.id = r.job_id
JOIN job_versions v ON v.namespace_id = r.namespace_id AND v.id = r.job_version_id
WHERE r.namespace_id = @namespace_id
  AND (sqlc.narg(job_id)::uuid IS NULL OR r.job_id = sqlc.narg(job_id)::uuid)
  AND (cardinality(@statuses::text[]) = 0 OR r.status = ANY(@statuses::text[]))
  AND (cardinality(@triggers::text[]) = 0 OR r.triggered_by = ANY(@triggers::text[]))
  AND (NOT @late_only::boolean OR r.late_at IS NOT NULL)
  AND (sqlc.narg(created_after)::timestamptz IS NULL OR r.created_at >= sqlc.narg(created_after)::timestamptz)
  AND (sqlc.narg(created_before)::timestamptz IS NULL OR r.created_at < sqlc.narg(created_before)::timestamptz)
  AND (COALESCE(cardinality(@failure_classes::smallint[]), 0) = 0 OR EXISTS (
      SELECT 1 FROM run_failure_classes c
      WHERE c.namespace_id = r.namespace_id AND c.run_id = r.id AND c.failure_class = ANY(@failure_classes::smallint[])))
  AND (NOT @has_cursor::boolean OR (r.created_at, r.id) < (@cursor_created_at::timestamptz, @cursor_id::uuid))
ORDER BY r.created_at DESC, r.id DESC
LIMIT @row_limit;

-- name: ListWaitingRuns :many
-- ListRuns for the waiting filters. It starts from the runs that wait (the
-- small side, through approvals_namespace_status_idx and event_waits_waiting_idx)
-- and not from the newest runs. With both flags set, a run waiting for either
-- matches. Only live runs can wait.
SELECT r.*, j.name AS job_name, v.version AS job_version
FROM runs r
JOIN jobs j ON j.namespace_id = r.namespace_id AND j.id = r.job_id
JOIN job_versions v ON v.namespace_id = r.namespace_id AND v.id = r.job_version_id
WHERE r.namespace_id = @namespace_id
  AND r.status IN ('pending', 'running', 'cancelling')
  AND r.id IN (
      SELECT a.run_id FROM approvals a
      WHERE @waiting_for_approval::boolean AND a.namespace_id = @namespace_id AND a.status = 'waiting'
      UNION
      SELECT w.run_id FROM event_waits w
      WHERE @waiting_for_event::boolean AND w.namespace_id = @namespace_id AND w.status = 'waiting')
  AND (sqlc.narg(job_id)::uuid IS NULL OR r.job_id = sqlc.narg(job_id)::uuid)
  AND (cardinality(@statuses::text[]) = 0 OR r.status = ANY(@statuses::text[]))
  AND (cardinality(@triggers::text[]) = 0 OR r.triggered_by = ANY(@triggers::text[]))
  AND (NOT @late_only::boolean OR r.late_at IS NOT NULL)
  AND (sqlc.narg(created_after)::timestamptz IS NULL OR r.created_at >= sqlc.narg(created_after)::timestamptz)
  AND (sqlc.narg(created_before)::timestamptz IS NULL OR r.created_at < sqlc.narg(created_before)::timestamptz)
  AND (COALESCE(cardinality(@failure_classes::smallint[]), 0) = 0 OR EXISTS (
      SELECT 1 FROM run_failure_classes c
      WHERE c.namespace_id = r.namespace_id AND c.run_id = r.id AND c.failure_class = ANY(@failure_classes::smallint[])))
  AND (NOT @has_cursor::boolean OR (r.created_at, r.id) < (@cursor_created_at::timestamptz, @cursor_id::uuid))
ORDER BY r.created_at DESC, r.id DESC
LIMIT @row_limit;

-- name: FinishScheduledRun :one
-- Ends a scheduled run whose CreateScheduledRun did not report success: the
-- activity may still have inserted the row (a lost response, or an attempt
-- still running). Inserts the run already terminal, or ends the row it finds.
-- A later InsertScheduledRun then hits the row and changes nothing. Returns
-- the row only when this write ended the run, so it is counted once.
-- A failed run also queues its run_failed alert, in the same statement, when
-- the namespace's notification settings select it.
WITH upd AS (
    INSERT INTO runs (id, namespace_id, job_id, job_version_id, inputs, workflow_id, temporal_run_id,
                      status, start_attempts, started_at, finished_at, error, triggered_by)
    SELECT @id, v.namespace_id, v.job_id, v.id, '{}'::jsonb, @workflow_id, @temporal_run_id::text,
           @status::text, 1, @finished_at::timestamptz, @finished_at::timestamptz, sqlc.narg(error)::text, 'schedule'
    FROM job_versions v
    WHERE v.namespace_id = @namespace_id AND v.id = @job_version_id
      AND @status::text IN ('failed', 'cancelled')
    ON CONFLICT (id) DO UPDATE SET
        status = EXCLUDED.status,
        error = EXCLUDED.error,
        started_at = COALESCE(runs.started_at, EXCLUDED.started_at),
        finished_at = EXCLUDED.finished_at
    WHERE runs.namespace_id = EXCLUDED.namespace_id
      AND runs.workflow_id = EXCLUDED.workflow_id
      AND runs.status NOT IN ('succeeded', 'failed', 'cancelled')
    RETURNING namespace_id, id, job_id, status, started_at, finished_at, triggered_by
),
    ins AS (
        INSERT INTO notifications (namespace_id, event, dedupe_key, run_id)
        SELECT upd.namespace_id, 'run_failed', 'run_failed:' || upd.id, upd.id
        FROM upd
        JOIN notification_settings s ON s.namespace_id = upd.namespace_id
        JOIN jobs j ON j.namespace_id = upd.namespace_id AND j.id = upd.job_id
        WHERE 'run_failed' = ANY(s.events) AND (cardinality(s.jobs) = 0 OR j.name = ANY(s.jobs))
          AND upd.status = 'failed'
        ON CONFLICT (namespace_id, dedupe_key) DO NOTHING
    )
SELECT started_at, finished_at, triggered_by FROM upd;

-- name: RecordStartAttempt :one
-- Scheduled runs are started by Temporal, never by the API.
UPDATE runs SET start_attempts = start_attempts + 1, last_start_attempt_at = now()
WHERE namespace_id = @namespace_id AND id = @id AND status = 'pending' AND triggered_by <> 'schedule'
RETURNING start_attempts, workflow_id;

-- name: MarkRunStarted :one
-- Records the Temporal run ID and moves pending to running. Any other
-- status (cancelling or terminal) is left as it is.
UPDATE runs SET
    temporal_run_id = COALESCE(temporal_run_id, @temporal_run_id::text),
    status = CASE WHEN status = 'pending' THEN 'running' ELSE status END,
    started_at = CASE WHEN status = 'pending' THEN COALESCE(started_at, now()) ELSE started_at END
WHERE namespace_id = @namespace_id AND id = @id
RETURNING status;

-- name: MarkRunStartFailed :execrows
-- Only for a start that Temporal definitively rejected.
-- Also queues the run_failed alert when the namespace's notification
-- settings select it.
WITH upd AS (
    UPDATE runs SET status = 'failed', error = @error::text, finished_at = now()
    WHERE runs.namespace_id = @namespace_id AND runs.id = @id AND runs.status = 'pending'
    RETURNING runs.namespace_id, runs.id, runs.job_id, runs.status
),
    ins AS (
        INSERT INTO notifications (namespace_id, event, dedupe_key, run_id)
        SELECT upd.namespace_id, 'run_failed', 'run_failed:' || upd.id, upd.id
        FROM upd
        JOIN notification_settings s ON s.namespace_id = upd.namespace_id
        JOIN jobs j ON j.namespace_id = upd.namespace_id AND j.id = upd.job_id
        WHERE 'run_failed' = ANY(s.events) AND (cardinality(s.jobs) = 0 OR j.name = ANY(s.jobs))
        ON CONFLICT (namespace_id, dedupe_key) DO NOTHING
    )
SELECT id FROM upd;

-- name: RequestRunCancel :one
UPDATE runs SET status = 'cancelling', cancel_requested_at = COALESCE(cancel_requested_at, now())
WHERE namespace_id = @namespace_id AND id = @id
  AND status IN ('pending', 'running', 'cancelling')
RETURNING status;

-- name: MarkRunCancelled :execrows
-- Reconciler only: a cancel was requested for a run whose workflow start was
-- never confirmed and is not visible in Temporal after the grace period.
UPDATE runs SET status = 'cancelled', finished_at = now()
WHERE namespace_id = @namespace_id AND id = @id
  AND status = 'cancelling' AND temporal_run_id IS NULL;

-- name: ClaimRunsToReconcile :many
-- Leases pending and cancelling runs not checked since @checked_before.
-- SKIP LOCKED plus the lease keeps API replicas from working on the same run.
UPDATE runs SET last_checked_at = now()
WHERE id IN (
    SELECT c.id FROM runs c
    WHERE c.namespace_id = @namespace_id
      AND c.status IN ('pending', 'cancelling')
      AND COALESCE(c.last_checked_at, c.created_at) < @checked_before::timestamptz
    ORDER BY COALESCE(c.last_checked_at, c.created_at)
    LIMIT @row_limit
    FOR UPDATE SKIP LOCKED
)
AND namespace_id = @namespace_id
RETURNING *;

-- name: ListTaskRuns :many
SELECT * FROM task_runs
WHERE namespace_id = @namespace_id AND run_id = @run_id
ORDER BY created_at, task_id, attempt;

-- name: OrchestratorMarkRunRunning :execrows
-- The orchestrator's first index write. Moves pending to running; a
-- cancelling run stays cancelling and a terminal run is left alone.
UPDATE runs SET
    status = CASE WHEN status = 'pending' THEN 'running' ELSE status END,
    started_at = COALESCE(started_at, @started_at::timestamptz)
WHERE namespace_id = @namespace_id AND id = @id
  AND status IN ('pending', 'running', 'cancelling');

-- name: OrchestratorFinishRun :one
-- Writes the run's terminal status. A run that is already terminal keeps
-- its status, so a repeated write never changes the outcome. Returns the
-- row only for the write that ended the run, so it is counted once.
-- A failed run also queues its run_failed alert, in the same statement, when
-- the namespace's notification settings select it.
WITH upd AS (
    UPDATE runs SET
        status = @status::text,
        error = sqlc.narg(error)::text,
        started_at = COALESCE(runs.started_at, @finished_at::timestamptz),
        finished_at = @finished_at::timestamptz
    WHERE runs.namespace_id = @namespace_id AND runs.id = @id
      AND runs.status NOT IN ('succeeded', 'failed', 'cancelled')
      AND @status::text IN ('succeeded', 'failed', 'cancelled')
    RETURNING runs.namespace_id, runs.id, runs.job_id, runs.status, runs.started_at, runs.finished_at, runs.triggered_by
),
    ins AS (
        INSERT INTO notifications (namespace_id, event, dedupe_key, run_id)
        SELECT upd.namespace_id, 'run_failed', 'run_failed:' || upd.id, upd.id
        FROM upd
        JOIN notification_settings s ON s.namespace_id = upd.namespace_id
        JOIN jobs j ON j.namespace_id = upd.namespace_id AND j.id = upd.job_id
        WHERE 'run_failed' = ANY(s.events) AND (cardinality(s.jobs) = 0 OR j.name = ANY(s.jobs))
          AND upd.status = 'failed'
        ON CONFLICT (namespace_id, dedupe_key) DO NOTHING
    )
SELECT started_at, finished_at, triggered_by FROM upd;

-- name: OrchestratorMarkRunLate :one
-- Flags a run that went past its late_after. late_at is the due time. No row
-- means the run was already late or already over, so it is not counted.
-- The run_late alert is queued in the same statement, when the namespace's
-- notification settings select it.
WITH upd AS (
    UPDATE runs SET late_at = @late_at::timestamptz
    WHERE runs.namespace_id = @namespace_id AND runs.id = @id
      AND runs.late_at IS NULL
      AND runs.status NOT IN ('succeeded', 'failed', 'cancelled')
    RETURNING runs.namespace_id, runs.id, runs.job_id, runs.status, runs.triggered_by
),
    ins AS (
        INSERT INTO notifications (namespace_id, event, dedupe_key, run_id)
        SELECT upd.namespace_id, 'run_late', 'run_late:' || upd.id, upd.id
        FROM upd
        JOIN notification_settings s ON s.namespace_id = upd.namespace_id
        JOIN jobs j ON j.namespace_id = upd.namespace_id AND j.id = upd.job_id
        WHERE 'run_late' = ANY(s.events) AND (cardinality(s.jobs) = 0 OR j.name = ANY(s.jobs))
        ON CONFLICT (namespace_id, dedupe_key) DO NOTHING
    )
SELECT triggered_by FROM upd;

-- name: UpsertTaskRun :execrows
-- Records one task attempt. Repeating a write is harmless, and a terminal
-- attempt status is never replaced. Usage is set, never added to, so a
-- repeated write cannot count tokens or cost twice.
INSERT INTO task_runs (namespace_id, run_id, task_id, attempt, status, started_at, finished_at, error, outputs,
                       error_type, input_tokens, output_tokens, cost_pusd, cost_complete, model, provider, llm_calls,
                       inputs, reused_from_run_id)
SELECT r.namespace_id, r.id, @task_id, @attempt, @status, sqlc.narg(started_at)::timestamptz,
       sqlc.narg(finished_at)::timestamptz, sqlc.narg(error)::text, sqlc.narg(outputs)::jsonb,
       sqlc.narg(error_type)::text, @input_tokens::bigint, @output_tokens::bigint,
       sqlc.narg(cost_pusd)::bigint, @cost_complete::boolean, sqlc.narg(model)::text,
       sqlc.narg(provider)::text, sqlc.narg(llm_calls)::jsonb, sqlc.narg(inputs)::jsonb,
       sqlc.narg(reused_from_run_id)::uuid
FROM runs r WHERE r.namespace_id = @namespace_id AND r.id = @run_id
ON CONFLICT (run_id, task_id, attempt) DO UPDATE SET
    status = EXCLUDED.status,
    inputs = COALESCE(task_runs.inputs, EXCLUDED.inputs),
    reused_from_run_id = COALESCE(task_runs.reused_from_run_id, EXCLUDED.reused_from_run_id),
    started_at = COALESCE(task_runs.started_at, EXCLUDED.started_at),
    finished_at = COALESCE(EXCLUDED.finished_at, task_runs.finished_at),
    error = COALESCE(EXCLUDED.error, task_runs.error),
    outputs = COALESCE(EXCLUDED.outputs, task_runs.outputs),
    error_type = COALESCE(EXCLUDED.error_type, task_runs.error_type),
    input_tokens = CASE WHEN EXCLUDED.llm_calls IS NULL THEN task_runs.input_tokens ELSE EXCLUDED.input_tokens END,
    output_tokens = CASE WHEN EXCLUDED.llm_calls IS NULL THEN task_runs.output_tokens ELSE EXCLUDED.output_tokens END,
    cost_pusd = CASE WHEN EXCLUDED.llm_calls IS NULL THEN task_runs.cost_pusd ELSE EXCLUDED.cost_pusd END,
    cost_complete = CASE WHEN EXCLUDED.llm_calls IS NULL THEN task_runs.cost_complete ELSE EXCLUDED.cost_complete END,
    model = COALESCE(EXCLUDED.model, task_runs.model),
    provider = COALESCE(EXCLUDED.provider, task_runs.provider),
    llm_calls = COALESCE(EXCLUDED.llm_calls, task_runs.llm_calls)
WHERE task_runs.namespace_id = EXCLUDED.namespace_id
  AND task_runs.status IN ('pending', 'running', 'waiting');

-- name: GetRunUsage :one
-- Token and cost totals of a run over every attempt, failed ones included.
-- cost_complete is false when any attempt had a call without a price;
-- total_cost_pusd then covers only the priced calls.
SELECT COALESCE(SUM(input_tokens), 0)::bigint AS total_input_tokens,
       COALESCE(SUM(output_tokens), 0)::bigint AS total_output_tokens,
       COALESCE(SUM(cost_pusd), 0)::bigint AS total_cost_pusd,
       COALESCE(bool_and(cost_complete), true)::boolean AS cost_complete
FROM task_runs
WHERE namespace_id = @namespace_id AND run_id = @run_id;

-- name: UpsertApproval :exec
-- Records an approval step. Only a waiting approval changes, so the first
-- outcome the workflow recorded is kept and repeated writes are harmless.
INSERT INTO approvals (namespace_id, run_id, task_id, message, status, on_timeout, expires_at, requested_at,
                       decided_by_token_id, decided_by_name, decided_at, comment, request_id)
SELECT r.namespace_id, r.id, @task_id, @message, @status, @on_timeout, sqlc.narg(expires_at)::timestamptz,
       @requested_at, sqlc.narg(decided_by_token_id)::uuid, sqlc.narg(decided_by_name)::text,
       sqlc.narg(decided_at)::timestamptz, sqlc.narg(comment)::text, sqlc.narg(request_id)::text
FROM runs r WHERE r.namespace_id = @namespace_id AND r.id = @run_id
ON CONFLICT (run_id, task_id) DO UPDATE SET
    status = EXCLUDED.status,
    decided_by_token_id = EXCLUDED.decided_by_token_id,
    decided_by_name = EXCLUDED.decided_by_name,
    decided_at = EXCLUDED.decided_at,
    comment = EXCLUDED.comment,
    request_id = EXCLUDED.request_id
WHERE approvals.namespace_id = EXCLUDED.namespace_id
  AND approvals.status = 'waiting';

-- name: GetApproval :one
SELECT * FROM approvals
WHERE namespace_id = @namespace_id AND run_id = @run_id AND task_id = @task_id;

-- name: ListApprovals :many
SELECT * FROM approvals
WHERE namespace_id = @namespace_id AND run_id = @run_id
ORDER BY requested_at, task_id;
