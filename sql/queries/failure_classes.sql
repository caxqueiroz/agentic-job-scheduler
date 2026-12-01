-- name: ClaimUnclassifiedFailedRuns :many
-- Background classifier only: failed runs with no stored cause, newest
-- first, across namespaces (each row carries its namespace, and every
-- follow-up query is scoped by it). Run inside a transaction: the row locks
-- keep API replicas from classifying the same run, and NO KEY UPDATE still
-- lets other tables insert rows that reference the run (retries, alerts,
-- summaries). A run that finished in the last 10 seconds waits, so task rows
-- the orchestrator indexes late land before it is classified.
SELECT r.namespace_id, r.id
FROM runs r
WHERE r.status = 'failed'
  AND COALESCE(r.finished_at, r.created_at) < now() - interval '10 seconds'
  AND NOT EXISTS (
      SELECT 1 FROM run_failure_classes c
      WHERE c.namespace_id = r.namespace_id AND c.run_id = r.id)
ORDER BY r.finished_at DESC NULLS LAST
LIMIT @row_limit
FOR NO KEY UPDATE OF r SKIP LOCKED;

-- name: InsertFailureClass :execrows
INSERT INTO run_failure_classes (namespace_id, run_id, failure_class, task_id)
VALUES (@namespace_id, @run_id, @failure_class, @task_id)
ON CONFLICT DO NOTHING;
