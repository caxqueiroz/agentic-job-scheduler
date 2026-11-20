-- name: AppendTaskLogs :execrows
-- Appends log lines of one task attempt. Lines already stored (same
-- attempt and seq) are left as they are, so a retried append is harmless.
-- @lines is a JSON array of {seq, logged_at, level, message}.
INSERT INTO task_logs (namespace_id, run_id, task_id, item_index, attempt, seq, logged_at, level, message)
SELECT r.namespace_id, r.id, @task_id::text, sqlc.narg(item_index)::integer, @attempt::integer,
       l.seq, l.logged_at, l.level, l.message
FROM runs r,
     jsonb_to_recordset(@lines::jsonb) AS l(seq bigint, logged_at timestamptz, level text, message text)
WHERE r.namespace_id = @namespace_id AND r.id = @run_id
ON CONFLICT DO NOTHING;

-- name: ListTaskLogs :many
-- Log lines of a run in (task, item, attempt, seq) order, optionally for
-- one task, fan-out item or attempt.
SELECT * FROM task_logs
WHERE namespace_id = @namespace_id AND run_id = @run_id
  AND (sqlc.narg(task_id)::text IS NULL OR task_id = sqlc.narg(task_id)::text)
  AND (sqlc.narg(item_index)::integer IS NULL OR item_index = sqlc.narg(item_index)::integer)
  AND (sqlc.narg(attempt)::integer IS NULL OR attempt = sqlc.narg(attempt)::integer)
  AND (NOT @has_cursor::boolean OR (task_id, COALESCE(item_index, -1), attempt, seq) >
       (@cursor_task_id::text, @cursor_item_index::integer, @cursor_attempt::integer, @cursor_seq::bigint))
ORDER BY task_id, COALESCE(item_index, -1), attempt, seq
LIMIT @row_limit;

-- name: ListLastTaskLogs :many
-- The last @row_limit lines of one task attempt (a fan-out item when
-- item_index is set), newest first.
SELECT * FROM task_logs
WHERE namespace_id = @namespace_id AND run_id = @run_id AND task_id = @task_id
  AND item_index IS NOT DISTINCT FROM sqlc.narg(item_index)::integer
  AND attempt = @attempt
ORDER BY seq DESC
LIMIT @row_limit;
